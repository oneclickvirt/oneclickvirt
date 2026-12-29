package update

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"time"
)

// Service coordinates panel-triggered updates. It is deliberately process
// local: a second request is rejected while an update/restart is in progress,
// and the on-disk backup manifest remains the durable rollback source.
type Service struct {
	operationMu       sync.Mutex
	stateMu           sync.RWMutex
	state             OperationState
	persistenceFailed bool
	clientMu          sync.Mutex
	client            *http.Client
	cacheMu           sync.Mutex
	cache             releaseCache
	now               func() time.Time
}

type releaseCache struct {
	repo      string
	releases  []githubRelease
	checkedAt time.Time
}

type persistedOperationState struct {
	Operation          OperationState `json:"operation"`
	IdempotencyKeyHash string         `json:"idempotencyKeyHash,omitempty"`
	RequestFingerprint string         `json:"requestFingerprint,omitempty"`
}

const maxOperationAge = 25 * time.Minute

var defaultService = NewService()

func NewService() *Service {
	service := &Service{
		state: OperationState{Status: OperationIdle},
		now:   time.Now,
	}
	service.restoreState()
	return service
}

func GetService() *Service {
	return defaultService
}

func (s *Service) Capability() Capability {
	cfg := loadRuntimeConfig()
	capability := Capability{
		Mode:          cfg.Mode,
		Flavor:        cfg.Flavor,
		Automatic:     cfg.automaticAllowed(),
		InstallRoot:   cfg.InstallRoot,
		ServerPath:    cfg.ServerPath,
		WebPath:       cfg.WebPath,
		ServiceName:   cfg.ServiceName,
		ProxyServices: append([]string(nil), cfg.ProxyServices...),
		CDNEndpoints:  safeCDNEndpoints(cfg.CDNEndpoints),
		Commands:      manualCommands(cfg),
	}

	if capability.Automatic {
		capability.CanUpdate = true
		capability.CanRollback = true
		capability.CanRestart = true
		return capability
	}

	switch cfg.Mode {
	case ModeDocker, ModeCompose:
		capability.Reason = "容器部署的文件由镜像/编排管理，面板不会直接改写容器；请使用下方命令更新并重建服务"
	case ModeSource:
		capability.Reason = "源码部署需要在源码目录完成构建和迁移，面板仅展示可复制命令"
	case ModeEmbedded:
		capability.Reason = "当前为一体化或嵌入式运行模式，未检测到受控 systemd 安装；请按当前镜像或打包方式部署新版本，面板不会提供主机安装脚本"
	case ModeDisabled:
		capability.Reason = "管理员已通过 ONECLICKVIRT_UPDATE_ENABLED=false 禁用面板更新"
	default:
		capability.Reason = "未识别到可安全操作的部署方式，面板不会执行主机写入或生成主机安装命令"
	}
	return capability
}

func (s *Service) CheckUpdates(ctx context.Context) (UpdateInfo, error) {
	cfg := loadRuntimeConfig()
	current := readInstalledVersion(cfg)
	info := UpdateInfo{
		CurrentVersion: current,
		Capability:     s.Capability(),
		Rollback:       s.listBackups(cfg),
		Operation:      s.Operation(),
		CheckedAt:      s.now(),
		Releases:       []Release{},
	}
	releases, err := s.fetchReleases(ctx, cfg)
	if err != nil {
		return info, err
	}
	for _, release := range releases {
		public := publicRelease(release, cfg)
		public.CanUpdate = public.CanApply && compareVersions(release.TagName, current) > 0
		public.CanRollback = public.CanApply && compareVersions(release.TagName, current) < 0
		info.Releases = append(info.Releases, public)
	}
	if latest, ok := latestStableRelease(releases); ok {
		info.LatestVersion = latest.TagName
		info.ReleaseURL = latest.HTMLURL
		info.UpdateAvailable = compareVersions(info.LatestVersion, current) > 0
	}
	return info, nil
}

func (s *Service) RollbackVersions(ctx context.Context) (UpdateInfo, error) {
	cfg := loadRuntimeConfig()
	info, err := s.CheckUpdates(ctx)
	if err != nil {
		// Local backups are still useful when GitHub/CDN metadata is unavailable.
		info.Rollback = s.listBackups(cfg)
		if len(info.Rollback) == 0 {
			return info, err
		}
	}
	current := normalizeTag(readInstalledVersion(cfg))
	filtered := make([]Release, 0, len(info.Releases))
	for _, release := range info.Releases {
		if release.CanRollback && compareVersions(release.Tag, current) < 0 {
			filtered = append(filtered, release)
		}
	}
	info.Releases = filtered
	return info, nil
}

