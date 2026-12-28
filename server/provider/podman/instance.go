package podman

import (
	"context"
	"fmt"
	"strconv"
	"strings"
	"time"

	"oneclickvirt/global"
	providerModel "oneclickvirt/model/provider"
	"oneclickvirt/provider"
	"oneclickvirt/utils"

	"github.com/google/uuid"
	"go.uber.org/zap"
)

// sshListInstances 列出所有实例
func (p *PodmanProvider) sshListInstances(ctx context.Context) ([]provider.Instance, error) {
	command := fmt.Sprintf("ids=$(%s ps -aq) || exit; [ -z \"$ids\" ] || %s inspect --format '{{.Name}}|{{.State.Status}}|{{.Config.Image}}|{{.Id}}' $ids", cliName, cliName)
	output, err := p.sshClient.ExecuteWithLogging(command, "PODMAN_LIST")
	if err != nil {
		return nil, err
	}
	if strings.TrimSpace(output) == "" {
		return []provider.Instance{}, nil
	}
	var instances []provider.Instance
	validRecords := 0
	for _, line := range strings.Split(output, "\n") {
		record, err := utils.ParseContainerInspectOutput(line)
		if err != nil {
			continue
		}
		validRecords++
		if provider.IsRuntimeInfrastructureContainer(record.Name) {
			continue
		}
		state := strings.ToLower(record.Status)
		instances = append(instances, provider.Instance{
			ID: record.ID, Name: strings.TrimPrefix(record.Name, "/"),
			Status: mapContainerStatus(state, state == "running", state == "paused"),
			Image:  record.Image,
		})
	}
	if validRecords == 0 {
		return nil, fmt.Errorf("invalid Podman inspect output: no valid instance records")
	}

	p.enrichInstancesWithNetworkInfo(&instances)

	global.APP_LOG.Info("获取Podman容器实例列表成功", zap.Int("count", len(instances)))
	return instances, nil
}

// enrichInstancesWithNetworkInfo 补充获取实例的网络信息
func (p *PodmanProvider) enrichInstancesWithNetworkInfo(instances *[]provider.Instance) {
	for idx := range *instances {
		instance := &(*instances)[idx]
		if instance.Status != "running" {
			continue
		}

		if ipAddress, err := p.getContainerPrivateIP(instance.Name); err == nil {
			instance.PrivateIP = ipAddress
			instance.IP = ipAddress
		}

		vethCmd := fmt.Sprintf(`
CONTAINER_NAME=%s
CONTAINER_PID=$(%s inspect -f '{{.State.Pid}}' "$CONTAINER_NAME" 2>/dev/null)
if [ -z "$CONTAINER_PID" ] || [ "$CONTAINER_PID" = "0" ]; then
    exit 1
fi
HOST_VETH_IFINDEX=$(nsenter -t $CONTAINER_PID -n ip link show eth0 2>/dev/null | head -n1 | sed -n 's/.*@if\([0-9]\+\).*/\1/p')
if [ -z "$HOST_VETH_IFINDEX" ]; then
    exit 1
fi
VETH_NAME=$(ip -o link show 2>/dev/null | awk -v idx="$HOST_VETH_IFINDEX" -F': ' '$1 == idx {print $2}' | cut -d'@' -f1)
if [ -n "$VETH_NAME" ]; then
    echo "$VETH_NAME"
fi
`, shellSingleQuote(instance.Name), cliName)
		vethOutput, err := p.sshClient.Execute(vethCmd)
		if err == nil {
			vethInterface, parseErr := utils.ParseFirstNetworkInterfaceOutput(vethOutput)
			if parseErr == nil {
				if instance.Metadata == nil {
					instance.Metadata = make(map[string]string)
				}
				instance.Metadata["network_interface"] = vethInterface
			}
		}

		checkIPv6Cmd := fmt.Sprintf("%s inspect %s --format '{{range $net, $config := .NetworkSettings.Networks}}{{$net}}{{println}}{{end}}'", cliName, shellSingleQuote(instance.Name))
		networksOutput, err := p.sshClient.Execute(checkIPv6Cmd)
		if err == nil && strings.Contains(networksOutput, ipv6Network) {
			cmd := fmt.Sprintf("%s inspect %s --format '{{range $net, $config := .NetworkSettings.Networks}}{{if $config.GlobalIPv6Address}}{{$config.GlobalIPv6Address}}{{end}}{{end}}'", cliName, shellSingleQuote(instance.Name))
			output, err := p.sshClient.Execute(cmd)
			if err == nil {
				ipv6Address, parseErr := utils.ParseFirstIPv6AddressOutput(output)
				if parseErr == nil {
					instance.IPv6Address = ipv6Address
				}
			}
		}

		// Routed manual mode keeps a ULA on the Podman network while the
		// installer-owned helper attaches the usable public /128 separately.
		// Prefer that recorded public address over Podman's internal address.
		allocationCmd := fmt.Sprintf("awk -v name=%s '$1 == name {print $2; exit}' %s 2>/dev/null", shellSingleQuote(instance.Name), shellSingleQuote(ipv6AllocationFile))
		if allocationOutput, allocationErr := p.sshClient.Execute(allocationCmd); allocationErr == nil {
			if ipv6Address, parseErr := utils.ParseFirstIPv6AddressOutput(allocationOutput); parseErr == nil {
				instance.IPv6Address = ipv6Address
			}
		}
	}
}

