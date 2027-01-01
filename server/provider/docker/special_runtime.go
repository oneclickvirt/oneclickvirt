package docker

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"fmt"
	"path"
	"strconv"
	"strings"
	"sync"
	"time"

	"oneclickvirt/global"
	providerModel "oneclickvirt/model/provider"
	"oneclickvirt/provider"
	"oneclickvirt/utils"

	"go.uber.org/zap"
)

type dockerSpecialRuntimeImage struct {
	Kind    string
	Image   string
	Version string
}

func normalizeDockurrMacOSVersion(version string) string {
	switch strings.ToLower(strings.TrimSpace(version)) {
	case "big-sur":
		return "11"
	case "monterey":
		return "12"
	case "ventura":
		return "13"
	case "sonoma":
		return "14"
	case "sequoia":
		return "15"
	case "tahoe":
		return "26"
	default:
		return strings.TrimSpace(version)
	}
}

func isSupportedDockurrMacOSVersion(version string) bool {
	switch normalizeDockurrMacOSVersion(version) {
	case "", "latest", "11", "12", "13", "14", "15", "26":
		return true
	default:
		return false
	}
}

func (d *DockerProvider) sshCreateSpecialRuntimeInstance(ctx context.Context, config provider.InstanceConfig, createOwner string, updateProgress func(int, string)) (bool, error) {
	specialImage, ok := detectDockerSpecialRuntimeImage(config)
	if !ok {
		return false, nil
	}
	if d.runtime.ProviderType != "docker" && d.runtime.ProviderType != "orbstack" {
		return true, fmt.Errorf("镜像 %s 需要 Docker 运行时，当前节点类型为 %s", config.Image, d.runtime.ProviderType)
	}
	if !utils.IsValidContainerRuntimeName(config.Name) {
		return true, fmt.Errorf("容器名称格式无效: %s", config.Name)
	}

	networkType := d.config.NetworkType
	if config.Metadata != nil {
		if metaNetworkType, ok := config.Metadata["network_type"]; ok {
			networkType = metaNetworkType
		}
	}
	staticIPv6 := ""
	if config.Metadata != nil {
		staticIPv6 = config.Metadata["static_ipv6"]
	}
	networkSelection, routedPresent, err := d.routedNetworkSelection(config, networkType)
	if !routedPresent {
		networkSelection, err = d.resolveDockerContainerNetwork(networkType, staticIPv6)
	}
	if err != nil {
		return true, err
	}
	networkFlags := dockerNetworkOptionFlags(networkSelection) + dockerInstallerNetworkLabels(networkSelection)
	if networkSelection.RoutedVeth {
		labelArgs, labelErr := provider.RoutedIPv6RuntimeLabelArgs(networkSelection)
		if labelErr != nil {
			return true, fmt.Errorf("构造隧道路由IPv6运行时标签失败: %w", labelErr)
		}
		networkFlags += " " + labelArgs
	}

	updateProgress(18, "准备特殊运行时镜像...")
	networkFlags += " --label " + shellSingleQuote("oneclickvirt.create-token="+createOwner)

	config.ContainerCreateToken = createOwner
	switch specialImage.Kind {
	case "windows":
		err = d.createDockerWindowsRuntime(ctx, config, specialImage, networkFlags, updateProgress)
	case "android":
		err = d.createDockerAndroidRuntime(ctx, config, specialImage, networkFlags, updateProgress)
	case "android-emulator":
		err = d.createDockerAndroidEmulatorRuntime(ctx, config, specialImage, networkFlags, updateProgress)
	case "ios":
		err = d.createDockerIOSRuntime(ctx, config, specialImage, networkFlags, updateProgress)
	case "macos":
		err = d.createDockerMacOSRuntime(ctx, config, specialImage, networkFlags, updateProgress)
	default:
		err = fmt.Errorf("不支持的特殊 Docker 运行时镜像类型: %s", specialImage.Kind)
	}
	if err == nil {
		err = d.connectDockerAdditionalNetworks(config.Name, networkSelection)
	}
	if err == nil {
		updateProgress(96, "等待特殊运行时容器启动...")
		err = d.waitContainerRunning(ctx, config.Name, dockerSpecialGuestBootTimeout(config))
	}
	if err != nil {
		diagnostics := d.collectCreateDiagnostics(config.Name)
		if specialImage.Kind == "android" || specialImage.Kind == "android-emulator" || specialImage.Kind == "ios" || specialImage.Kind == "macos" || specialImage.Kind == "windows" {
			d.rollbackSpecialRuntimeCreate(config, specialImage.Kind)
		}
		return true, fmt.Errorf("%w; diagnostics: %s", err, utils.TruncateString(strings.TrimSpace(diagnostics), 8000))
	}

	if privateIP, err := d.getContainerPrivateIP(config.Name); err == nil && privateIP != "" {
		var instance providerModel.Instance
		if err := global.GetDB().Where("name = ? AND provider_id = ?", config.Name, d.config.ID).First(&instance).Error; err == nil {
			if err := global.GetDB().Model(&instance).Update("private_ip", privateIP).Error; err == nil {
				global.APP_LOG.Debug("已更新特殊 Docker 实例内网IP",
					zap.String("instanceName", config.Name),
					zap.String("privateIP", privateIP))
			}
		}
	}

	updateProgress(98, "初始化流量监控...")
	if err := d.initializePmacctMonitoring(ctx, config); err != nil {
		global.APP_LOG.Warn("初始化特殊运行时流量监控失败", zap.Error(err))
	}

	// Dockurr exposes an installer before the OS is usable. WDS does not
	// use this viewer and retains its existing login handling.
	switch specialImage.Kind {
	case "macos":
		config.ReportSetup(providerModel.SetupInstaller)
	case "ios", "android", "android-emulator":
		config.ReportSetup(providerModel.SetupViewer)
	}
	updateProgress(100, "特殊Docker实例创建完成")
	global.APP_LOG.Info("特殊Docker运行时实例创建成功",
		zap.String("name", utils.TruncateString(config.Name, 32)),
		zap.String("kind", specialImage.Kind),
		zap.String("image", utils.TruncateString(specialImage.Image, 64)))
	return true, nil
}

// Only roll back objects carrying this attempt's token. A failed docker run
// can leave a created container behind even before it returns an ID.
func (d *DockerProvider) rollbackSpecialRuntimeCreate(config provider.InstanceConfig, kind string) {
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	owner := config.ContainerCreateToken
	if owner == "" {
		return
	}
	primaryRemoved := true
	remove := func(name string) {
		if err := utils.RemoveOwnedRuntimeContainer(ctx, d.sshClient, d.runtime.CLI, name, owner); err != nil {
			global.APP_LOG.Warn("清理创建失败的移动实例容器未完成", zap.String("name", name), zap.Error(err))
			if name == config.Name {
				primaryRemoved = false
			}
		}
	}
	if kind == "android" {
		remove(androidWebContainerName(config.Name))
	}
	remove(config.Name)
	if kind == "android" && primaryRemoved {
		if _, err := utils.ExecuteShellCommandContext(ctx, d.sshClient, dockerBinderMountCleanupCommand(config.Name, owner)); err != nil {
			global.APP_LOG.Warn("清理 ReDroid binderfs 未完成", zap.String("name", config.Name), zap.Error(err))
		}
	}
	if kind == "ios" || kind == "android-emulator" || kind == "macos" || kind == "windows" {
		cmd := fmt.Sprintf("%s volume ls -q --filter %s --filter %s | xargs -r %s volume rm", d.runtime.CLI, shellSingleQuote("label=oneclickvirt.parent-instance="+config.Name), shellSingleQuote("label=oneclickvirt.create-token="+owner), d.runtime.CLI)
		if _, err := utils.ExecuteShellCommandContext(ctx, d.sshClient, cmd); err != nil {
			global.APP_LOG.Warn("清理创建失败的移动实例数据卷未完成", zap.String("name", config.Name), zap.Error(err))
		}
	}
}

