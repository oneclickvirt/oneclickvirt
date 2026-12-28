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

// sshListImages 列出所有镜像
func (p *PodmanProvider) sshListImages(ctx context.Context) ([]provider.Image, error) {
	output, err := p.sshClient.ExecuteWithLogging(cliName+" images --format '{{.Repository}}|{{.Tag}}|{{.ID}}|{{.Size}}|{{.CreatedAt}}'", "PODMAN_IMAGES")
	if err != nil {
		return nil, err
	}

	images := parsePodmanImageList(output)
	global.APP_LOG.Info("获取Podman镜像列表成功", zap.Int("count", len(images)))
	return images, nil
}

func parsePodmanImageList(output string) []provider.Image {
	lines := strings.Split(strings.TrimSpace(output), "\n")
	if len(lines) == 0 {
		return []provider.Image{}
	}

	var images []provider.Image
	for _, line := range lines {
		fields := strings.Split(strings.TrimSpace(line), "|")
		if len(fields) < 4 {
			continue
		}
		for i := range fields {
			fields[i] = strings.TrimSpace(fields[i])
		}
		if fields[0] == "" || strings.EqualFold(fields[0], "repository") || provider.IsRuntimeInfrastructureImage(fields[0]) {
			continue
		}
		images = append(images, provider.Image{
			ID:   fields[2],
			Name: fields[0],
			Tag:  fields[1],
			Size: fields[3],
		})
	}

	return images
}

// sshPullImage 拉取镜像
func (p *PodmanProvider) sshPullImage(ctx context.Context, image string) error {
	return p.sshPullImageWithTimeout(ctx, image, 30*time.Minute)
}

func (p *PodmanProvider) sshPullImageWithTimeout(ctx context.Context, image string, timeout time.Duration) error {
	pullCmd := fmt.Sprintf("%s pull %s", cliName, shellSingleQuote(image))
	output, err := p.sshClient.ExecuteWithTimeout(pullCmd, timeout)
	if err != nil {
		global.APP_LOG.Error("Podman镜像拉取失败",
			zap.String("image", utils.TruncateString(image, 64)),
			zap.String("output", utils.TruncateString(output, 500)),
			zap.Error(err))
		return fmt.Errorf("failed to pull image: %w", err)
	}
	global.APP_LOG.Info("Podman镜像拉取成功", zap.String("image", utils.TruncateString(image, 64)))
	return nil
}

// sshDeleteImage 删除镜像
func (p *PodmanProvider) sshDeleteImage(ctx context.Context, id string) error {
	output, err := utils.ExecuteShellCommandContext(ctx, p.sshClient, fmt.Sprintf("%s rmi %s", cliName, shellSingleQuote(id)))
	if err != nil {
		return fmt.Errorf("failed to delete image (containers using it are preserved): %w; output: %s", err, utils.TruncateString(output, 1000))
	}
	global.APP_LOG.Info("Podman镜像删除成功", zap.String("id", utils.TruncateString(id, 32)))
	return nil
}

// loadImageToPodman 加载镜像到Podman
// Podman 加载本地 tar 后镜像统一存储在 localhost/ 命名空间下
func (p *PodmanProvider) loadImageToPodman(imagePath, targetImageName string, timeoutOverride ...time.Duration) error {
	loadCmd := fmt.Sprintf("%s load -i %s", cliName, shellSingleQuote(imagePath))
	timeout := 30 * time.Minute
	if len(timeoutOverride) > 0 && timeoutOverride[0] > 0 {
		timeout = timeoutOverride[0]
	}
	output, err := p.sshClient.ExecuteWithTimeout(loadCmd, timeout)
	if err != nil {
		global.APP_LOG.Error("Podman镜像加载失败",
			zap.String("imagePath", utils.TruncateString(imagePath, 64)),
			zap.String("output", utils.TruncateString(output, 500)),
			zap.Error(err))
		return fmt.Errorf("failed to load image from %s: %w", imagePath, err)
	}

	var loadedImageName string
	lines := strings.Split(output, "\n")
	for _, line := range lines {
		if strings.Contains(line, "Loaded image:") {
			parts := strings.Split(line, "Loaded image:")
			if len(parts) > 1 {
				loadedImageName = strings.TrimSpace(parts[1])
				break
			}
		}
	}

	// 确保 targetImageName 带有 localhost/ 前缀
	normalizedTarget := normalizePodmanImageName(targetImageName)

	if loadedImageName != "" && loadedImageName != normalizedTarget {
		tagCmd := fmt.Sprintf("%s tag %s %s", cliName, shellSingleQuote(loadedImageName), shellSingleQuote(normalizedTarget))
		_, err = p.sshClient.Execute(tagCmd)
		if err != nil {
			return fmt.Errorf("failed to tag image from %s to %s: %w", loadedImageName, normalizedTarget, err)
		}
	}

	global.APP_LOG.Debug("Podman镜像加载成功",
		zap.String("imagePath", utils.TruncateString(imagePath, 64)),
		zap.String("targetImageName", utils.TruncateString(normalizedTarget, 64)))
	return nil
}

// cleanupPodmanImage 清理Podman镜像
func (p *PodmanProvider) cleanupPodmanImage(imageName string) {
	normalized := normalizePodmanImageName(imageName)
	p.sshClient.Execute(fmt.Sprintf("%s rmi %s", cliName, shellSingleQuote(normalized)))
	// 也清理不带前缀的名称
	if normalized != imageName {
		p.sshClient.Execute(fmt.Sprintf("%s rmi %s", cliName, shellSingleQuote(imageName)))
	}
	p.sshClient.Execute(fmt.Sprintf("%s image prune -f", cliName))
}

// imageExists 检查Podman镜像是否已存在
// 同时检查带 localhost/ 前缀和不带前缀的镜像名
func (p *PodmanProvider) imageExists(imageName string) bool {
	normalized := normalizePodmanImageName(imageName)
	// 使用 podman image exists 直接检查，避免 grep 匹配不一致
	_, err := p.sshClient.Execute(fmt.Sprintf("%s image exists %s", cliName, shellSingleQuote(normalized)))
	if err == nil {
		return true
	}
	// 回退检查不带 localhost/ 前缀的名称
	_, err = p.sshClient.Execute(fmt.Sprintf("%s image exists %s", cliName, shellSingleQuote(imageName)))
	return err == nil
}

// normalizePodmanImageName 确保镜像名称带有 localhost/ 前缀
// Podman 加载本地 tar 后镜像统一存储在 localhost/ 命名空间下
func normalizePodmanImageName(imageName string) string {
	// 已经带有域名前缀（包含 . 或 localhost/）的不处理
	if strings.HasPrefix(imageName, "localhost/") {
		return imageName
	}
	// 包含域名（如 docker.io/ ghcr.io/ 等）的不处理
	parts := strings.SplitN(imageName, "/", 2)
	if len(parts) == 2 && strings.Contains(parts[0], ".") {
		return imageName
	}
	return "localhost/" + imageName
}