// sshCreateInstance 创建实例
func (p *PodmanProvider) sshCreateInstance(ctx context.Context, config provider.InstanceConfig) error {
	return p.sshCreateInstanceWithProgress(ctx, config, nil)
}

// sshCreateInstanceWithProgress 创建实例并报告进度
func (p *PodmanProvider) sshCreateInstanceWithProgress(ctx context.Context, config provider.InstanceConfig, progressCallback provider.ProgressCallback) error {
	if ctx == nil {
		ctx = context.Background()
	}
	if config.CopyMode && config.CopySourceName == config.Name {
		return fmt.Errorf("复制源与目标不能相同")
	}
	if err := utils.RequireRuntimeContainerAbsent(ctx, p.sshClient, cliName, config.Name); err != nil {
		return err
	}
	createOwner := config.ContainerCreateToken
	if createOwner == "" {
		createOwner = uuid.NewString()
	}

	updateProgress := func(percentage int, message string) {
		if progressCallback != nil {
			progressCallback(percentage, message)
		}
		global.APP_LOG.Debug("Podman实例创建进度",
			zap.String("instance", config.Name),
			zap.Int("percentage", percentage),
			zap.String("message", message))
	}

	updateProgress(10, "开始创建Podman实例...")

	// 预检：确保 Podman CLI 可用，避免后续命令以 127 失败且错误不明确
	if _, err := utils.ExecuteShellCommandContext(ctx, p.sshClient, fmt.Sprintf("command -v %s >/dev/null 2>&1", cliName)); err != nil {
		return fmt.Errorf("%s 命令不可用，请确认 provider 节点已安装并在 PATH 中: %w", cliName, err)
	}

	// 确保SSH脚本文件可用（非致命错误，SSH脚本仅用于后续密码配置）
	updateProgress(15, "确保SSH脚本可用...")
	if err := p.ensureSSHScriptsAvailable(p.config.Country); err != nil {
		global.APP_LOG.Warn("确保SSH脚本可用失败，但继续创建实例",
			zap.String("name", utils.TruncateString(config.Name, 32)),
			zap.Error(err))
	}

	updateProgress(20, "处理Podman镜像...")
	// Podman 加载本地 tar 后镜像统一存储在 localhost/ 命名空间下。
	// Provider image 列表可能已经返回 oneclickvirt_ 前缀，避免二次加前缀。
	imageNameWithPrefix := normalizePodmanImageName(podmanManagedImageName(config.Image))
	// 标记是否使用了 registry 回退拉取（原始镜像无持久进程，需附加 keep-alive 命令）
	registryFallback := false

	if config.CopyMode && config.CopySourceName != "" {
		if !utils.IsValidContainerRuntimeName(config.CopySourceName) {
			return fmt.Errorf("源容器名称格式无效: %s", config.CopySourceName)
		}
		updateProgress(25, "从源容器创建临时镜像...")
		if _, err := utils.ExecuteShellCommandContext(ctx, p.sshClient, fmt.Sprintf("%s inspect %s >/dev/null 2>&1", cliName, shellSingleQuote(config.CopySourceName))); err != nil {
			return fmt.Errorf("源容器 %s 不存在或不可访问: %w", config.CopySourceName, err)
		}
		copyImageName := normalizePodmanImageName(strings.ReplaceAll(createOwner, "-", "") + "_oneclickvirt_copy_" + strings.ToLower(strings.NewReplacer("_", "-", ".", "-", "/", "-").Replace(config.Name)))
		commitCmd := fmt.Sprintf("%s commit %s %s", cliName, shellSingleQuote(config.CopySourceName), shellSingleQuote(copyImageName))
		defer func() {
			if err := utils.RemoveUnusedRuntimeImage(p.sshClient, cliName, copyImageName); err != nil {
				global.APP_LOG.Debug("复制镜像清理未完成，保留供使用或排障", zap.String("image", copyImageName), zap.Error(err))
			}
		}()
		if out, err := utils.ExecuteShellCommandTimeoutContext(ctx, p.sshClient, commitCmd, 10*time.Minute); err != nil {
			return fmt.Errorf("从源容器创建临时镜像失败: %w; output: %s", err, utils.TruncateString(out, 300))
		}
		imageNameWithPrefix = copyImageName
	} else {
		imageExistsResult := p.imageExists(imageNameWithPrefix)
		if !imageExistsResult {
			imageImportTimeout := utils.ResolveImageLifecycleTimeout(
				config.ImageImportTimeoutSeconds,
				utils.DefaultImageLifecycleTimeouts("podman", config.InstanceType).ImageImport,
			)
			imageImportDeadline := time.Now().Add(imageImportTimeout)
			if config.ImageURL != "" {
				imageURL := config.ImageURL
				imageName := config.Image
				useCDN := config.UseCDN
				_, sfErr, _ := p.imageImportGroup.Do(imageNameWithPrefix, func() (interface{}, error) {
					if p.imageExists(imageNameWithPrefix) {
						return nil, nil
					}

					updateProgress(30, "下载镜像到远程服务器...")
					remaining, err := utils.RemainingImageLifecycleTimeout(imageImportDeadline, "Podman镜像导入")
					if err != nil {
						return nil, err
					}
					remotePath, err := p.downloadImageToRemoteWithTimeout(imageURL, imageName, p.config.Country, p.config.Architecture, useCDN, remaining)
					if err != nil {
						return nil, fmt.Errorf("下载镜像失败: %w", err)
					}

					updateProgress(50, "加载镜像到Podman...")
					remaining, err = utils.RemainingImageLifecycleTimeout(imageImportDeadline, "Podman镜像导入")
					if err != nil {
						return nil, err
					}
					if err := p.loadImageToPodman(remotePath, imageNameWithPrefix, remaining); err != nil {
						global.APP_LOG.Warn("Podman镜像加载失败，尝试重新下载",
							zap.String("image", utils.TruncateString(imageNameWithPrefix, 64)),
							zap.Error(err))

						p.cleanupRemoteImage(imageName, imageURL, p.config.Architecture)
						p.cleanupPodmanImage(imageNameWithPrefix)

						updateProgress(40, "重新下载镜像...")
						remaining, err = utils.RemainingImageLifecycleTimeout(imageImportDeadline, "Podman镜像导入")
						if err != nil {
							return nil, err
						}
						remotePath, err = p.downloadImageToRemoteWithTimeout(imageURL, imageName, p.config.Country, p.config.Architecture, useCDN, remaining)
						if err != nil {
							return nil, fmt.Errorf("重新下载镜像失败: %w", err)
						}

						updateProgress(55, "重新加载镜像到Podman...")
						remaining, err = utils.RemainingImageLifecycleTimeout(imageImportDeadline, "Podman镜像导入")
						if err != nil {
							return nil, err
						}
						if err := p.loadImageToPodman(remotePath, imageNameWithPrefix, remaining); err != nil {
							return nil, fmt.Errorf("重新加载镜像失败: %w", err)
						}
					}

					updateProgress(60, "清理临时文件...")
					p.cleanupRemoteImage(imageName, imageURL, p.config.Architecture)
					return nil, nil
				})
				if sfErr != nil {
					return sfErr
				}
			} else {
				// 镜像不存在且没有下载URL，尝试从 registry 拉取原始镜像并打标
				updateProgress(25, "从 registry 拉取原始镜像作为回退...")
				global.APP_LOG.Info("Podman镜像不存在且无下载URL，尝试从 registry 拉取原始镜像",
					zap.String("rawImage", utils.TruncateString(config.Image, 64)),
					zap.String("targetImage", utils.TruncateString(imageNameWithPrefix, 64)))

				pullTimeout, err := utils.RemainingImageLifecycleTimeout(imageImportDeadline, "Podman镜像导入")
				if err != nil {
					return err
				}
				pullErr := p.sshPullImageWithTimeout(ctx, config.Image, pullTimeout)
				if pullErr != nil {
					global.APP_LOG.Error("从 registry 拉取镜像也失败",
						zap.String("rawImage", utils.TruncateString(config.Image, 64)),
						zap.Error(pullErr))
					return fmt.Errorf("镜像 %s 不存在，且没有提供下载URL；从 registry 拉取也失败: %w", imageNameWithPrefix, pullErr)
				}

				tagCmd := fmt.Sprintf("%s tag %s %s", cliName, shellSingleQuote(config.Image), shellSingleQuote(imageNameWithPrefix))
				if tagOutput, tagErr := utils.ExecuteShellCommandContext(ctx, p.sshClient, tagCmd); tagErr != nil {
					global.APP_LOG.Warn("Podman镜像打标失败",
						zap.String("rawImage", utils.TruncateString(config.Image, 64)),
						zap.String("targetImage", utils.TruncateString(imageNameWithPrefix, 64)),
						zap.String("output", utils.TruncateString(tagOutput, 500)),
						zap.Error(tagErr))
					return fmt.Errorf("registry镜像打标失败: %w; output: %s", tagErr, utils.TruncateString(strings.TrimSpace(tagOutput), 2000))
				}
				registryFallback = true
				updateProgress(55, "原始镜像拉取并打标完成")
			}
		} else {
			updateProgress(60, "Podman镜像已存在，跳过下载...")
		}
	}

	p.ensureRegistriesConf()

	updateProgress(72, "构建podman run命令...")
	cmd := fmt.Sprintf("%s run -d --name %s", cliName, shellSingleQuote(config.Name))
	cmd += " --label " + shellSingleQuote("oneclickvirt.create-token="+createOwner)

	networkType := p.config.NetworkType
	if config.Metadata != nil {
		if metaNetworkType, ok := config.Metadata["network_type"]; ok {
			networkType = metaNetworkType
		}
	}

	staticIPv6 := ""
	if config.Metadata != nil {
		staticIPv6 = strings.TrimSpace(config.Metadata["static_ipv6"])
	}
	// A controller-assigned routed address must use a network created for the
	// corresponding tunnel. Falling back to the legacy shared network would
	// silently lose the routed prefix and leave the instance without IPv6.
	networkSelection, routedPresent, err := p.routedNetworkSelection(config, networkType)
	if !routedPresent {
		networkSelection, err = p.resolvePodmanContainerNetwork(networkType, staticIPv6)
	}
	if err != nil {
		return err
	}
	cmd = appendPodmanNetworkOptions(cmd, networkSelection)
	if shouldRemovePodmanIPv6IPv4(networkSelection) {
		cmd += " --label " + shellSingleQuote(ipv6NoIPv4Label+"=true")
	}
	if networkSelection.RoutedVeth {
		labelArgs, labelErr := provider.RoutedIPv6RuntimeLabelArgs(networkSelection)
		if labelErr != nil {
			return fmt.Errorf("构造隧道路由IPv6运行时标签失败: %w", labelErr)
		}
		cmd += " " + labelArgs
	}

	if config.CPU != "" {
		cmd += fmt.Sprintf(" --cpus=%s", config.CPU)
	}

	if config.Memory != "" {
		cmd += fmt.Sprintf(" --memory=%s", config.Memory)
	}

	updateProgress(75, "配置存储限制...")
	var storageOptStr string
	if config.Disk != "" && config.Disk != "0" {
		supportsDiskLimit, storageDriver, err := p.checkStorageDriver()
		if err != nil {
			global.APP_LOG.Warn("检查存储驱动失败，跳过硬盘大小限制",
				zap.String("name", utils.TruncateString(config.Name, 32)),
				zap.Error(err))
		} else if supportsDiskLimit {
			diskSize := strings.ToLower(config.Disk)
			var finalDiskSize string
			if strings.HasSuffix(diskSize, "mb") || strings.HasSuffix(diskSize, "m") {
				mbValue := strings.TrimSuffix(strings.TrimSuffix(diskSize, "mb"), "m")
				if mb, err := strconv.Atoi(mbValue); err == nil {
					gb := (mb + 1023) / 1024
					if gb < 1 {
						gb = 1
					}
					finalDiskSize = fmt.Sprintf("%dG", gb)
				} else {
					finalDiskSize = "1G"
				}
			} else if strings.HasSuffix(diskSize, "gb") || strings.HasSuffix(diskSize, "g") {
				finalDiskSize = config.Disk
				if !strings.HasSuffix(diskSize, "g") {
					finalDiskSize = strings.TrimSuffix(config.Disk, "b")
				}
			} else {
				if mb, err := strconv.Atoi(config.Disk); err == nil {
					gb := (mb + 1023) / 1024
					if gb < 1 {
						gb = 1
					}
					finalDiskSize = fmt.Sprintf("%dG", gb)
				} else {
					finalDiskSize = "1G"
				}
			}
			storageOptStr = fmt.Sprintf(" --storage-opt size=%s", finalDiskSize)
			cmd += storageOptStr
			global.APP_LOG.Debug("已启用硬盘大小限制",
				zap.String("name", utils.TruncateString(config.Name, 32)),
				zap.String("storage_driver", storageDriver))
		}
	}

	updateProgress(80, "配置端口映射...")
	for _, port := range config.Ports {
		portMapping := port
		if strings.HasPrefix(portMapping, "0.0.0.0:") {
			if strings.HasSuffix(portMapping, "/both") {
				baseMapping := strings.TrimSuffix(portMapping, "/both")
				cmd += fmt.Sprintf(" -p %s", shellSingleQuote(baseMapping+"/tcp"))
				cmd += fmt.Sprintf(" -p %s", shellSingleQuote(baseMapping+"/udp"))
			} else {
				cmd += fmt.Sprintf(" -p %s", shellSingleQuote(portMapping))
			}
		} else if strings.Contains(portMapping, ":") {
			protocol := ""
			baseMapping := portMapping
			if strings.Contains(portMapping, "/") {
				parts := strings.Split(portMapping, "/")
				baseMapping = parts[0]
				if len(parts) > 1 {
					protocol = "/" + parts[1]
				}
			}
			portParts := strings.Split(baseMapping, ":")
			if len(portParts) >= 2 {
				hostPort := portParts[len(portParts)-2]
				guestPort := portParts[len(portParts)-1]
				if protocol == "/both" {
					cmd += fmt.Sprintf(" -p %s", shellSingleQuote(fmt.Sprintf("0.0.0.0:%s:%s/tcp", hostPort, guestPort)))
					cmd += fmt.Sprintf(" -p %s", shellSingleQuote(fmt.Sprintf("0.0.0.0:%s:%s/udp", hostPort, guestPort)))
				} else {
					cmd += fmt.Sprintf(" -p %s", shellSingleQuote(fmt.Sprintf("0.0.0.0:%s:%s%s", hostPort, guestPort, protocol)))
				}
			}
		} else {
			cmd += fmt.Sprintf(" -p %s", shellSingleQuote(fmt.Sprintf("0.0.0.0:%s:%s", portMapping, portMapping)))
		}
	}

	updateProgress(85, "配置LXCFS卷挂载...")
	lxcfsAvailable, lxcfsVolumes, lxcfsReason, err := p.checkLXCFS()
	if err != nil {
		global.APP_LOG.Warn("检查LXCFS状态失败",
			zap.String("name", utils.TruncateString(config.Name, 32)),
			zap.Error(err))
	} else if lxcfsAvailable && len(lxcfsVolumes) > 0 {
		for _, volume := range lxcfsVolumes {
			cmd += " " + volume
		}
		global.APP_LOG.Debug("已启用LXCFS卷挂载",
			zap.String("name", utils.TruncateString(config.Name, 32)),
			zap.String("reason", lxcfsReason))
	}

	updateProgress(90, "配置容器能力和环境变量...")
	gpuOptStr := ""
	if config.GpuEnabled {
		if strings.TrimSpace(config.GpuDeviceIds) != "" {
			gpuOptStr = fmt.Sprintf(" --gpus %s", shellSingleQuote("device="+strings.TrimSpace(config.GpuDeviceIds)))
		} else {
			gpuOptStr = " --gpus all"
		}
		cmd += gpuOptStr
	}
	// Podman需要这些能力才能正确配置iptables转发规则
	cmd += " --cap-add=MKNOD --cap-add=NET_ADMIN --cap-add=NET_RAW"

	for key, value := range config.Env {
		cmd += fmt.Sprintf(" -e %s", shellSingleQuote(key+"="+value))
	}

	cmd += fmt.Sprintf(" %s", shellSingleQuote(imageNameWithPrefix))

	// 若使用 registry 回退拉取的原始镜像（无持久进程），追加 keep-alive 命令
	if registryFallback {
		cmd += " sh -c 'trap : TERM INT; tail -f /dev/null & wait'"
		global.APP_LOG.Debug("使用 registry 回退镜像，附加 keep-alive 命令",
			zap.String("name", utils.TruncateString(config.Name, 32)))
	}

	updateProgress(95, "执行Podman创建命令...")
	global.APP_LOG.Debug("开始执行Podman创建命令",
		zap.String("name", utils.TruncateString(config.Name, 32)))

	instanceInitDeadline := time.Now().Add(utils.ResolveImageLifecycleTimeout(
		config.InstanceInitTimeoutSeconds,
		utils.DefaultImageLifecycleTimeouts("podman", config.InstanceType).InstanceInit,
	))
	runInstanceInit := func(command string) (string, error) {
		return utils.ExecuteShellCommandWithLifecycleDeadline(ctx, p.sshClient, command, instanceInitDeadline, "Podman实例创建")
	}
	effectiveCmd := cmd
	output, err := runInstanceInit(effectiveCmd)
	if ctx.Err() != nil {
		return ctx.Err()
	}
	if err != nil {
		if gpuOptStr != "" {
			global.APP_LOG.Warn("Podman GPU参数创建失败，自动回退为无GPU创建",
				zap.String("name", utils.TruncateString(config.Name, 32)),
				zap.String("output", utils.TruncateString(output, 300)),
				zap.Error(err))
			if cleanupErr := utils.RemoveOwnedRuntimeContainer(ctx, p.sshClient, cliName, config.Name, createOwner); cleanupErr != nil {
				return fmt.Errorf("创建回退前清理失败: %w", cleanupErr)
			}
			effectiveCmd = strings.Replace(cmd, gpuOptStr, "", 1)
			output, err = runInstanceInit(effectiveCmd)
		}
	}
	if ctx.Err() != nil {
		return ctx.Err()
	}
	if err != nil {
		// If storage-opt was added and Podman rejects it, retry without it and invalidate cache
		if storageOptStr != "" && (strings.Contains(output, "unknown option size") || strings.Contains(output, "configure storage")) {
			global.APP_LOG.Warn("检测到--storage-opt不受支持，清除缓存并重试",
				zap.String("name", utils.TruncateString(config.Name, 32)),
				zap.String("output", utils.TruncateString(output, 200)))
			// Clean up any partial container state
			if cleanupErr := utils.RemoveOwnedRuntimeContainer(ctx, p.sshClient, cliName, config.Name, createOwner); cleanupErr != nil {
				return fmt.Errorf("创建回退前清理失败: %w", cleanupErr)
			}
			// Invalidate stale storage driver cache
			_, _ = utils.ExecuteShellCommandContext(ctx, p.sshClient, fmt.Sprintf("echo 'overlay' > %s", storageDriverFile))
			// Retry without storage-opt
			cmdRetry := strings.Replace(effectiveCmd, storageOptStr, "", 1)
			output, err = runInstanceInit(cmdRetry)
			if ctx.Err() != nil {
				return ctx.Err()
			}
			if err != nil {
				diagnostics := p.collectCreateDiagnostics(config.Name)
				global.APP_LOG.Error("Podman创建容器失败(重试后)",
					zap.String("name", utils.TruncateString(config.Name, 32)),
					zap.String("output", utils.TruncateString(output, 2000)),
					zap.String("diagnostics", utils.TruncateString(diagnostics, 4000)),
					zap.Error(err))
				return fmt.Errorf("failed to create container: %w; output: %s; diagnostics: %s", err, utils.TruncateString(strings.TrimSpace(output), 8000), utils.TruncateString(strings.TrimSpace(diagnostics), 8000))
			}
		} else {
			diagnostics := p.collectCreateDiagnostics(config.Name)
			global.APP_LOG.Error("Podman创建容器失败",
				zap.String("name", utils.TruncateString(config.Name, 32)),
				zap.String("output", utils.TruncateString(output, 2000)),
				zap.String("diagnostics", utils.TruncateString(diagnostics, 4000)),
				zap.Error(err))
			return fmt.Errorf("failed to create container: %w; output: %s; diagnostics: %s", err, utils.TruncateString(strings.TrimSpace(output), 8000), utils.TruncateString(strings.TrimSpace(diagnostics), 8000))
		}
	}
	if err := p.connectPodmanAdditionalNetworks(config.Name, networkSelection, ctx); err != nil {
		if cleanupErr := utils.RemoveOwnedRuntimeContainer(ctx, p.sshClient, cliName, config.Name, createOwner); cleanupErr != nil {
			return fmt.Errorf("%w; cleanup: %v", err, cleanupErr)
		}
		return err
	}

	updateProgress(96, "等待容器完全启动...")
	if err := p.ensureContainerRunning(ctx, config.Name, config.GuestBootTimeoutSeconds); err != nil {
		return fmt.Errorf("新建容器未就绪: %w", err)
	}

	p.ensureContainerNetworkRouting()

	updateProgress(97, "配置SSH密码...")
	if err := p.configureInstanceSSHPassword(ctx, config); err != nil {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		global.APP_LOG.Warn("配置SSH密码失败", zap.Error(err))
	}

	updateProgress(97, "获取实例内网IP...")
	if privateIP, err := p.getContainerPrivateIP(config.Name); err == nil && privateIP != "" {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		var instance providerModel.Instance
		if err := global.GetDB().Where("name = ? AND provider_id = ?", config.Name, p.config.ID).First(&instance).Error; err == nil {
			global.GetDB().Model(&instance).Update("private_ip", privateIP)
		}
	}

	if ctx.Err() != nil {
		return ctx.Err()
	}
	updateProgress(98, "初始化流量监控...")
	if err := p.initializePmacctMonitoring(ctx, config); err != nil {
		global.APP_LOG.Warn("初始化流量监控失败", zap.Error(err))
	}

	if ctx.Err() != nil {
		return ctx.Err()
	}
	updateProgress(100, "Podman实例创建完成")
	global.APP_LOG.Info("Podman容器实例创建成功", zap.String("name", utils.TruncateString(config.Name, 32)))
	return nil
}