func detectDockerSpecialRuntimeImage(config provider.InstanceConfig) (*dockerSpecialRuntimeImage, bool) {
	candidateURL := strings.TrimSpace(config.ImageURL)
	candidateImage := strings.ToLower(strings.TrimSpace(config.Image))
	if strings.HasPrefix(candidateURL, "docker://") {
		ref := strings.TrimPrefix(strings.Split(candidateURL, "?")[0], "docker://")
		tag := "latest"
		if idx := strings.LastIndex(ref, ":"); idx > strings.LastIndex(ref, "/") {
			tag = strings.TrimSpace(ref[idx+1:])
			ref = strings.TrimSpace(ref[:idx])
		}
		switch strings.ToLower(ref) {
		case "spiritlhl/wds":
			return &dockerSpecialRuntimeImage{Kind: "windows", Image: "spiritlhl/wds:" + tag, Version: tag}, true
		case "dockurr/windows":
			return &dockerSpecialRuntimeImage{Kind: "windows", Image: "dockurr/windows:latest", Version: tag}, true
		case "redroid/redroid":
			return &dockerSpecialRuntimeImage{Kind: "android", Image: "redroid/redroid:" + tag, Version: tag}, true
		case "budtmo/docker-android":
			return &dockerSpecialRuntimeImage{Kind: "android-emulator", Image: "budtmo/docker-android:" + tag, Version: tag}, true
		case "ghcr.io/tiann/idroid":
			return &dockerSpecialRuntimeImage{Kind: "ios", Image: "ghcr.io/tiann/idroid:" + tag, Version: tag}, true
		case "dockurr/macos":
			return &dockerSpecialRuntimeImage{Kind: "macos", Image: "dockurr/macos:latest", Version: normalizeDockurrMacOSVersion(tag)}, true
		}
	}

	switch {
	case strings.HasPrefix(candidateImage, "windows-dockurr-"):
		return &dockerSpecialRuntimeImage{Kind: "windows", Image: "dockurr/windows:latest", Version: strings.TrimPrefix(candidateImage, "windows-dockurr-")}, true
	case strings.HasPrefix(candidateImage, "windows-"):
		tag := strings.TrimPrefix(candidateImage, "windows-")
		if tag == "" {
			tag = "2022"
		}
		return &dockerSpecialRuntimeImage{Kind: "windows", Image: "spiritlhl/wds:" + tag, Version: tag}, true
	case strings.HasPrefix(candidateImage, "android-emulator-"):
		tag := strings.TrimPrefix(candidateImage, "android-emulator-")
		if tag == "" {
			tag = "emulator_14.0"
		}
		return &dockerSpecialRuntimeImage{Kind: "android-emulator", Image: "budtmo/docker-android:" + tag, Version: tag}, true
	case strings.HasPrefix(candidateImage, "android-"):
		tag := strings.TrimPrefix(candidateImage, "android-")
		if tag == "" {
			tag = "11.0.0-latest"
		}
		return &dockerSpecialRuntimeImage{Kind: "android", Image: "redroid/redroid:" + tag, Version: tag}, true
	case strings.HasPrefix(candidateImage, "idroid-"):
		tag := strings.TrimPrefix(candidateImage, "idroid-")
		if tag == "" {
			tag = "latest"
		}
		return &dockerSpecialRuntimeImage{Kind: "ios", Image: "ghcr.io/tiann/idroid:" + tag, Version: tag}, true
	case strings.HasPrefix(candidateImage, "macos-"):
		version := normalizeDockurrMacOSVersion(strings.TrimPrefix(candidateImage, "macos-"))
		if version == "" {
			version = "15"
		}
		return &dockerSpecialRuntimeImage{Kind: "macos", Image: "dockurr/macos:latest", Version: version}, true
	default:
		return nil, false
	}
}

func (d *DockerProvider) createDockerWindowsRuntime(ctx context.Context, config provider.InstanceConfig, image *dockerSpecialRuntimeImage, networkFlags string, updateProgress func(int, string)) error {
	if strings.HasPrefix(strings.ToLower(image.Image), "dockurr/windows:") {
		return d.createDockurrWindowsRuntime(ctx, config, image, networkFlags, updateProgress)
	}
	updateProgress(30, "拉取Windows运行时镜像...")
	if output, err := d.sshClient.ExecuteWithTimeout(fmt.Sprintf("%s pull %s", d.runtime.CLI, shellSingleQuote(image.Image)), dockerSpecialImageImportTimeout(config)); err != nil {
		return fmt.Errorf("拉取Windows镜像失败: %w; output: %s", err, utils.TruncateString(output, 1000))
	}

	rdpPort := selectMappedHostPort(config.Ports, 3389, 0)
	if rdpPort == 0 {
		rdpPort = selectFirstMappedHostPort(config.Ports, 33896)
	}

	cmd := dockerWindowsRuntimeRunCommand(d.runtime.CLI, config, image, networkFlags, rdpPort)

	updateProgress(80, "创建Windows运行时容器...")
	deadline := time.Now().Add(dockerSpecialInstanceInitTimeout(config))
	output, err := utils.ExecuteShellCommandWithLifecycleDeadline(ctx, d.sshClient, cmd, deadline, "Windows容器创建")
	if err != nil {
		return fmt.Errorf("创建Windows容器失败: %w; output: %s", err, utils.TruncateString(output, 2000))
	}

	if err := utils.SleepContext(ctx, min(time.Until(deadline), 3*time.Second)); err != nil {
		return err
	}
	startupCmd := fmt.Sprintf("%s exec %s bash -lc %s", d.runtime.CLI, shellSingleQuote(config.Name), shellSingleQuote("if [ -f /startup.sh ]; then bash /startup.sh; elif [ -f startup.sh ]; then bash startup.sh; fi"))
	if output, err := utils.ExecuteShellCommandWithLifecycleDeadline(ctx, d.sshClient, startupCmd, deadline, "Windows启动脚本"); err != nil {
		global.APP_LOG.Warn("Windows运行时启动脚本执行失败，容器已创建",
			zap.String("name", utils.TruncateString(config.Name, 32)),
			zap.String("output", utils.TruncateString(output, 1000)),
			zap.Error(err))
	}
	return nil
}

func (d *DockerProvider) createDockurrWindowsRuntime(ctx context.Context, config provider.InstanceConfig, image *dockerSpecialRuntimeImage, networkFlags string, updateProgress func(int, string)) error {
	updateProgress(30, "拉取 Dockurr Windows 运行时镜像...")
	if output, err := d.sshClient.ExecuteWithTimeout(fmt.Sprintf("%s pull %s", d.runtime.CLI, shellSingleQuote(image.Image)), dockerSpecialImageImportTimeout(config)); err != nil {
		return fmt.Errorf("拉取 Dockurr Windows 镜像失败: %w; output: %s", err, utils.TruncateString(output, 1000))
	}
	volumeName := dockurrWindowsDataVolumeName(config.Name)
	createVolume := fmt.Sprintf("%s volume create --label %s --label %s %s", d.runtime.CLI,
		shellSingleQuote("oneclickvirt.parent-instance="+config.Name),
		shellSingleQuote("oneclickvirt.create-token="+config.ContainerCreateToken),
		shellSingleQuote(volumeName))
	if output, err := d.sshClient.ExecuteWithTimeout(createVolume, 30*time.Second); err != nil {
		return fmt.Errorf("创建 Dockurr Windows 持久数据卷失败: %w; output: %s", err, utils.TruncateString(output, 800))
	}
	// Only publish RDP when an explicit mapping targets it. The panel uses
	// the loopback viewer and does not require an extra public port.
	rdpPort := selectMappedHostPort(config.Ports, 3389, 0)
	webPort, release, err := d.reserveDockerLoopbackPort(config, 40000, rdpPort)
	if err != nil {
		return err
	}
	defer release()
	// Older Dockurr builds terminate QEMU after 30 seconds even while
	// nested UEFI is still starting. Only wrap the known tini entrypoint.
	host := d.probeDockurrHost(image.Image)
	var password string
	if dockurrUnattendedDesktop(image) {
		if config.SetupResult == nil || config.CopyMode || config.ContainerCreateToken == "" {
			return fmt.Errorf("自动安装 Windows 需要新实例的受控数据卷和凭据接收方")
		}
		// A reused volume can already contain a Windows installation. Never
		// claim to have set a new password on an existing disk.
		check := fmt.Sprintf("%s volume inspect -f '{{index .Labels \"oneclickvirt.create-token\"}}' %s", d.runtime.CLI, shellSingleQuote(volumeName))
		if owner, err := utils.ExecuteShellCommandTimeoutContext(ctx, d.sshClient, check, 10*time.Second); err != nil || strings.TrimSpace(owner) != config.ContainerCreateToken {
			return fmt.Errorf("当前 Windows 数据卷不属于本次创建，已停止自动安装")
		}
		// rand.Text provides 128 random bits. Include three character
		// classes without cmd.exe or XML metacharacters.
		password = rand.Text() + "aA1"
	}
	command := dockerDockurrWindowsRunCommand(d.runtime.CLI, config, image, networkFlags, rdpPort, webPort, volumeName, host)
	updateProgress(75, "启动 Dockurr Windows 与受控浏览器控制台...")
	output, err := utils.ExecuteShellCommandTimeoutContext(ctx, d.sshClient, command, dockerSpecialInstanceInitTimeout(config))
	if err != nil {
		return fmt.Errorf("创建 Dockurr Windows 容器失败: %w; output: %s", err, utils.TruncateString(output, 2000))
	}
	if password != "" {
		if err := d.startWindowsInstaller(ctx, strings.TrimSpace(output), password, dockerSpecialInstanceInitTimeout(config)); err != nil {
			return err
		}
	}
	updateProgress(88, "检查宿主机上的安装控制台入口...")
	if err := waitRuntimeConsole(ctx, d.sshClient, d.runtime.CLI, config.Name, webPort, dockurrConsole, dockerSpecialGuestBootTimeout(config)); err != nil {
		return err
	}
	if err := persistDockerWebConsoleMetadata(config, fmt.Sprintf("http://127.0.0.1:%d/", webPort)); err != nil {
		return fmt.Errorf("保存 Dockurr Windows Web Console 元数据失败: %w", err)
	}
	config.ReportWindowsInstaller(password)
	return nil
}

// Only the modern desktop presets have a verified local-account answer
// file. Server, legacy and custom editions keep the interactive flow.
func dockurrUnattendedDesktop(image *dockerSpecialRuntimeImage) bool {
	if image == nil || image.Image != "dockurr/windows:latest" {
		return false
	}
	switch strings.ToLower(image.Version) {
	case "10", "10l", "10e", "11", "11l", "11e", "latest":
		return true
	}
	return false
}