func (s *Service) Operation() OperationState {
	s.refreshStateFromDisk()
	s.stateMu.RLock()
	defer s.stateMu.RUnlock()
	return cloneOperation(s.state)
}

func (s *Service) findIdempotentOperation(requestKey, fingerprint string) (OperationState, bool, error) {
	keyHash := hashRequestKey(requestKey)
	if keyHash == "" {
		return OperationState{}, false, nil
	}
	s.operationMu.Lock()
	defer s.operationMu.Unlock()
	current := s.Operation()
	if current.idempotencyKeyHash != keyHash {
		return OperationState{}, false, nil
	}
	if current.requestFingerprint != fingerprint {
		return current, true, fmt.Errorf("幂等键已用于其他操作")
	}
	return current, true, nil
}

func (s *Service) beginOperation(action, target, backupID, requestKey, fingerprint string) (OperationState, bool, error) {
	s.operationMu.Lock()
	defer s.operationMu.Unlock()
	current := s.Operation()
	keyHash := hashRequestKey(requestKey)
	if keyHash != "" && current.idempotencyKeyHash == keyHash {
		if current.requestFingerprint != fingerprint {
			return current, false, fmt.Errorf("幂等键已用于其他操作")
		}
		return current, false, nil
	}
	if current.Status == OperationStaging || current.Status == OperationScheduled || current.Status == OperationApplying {
		return current, false, fmt.Errorf("更新或重启操作正在进行中")
	}
	state := OperationState{
		Revision:           1,
		ID:                 fmt.Sprintf("ocv-%d", s.now().UnixNano()),
		Action:             action,
		Target:             target,
		BackupID:           backupID,
		Status:             OperationScheduled,
		StartedAt:          s.now(),
		idempotencyKeyHash: keyHash,
		requestFingerprint: fingerprint,
	}
	s.stateMu.Lock()
	// The detached worker must be able to read this exact operation before we
	// acknowledge the request or launch it. A failed write must remain retryable.
	if err := writeOperationState(loadRuntimeConfig(), state); err != nil {
		s.stateMu.Unlock()
		return cloneOperation(current), false, fmt.Errorf("无法保存升级任务，请检查安装目录权限和磁盘空间: %w", err)
	}
	s.state = state
	s.persistenceFailed = false
	s.stateMu.Unlock()
	return cloneOperation(state), true, nil
}

func hashRequestKey(value string) string {
	if value == "" {
		return ""
	}
	digest := sha256.Sum256([]byte(value))
	return hex.EncodeToString(digest[:])
}

func operationFingerprint(action, target, backupID string) string {
	value, _ := json.Marshal([]string{action, target, backupID})
	digest := sha256.Sum256(value)
	return hex.EncodeToString(digest[:])
}

func (s *Service) updateOperation(id, status, message string, operationErr error) error {
	s.stateMu.Lock()
	defer s.stateMu.Unlock()
	if s.state.ID != id {
		return fmt.Errorf("升级任务已变更")
	}
	s.state.Revision++
	s.state.Status = status
	s.state.Message = message
	s.state.Error = ""
	if operationErr != nil {
		s.state.Error = operationErr.Error()
	}
	if status == OperationSucceeded || status == OperationFailed {
		finished := s.now()
		s.state.FinishedAt = &finished
	}
	return s.persistStateLocked()
}

func cloneOperation(value OperationState) OperationState {
	if value.FinishedAt != nil {
		finished := *value.FinishedAt
		value.FinishedAt = &finished
	}
	return value
}