func (p *PodmanProvider) resolvePodmanContainerNetwork(networkType, staticIPv6 string) (utils.ContainerNetworkSelection, error) {
	hasIPv6 := utils.NetworkTypeHasIPv6(networkType)
	mode := podmanIPv6NetworkModeManaged
	ipv6Available := false
	if hasIPv6 {
		mode, ipv6Available = p.podmanIPv6NetworkAvailability()
	}
	if err := rejectPodmanNAT66PublicStaticIPv6(staticIPv6, ipv6Available && mode == podmanIPv6NetworkModeNAT); err != nil {
		return utils.ContainerNetworkSelection{}, err
	}

	selection, err := utils.ResolveContainerNetwork(networkType, staticIPv6, ipv4Network, ipv6Network, ipv6Available)
	if err != nil || !selection.IPv6 {
		return selection, err
	}

	if mode == podmanIPv6NetworkModeUnmanaged || mode == podmanIPv6NetworkModeManual {
		// Keep IPv4 NAT primary, then attach the routed IPv6 network separately.
		selection.Network = ipv4Network
		selection.AdditionalNetworks = append(selection.AdditionalNetworks, selection.IPv6Network)
		selection.ManualIPv6 = mode == podmanIPv6NetworkModeManual
	}
	if strings.EqualFold(strings.TrimSpace(networkType), "ipv6_only") {
		// Older Podman cannot connect a network to a container created with
		// --network=none. Start on IPv6 directly, then remove implicit IPv4.
		selection.Network = selection.IPv6Network
		selection.AdditionalNetworks = nil
		selection.IPv6Only = true
	}
	return selection, nil
}