// Stage credentials outside /storage (which may be shared with the guest).
// The password never appears in docker inspect, command arguments, task
// metadata or logs. Only copy to the immutable ID returned by docker create.
func (d *DockerProvider) startWindowsInstaller(ctx context.Context, id, password string, timeout time.Duration) error {
	if len(id) != 64 || strings.Trim(id, "0123456789abcdef") != "" || password == "" {
		return fmt.Errorf("无法确认 Windows 安装容器或初始凭据")
	}
	dir := "/tmp/ocv-win-" + rand.Text()
	file := dir + "/password"
	if _, err := utils.ExecuteShellCommandTimeoutContext(ctx, d.sshClient, "mkdir -m 700 "+dir, 10*time.Second); err != nil {
		return fmt.Errorf("创建 Windows 凭据临时目录失败: %w", err)
	}
	defer func() {
		if _, err := d.sshClient.ExecuteWithTimeout("rm -f "+file+" && rmdir "+dir, 10*time.Second); err != nil {
			global.APP_LOG.Warn("Windows 安装凭据临时目录清理失败", zap.String("directory", dir))
		}
	}()
	if err := d.sshClient.UploadContent(password, file, 0600); err != nil {
		return fmt.Errorf("上传 Windows 初始凭据失败")
	}
	cmd := fmt.Sprintf("%[1]s cp %[2]s %[3]s:/run/.ocv-password && %[1]s start %[3]s", d.runtime.CLI, file, id)
	if _, err := utils.ExecuteShellCommandTimeoutContext(ctx, d.sshClient, cmd, timeout); err != nil {
		return fmt.Errorf("启动 Windows 自动安装失败: %w", err)
	}
	return nil
}

func dockurrWindowsDataVolumeName(instanceName string) string {
	name := "oneclickvirt-windows-" + strings.Trim(strings.ToLower(instanceName), "-") + "-data"
	if len(name) > 120 {
		name = strings.TrimRight(name[:120], "-")
	}
	return name
}

type dockurrHost struct {
	knownEntrypoint bool
	nested          bool
	invariantTSC    bool
	xsaves          bool
}

// Dockurr tags its NAT rules with -m comment. A container with NET_ADMIN
// cannot always autoload the host module. Keep the upstream fallback when
// modprobe is unavailable and leave docker create's stdout strictly intact.
const dockurrNeedsComment = `[ -d /sys/module ] && [ ! -d /sys/module/xt_comment ]`
const dockurrLoadComment = `modprobe xt_comment >/dev/null 2>&1 || :`
const dockurrNetworkSetup = "if " + dockurrNeedsComment + "; then " + dockurrLoadComment + "; fi\n"

// A host reboot may unload xt_comment. Only prepare containers that use
// the exact runtime images selected by detectDockerSpecialRuntimeImage.
func (d *DockerProvider) prepareExistingDockurrNetwork(ctx context.Context, id string) {
	if d.runtime.ProviderType != "docker" && d.runtime.ProviderType != "orbstack" {
		return
	}
	cmd := fmt.Sprintf(`if %s; then
  case "$(%s inspect --type container -f '{{.Config.Image}}' -- %s 2>/dev/null)" in
    dockurr/windows:latest|dockurr/macos:latest) %s ;;
  esac
fi`, dockurrNeedsComment, d.runtime.CLI, shellSingleQuote(id), dockurrLoadComment)
	_, _ = utils.ExecuteShellCommandTimeoutContext(ctx, d.sshClient, cmd, 5*time.Second)
}

func (d *DockerProvider) probeDockurrHost(image string) dockurrHost {
	probe := fmt.Sprintf("%s image inspect --format '{{json .Config.Entrypoint}}' %s; %s",
		d.runtime.CLI, shellSingleQuote(image), dockerVirtualizationProbeScript())
	result, err := d.sshClient.ExecuteWithTimeout(probe, 10*time.Second)
	if err != nil {
		global.APP_LOG.Warn("探测 Dockurr 入口和宿主 CPU 失败，保留默认配置", zap.Error(err))
		return dockurrHost{}
	}
	return parseDockurrHost(result)
}

func parseDockurrHost(probe string) dockurrHost {
	entrypoint, features, ok := strings.Cut(strings.TrimSpace(probe), "\n")
	if !ok {
		features = entrypoint
		entrypoint = ""
	}
	fields := strings.Fields(features)
	if len(fields) != 3 {
		return dockurrHost{}
	}
	return dockurrHost{
		knownEntrypoint: strings.TrimSpace(entrypoint) == `["/usr/bin/tini","-s","/run/entry.sh"]`,
		nested:          fields[0] == "1",
		invariantTSC:    fields[1] == "1",
		xsaves:          fields[2] == "1",
	}
}

func (host dockurrHost) windowsBootWatchdog(override int) time.Duration {
	if !host.knownEntrypoint || (!host.nested && !utils.ValidImageLifecycleTimeout(override)) {
		return 0
	}
	return utils.ResolveImageLifecycleTimeout(override, 5*time.Minute)
}

// Dockurr checks the memory budget again after downloading and extracting the
// installer. The cgroup charge includes clean file cache from the ISO. Keep
// the upstream host-availability, cgroup-limit, reserve and guest minimum checks.
const dockurrCacheLoader = `ocvDiscountFileCache() {
  local stat=/sys/fs/cgroup/memory.stat prefix="" cache=file reclaim
  if [ ! -r /sys/fs/cgroup/memory.max ]; then
    stat=/sys/fs/cgroup/memory/memory.stat
    prefix=total_
    cache=cache
  fi
  [ -r "$stat" ] || return 0
  reclaim=$(awk -v p="$prefix" -v file="$cache" '
    { n[$1]=$2 }
    END {
      clean = n[p file] - n[p "shmem"] - n[p "file_mapped"] - n[p "mapped_file"]
      clean -= n[p "file_dirty"] + n[p "file_writeback"] + n[p "dirty"] + n[p "writeback"]
      printf "%.0f", clean
    }' "$stat") || return 0
  if [[ "$reclaim" =~ ^[0-9]+$ ]] && (( reclaim <= current )); then
    current=$((current - reclaim))
  fi
}
. /dev/stdin <<< "$(awk '$0 == "    local available=$(( limit - current ))" {print "    ocvDiscountFileCache"} {print}' utils.sh)"`

// Modify only the known helpers in memory. Unknown versions keep their own
// checks. QEMU_TIMEOUT controls shutdown, not the firmware boot watchdog.
func dockurrEntrypoint(watchdog time.Duration) string {
	script := `entry=/run/entry.sh
script=$(cat "$entry")
helpers="$(dirname "$entry")/utils.sh"
if [ -r "$helpers" ] && grep -Fqx '. utils.sh      # Load functions' "$entry" &&
   grep -Fqx '    local available=$(( limit - current ))' "$helpers" &&
   ! grep -q 'memory.stat' "$helpers"; then
  loader=$(cat <<'OCV_LOADER'
` + dockurrCacheLoader + `
OCV_LOADER
)
  script=${script/". utils.sh"/"$loader"}
fi
`
	if watchdog > 0 {
		script += fmt.Sprintf(`script=$(sed 's/^waitForBoot "\$pid" 30 &$/waitForBoot "$pid" %d \&/' <<< "$script")
`, int(watchdog.Seconds()))
	}
	return script + `exec /bin/bash -c "$script" "$entry"`
}

func dockerDockurrWindowsRunCommand(cli string, config provider.InstanceConfig, image *dockerSpecialRuntimeImage, networkFlags string, rdpPort, webPort int, volumeName string, host dockurrHost) string {
	runtime := shellSingleQuote(image.Image)
	action := "run -d"
	bootstrap := "exec /run/entry.sh"
	if host.knownEntrypoint {
		bootstrap = dockurrEntrypoint(host.windowsBootWatchdog(config.GuestBootTimeoutSeconds))
	}
	if dockurrUnattendedDesktop(image) {
		action = "create"
		// Let the first logon run the upstream provisioning commands,
		// then require credentials for later logons and enable RDP NLA.
		const finish = `reg add "HKLM\SOFTWARE\Microsoft\Windows NT\CurrentVersion\Winlogon" /v AutoAdminLogon /t REG_SZ /d 0 /f & reg delete "HKLM\SOFTWARE\Microsoft\Windows NT\CurrentVersion\Winlogon" /v DefaultPassword /f & reg add "HKLM\SYSTEM\CurrentControlSet\Control\Terminal Server\WinStations\RDP-Tcp" /v UserAuthentication /t REG_DWORD /d 1 /f`
		networkFlags += " -e " + shellSingleQuote("USERNAME="+providerModel.DockurrWindowsUser) + " -e " + shellSingleQuote("COMMAND="+finish)
		bootstrap = `PASSWORD=$(cat /run/.ocv-password)
test -n "$PASSWORD"
export PASSWORD
` + bootstrap
	}
	if host.knownEntrypoint || dockurrUnattendedDesktop(image) {
		networkFlags += " --entrypoint /usr/bin/tini"
		runtime += " -s -- /bin/bash -ec " + shellSingleQuote(bootstrap)
	}
	rdp := ""
	if rdpPort > 0 {
		rdp = " -p " + shellSingleQuote(fmt.Sprintf("0.0.0.0:%d:3389/tcp", rdpPort))
	}
	return dockurrNetworkSetup + fmt.Sprintf("%s %s --name %s%s --restart unless-stopped --stop-timeout 120 --device=/dev/kvm --device=/dev/net/tun --cap-add=NET_ADMIN --label %s%s%s%s -p %s -v %s:/storage %s",
		cli, action,
		shellSingleQuote(config.Name),
		networkFlags,
		shellSingleQuote("oneclickvirt.web-console=dockurr-windows"),
		dockerSpecialResourceFlags(config),
		dockerSpecialWindowsEnvFlags(image)+dockerGuestResourceEnvFlags(config, false),
		rdp,
		shellSingleQuote(fmt.Sprintf("127.0.0.1:%d:8006/tcp", webPort)),
		shellSingleQuote(volumeName),
		runtime)
}

func dockerWindowsRuntimeRunCommand(cli string, config provider.InstanceConfig, image *dockerSpecialRuntimeImage, networkFlags string, rdpPort int) string {
	return fmt.Sprintf("%s run -d --name %s%s --privileged=true --device=/dev/kvm --device=/dev/net/tun --cap-add=NET_ADMIN --cap-add=SYS_ADMIN%s%s -p %s %s /sbin/init",
		cli,
		shellSingleQuote(config.Name),
		networkFlags,
		dockerSpecialResourceFlags(config),
		dockerSpecialWindowsEnvFlags(image),
		shellSingleQuote(fmt.Sprintf("0.0.0.0:%d:3389/tcp", rdpPort)),
		shellSingleQuote(image.Image))
}

