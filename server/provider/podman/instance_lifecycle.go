package podman

import (
	"context"
	"fmt"
	"strings"
	"time"

	"oneclickvirt/global"
	"oneclickvirt/provider"
	"oneclickvirt/utils"

	"go.uber.org/zap"
)

func (p *PodmanProvider) rejectInfrastructureContainer(ctx context.Context, id string) error {
	if provider.IsRuntimeInfrastructureContainer(id) {
		return fmt.Errorf("refusing to manage runtime infrastructure container %s", id)
	}
	output, err := utils.ExecuteShellCommandContext(ctx, p.sshClient, fmt.Sprintf("%s inspect -f '{{.Name}}' %s 2>/dev/null", cliName, shellSingleQuote(id)))
	if err != nil {
		return nil
	}
	for _, name := range strings.Split(output, "\n") {
		if provider.IsRuntimeInfrastructureContainer(name) {
			return fmt.Errorf("refusing to manage runtime infrastructure container %s", id)
		}
	}
	return nil
}

// sshStartInstance starts without restarting a running guest.
func (p *PodmanProvider) sshStartInstance(ctx context.Context, id string) error {
	return p.sshStartInstanceWithTimeout(ctx, id, 30*time.Second)
}

func (p *PodmanProvider) sshStartInstanceWithTimeout(ctx context.Context, id string, timeout time.Duration) error {
	if err := utils.EnsureRuntimeContainerRunningWithTimeout(ctx, p.sshClient, cliName, id, timeout); err != nil {
		return err
	}
	if err := p.restoreIPv6AfterStart(id, ctx); err != nil {
		return p.stopAfterNetworkRestoreFailure(ctx, id, err)
	}
	return nil
}

func (p *PodmanProvider) stopAfterNetworkRestoreFailure(ctx context.Context, id string, restoreErr error) error {
	cleanupCtx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	output, err := utils.ExecuteShellCommandContext(cleanupCtx, p.sshClient, fmt.Sprintf("%s stop %s", cliName, shellSingleQuote(id)))
	if err != nil {
		return fmt.Errorf("network restore failed: %w; stopping container also failed: %v; output: %s", restoreErr, err, utils.TruncateString(strings.TrimSpace(output), 1000))
	}
	return fmt.Errorf("network restore failed; container stopped to avoid running with incomplete network configuration: %w", restoreErr)
}

// sshStopInstance confirms stopped state before returning success.
func (p *PodmanProvider) sshStopInstance(ctx context.Context, id string) error {
	if err := p.rejectInfrastructureContainer(ctx, id); err != nil {
		return err
	}
	return utils.StopRuntimeContainer(ctx, p.sshClient, cliName, id)
}

// sshRestartInstance 重启实例
func (p *PodmanProvider) sshRestartInstance(ctx context.Context, id string) error {
	restartCmd := fmt.Sprintf("%s restart %s", cliName, shellSingleQuote(id))
	output, err := utils.ExecuteShellCommandContext(ctx, p.sshClient, restartCmd)
	if err != nil {
		global.APP_LOG.Error("Podman实例重启失败",
			zap.String("id", utils.TruncateString(id, 32)),
			zap.String("output", utils.TruncateString(output, 500)),
			zap.Error(err))
		return fmt.Errorf("failed to restart container: %w; output: %s", err, utils.TruncateString(strings.TrimSpace(output), 8000))
	}
	global.APP_LOG.Info("Podman实例重启成功", zap.String("id", utils.TruncateString(id, 32)))
	if err := p.restoreIPv6AfterStart(id, ctx); err != nil {
		return p.stopAfterNetworkRestoreFailure(ctx, id, err)
	}
	return nil
}