func shouldRemovePodmanIPv6IPv4(selection utils.ContainerNetworkSelection) bool {
	// Netavark installs published IPv4 ports for every attached IPv4 subnet.
	// Removing the secondary address on dual-stack guests leaves live DNAT
	// rules pointing at an absent address, with ordering changing on restart.
	// Only IPv6-only guests must suppress every runtime-assigned IPv4.
	return selection.IPv6Network == ipv6Network && selection.IPv6Only
}

func appendPodmanNetworkOptions(command string, selection utils.ContainerNetworkSelection) string {
	if selection.IPv6Only {
		// Inheriting an IPv4-only host resolv.conf makes an otherwise routed
		// IPv6-only guest unable to resolve package mirrors or SSH dependencies.
		command += " --dns=2606:4700:4700::1111 --dns=2001:4860:4860::8888"
	}
	if selection.Network != "" {
		command += fmt.Sprintf(" --network=%s", shellSingleQuote(selection.Network))
	}
	if selection.StaticIPv6 != "" && !selection.RoutedVeth && !selection.ManualIPv6 && (selection.IPv6Network == "" || selection.IPv6Network == selection.Network) {
		command += fmt.Sprintf(" --ip6=%s", shellSingleQuote(selection.StaticIPv6))
	}
	return command
}