func dockerSpecialWindowsEnvFlags(image *dockerSpecialRuntimeImage) string {
	if image == nil || !strings.HasPrefix(strings.ToLower(strings.TrimSpace(image.Image)), "dockurr/windows:") {
		return ""
	}
	version := strings.TrimSpace(image.Version)
	if version == "" || strings.EqualFold(version, "latest") {
		return ""
	}
	return fmt.Sprintf(" -e %s", shellSingleQuote("VERSION="+version))
}

func (d *DockerProvider) createDockerAndroidRuntime(ctx context.Context, config provider.InstanceConfig, image *dockerSpecialRuntimeImage, networkFlags string, updateProgress func(int, string)) error {
	updateProgress(30, "拉取Android运行时镜像...")
	if output, err := d.sshClient.ExecuteWithTimeout(fmt.Sprintf("%s pull %s", d.runtime.CLI, shellSingleQuote(image.Image)), dockerSpecialImageImportTimeout(config)); err != nil {
		return fmt.Errorf("拉取Android镜像失败: %w; output: %s", err, utils.TruncateString(output, 1000))
	}

	binderPath := dockerBinderMountPath(config.Name)
	if output, err := d.sshClient.ExecuteWithTimeout(dockerBinderMountSetupCommand(config.Name, config.ContainerCreateToken), 30*time.Second); err != nil {
		return fmt.Errorf("未能准备 ReDroid binderfs 设备: %w; output: %s", err, utils.TruncateString(output, 1000))
	}
	adbPort := selectMappedHostPort(config.Ports, 5555, 0)
	webPort, release, err := d.reserveDockerLoopbackPort(config, 18000, adbPort)
	if err != nil {
		return err
	}
	defer release()
	// Bind the viewer on the guest's namespace. Docker keeps this binding
	// stable across stop/start, even if the guest bridge address changes.
	networkFlags += " --label oneclickvirt.web-console=redroid -p " + shellSingleQuote(fmt.Sprintf("127.0.0.1:%d:8000/tcp", webPort))
	cmd := d.redroidCommand(config, image, networkFlags, adbPort, binderPath)
	updateProgress(80, "创建Android运行时容器...")
	output, err := d.sshClient.ExecuteWithTimeout(cmd, dockerSpecialInstanceInitTimeout(config))
	if err != nil {
		return fmt.Errorf("创建Android容器失败: %w; output: %s", err, utils.TruncateString(output, 2000))
	}
	if err := d.startAndroidWebConsole(ctx, config, image, adbPort, webPort); err != nil {
		return fmt.Errorf("安卓浏览器控制台启动失败: %w", err)
	}
	return nil
}

func (d *DockerProvider) redroidCommand(config provider.InstanceConfig, image *dockerSpecialRuntimeImage, networkFlags string, adbPort int, binderMount ...string) string {
	// ADB has no authentication by default. Keep local debugging available
	// through SSH, letting Docker allocate a free port on concurrent creates.
	binding := "127.0.0.1::5555/tcp"
	if adbPort > 0 {
		binding = fmt.Sprintf("127.0.0.1:%d:5555/tcp", adbPort)
	}
	binderFlags := ""
	if len(binderMount) > 0 && strings.TrimSpace(binderMount[0]) != "" {
		for _, device := range []string{"binder", "hwbinder", "vndbinder"} {
			source := path.Join(binderMount[0], device)
			binderFlags += " --mount " + shellSingleQuote("type=bind,source="+source+",target=/dev/"+device)
		}
	}
	return fmt.Sprintf("%s run -d --name %s%s --privileged%s%s -p %s %s androidboot.use_memfd=1 androidboot.redroid_width=720 androidboot.redroid_height=1280 androidboot.redroid_dpi=320", d.runtime.CLI, shellSingleQuote(config.Name), networkFlags, dockerSpecialResourceFlags(config), binderFlags, shellSingleQuote(binding), shellSingleQuote(image.Image))
}

func dockerBinderMountPath(instanceName string) string {
	if !utils.IsValidContainerRuntimeName(strings.TrimSpace(instanceName)) {
		return ""
	}
	return path.Join("/var/lib/oneclickvirt/binderfs/mounts", strings.TrimSpace(instanceName))
}

const binderfsPrepareScript = `#!/bin/sh
set -eu
base=/var/lib/oneclickvirt/binderfs
grep -qw binder /proc/filesystems || modprobe binder_linux
grep -qw binder /proc/filesystems || { echo 'ReDroid requires CONFIG_ANDROID_BINDERFS=y' >&2; exit 1; }
mkdir -p "$base/mounts" "$base/instances"
for marker in "$base"/instances/*; do
    [ -f "$marker" ] || continue
    name=${marker##*/}
    case "$name" in *[!A-Za-z0-9_.-]*|'') echo "invalid binderfs instance name" >&2; exit 1 ;; esac
    mount_dir="$base/mounts/$name"
    mkdir -p "$mount_dir"
    if ! mountpoint -q "$mount_dir"; then mount -t binder binder "$mount_dir"; fi
    if [ ! -c "$mount_dir/binder" ] || [ ! -c "$mount_dir/hwbinder" ] || [ ! -c "$mount_dir/vndbinder" ]; then
        python3 - "$mount_dir" <<'PY'
import fcntl, os, struct, sys
mount_dir = sys.argv[1]
fd = os.open(os.path.join(mount_dir, "binder-control"), os.O_RDWR | os.O_CLOEXEC)
# BINDER_CTL_ADD from the Linux binderfs UAPI.
for name in ("binder", "hwbinder", "vndbinder"):
    if not os.path.exists(os.path.join(mount_dir, name)):
        fcntl.ioctl(fd, 0xC1086201, bytearray(struct.pack("256sII", name.encode(), 0, 0)), True)
PY
    fi
    for device in binder hwbinder vndbinder; do chmod 0666 "$mount_dir/$device"; done
done
`

const binderfsServiceUnit = `[Unit]
Description=OneClickVirt Android binderfs devices
After=local-fs.target systemd-modules-load.service
Before=docker.service

[Service]
Type=oneshot
ExecStart=/usr/local/sbin/oneclickvirt-binderfs-prepare
RemainAfterExit=yes

[Install]
WantedBy=multi-user.target
`

func dockerBinderMountSetupCommand(instanceName, owner string) string {
	pathValue := dockerBinderMountPath(instanceName)
	if pathValue == "" || owner == "" {
		return "echo 'invalid ReDroid instance name for binderfs mount' >&2; exit 1"
	}
	const scriptPath = "/usr/local/sbin/oneclickvirt-binderfs-prepare"
	const servicePath = "/etc/systemd/system/oneclickvirt-binderfs.service"
	const registryPath = "/var/lib/oneclickvirt/binderfs/instances"
	return fmt.Sprintf("set -eu; install -d -m 0755 %s; cat > %s <<'OCV_BINDERFS_SCRIPT'\n%sOCV_BINDERFS_SCRIPT\nchmod 0755 %s; cat > %s <<'OCV_BINDERFS_UNIT'\n%sOCV_BINDERFS_UNIT\n(set -C; printf '%%s' %s > %s) || { echo 'binderfs instance already registered' >&2; exit 1; }; if command -v systemctl >/dev/null 2>&1 && [ -d /run/systemd/system ]; then systemctl daemon-reload; systemctl enable oneclickvirt-binderfs.service >/dev/null; fi; %s",
		shellSingleQuote(registryPath), shellSingleQuote(scriptPath), binderfsPrepareScript,
		shellSingleQuote(scriptPath), shellSingleQuote(servicePath), binderfsServiceUnit,
		shellSingleQuote(owner), shellSingleQuote(path.Join(registryPath, strings.TrimSpace(instanceName))),
		shellSingleQuote(scriptPath))
}

func dockerBinderMountCleanupCommand(instanceName, owner string) string {
	pathValue := dockerBinderMountPath(instanceName)
	if pathValue == "" {
		return "exit 0"
	}
	marker := shellSingleQuote(path.Join("/var/lib/oneclickvirt/binderfs/instances", strings.TrimSpace(instanceName)))
	mountPath := shellSingleQuote(pathValue)
	guard := ""
	if owner != "" {
		guard = fmt.Sprintf(`[ "$(cat %s)" = %s ] || exit 0; `, marker, shellSingleQuote(owner))
	}
	return fmt.Sprintf("set -eu; [ -f %s ] || exit 0; %sif mountpoint -q %s; then umount %s; fi; rm -f %s; rmdir %s 2>/dev/null || true", marker, guard, mountPath, mountPath, marker, mountPath)
}