// sshDeleteInstance 删除实例 - 多重删除策略
func (p *PodmanProvider) sshDeleteInstance(ctx context.Context, id string) error {
	if err := p.rejectInfrastructureContainer(ctx, id); err != nil {
		return err
	}
	global.APP_LOG.Debug("开始删除Podman实例", zap.String("id", utils.TruncateString(id, 32)))

	cleanupCmd := fmt.Sprintf("%s ps -a --filter %s --filter status=exited -q | xargs -r %s rm -f", cliName, containerNameFilter(id), cliName)
	if _, err := utils.ExecuteShellCommandContext(ctx, p.sshClient, cleanupCmd); err != nil && ctx.Err() != nil {
		return ctx.Err()
	}

	deleteStrategies := []struct {
		name     string
		commands []string
	}{
		{
			name: "graceful_stop_and_remove",
			commands: []string{
				fmt.Sprintf("%s stop %s", cliName, shellSingleQuote(id)),
				fmt.Sprintf("%s rm %s", cliName, shellSingleQuote(id)),
			},
		},
		{
			name: "force_remove",
			commands: []string{
				fmt.Sprintf("%s rm -f %s", cliName, shellSingleQuote(id)),
			},
		},
		{
			name: "kill_and_remove",
			commands: []string{
				fmt.Sprintf("%s kill %s", cliName, shellSingleQuote(id)),
				fmt.Sprintf("%s rm %s", cliName, shellSingleQuote(id)),
			},
		},
	}

	maxRetries := 3
	retryDelay := 2 * time.Second

	for strategyIndex, strategy := range deleteStrategies {
		for retry := 1; retry <= maxRetries; retry++ {
			success := true

			for _, cmd := range strategy.commands {
				output, err := utils.ExecuteShellCommandContext(ctx, p.sshClient, cmd)
				if err != nil {
					if p.isAcceptableError(err, output) {
						continue
					}
					success = false
					break
				}
			}

			if success {
				if p.verifyContainerDeleted(ctx, id) {
					global.APP_LOG.Info("Podman实例删除成功",
						zap.String("id", utils.TruncateString(id, 32)),
						zap.String("strategy", strategy.name))
					return nil
				}
				success = false
			}

			if !success && retry < maxRetries {
				retryTimer := time.NewTimer(retryDelay)
				select {
				case <-ctx.Done():
					retryTimer.Stop()
					return ctx.Err()
				case <-retryTimer.C:
				}
			}
		}

		if strategyIndex < len(deleteStrategies)-1 {
			if err := utils.SleepContext(ctx, time.Second); err != nil {
				return err
			}
		}
	}

	finalCleanupCmd := fmt.Sprintf("%s ps -a --filter %s -q | xargs -r %s rm -f", cliName, containerNameFilter(id), cliName)
	if _, err := utils.ExecuteShellCommandContext(ctx, p.sshClient, finalCleanupCmd); err != nil && ctx.Err() != nil {
		return ctx.Err()
	}

	if p.verifyContainerDeleted(ctx, id) {
		return nil
	}

	return fmt.Errorf("failed to delete container after trying all strategies: %s", id)
}

// isAcceptableError 检查是否是可以接受的错误
func (p *PodmanProvider) isAcceptableError(err error, output string) bool {
	errorStr := strings.ToLower(err.Error())
	outputStr := strings.ToLower(output)
	acceptableErrors := []string{
		"no such container", "not found", "already removed",
		"container not found", "no containers to remove",
		"is not running", "cannot stop container", "no such process",
	}
	for _, acceptableErr := range acceptableErrors {
		if strings.Contains(errorStr, acceptableErr) || strings.Contains(outputStr, acceptableErr) {
			return true
		}
	}
	return false
}

// verifyContainerDeleted 验证容器是否真的被删除
func (p *PodmanProvider) verifyContainerDeleted(ctx context.Context, id string) bool {
	checkCmd := fmt.Sprintf("%s inspect %s --format '{{.State.Status}}'", cliName, shellSingleQuote(id))
	output, err := utils.ExecuteShellCommandContext(ctx, p.sshClient, checkCmd)
	if err != nil {
		outputStr := strings.ToLower(output)
		if strings.Contains(outputStr, "no such object") ||
			strings.Contains(outputStr, "no such container") ||
			strings.Contains(outputStr, "not found") {
			// continue to verify
		} else {
			return false
		}
	} else {
		return false
	}

	listByNameCmd := fmt.Sprintf("%s ps -a --filter %s --format '{{.Names}}:{{.Status}}'", cliName, containerNameFilter(id))
	listByNameOutput, listByNameErr := utils.ExecuteShellCommandContext(ctx, p.sshClient, listByNameCmd)
	if listByNameErr == nil && strings.TrimSpace(listByNameOutput) != "" {
		return false
	}

	listCmd := fmt.Sprintf("%s ps -a --filter %s --format '{{.ID}}'", cliName, shellSingleQuote("id="+id))
	listOutput, listErr := utils.ExecuteShellCommandContext(ctx, p.sshClient, listCmd)
	if listErr == nil && strings.TrimSpace(listOutput) != "" {
		return false
	}

	return true
}