func (p *PodmanProvider) connectPodmanAdditionalNetworks(name string, selection utils.ContainerNetworkSelection, contexts ...context.Context) error {
	ctx := context.Background()
	if len(contexts) > 0 && contexts[0] != nil {
		ctx = contexts[0]
	}
	if selection.RoutedVeth {
		command, err := provider.RoutedIPv6VethAttachCommand(cliName, name, selection)
		if err != nil {
			return fmt.Errorf("构造隧道路由IPv6 veth命令失败: %w", err)
		}
		output, execErr := utils.ExecuteShellCommandContext(ctx, p.sshClient, command)
		if execErr == nil {
			return nil
		}
		if ctx.Err() != nil {
			return ctx.Err()
		}
		diagnostics := p.collectCreateDiagnostics(name)
		return fmt.Errorf("附加隧道路由IPv6 veth失败，保留容器供排障: %w; output: %s; diagnostics: %s",
			execErr, utils.TruncateString(strings.TrimSpace(output), 4000), utils.TruncateString(strings.TrimSpace(diagnostics), 6000))
	}
	for _, network := range selection.AdditionalNetworks {
		if strings.TrimSpace(network) == "" {
			continue
		}
		command := fmt.Sprintf("%s network connect", cliName)
		if network == selection.IPv6Network && selection.StaticIPv6 != "" && !selection.ManualIPv6 {
			command += fmt.Sprintf(" --ip6=%s", shellSingleQuote(selection.StaticIPv6))
		}
		command += fmt.Sprintf(" %s %s", shellSingleQuote(network), shellSingleQuote(name))
		output, err := utils.ExecuteShellCommandContext(ctx, p.sshClient, command)
		if err == nil {
			continue
		}
		if ctx.Err() != nil {
			return ctx.Err()
		}
		diagnostics := p.collectCreateDiagnostics(name)
		return fmt.Errorf("附加隧道路由IPv6网络失败，保留容器供排障: %w; output: %s; diagnostics: %s",
			err, utils.TruncateString(strings.TrimSpace(output), 4000), utils.TruncateString(strings.TrimSpace(diagnostics), 6000))
	}
	if shouldRemovePodmanIPv6IPv4(selection) {
		if err := p.removeIPv4FromPodmanIPv6Attachment(name, ctx); err != nil {
			return fmt.Errorf("移除Podman IPv6网络意外分配的IPv4失败: %w", err)
		}
	}
	if selection.ManualIPv6 {
		helpCommand := fmt.Sprintf("%s %s", shellSingleQuote(ipv6ManualHelper), shellSingleQuote(name))
		if selection.StaticIPv6 != "" {
			helpCommand += fmt.Sprintf(" %s", shellSingleQuote(selection.StaticIPv6))
		}
		output, err := utils.ExecuteShellCommandContext(ctx, p.sshClient, helpCommand)
		if err != nil {
			if ctx.Err() != nil {
				return ctx.Err()
			}
			diagnostics := p.collectCreateDiagnostics(name)
			return fmt.Errorf("附加手工路由IPv6失败，保留容器供排障: %w; output: %s; diagnostics: %s",
				err, utils.TruncateString(strings.TrimSpace(output), 4000), utils.TruncateString(strings.TrimSpace(diagnostics), 6000))
		}
	}
	return nil
}