func (d *DockerProvider) createDockerAndroidEmulatorRuntime(ctx context.Context, config provider.InstanceConfig, image *dockerSpecialRuntimeImage, networkFlags string, updateProgress func(int, string)) error {
	updateProgress(30, "拉取 Android KVM 模拟器镜像...")
	if output, err := d.sshClient.ExecuteWithTimeout(fmt.Sprintf("%s pull %s", d.runtime.CLI, shellSingleQuote(image.Image)), dockerSpecialImageImportTimeout(config)); err != nil {
		return fmt.Errorf("拉取 Android 模拟器镜像失败: %w; output: %s", err, utils.TruncateString(output, 1200))
	}

	volumeName := androidEmulatorDataVolumeName(config.Name)
	volumeLabel := shellSingleQuote("oneclickvirt.parent-instance=" + config.Name)
	createVolume := fmt.Sprintf("%s volume create --label %s --label %s %s", d.runtime.CLI, volumeLabel, shellSingleQuote("oneclickvirt.create-token="+config.ContainerCreateToken), shellSingleQuote(volumeName))
	if output, err := d.sshClient.ExecuteWithTimeout(createVolume, 30*time.Second); err != nil {
		return fmt.Errorf("创建 Android 模拟器持久数据卷失败: %w; output: %s", err, utils.TruncateString(output, 800))
	}
	webPort, release, err := d.reserveDockerLoopbackPort(config, 30000, 0)
	if err != nil {
		return err
	}
	defer release()
	bootTimeout := dockerSpecialGuestBootTimeout(config)
	command := d.androidEmulatorCommand(config, image, networkFlags, webPort, volumeName, bootTimeout)
	updateProgress(75, "启动 Android KVM 模拟器与浏览器控制台...")
	output, err := d.sshClient.ExecuteWithTimeout(command, dockerSpecialInstanceInitTimeout(config))
	if err != nil {
		return fmt.Errorf("创建 Android KVM 模拟器失败: %w; output: %s", err, utils.TruncateString(output, 1600))
	}
	updateProgress(88, "等待 Android 模拟器系统与桌面完成启动...")
	if err := waitRuntimeConsole(ctx, d.sshClient, d.runtime.CLI, config.Name, webPort, emulatorConsole, bootTimeout); err != nil {
		return err
	}
	if err := persistDockerWebConsoleMetadata(config, fmt.Sprintf("http://127.0.0.1:%d/", webPort)); err != nil {
		return fmt.Errorf("保存 Android 模拟器 Web Console 元数据失败: %w", err)
	}
	global.APP_LOG.Info("Android KVM 模拟器已启动",
		zap.String("instance", utils.TruncateString(config.Name, 64)),
		zap.String("image", utils.TruncateString(image.Image, 128)),
		zap.Int("webPort", webPort),
		zap.String("dataVolume", utils.TruncateString(volumeName, 96)))
	return nil
}

// Xvfb leaves /tmp/.X0-lock and its socket behind on abrupt stops. A private
// tmpfs resets both at every start, even after a host reboot or a SIGKILL.
// Keep the AVD and Android user data on the separate persistent home volume.
func (d *DockerProvider) androidEmulatorCommand(config provider.InstanceConfig, image *dockerSpecialRuntimeImage, networkFlags string, webPort int, volumeName string, bootTimeout time.Duration) string {
	device, emulatorArgs := androidEmulatorSettings(config)
	return fmt.Sprintf(
		"%s run -d --name %s%s --restart unless-stopped --tmpfs /tmp:rw,nosuid,nodev,mode=1777,size=256m --device=/dev/kvm --user 0:0 --entrypoint /usr/bin/python3 --label %s%s -e %s -e DEVICE_INTERVAL_WAITING=%d -e HOME=/home/androidusr -e USER=androidusr -e LOGNAME=androidusr -e WEB_VNC=true -p %s -v %s:/home/androidusr %s -c %s",
		d.runtime.CLI,
		shellSingleQuote(config.Name),
		networkFlags,
		shellSingleQuote("oneclickvirt.web-console=android-emulator"),
		dockerSpecialResourceFlags(config),
		shellSingleQuote("EMULATOR_DEVICE="+device)+" -e "+shellSingleQuote("EMULATOR_ADDITIONAL_ARGS="+emulatorArgs),
		androidEmulatorPollSeconds(bootTimeout),
		shellSingleQuote(fmt.Sprintf("127.0.0.1:%d:6080/tcp", webPort)),
		shellSingleQuote(volumeName),
		shellSingleQuote(image.Image),
		shellSingleQuote(androidEmulatorRootlessBootstrap()),
	)
}

// budtmo's helper checks 59 times after ADB connects and checks for
// success at the start of the next iteration. That leaves 57 intervals
// before the last usable sample. Its default of 2s gives up during a
// slow first boot. Bound the shared interval at the one-hour preset so
// long custom budgets don't stall the helper on subsequent restarts.
// The controller checks the actual launcher and noVNC independently
// throughout the full per-image timeout.
func androidEmulatorPollSeconds(bootTimeout time.Duration) int {
	const window = 57 * time.Second
	const maxInterval = int((time.Hour + window - 1) / window)
	return max(2, min(maxInterval, int((bootTimeout+window-1)/window)))
}

func androidEmulatorSettings(config provider.InstanceConfig) (string, string) {
	device := strings.TrimSpace(config.Metadata["android_emulator_device"])
	if device == "" {
		device = "Nexus 4"
	}
	args := make([]string, 0, 3)
	if cores := androidEmulatorGuestCoreCount(config.CPU); cores > 0 {
		args = append(args, fmt.Sprintf("-cores %d", cores))
	}
	if memoryMB := androidEmulatorGuestMemoryMB(config.Memory); memoryMB > 0 {
		args = append(args, fmt.Sprintf("-memory %d", androidEmulatorGuestMemoryLimitMB(memoryMB)))
	}
	// Cold boot avoids restoring a partial Quick Boot snapshot after a
	// container restart. Android userdata remains on its persistent volume.
	return device, strings.Join(append(args, "-no-snapshot"), " ")
}

// A stale hardware-qemu.ini.lock can name a PID reused by the new
// container. Serialize launchers on the private home volume and respect the
// emulator's own multi-instance lock before removing only that PID file.
const androidEmulatorVolumeLock = `import fcntl
home = os.open(os.environ["HOME"], os.O_RDONLY | os.O_DIRECTORY)
fcntl.flock(home, fcntl.LOCK_EX | fcntl.LOCK_NB)
os.set_inheritable(home, True)
avd = pathlib.Path(os.environ["HOME"]) / "emulator"
if avd.is_dir() and not avd.is_symlink():
    multi = os.open(avd / "multiinstance.lock", os.O_RDWR | os.O_CREAT | os.O_NOFOLLOW, 0o600)
    fcntl.lockf(multi, fcntl.LOCK_EX | fcntl.LOCK_NB)
    # On Linux BSD and POSIX locks are independent.
    if os.uname().sysname == "Linux":
        fcntl.flock(multi, fcntl.LOCK_EX | fcntl.LOCK_NB)
    (avd / "hardware-qemu.ini.lock").unlink(missing_ok=True)
    os.close(multi)
`

// The upstream image removes the root passwd entry after its first /dev/kvm
// ownership change, then unconditionally invokes sudo chown again on restart.
// Restore that entry and the X11 socket directory in the new tmpfs, then
// drop privileges before accessing the persistent volume.
func androidEmulatorRootlessBootstrap() string {
	return `import os, pathlib, shutil
os.mkdir("/tmp/.X11-unix", 0o1777)
os.chmod("/tmp/.X11-unix", 0o1777)
p = pathlib.Path("/etc/passwd")
data = p.read_text()
if not any(line.startswith("root:") for line in data.splitlines()):
    p.write_text("root:x:0:0:root:/root:/bin/bash" + chr(10) + data)
os.setgroups([1301])
os.setgid(1301)
os.setuid(1300)
os.environ["HOME"] = "/home/androidusr"
os.environ["USER"] = "androidusr"
os.environ["LOGNAME"] = "androidusr"
` + androidEmulatorVolumeLock + `shutil.rmtree("/home/androidusr/.android/avd/running", ignore_errors=True)
script = os.path.join(os.environ.get("APP_PATH", "/home/androidusr/docker-android"), "mixins/scripts/run.sh")
os.execv("/bin/sh", ["sh", "-c", script])`
}

// Docker resource values from OneClickVirt can be decimal bytes
// ("4000000000"), while manual settings can use Docker suffixes ("4g").
// Convert both before reserving memory for the emulator within its cgroup.
func androidEmulatorGuestMemoryMB(value string) int64 {
	value = strings.ToLower(strings.TrimSpace(value))
	if value == "" {
		return 0
	}
	multiplier := float64(1)
	number := value
	if strings.HasSuffix(value, "gb") || strings.HasSuffix(value, "g") {
		multiplier = 1024
		number = strings.TrimSuffix(strings.TrimSuffix(value, "gb"), "g")
	} else if strings.HasSuffix(value, "mb") || strings.HasSuffix(value, "m") {
		number = strings.TrimSuffix(strings.TrimSuffix(value, "mb"), "m")
	} else if strings.HasSuffix(value, "b") {
		multiplier = 1.0 / (1024 * 1024)
		number = strings.TrimSuffix(value, "b")
	}
	amount, err := strconv.ParseFloat(strings.TrimSpace(number), 64)
	if err != nil || amount <= 0 {
		return 0
	}
	if multiplier == 1 && amount > 1024*1024 {
		multiplier = 1.0 / (1024 * 1024)
	}
	return int64(amount * multiplier)
}

// Leave four gigabytes of the container limit for QEMU, the Android host
// process, the web viewer and first-boot work. The 4 GB minimum stays at a
// 2 GB Android guest because nested emulation also needs that headroom.
func androidEmulatorGuestMemoryLimitMB(containerMemoryMB int64) int64 {
	if containerMemoryMB <= 0 {
		return 0
	}
	if containerMemoryMB <= 6144 {
		return 2048
	}
	guestMB := (containerMemoryMB - 4096) / 2048 * 2048
	return max(int64(2048), min(int64(12288), guestMB))
}

func androidEmulatorGuestCoreCount(value string) int {
	cores, err := strconv.ParseFloat(strings.TrimSpace(value), 64)
	if err != nil || cores < 1 || cores > 32 {
		return 0
	}
	return int(cores)
}