func manualCommands(cfg runtimeConfig) []Command {
	target := "<版本号>"
	switch cfg.Mode {
	case ModeSystemd:
		scriptPath := cfg.ScriptPath
		var scriptCommand string
		if strings.TrimSpace(scriptPath) != "" && fileExists(scriptPath) {
			scriptCommand = fmt.Sprintf("sudo INSTALL_VERSION=%s bash %s upgrade", shellQuote(target), shellQuote(scriptPath))
		} else {
			scriptCommand = fmt.Sprintf("curl -fsSL https://raw.githubusercontent.com/%s/main/scripts/install.sh -o /tmp/oneclickvirt-install.sh && sudo INSTALL_VERSION=%s bash /tmp/oneclickvirt-install.sh upgrade", cfg.Repo, shellQuote(target))
		}
		commands := []Command{
			{Key: "script-upgrade", Label: "使用原有安装脚本升级", Description: "仅适用于当前受控 systemd 安装；指定目标版本并沿用安装器的备份与失败恢复流程。", Command: scriptCommand, Available: true, Destructive: true},
			{Key: "script-rollback", Label: "使用原有安装脚本回退到指定版本", Description: "仅适用于当前受控 systemd 安装；回退只替换主控与 Web 资产，数据库迁移不会自动逆向。", Command: scriptCommand, Available: true, Destructive: true},
		}
		if serviceCommand, err := cfg.commandForService("restart"); err == nil {
			parts := []string{"sudo " + serviceCommand}
			for _, proxyService := range cfg.ProxyServices {
				proxyCommand, err := (runtimeConfig{ServiceName: proxyService}).commandForService("reload")
				if err == nil {
					parts = append(parts, "sudo "+proxyCommand)
				}
			}
			commands = append(commands, Command{Key: "restart", Label: "重启主控并重载已配置反向代理", Description: "仅重启受控 systemd 服务，并重载通过 ONECLICKVIRT_PROXY_SERVICES 明确指定的反向代理。", Command: strings.Join(parts, " && "), Available: true, Destructive: true})
		}
		return commands
	case ModeDocker:
		return []Command{
			{Key: "docker-list", Label: "查看当前容器名称和镜像", Description: "先确认当前容器名以及使用的是内置数据库镜像还是 no-db 镜像。", Command: "docker ps -a --format 'table {{.Names}}\\t{{.Image}}'", Available: true},
			{Key: "docker-inspect", Label: "导出默认名称容器配置", Description: "默认容器名为 oneclickvirt；如使用了其他名称，请先替换命令中的容器名。保留此文件以核对端口、环境变量、网络和挂载。", Command: "docker inspect oneclickvirt > oneclickvirt.before-update.json", Available: true},
			{Key: "docker-pull-full", Label: "拉取所选版本的内置数据库镜像", Description: "拉取不会替换正在运行的容器。确认当前使用内置数据库镜像后，再按原端口、环境变量和卷参数重建容器；必须继续挂载原数据卷。默认从 Docker Hub 拉取，使用 GHCR 的实例应把镜像前缀替换为 ghcr.io/oneclickvirt/oneclickvirt。", Command: fmt.Sprintf("docker pull %s", shellQuote("oneclickvirt/oneclickvirt:"+target)), Available: true},
			{Key: "docker-pull-no-db", Label: "拉取所选版本的 no-db 镜像", Description: "拉取不会替换正在运行的容器。确认当前使用 no-db 镜像后，再按原数据库配置、端口、环境变量和卷参数重建容器；必须继续挂载原存储卷。默认从 Docker Hub 拉取，使用 GHCR 的实例应把镜像前缀替换为 ghcr.io/oneclickvirt/oneclickvirt。", Command: fmt.Sprintf("docker pull %s", shellQuote("oneclickvirt/oneclickvirt:no-db-"+target)), Available: true},
		}
	case ModeCompose:
		return []Command{{
			Key: "compose", Label: "Compose 构建并重建 API 与 Web", Description: "在包含 docker-compose.yaml 的仓库目录执行。先切换到所选 Release，再只重建 api 和 web；mysql_data 命名卷会保留。", Command: fmt.Sprintf("git fetch --tags && git checkout --detach %s && docker compose up -d --build --force-recreate api web", shellQuote(target)), Available: true, Destructive: true,
		}}
	case ModeSource:
		return []Command{{
			Key: "source", Label: "源码构建前后端", Description: "在源码根目录执行。构建完成后仍需按当前进程管理方式部署产物并重启；面板不会替换源码部署文件。", Command: fmt.Sprintf("git fetch --tags && git checkout --detach %s && (cd web && npm ci && npm run build) && (cd server && go build -o oneclickvirt-server .)", shellQuote(target)), Available: true, Destructive: true,
		}}
	}
	return []Command{}
}

func safeCDNEndpoints(values []string) []string {
	return validHTTPSURLs(values)
}

func (s *Service) cachedReleases(repo string) ([]githubRelease, bool) {
	s.cacheMu.Lock()
	defer s.cacheMu.Unlock()
	if s.cache.repo != repo || s.cache.checkedAt.IsZero() || s.now().Sub(s.cache.checkedAt) > 5*time.Minute {
		return nil, false
	}
	return append([]githubRelease(nil), s.cache.releases...), true
}