func podmanManagedImageName(image string) string {
	image = strings.TrimSpace(image)
	localName := strings.TrimPrefix(image, "localhost/")
	if strings.HasPrefix(localName, "oneclickvirt_") || strings.Contains(localName, "/oneclickvirt_") {
		return image
	}
	return "oneclickvirt_" + image
}

func (p *PodmanProvider) collectCreateDiagnostics(name string) string {
	commands := []struct {
		label string
		cmd   string
	}{
		{"containers", fmt.Sprintf("%s ps -a --filter %s --no-trunc", cliName, shellSingleQuote("name=^"+name+"$"))},
		{"logs", fmt.Sprintf("%s logs --tail 80 %s 2>&1", cliName, shellSingleQuote(name))},
		{"inspect", fmt.Sprintf("%s inspect %s 2>&1", cliName, shellSingleQuote(name))},
		{"runtime info", fmt.Sprintf("%s info 2>&1 | sed -n '1,120p'", cliName)},
		{"podman journal", "journalctl -u podman -n 80 --no-pager 2>/dev/null"},
	}
	var parts []string
	for _, command := range commands {
		output, err := p.sshClient.Execute(command.cmd)
		if trimmed := strings.TrimSpace(output); trimmed != "" {
			parts = append(parts, fmt.Sprintf("[%s]\n%s", command.label, trimmed))
		}
		if err != nil {
			parts = append(parts, fmt.Sprintf("[%s error]\n%v", command.label, err))
		}
	}
	return strings.Join(parts, "\n\n")
}

// ensureContainerNetworkRouting 确保宿主机上的iptables路由规则存在
func (p *PodmanProvider) ensureContainerNetworkRouting() {
	rules := []string{
		fmt.Sprintf("iptables -t nat -C POSTROUTING -s %s ! -d %s -j MASQUERADE 2>/dev/null || iptables -t nat -A POSTROUTING -s %s ! -d %s -j MASQUERADE", ipv4Subnet, ipv4Subnet, ipv4Subnet, ipv4Subnet),
		fmt.Sprintf("iptables -C FORWARD -s %s -j ACCEPT 2>/dev/null || iptables -A FORWARD -s %s -j ACCEPT", ipv4Subnet, ipv4Subnet),
		fmt.Sprintf("iptables -C FORWARD -d %s -j ACCEPT 2>/dev/null || iptables -A FORWARD -d %s -j ACCEPT", ipv4Subnet, ipv4Subnet),
	}
	for _, rule := range rules {
		if _, err := p.sshClient.Execute(rule); err != nil {
			global.APP_LOG.Warn("iptables路由规则设置失败（非致命）",
				zap.String("subnet", ipv4Subnet),
				zap.Error(err))
		}
	}
}