func androidEmulatorDataVolumeName(instanceName string) string {
	name := "oneclickvirt-android-emulator-" + strings.Trim(strings.ToLower(instanceName), "-") + "-data"
	if len(name) > 120 {
		name = strings.TrimRight(name[:120], "-")
	}
	return name
}

const defaultAndroidWebConsoleImage = "shmayro/scrcpy-web@sha256:952c4b5493c677c68fa573f0ffd96e87d15fbb65169a90d9715c00ea3e84a92c"

func androidWebContainerName(instanceName string) string {
	return "ocv-viewer-" + strings.Trim(instanceName, "-")
}

// adbd can appear well before system_server. Starting scrcpy during this
// window can leave a working HTTP server with no device-side video service.
// Racing the first adb connect with npm's discovery can start two scrcpy
// servers for the same device, both trying to bind the same port.
func redroidViewerEntrypoint(override int, autoStartPinnedScrcpy ...bool) string {
	// Bound the ADB calls as well as the sleeps. Keep the long-lived viewer
	// outside the timeout so it can stay connected after a successful boot.
	budget := utils.ResolveImageLifecycleTimeout(override, 3*time.Minute)
	const waitForADB = `while :; do
  timeout -k 1 4 adb connect 127.0.0.1:5555 >/dev/null 2>&1
  if state=$(timeout -k 1 4 adb -s 127.0.0.1:5555 get-state 2>/dev/null) && [ "$state" = device ] &&
     boot=$(timeout -k 1 4 adb -s 127.0.0.1:5555 shell getprop sys.boot_completed 2>/dev/null) &&
     [ "$(printf '%s' "$boot" | tr -d '\r')" = 1 ] &&
     timeout -k 1 4 adb -s 127.0.0.1:5555 shell service check display | grep -q "display: found"; then
    exit 0
  fi
  sleep 2
done`
	bootstrap := ""
	if len(autoStartPinnedScrcpy) == 0 || autoStartPinnedScrcpy[0] {
		bootstrap = `# The browser normally starts this server when the user selects a stream.
# Start the pinned server here as well so creation readiness does not depend
# on a first manual click. The viewer and the Android guest share a network
# namespace, while adb forward keeps the device port private to the viewer.
server_jar="${SCRCPY_SERVER_JAR:-/root/ws-scrcpy/vendor/Genymobile/scrcpy/scrcpy-server.jar}"
[ -f "$server_jar" ] || { echo "scrcpy server jar missing from viewer" >&2; exit 1; }
timeout -k 1 20 adb push "$server_jar" /data/local/tmp/scrcpy-server.jar >/dev/null || exit 1
timeout -k 1 4 adb forward --remove-all >/dev/null || exit 1
timeout -k 1 4 adb forward tcp:8001 tcp:8886 >/dev/null || exit 1
# Detach on Android, not in the viewer. Wait for adbd to accept the launch
# before npm starts discovery, without tying the server lifetime to adb.
timeout -k 1 9 adb -s 127.0.0.1:5555 shell "CLASSPATH=/data/local/tmp/scrcpy-server.jar nohup app_process / com.genymobile.scrcpy.Server 1.19-ws8 web ERROR 8886 true </dev/null >/dev/null 2>&1 &" || exit 1
sleep 2
`
	}
	return fmt.Sprintf(`timeout %d sh -c %s || {
  echo "ReDroid ADB unavailable after %d seconds" >&2
  exit 1
}
`+bootstrap+`exec npm start`, int(budget.Seconds()), shellSingleQuote(waitForADB), int(budget.Seconds()))
}

func (d *DockerProvider) startAndroidWebConsole(ctx context.Context, config provider.InstanceConfig, image *dockerSpecialRuntimeImage, adbPort, webPort int) error {
	if strings.EqualFold(strings.TrimSpace(config.Metadata["disable_web_console"]), "true") {
		return fmt.Errorf("已显式禁用 Android Web Console")
	}
	webImage := strings.TrimSpace(config.Metadata["web_console_image"])
	if webImage == "" {
		webImage = defaultAndroidWebConsoleImage
	}
	viewerImageImportTimeout := dockerSpecialImageImportTimeout(config)
	if output, err := d.sshClient.ExecuteWithTimeout(fmt.Sprintf("%s pull %s", d.runtime.CLI, shellSingleQuote(webImage)), viewerImageImportTimeout); err != nil {
		return fmt.Errorf("拉取 Web Console 镜像 %s 失败: %w; output: %s", webImage, err, utils.TruncateString(output, 1200))
	}

	containerName := androidWebContainerName(config.Name)
	// A viewer shares only the guest network namespace. A literal bridge
	// IP in its command could silently connect to a different guest on reuse.
	// Disable adb's emulator scan to avoid listing localhost:5555 twice.
	parentLabel := shellSingleQuote("oneclickvirt.parent-instance=" + config.Name)
	command := fmt.Sprintf(
		"%s run -d --name %s --network %s --restart unless-stopped -e ADB_LOCAL_TRANSPORT_MAX_PORT=0 --label %s --label %s %s sh -lc %s",
		d.runtime.CLI,
		shellSingleQuote(containerName),
		shellSingleQuote("container:"+config.Name),
		parentLabel,
		shellSingleQuote("oneclickvirt.create-token="+config.ContainerCreateToken),
		shellSingleQuote(webImage),
		shellSingleQuote(redroidViewerEntrypoint(int(dockerSpecialGuestBootTimeout(config).Seconds()), webImage == defaultAndroidWebConsoleImage)),
	)
	output, err := d.sshClient.ExecuteWithTimeout(command, dockerSpecialInstanceInitTimeout(config))
	if err != nil {
		return fmt.Errorf("创建 Android Web Console 容器失败: %w; output: %s", err, utils.TruncateString(output, 1600))
	}
	if err := waitRuntimeConsole(ctx, d.sshClient, d.runtime.CLI, containerName, webPort, redroidProbe(webImage), dockerSpecialGuestBootTimeout(config)); err != nil {
		return err
	}
	viewer := "custom"
	if webImage == defaultAndroidWebConsoleImage {
		viewer = "ws-scrcpy"
	}
	if err := persistDockerViewerMetadata(config, fmt.Sprintf("http://127.0.0.1:%d/", webPort), viewer); err != nil {
		return fmt.Errorf("保存 Android Web Console 元数据失败: %w", err)
	}
	global.APP_LOG.Info("Android Web Console 已启动",
		zap.String("instance", utils.TruncateString(config.Name, 64)),
		zap.String("viewerImage", utils.TruncateString(webImage, 128)),
		zap.Int("port", webPort),
		zap.Int("adbPort", adbPort),
		zap.String("androidImage", image.Image))
	return nil
}

func persistDockerWebConsoleMetadata(config provider.InstanceConfig, webURL string) error {
	return persistDockerViewerMetadata(config, webURL, "")
}

func persistDockerViewerMetadata(config provider.InstanceConfig, webURL, viewer string) error {
	instanceID, err := strconv.ParseUint(strings.TrimSpace(config.Metadata["instance_id"]), 10, 32)
	if err != nil || instanceID == 0 {
		return fmt.Errorf("缺少有效 instance_id")
	}
	var instance providerModel.Instance
	db := global.GetDB()
	if db == nil {
		return fmt.Errorf("数据库暂时不可用")
	}
	if err := db.Select("id", "discovered_data").First(&instance, uint(instanceID)).Error; err != nil {
		return err
	}
	root := make(map[string]interface{})
	if strings.TrimSpace(instance.DiscoveredData) != "" {
		if err := json.Unmarshal([]byte(instance.DiscoveredData), &root); err != nil {
			return fmt.Errorf("读取控制台元数据失败: %w", err)
		}
		if root == nil {
			root = make(map[string]interface{})
		}
	}
	console := make(map[string]interface{})
	if existing, ok := root["console"].(map[string]interface{}); ok {
		for key, value := range existing {
			console[key] = value
		}
	}
	transport := strings.ToLower(strings.TrimSpace(dockerProviderConsoleTransport(config)))
	web := map[string]interface{}{
		"protocol":  consoleProtocolWebMetadata,
		"url":       webURL,
		"transport": transport,
		"managed":   true,
		"updatedAt": time.Now().UTC().Format(time.RFC3339),
	}
	if viewer != "" {
		web["viewer"] = viewer
	}
	console["web"] = web
	root["console"] = console
	data, err := json.Marshal(root)
	if err != nil {
		return err
	}
	result := db.Model(&providerModel.Instance{}).Where("id = ?", uint(instanceID)).Update("discovered_data", string(data))
	if result.Error != nil {
		return result.Error
	}
	if result.RowsAffected == 0 {
		return fmt.Errorf("保存控制台元数据时实例已不存在")
	}
	return nil
}

// The Docker daemon may run inside a VM (OrbStack) or place named volumes
// on a different filesystem. Check /data from the daemon's view. Use the
// already pulled runtime without its entrypoint, network, or write access.
func idroidVolumeProbe(cli, volume, image string) string {
	const probe = "import os; s = os.statvfs('/data'); print(s.f_bavail * s.f_frsize)"
	mount := "type=volume,src=" + volume + ",dst=/data,readonly,volume-nocopy"
	return fmt.Sprintf("%s run --rm --platform linux/arm64 --network none --cap-drop ALL --security-opt no-new-privileges --read-only --mount %s --entrypoint python3 %s -IS -c %s",
		cli, shellSingleQuote(mount), shellSingleQuote(image), shellSingleQuote(probe))
}

func checkIDroidVolumeSpace(output string) error {
	const minimum = 40 << 30
	available, err := strconv.ParseUint(strings.TrimSpace(utils.StripTerminalCSI(output)), 10, 64)
	if err != nil {
		return fmt.Errorf("无法确认 iDroid 数据卷可用空间")
	}
	if available < minimum {
		return fmt.Errorf("iDroid 数据卷需要至少 40 GiB 可用空间，当前剩余 %d MiB", available>>20)
	}
	return nil
}