func (s *Service) storeReleases(repo string, releases []githubRelease) {
	s.cacheMu.Lock()
	s.cache = releaseCache{repo: repo, releases: append([]githubRelease(nil), releases...), checkedAt: s.now()}
	s.cacheMu.Unlock()
}

func ensureUpdateDir(cfg runtimeConfig) (string, error) {
	if !safeAbsolutePath(cfg.InstallRoot) || cfg.InstallRoot == "/opt" || cfg.InstallRoot == "/usr" {
		return "", fmt.Errorf("拒绝使用不安全的安装目录")
	}
	if err := cfg.validateTargetPath(cfg.ServerPath); err != nil {
		return "", err
	}
	if cfg.UpdateWeb {
		if err := cfg.validateTargetPath(cfg.WebPath); err != nil {
			return "", err
		}
	}
	path := filepath.Join(cfg.InstallRoot, ".oneclickvirt-update")
	if !isWithin(path, cfg.InstallRoot) {
		return "", fmt.Errorf("更新目录越界")
	}
	if info, err := os.Lstat(path); err == nil && (info.Mode()&os.ModeSymlink != 0 || !info.IsDir()) {
		return "", fmt.Errorf("更新目录不是受控目录")
	}
	return path, nil
}

func (s *Service) restoreState() {
	s.refreshStateFromDisk()
}

func (s *Service) refreshStateFromDisk() {
	// Serialize the read with local writers; a delayed read must never replace
	// a state published while it was waiting for the mutex.
	s.stateMu.Lock()
	defer s.stateMu.Unlock()
	cfg := loadRuntimeConfig()
	updateDir, err := ensureUpdateDir(cfg)
	if err != nil {
		return
	}
	data, err := os.ReadFile(filepath.Join(updateDir, "state.json"))
	if err != nil {
		return
	}
	var persisted persistedOperationState
	if json.Unmarshal(data, &persisted) != nil || persisted.Operation.ID == "" {
		var legacyState OperationState
		if json.Unmarshal(data, &legacyState) != nil || legacyState.ID == "" {
			return
		}
		persisted.Operation = legacyState
	}
	diskState := persisted.Operation
	diskState.idempotencyKeyHash = persisted.IdempotencyKeyHash
	diskState.requestFingerprint = persisted.RequestFingerprint
	if diskState.ID == "" {
		return
	}
	if isActiveOperation(diskState) && (diskState.StartedAt.IsZero() || s.now().Sub(diskState.StartedAt) > maxOperationAge) {
		diskState.Status = OperationFailed
		diskState.Error = "更新工作进程超时或已中断，请检查服务日志和本地备份"
		finished := s.now()
		diskState.FinishedAt = &finished
		// Timeout is a reader-derived state. Do not overwrite a newer worker
		// result (or a different operation) on disk from this stale snapshot.
	}

	if !(s.persistenceFailed && s.state.ID == diskState.ID && diskState.Revision <= s.state.Revision) && shouldAdoptPersistedOperation(s.state, diskState) {
		s.state = diskState
	}
}

func (s *Service) persistStateLocked() error {
	if err := writeOperationState(loadRuntimeConfig(), s.state); err != nil {
		s.persistenceFailed = true
		s.state.Status = OperationFailed
		s.state.Error = fmt.Sprintf("无法保存升级状态，请检查安装目录权限、磁盘空间和服务日志: %v", err)
		finished := s.now()
		s.state.FinishedAt = &finished
		return fmt.Errorf("%s", s.state.Error)
	}
	s.persistenceFailed = false
	return nil
}

func writeOperationState(cfg runtimeConfig, state OperationState) error {
	updateDir, err := ensureUpdateDir(cfg)
	if err != nil {
		return err
	}
	unlock, err := lockOperationState(updateDir)
	if err != nil {
		return err
	}
	defer unlock()
	var existing persistedOperationState
	if previous, err := os.ReadFile(filepath.Join(updateDir, "state.json")); err == nil {
		if json.Unmarshal(previous, &existing) == nil {
			old := existing.Operation
			if old.ID != state.ID && old.StartedAt.After(state.StartedAt) || old.ID == state.ID && (old.Revision > state.Revision || old.Revision > 0 && old.Revision == state.Revision && old.Status != state.Status) {
				return fmt.Errorf("升级状态已被更新，拒绝写入旧状态")
			}
		}
	}
	persisted := persistedOperationState{
		Operation:          state,
		IdempotencyKeyHash: state.idempotencyKeyHash,
		RequestFingerprint: state.requestFingerprint,
	}
	data, err := json.MarshalIndent(persisted, "", "  ")
	if err != nil {
		return err
	}
	return atomicWrite(filepath.Join(updateDir, "state.json"), data, 0640)
}