func (d *DockerProvider) createDockerIOSRuntime(ctx context.Context, config provider.InstanceConfig, image *dockerSpecialRuntimeImage, networkFlags string, updateProgress func(int, string)) error {
	updateProgress(30, "拉取 iDroid 容器镜像...")
	if output, err := d.sshClient.ExecuteWithTimeout(fmt.Sprintf("%s pull %s", d.runtime.CLI, shellSingleQuote(image.Image)), dockerSpecialImageImportTimeout(config)); err != nil {
		return fmt.Errorf("拉取 iDroid 镜像失败: %w; output: %s", err, utils.TruncateString(output, 1200))
	}

	volumeName := idroidDataVolumeName(config.Name)
	volumeLabel := shellSingleQuote("oneclickvirt.parent-instance=" + config.Name)
	createVolume := fmt.Sprintf("%s volume create --label %s --label %s %s", d.runtime.CLI, volumeLabel, shellSingleQuote("oneclickvirt.create-token="+config.ContainerCreateToken), shellSingleQuote(volumeName))
	if output, err := d.sshClient.ExecuteWithTimeout(createVolume, 30*time.Second); err != nil {
		return fmt.Errorf("创建 iDroid 持久数据卷失败: %w; output: %s", err, utils.TruncateString(output, 800))
	}

	freeSpaceCheck := idroidVolumeProbe(d.runtime.CLI, volumeName, image.Image)
	output, err := utils.ExecuteShellCommandTimeoutContext(ctx, d.sshClient, freeSpaceCheck, 30*time.Second)
	if err != nil {
		return fmt.Errorf("无法检查 iDroid 数据卷可用空间: %w", err)
	}
	if err := checkIDroidVolumeSpace(output); err != nil {
		return err
	}

	webPort, release, err := d.reserveDockerLoopbackPort(config, 28000, 0)
	if err != nil {
		return err
	}
	defer release()
	containerName := shellSingleQuote(config.Name)
	command := fmt.Sprintf(
		"%s run -d --name %s%s --platform linux/arm64 --security-opt seccomp=unconfined --label %s%s -p %s -v %s:/data -e IDROID_PANEL_BIND=0.0.0.0 -e IDROID_WEB_PORT=8080 %s",
		d.runtime.CLI,
		containerName,
		networkFlags,
		shellSingleQuote("oneclickvirt.web-console=idroid"),
		dockerSpecialResourceFlags(config),
		shellSingleQuote(fmt.Sprintf("127.0.0.1:%d:8080/tcp", webPort)),
		shellSingleQuote(volumeName),
		shellSingleQuote(image.Image),
	)
	updateProgress(75, "启动 iDroid 并准备浏览器控制台...")
	output, err = d.sshClient.ExecuteWithTimeout(command, dockerSpecialInstanceInitTimeout(config))
	if err != nil {
		return fmt.Errorf("创建 iDroid 实例失败: %w; output: %s", err, utils.TruncateString(output, 1600))
	}
	updateProgress(88, "等待 iDroid 固件初始化和浏览器画面就绪...")
	probe := idroidConsole
	// docker run -d prints the immutable ID last. Unknown runtime output
	// disables automatic recovery rather than falling back to a name.
	if fields := strings.Fields(output); len(fields) > 0 {
		id := fields[len(fields)-1]
		if len(id) == 64 && strings.Trim(id, "0123456789abcdef") == "" {
			probe.retryFirmwareByID = id
		}
	}
	if err := waitRuntimeConsole(ctx, d.sshClient, d.runtime.CLI, config.Name, webPort, probe, dockerSpecialGuestBootTimeout(config)); err != nil {
		return err
	}
	// Enable recovery only after first boot. A failed firmware download
	// must not leave a container in an automatic restart loop.
	if _, err := utils.ExecuteShellCommandTimeoutContext(ctx, d.sshClient, d.runtime.CLI+" update --restart unless-stopped "+containerName, 15*time.Second); err != nil {
		global.APP_LOG.Warn("设置 iDroid 自动恢复失败，保留已就绪的实例", zap.Error(err))
	}
	if err := persistDockerWebConsoleMetadata(config, fmt.Sprintf("http://127.0.0.1:%d/", webPort)); err != nil {
		return fmt.Errorf("保存 iDroid Web Console 元数据失败: %w", err)
	}
	global.APP_LOG.Info("iDroid 容器已启动",
		zap.String("instance", utils.TruncateString(config.Name, 64)),
		zap.String("image", utils.TruncateString(image.Image, 128)),
		zap.Int("webPort", webPort),
		zap.String("dataVolume", utils.TruncateString(volumeName, 96)))
	return nil
}

// In-flight reservations close the time gap between a remote probe and
// docker run. Stopped guests still own their configured ports on next start.
type viewerPortKey struct {
	providerID uint
	port       int
}

var viewerPorts [64]struct {
	sync.Mutex
	pending map[viewerPortKey]bool
}

func (d *DockerProvider) reserveDockerLoopbackPort(config provider.InstanceConfig, basePort, excluded int) (int, func(), error) {
	if parsed, err := strconv.Atoi(strings.TrimSpace(config.Metadata["web_console_port_base"])); err == nil && parsed >= 1024 && parsed <= 64000 {
		basePort = parsed
	}
	// Serialize the snapshot with releases on this node, so a delayed response
	// cannot forget a port that finished binding while the probe was in flight.
	ports := &viewerPorts[d.config.ID%uint(len(viewerPorts))]
	ports.Lock()
	defer ports.Unlock()
	if ports.pending == nil {
		ports.pending = make(map[viewerPortKey]bool)
	}
	command := fmt.Sprintf(`ids=$(%[1]s ps -aq) || exit 1
if [ -n "$ids" ]; then
  %[1]s inspect -f '{{range .HostConfig.PortBindings}}{{range .}}{{println .HostPort}}{{end}}{{end}}' $ids || exit 1
fi
if command -v ss >/dev/null 2>&1; then ss -Hltn | awk '{sub(/^.*:/,"",$4); print $4}'; fi`, d.runtime.CLI)
	output, err := d.sshClient.ExecuteWithTimeout(command, 30*time.Second)
	if err != nil {
		return 0, nil, fmt.Errorf("分配 Web Console 端口失败: %w", err)
	}
	used := map[int]bool{excluded: true}
	for _, field := range strings.Fields(utils.StripTerminalCSI(output)) {
		if port, e := strconv.Atoi(field); e == nil {
			used[port] = true
		}
	}
	for port := basePort; port <= webConsolePortRangeEnd(basePort); port++ {
		key := viewerPortKey{d.config.ID, port}
		if used[port] || ports.pending[key] {
			continue
		}
		ports.pending[key] = true
		return port, func() {
			ports.Lock()
			delete(ports.pending, key)
			ports.Unlock()
		}, nil
	}
	return 0, nil, fmt.Errorf("没有可用的 Web Console 端口")
}

func idroidDataVolumeName(instanceName string) string {
	name := "oneclickvirt-idroid-" + strings.Trim(strings.ToLower(instanceName), "-") + "-data"
	if len(name) > 120 {
		name = strings.TrimRight(name[:120], "-")
	}
	return name
}

func webConsolePortRangeEnd(basePort int) int {
	if basePort+199 < 65535 {
		return basePort + 199
	}
	return 65535
}

const consoleProtocolWebMetadata = "web"

func dockerProviderConsoleTransport(config provider.InstanceConfig) string {
	if value := strings.TrimSpace(config.Metadata["connection_type"]); value != "" {
		return value
	}
	return ""
}

func (d *DockerProvider) createDockerMacOSRuntime(ctx context.Context, config provider.InstanceConfig, image *dockerSpecialRuntimeImage, networkFlags string, updateProgress func(int, string)) error {
	if !isSupportedDockurrMacOSVersion(image.Version) {
		return fmt.Errorf("unsupported Dockurr macOS version %q; supported versions are 11, 12, 13, 14, 15, and 26", image.Version)
	}
	updateProgress(30, "拉取macOS运行时镜像...")
	if output, err := d.sshClient.ExecuteWithTimeout(fmt.Sprintf("%s pull %s", d.runtime.CLI, shellSingleQuote(image.Image)), dockerSpecialImageImportTimeout(config)); err != nil {
		return fmt.Errorf("拉取macOS镜像失败: %w; output: %s", err, utils.TruncateString(output, 1000))
	}

	volumeName := macOSDataVolumeName(config.Name)
	createVolume := fmt.Sprintf("%s volume create --label %s --label %s %s", d.runtime.CLI,
		shellSingleQuote("oneclickvirt.parent-instance="+config.Name),
		shellSingleQuote("oneclickvirt.create-token="+config.ContainerCreateToken),
		shellSingleQuote(volumeName))
	if output, err := d.sshClient.ExecuteWithTimeout(createVolume, 30*time.Second); err != nil {
		return fmt.Errorf("创建 macOS 持久数据卷失败: %w; output: %s", err, utils.TruncateString(output, 800))
	}

	webPort, release, err := d.reserveDockerLoopbackPort(config, 38000, 0)
	if err != nil {
		return err
	}
	defer release()

	host := d.probeDockurrHost(image.Image)
	if host.nested {
		global.APP_LOG.Info("检测到嵌套虚拟化宿主，macOS guest 使用单核启动配置以避免多核时钟停滞",
			zap.String("instance", utils.TruncateString(config.Name, 64)),
			zap.Bool("invariantTSC", host.invariantTSC))
	}
	command := dockerMacOSRunCommand(d.runtime.CLI, config, image, networkFlags, webPort, volumeName, host)
	updateProgress(80, "启动 macOS 虚拟机和受控浏览器控制台...")
	output, err := d.sshClient.ExecuteWithTimeout(command, dockerSpecialInstanceInitTimeout(config))
	if err != nil {
		return fmt.Errorf("创建macOS容器失败: %w; output: %s", err, utils.TruncateString(output, 2000))
	}
	updateProgress(88, "检查宿主机上的安装控制台入口...")
	if err := waitRuntimeConsole(ctx, d.sshClient, d.runtime.CLI, config.Name, webPort, dockurrConsole, dockerSpecialGuestBootTimeout(config)); err != nil {
		return err
	}
	if err := persistDockerWebConsoleMetadata(config, fmt.Sprintf("http://127.0.0.1:%d/", webPort)); err != nil {
		return fmt.Errorf("保存 macOS Web Console 元数据失败: %w", err)
	}
	return nil
}

func dockerVirtualizationProbeScript() string {
	// Linux's constant_tsc flag is not enough to prove that KVM will expose
	// QEMU's invtsc CPUID bit. Nested KVM hosts can report constant_tsc while
	// still rejecting +invtsc. Check both exact CPU features before forwarding.
	return `nested=0; if command -v systemd-detect-virt >/dev/null 2>&1; then if systemd-detect-virt --quiet --vm 2>/dev/null; then nested=1; fi; elif grep -qw hypervisor /proc/cpuinfo 2>/dev/null; then nested=1; fi; tsc=0; if grep -qw invtsc /proc/cpuinfo 2>/dev/null; then tsc=1; fi; xsaves=0; if grep -qw xsaves /proc/cpuinfo 2>/dev/null; then xsaves=1; fi; printf '%s %s %s' "$nested" "$tsc" "$xsaves"`
}

func macOSDataVolumeName(instanceName string) string {
	name := "oneclickvirt-macos-" + strings.Trim(strings.ToLower(instanceName), "-") + "-data"
	if len(name) > 120 {
		name = strings.TrimRight(name[:120], "-")
	}
	return name
}

func dockerMacOSRunCommand(cli string, config provider.InstanceConfig, image *dockerSpecialRuntimeImage, networkFlags string, webPort int, volumeName string, host dockurrHost) string {
	runtime := shellSingleQuote(image.Image)
	if host.knownEntrypoint {
		networkFlags += " --entrypoint /usr/bin/tini"
		runtime += " -s -- /bin/bash -ec " + shellSingleQuote(dockurrEntrypoint(0))
	}
	return dockurrNetworkSetup + fmt.Sprintf("%s run -d --name %s%s --restart unless-stopped --stop-timeout 120 --device=/dev/kvm --device=/dev/net/tun --cap-add=NET_ADMIN%s%s -p %s -v %s:/storage %s",
		cli,
		shellSingleQuote(config.Name),
		networkFlags,
		dockerSpecialResourceFlags(config),
		dockerSpecialMacOSEnvFlags(config, image.Version, host.nested, host.invariantTSC, host.xsaves),
		shellSingleQuote(fmt.Sprintf("127.0.0.1:%d:8006/tcp", webPort)),
		shellSingleQuote(volumeName),
		runtime)
}

func dockerSpecialResourceFlags(config provider.InstanceConfig) string {
	flags := ""
	if strings.TrimSpace(config.CPU) != "" {
		flags += fmt.Sprintf(" --cpus=%s", shellSingleQuote(strings.TrimSpace(config.CPU)))
	}
	if strings.TrimSpace(config.Memory) != "" {
		flags += fmt.Sprintf(" --memory=%s", shellSingleQuote(strings.TrimSpace(config.Memory)))
	}
	return flags
}

func dockerSpecialMacOSEnvFlags(config provider.InstanceConfig, version string, nestedVirtualizedHost, invariantTSC, xsaves bool) string {
	// macOS Recovery does not expose Dockurr's default virtio-blk data disk as
	// an install target. SATA is recognized by Recovery and Disk Utility.
	flags := fmt.Sprintf(" -e %s", shellSingleQuote("DISK_TYPE=sata"))
	if version != "" && version != "latest" {
		flags += fmt.Sprintf(" -e %s", shellSingleQuote("VERSION="+version))
	}
	// Dockurr's default CPU model requests XSAVES. Mask it when the host does
	// not expose that CPUID bit, including on nested KVM systems. The optional
	// invariant TSC flag is safe only on a nested host reporting that exact bit.
	cpuFlags := make([]string, 0, 2)
	if !xsaves {
		cpuFlags = append(cpuFlags, "-xsaves")
	}
	if nestedVirtualizedHost && invariantTSC {
		cpuFlags = append(cpuFlags, "+invtsc")
	}
	if len(cpuFlags) > 0 {
		flags += fmt.Sprintf(" -e %s", shellSingleQuote("CPU_FLAGS="+strings.Join(cpuFlags, ",")))
	}
	return flags + dockerGuestResourceEnvFlags(config, nestedVirtualizedHost)
}

func dockerGuestResourceEnvFlags(config provider.InstanceConfig, singleCore bool) string {
	flags := ""
	if singleCore {
		flags += fmt.Sprintf(" -e %s", shellSingleQuote("CPU_CORES=1"))
	} else if cpu := dockerSpecialCPUCores(config.CPU); cpu != "" {
		flags += fmt.Sprintf(" -e %s", shellSingleQuote("CPU_CORES="+cpu))
	}
	if memory := strings.TrimSpace(config.Memory); memory != "" {
		flags += fmt.Sprintf(" -e %s", shellSingleQuote("RAM_SIZE="+memory))
	}
	if disk := strings.TrimSpace(config.Disk); disk != "" && disk != "0" {
		flags += fmt.Sprintf(" -e %s", shellSingleQuote("DISK_SIZE="+disk))
	}
	return flags
}

func dockerSpecialCPUCores(cpu string) string {
	value := strings.TrimSpace(cpu)
	if value == "" {
		return ""
	}
	if parsed, err := strconv.ParseFloat(value, 64); err == nil && parsed > 0 {
		if parsed < 1 {
			parsed = 1
		}
		return strconv.Itoa(int(parsed + 0.5))
	}
	return value
}

func selectMappedHostPort(ports []string, guestPort, fallback int) int {
	for _, mapping := range ports {
		host, guest, ok := parseDockerPortMapping(mapping)
		if ok && guest == guestPort && host > 0 {
			return host
		}
	}
	return fallback
}

func selectFirstMappedHostPort(ports []string, fallback int) int {
	for _, mapping := range ports {
		host, _, ok := parseDockerPortMapping(mapping)
		if ok && host > 0 {
			return host
		}
	}
	return fallback
}

func parseDockerPortMapping(mapping string) (int, int, bool) {
	base := strings.TrimSpace(mapping)
	if base == "" {
		return 0, 0, false
	}
	if idx := strings.Index(base, "/"); idx >= 0 {
		base = base[:idx]
	}
	parts := strings.Split(base, ":")
	if len(parts) == 1 {
		port, err := strconv.Atoi(parts[0])
		return port, port, err == nil
	}
	if len(parts) < 2 {
		return 0, 0, false
	}
	hostPort, hostErr := strconv.Atoi(parts[len(parts)-2])
	guestPort, guestErr := strconv.Atoi(parts[len(parts)-1])
	return hostPort, guestPort, hostErr == nil && guestErr == nil
}

func (d *DockerProvider) waitContainerRunning(ctx context.Context, name string, timeout time.Duration) error {
	if timeout <= 0 {
		timeout = utils.DefaultImageLifecycleTimeouts("docker", "container").GuestBoot
	}
	deadline := time.Now().Add(timeout)
	for {
		remaining := time.Until(deadline)
		if remaining <= 0 {
			break
		}
		statusOutput, err := d.sshClient.ExecuteWithTimeout(
			fmt.Sprintf("%s inspect %s --format '{{.State.Status}}'", d.runtime.CLI, shellSingleQuote(name)),
			min(remaining, 10*time.Second),
		)
		if err == nil && strings.EqualFold(strings.TrimSpace(statusOutput), "running") {
			return nil
		}
		waitFor := min(time.Until(deadline), 5*time.Second)
		if waitFor <= 0 {
			break
		}
		timer := time.NewTimer(waitFor)
		select {
		case <-ctx.Done():
			timer.Stop()
			return ctx.Err()
		case <-timer.C:
		}
	}
	return fmt.Errorf("等待容器 %s 进入 running 状态超时", name)
}

func dockerSpecialImageImportTimeout(config provider.InstanceConfig) time.Duration {
	defaults := utils.DefaultImageLifecycleTimeouts("docker", config.InstanceType)
	return utils.ResolveImageLifecycleTimeout(config.ImageImportTimeoutSeconds, defaults.ImageImport)
}

func dockerSpecialInstanceInitTimeout(config provider.InstanceConfig) time.Duration {
	defaults := utils.DefaultImageLifecycleTimeouts("docker", config.InstanceType)
	return utils.ResolveImageLifecycleTimeout(config.InstanceInitTimeoutSeconds, defaults.InstanceInit)
}

func dockerSpecialGuestBootTimeout(config provider.InstanceConfig) time.Duration {
	// Legacy requests sometimes contain only a catalog name.
	identity := strings.TrimSpace(config.ImageURL)
	if identity == "" {
		if runtime, ok := detectDockerSpecialRuntimeImage(config); ok {
			identity = "docker://" + runtime.Image
		}
	}
	defaults := utils.DefaultImageLifecycleTimeouts("docker", "container", identity)
	return utils.ResolveImageLifecycleTimeout(config.GuestBootTimeoutSeconds, defaults.GuestBoot)
}