func isActiveOperation(state OperationState) bool {
	return state.Status == OperationStaging || state.Status == OperationScheduled || state.Status == OperationApplying
}

func shouldAdoptPersistedOperation(current, persisted OperationState) bool {
	if persisted.ID == "" {
		return false
	}
	if current.ID == persisted.ID {
		if current.Revision > persisted.Revision {
			return false
		}
		if !isActiveOperation(current) && isActiveOperation(persisted) {
			return false
		}
		return true
	}
	if current.ID == "" || current.StartedAt.IsZero() {
		return true
	}
	return persisted.StartedAt.After(current.StartedAt)
}

// RunWorker is called by the detached systemd worker process. Keeping this
// entrypoint in the controller binary preserves the same release/parser code
// while allowing the HTTP process to be restarted safely during replacement.
func (s *Service) RunWorker(operationID, action, target, backupID string) error {
	cfg := loadRuntimeConfig()
	if err := cfg.validateForWorker(); err != nil {
		return err
	}
	if action != "update" && action != "rollback" && action != "restart" {
		return fmt.Errorf("更新工作进程操作无效")
	}
	if action == "restart" && (target != "" || backupID != "") {
		return fmt.Errorf("重启工作进程包含意外参数")
	}
	operation := s.Operation()
	if operation.ID != operationID || operation.Action != action || operation.Target != target || operation.BackupID != backupID {
		return fmt.Errorf("更新工作进程参数与已提交操作不匹配")
	}
	if !isActiveOperation(operation) {
		return fmt.Errorf("更新工作进程操作已结束")
	}
	if err := s.updateOperation(operationID, OperationApplying, "更新工作进程已启动", nil); err != nil {
		return err
	}
	if action == "restart" {
		s.runRestartOperation(operationID)
		return operationError(s.Operation())
	}
	s.runReleaseOperation(operationID, target, action == "rollback")
	return operationError(s.Operation())
}

func operationError(state OperationState) error {
	if state.Status == OperationFailed {
		if state.Error != "" {
			return fmt.Errorf("%s", state.Error)
		}
		return fmt.Errorf("更新工作进程失败")
	}
	return nil
}

func launchWorker(cfg runtimeConfig, operation OperationState) error {
	if _, err := exec.LookPath("systemd-run"); err != nil {
		return fmt.Errorf("systemd-run 不可用")
	}
	if !safeServiceName.MatchString(cfg.ServiceName) || !safeAbsolutePath(cfg.ServerPath) {
		return fmt.Errorf("更新工作进程路径不安全")
	}
	unit := "oneclickvirt-update-" + safeVersionForPath(operation.ID)
	args := []string{
		"--unit=" + unit,
		"--collect",
		"--no-block",
		"--quiet",
		"--service-type=oneshot",
		"--property=TimeoutStartSec=20min",
	}
	for _, environment := range cfg.workerEnvironment() {
		args = append(args, "--setenv="+environment)
	}
	args = append(args,
		cfg.ServerPath,
		"update-worker",
		"--operation-id", operation.ID,
		"--action", operation.Action,
	)
	if operation.Target != "" {
		args = append(args, "--target", operation.Target)
	}
	if operation.BackupID != "" {
		args = append(args, "--backup-id", operation.BackupID)
	}
	command := exec.Command("systemd-run", args...)
	if output, err := command.CombinedOutput(); err != nil {
		return fmt.Errorf("启动更新工作进程失败: %w (%s)", err, strings.TrimSpace(string(output)))
	}
	return nil
}

func currentVersionFile(cfg runtimeConfig) string {
	return filepath.Join(cfg.InstallRoot, "VERSION")
}

func readInstalledVersion(cfg runtimeConfig) string {
	data, err := os.ReadFile(currentVersionFile(cfg))
	if err == nil {
		version := strings.TrimSpace(string(data))
		if version != "" && normalizeTag(version) != "unknown" && releaseTagPattern.MatchString(version) {
			return version
		}
	}
	return currentVersion()
}
