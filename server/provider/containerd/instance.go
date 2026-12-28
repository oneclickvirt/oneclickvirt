package containerd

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
func (c *ContainerdProvider) sshListInstances(ctx context.Context) ([]provider.Instance, error) {
	output, err := c.sshClient.ExecuteWithLogging(cliName+" ps -a --format 'table {{.Names}}\\t{{.Status}}\\t{{.Image}}\\t{{.ID}}\\t{{.CreatedAt}}'", "CONTAINERD_LIST")
	if err != nil {
		return nil, err
	}

	lines := strings.Split(strings.TrimSpace(output), "\n")
	if len(lines) <= 1 {
		return []provider.Instance{}, nil
	}

	var instances []provider.Instance
	for _, line := range lines[1:] {
		fields := strings.Fields(line)
		if len(fields) < 4 {
			continue
		}
		if provider.IsRuntimeInfrastructureContainer(fields[0]) {
			continue
		}

		status := "unknown"
		statusField := strings.ToLower(fields[1])
		if strings.Contains(statusField, "up") {
			status = "running"
		} else if strings.Contains(statusField, "exited") {
			status = "stopped"
		}

		instance := provider.Instance{
			ID:     fields[3],
			Name:   fields[0],
			Status: status,
			Image:  fields[2],
		}
		instances = append(instances, instance)
	}

	c.enrichInstancesWithNetworkInfo(&instances)

	global.APP_LOG.Info("获取Containerd容器实例列表成功", zap.Int("count", len(instances)))
	return instances, nil
}

// enrichInstancesWithNetworkInfo 补充获取实例的网络信息
func (c *ContainerdProvider) enrichInstancesWithNetworkInfo(instances *[]provider.Instance) {
	for idx := range *instances {
		instance := &(*instances)[idx]
		if instance.Status != "running" {
			continue
		}

		cmd := fmt.Sprintf("%s inspect %s --format '{{range $net, $config := .NetworkSettings.Networks}}{{$config.IPAddress}}{{end}}'", cliName, shellSingleQuote(instance.Name))
		output, err := c.sshClient.Execute(cmd)
		if err == nil {
			ipAddress := utils.CleanCommandOutput(output)
			if ipAddress != "" && ipAddress != "<no value>" {
				instance.PrivateIP = ipAddress
				instance.IP = ipAddress
			}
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
		vethOutput, err := c.sshClient.Execute(vethCmd)
		if err == nil {
			vethInterface, parseErr := utils.ParseFirstNetworkInterfaceOutput(vethOutput)
			if parseErr == nil {
				if instance.Metadata == nil {
					instance.Metadata = make(map[string]string)
				}
				instance.Metadata["network_interface"] = vethInterface
			}
		}

		if instance.PrivateIP == "" {
			fallbackCmd := fmt.Sprintf("%s inspect %s --format '{{.NetworkSettings.IPAddress}}'", cliName, shellSingleQuote(instance.Name))
			fallbackOutput, fallbackErr := c.sshClient.Execute(fallbackCmd)
			if fallbackErr == nil {
				ipAddress, parseErr := utils.ParseFirstIPv4AddressOutput(fallbackOutput)
				if parseErr == nil {
					instance.PrivateIP = ipAddress
					instance.IP = ipAddress
				}
			}
		}

		checkIPv6Cmd := fmt.Sprintf("%s inspect %s --format '{{range $net, $config := .NetworkSettings.Networks}}{{$net}}{{println}}{{end}}'", cliName, shellSingleQuote(instance.Name))
		networksOutput, err := c.sshClient.Execute(checkIPv6Cmd)
		if err == nil && strings.Contains(networksOutput, ipv6Network) {
			cmd = fmt.Sprintf("%s inspect %s --format '{{range $net, $config := .NetworkSettings.Networks}}{{if $config.GlobalIPv6Address}}{{$config.GlobalIPv6Address}}{{end}}{{end}}'", cliName, shellSingleQuote(instance.Name))
			output, err = c.sshClient.Execute(cmd)
			if err == nil {
				ipv6Address, parseErr := utils.ParseFirstIPv6AddressOutput(output)
				if parseErr == nil {
					instance.IPv6Address = ipv6Address
				}
			}
		}
	}
}

// sshCreateInstance 创建实例
func (c *ContainerdProvider) sshCreateInstance(ctx context.Context, config provider.InstanceConfig) error {
	return c.sshCreateInstanceWithProgress(ctx, config, nil)
}

// sshCreateInstanceWithProgress 创建实例并报告进度
func (c *ContainerdProvider) sshCreateInstanceWithProgress(ctx context.Context, config provider.InstanceConfig, progressCallback provider.ProgressCallback) error {
	if ctx == nil {
		ctx = context.Background()
	}
	if config.CopyMode && config.CopySourceName == config.Name {
		return fmt.Errorf("复制源与目标不能相同")
	}
	if err := utils.RequireRuntimeContainerAbsent(ctx, c.sshClient, cliName, config.Name); err != nil {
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
		global.APP_LOG.Debug("Containerd实例创建进度",
			zap.String("instance", config.Name),
			zap.Int("percentage", percentage),
			zap.String("message", message))
	}

	updateProgress(10, "开始创建Containerd实例...")

	// 预检：确保 Containerd CLI 可用，避免后续命令以 127 失败且错误不明确
	if _, err := utils.ExecuteShellCommandContext(ctx, c.sshClient, fmt.Sprintf("command -v %s >/dev/null 2>&1", cliName)); err != nil {
		return fmt.Errorf("%s 命令不可用，请确认 provider 节点已安装并在 PATH 中: %w", cliName, err)
	}

	// 确保SSH脚本文件可用（非致命错误，SSH脚本仅用于后续密码配置）
	updateProgress(15, "确保SSH脚本可用...")
	if err := c.ensureSSHScriptsAvailable(c.config.Country); err != nil {
		global.APP_LOG.Warn("确保SSH脚本可用失败，但继续创建实例",
			zap.String("name", utils.TruncateString(config.Name, 32)),
			zap.Error(err))
	}

	updateProgress(20, "处理Containerd镜像...")
	// Provider image 列表可能已经返回 oneclickvirt_ 前缀，避免二次加前缀。
	imageNameWithPrefix := containerdManagedImageName(config.Image)
	// 标记是否使用了 registry 回退拉取（原始镜像无持久进程，需附加 keep-alive 命令）
	registryFallback := false

	if config.CopyMode && config.CopySourceName != "" {
		if !utils.IsValidContainerRuntimeName(config.CopySourceName) {
			return fmt.Errorf("源容器名称格式无效: %s", config.CopySourceName)
		}
		updateProgress(25, "从源容器创建临时镜像...")
		if _, err := utils.ExecuteShellCommandContext(ctx, c.sshClient, fmt.Sprintf("%s inspect %s >/dev/null 2>&1", cliName, shellSingleQuote(config.CopySourceName))); err != nil {
			return fmt.Errorf("源容器 %s 不存在或不可访问: %w", config.CopySourceName, err)
		}
		copyImageName := strings.ReplaceAll(createOwner, "-", "") + "_oneclickvirt_copy_" + strings.ToLower(strings.NewReplacer("_", "-", ".", "-", "/", "-").Replace(config.Name))
		commitCmd := fmt.Sprintf("%s commit %s %s", cliName, shellSingleQuote(config.CopySourceName), shellSingleQuote(copyImageName))
		defer func() {
			if err := utils.RemoveUnusedRuntimeImage(c.sshClient, cliName, copyImageName); err != nil {
				global.APP_LOG.Debug("复制镜像清理未完成，保留供使用或排障", zap.String("image", copyImageName), zap.Error(err))
			}
		}()
		if out, err := utils.ExecuteShellCommandTimeoutContext(ctx, c.sshClient, commitCmd, 10*time.Minute); err != nil {
			return fmt.Errorf("从源容器创建临时镜像失败: %w; output: %s", err, utils.TruncateString(out, 300))
		}
		imageNameWithPrefix = copyImageName
	} else {
		imageExistsResult := c.imageExists(imageNameWithPrefix)
		if !imageExistsResult {
			imageImportTimeout := utils.ResolveImageLifecycleTimeout(
				config.ImageImportTimeoutSeconds,
				utils.DefaultImageLifecycleTimeouts("containerd", config.InstanceType).ImageImport,
			)
			imageImportDeadline := time.Now().Add(imageImportTimeout)
			if config.ImageURL != "" {
				imageURL := config.ImageURL
				imageName := config.Image
				useCDN := config.UseCDN
				_, sfErr, _ := c.imageImportGroup.Do(imageNameWithPrefix, func() (interface{}, error) {
					if c.imageExists(imageNameWithPrefix) {
						return nil, nil
					}

					updateProgress(30, "下载镜像到远程服务器...")
					remaining, err := utils.RemainingImageLifecycleTimeout(imageImportDeadline, "Containerd镜像导入")
					if err != nil {
						return nil, err
					}
					remotePath, err := c.downloadImageToRemoteWithTimeout(imageURL, imageName, c.config.Country, c.config.Architecture, useCDN, remaining)
					if err != nil {
						return nil, fmt.Errorf("下载镜像失败: %w", err)
					}

					updateProgress(50, "加载镜像到Containerd...")
					remaining, err = utils.RemainingImageLifecycleTimeout(imageImportDeadline, "Containerd镜像导入")
					if err != nil {
						return nil, err
					}
					if err := c.loadImageToContainerd(remotePath, imageNameWithPrefix, remaining); err != nil {
						global.APP_LOG.Warn("Containerd镜像加载失败，尝试重新下载",
							zap.String("image", utils.TruncateString(imageNameWithPrefix, 64)),
							zap.Error(err))

						c.cleanupRemoteImage(imageName, imageURL, c.config.Architecture)
						c.cleanupContainerdImage(imageNameWithPrefix)

						updateProgress(40, "重新下载镜像...")
						remaining, err = utils.RemainingImageLifecycleTimeout(imageImportDeadline, "Containerd镜像导入")
						if err != nil {
							return nil, err
						}
						remotePath, err = c.downloadImageToRemoteWithTimeout(imageURL, imageName, c.config.Country, c.config.Architecture, useCDN, remaining)
						if err != nil {
							return nil, fmt.Errorf("重新下载镜像失败: %w", err)
						}

						updateProgress(55, "重新加载镜像到Containerd...")
						remaining, err = utils.RemainingImageLifecycleTimeout(imageImportDeadline, "Containerd镜像导入")
						if err != nil {
							return nil, err
						}
						if err := c.loadImageToContainerd(remotePath, imageNameWithPrefix, remaining); err != nil {
							return nil, fmt.Errorf("重新加载镜像失败: %w", err)
						}
					}

					updateProgress(60, "清理临时文件...")
					c.cleanupRemoteImage(imageName, imageURL, c.config.Architecture)
					return nil, nil
				})
				if sfErr != nil {
					return sfErr
				}
			} else {
				// 镜像不存在且没有下载URL，尝试从 registry 拉取原始镜像并打标
				updateProgress(25, "从 registry 拉取原始镜像作为回退...")
				global.APP_LOG.Info("Containerd镜像不存在且无下载URL，尝试从 registry 拉取原始镜像",
					zap.String("rawImage", utils.TruncateString(config.Image, 64)),
					zap.String("targetImage", utils.TruncateString(imageNameWithPrefix, 64)))

				pullTimeout, err := utils.RemainingImageLifecycleTimeout(imageImportDeadline, "Containerd镜像导入")
				if err != nil {
					return err
				}
				pullErr := c.sshPullImageWithTimeout(ctx, config.Image, pullTimeout)
				if pullErr != nil {
					global.APP_LOG.Error("从 registry 拉取镜像也失败",
						zap.String("rawImage", utils.TruncateString(config.Image, 64)),
						zap.Error(pullErr))
					return fmt.Errorf("镜像 %s 不存在，且没有提供下载URL；从 registry 拉取也失败: %w", imageNameWithPrefix, pullErr)
				}

				tagCmd := fmt.Sprintf("%s tag %s %s", cliName, shellSingleQuote(config.Image), shellSingleQuote(containerdRuntimeImageRef(imageNameWithPrefix)))
				if out, tagErr := utils.ExecuteShellCommandContext(ctx, c.sshClient, tagCmd); tagErr != nil {
					global.APP_LOG.Error("Containerd镜像打标失败",
						zap.String("rawImage", utils.TruncateString(config.Image, 64)),
						zap.String("targetImage", utils.TruncateString(imageNameWithPrefix, 64)),
						zap.String("output", utils.TruncateString(out, 500)),
						zap.Error(tagErr))
					return fmt.Errorf("registry镜像打标失败: %w; output: %s", tagErr, out)
				}
				labelCommand := fmt.Sprintf("ctr images label %s %s", shellSingleQuote(containerdRuntimeImageRef(imageNameWithPrefix)), shellSingleQuote(containerdRegistryFallbackLabel+"=true"))
				if _, labelErr := utils.ExecuteShellCommandContext(ctx, c.sshClient, labelCommand); labelErr != nil {
					return fmt.Errorf("记录 registry 回退镜像属性失败: %w", labelErr)
				}
				registryFallback = true
				updateProgress(55, "原始镜像拉取并打标完成")
			}
		} else {
			updateProgress(60, "Containerd镜像已存在，跳过下载...")
		}
	}

	if err := c.ensureContainerdRuntimeImageRef(imageNameWithPrefix); err != nil {
		return fmt.Errorf("当前 Containerd 镜像运行引用不可用: %w", err)
	}
	if !registryFallback {
		inspectCmd := fmt.Sprintf("%s image inspect --mode=native %s", cliName, shellSingleQuote(containerdRuntimeImageRef(imageNameWithPrefix)))
		imageConfig, inspectErr := utils.ExecuteShellCommandContext(ctx, c.sshClient, inspectCmd)
		if inspectErr != nil {
			return fmt.Errorf("读取缓存镜像启动配置失败: %w", inspectErr)
		}
		needsKeepAlive, parseErr := containerdCachedImageNeedsKeepAlive(imageConfig)
		if parseErr != nil {
			return parseErr
		}
		registryFallback = needsKeepAlive
	}

	updateProgress(72, "构建nerdctl run命令...")
	cmd := fmt.Sprintf("%s run -d --restart always --name %s", cliName, shellSingleQuote(config.Name))
	cmd += " --label " + shellSingleQuote("oneclickvirt.create-token="+createOwner)

	networkType := c.config.NetworkType
	if config.Metadata != nil {
		if metaNetworkType, ok := config.Metadata["network_type"]; ok {
			networkType = metaNetworkType
		}
	}

	staticIPv6 := ""
	if config.Metadata != nil {
		staticIPv6 = strings.TrimSpace(config.Metadata["static_ipv6"])
	}
	// Routed IPv6 allocations are isolated per tunnel. Do not fall back to the
	// shared legacy CNI network when the routed network cannot be prepared.
	networkSelection, routedPresent, err := c.routedNetworkSelection(config, networkType)
	if !routedPresent {
		networkSelection, err = c.resolveContainerdNetwork(networkType, staticIPv6)
	}
	if err != nil {
		return err
	}
	if networkSelection.StaticIPv6 != "" && !networkSelection.RoutedVeth {
		if err := c.ensureStaticIPv6Capability(ctx); err != nil {
			return err
		}
	}
	cmd = appendContainerdNetworkOptions(cmd, networkSelection)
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
	if config.Disk != "" && config.Disk != "0" {
		supportsDiskLimit, storageDriver, err := c.checkStorageDriver()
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
			cmd += fmt.Sprintf(" --storage-opt size=%s", finalDiskSize)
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
	lxcfsAvailable, lxcfsVolumes, lxcfsReason, err := c.checkLXCFS()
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
	// Containerd(nerdctl)仅需基本能力，不需要NET_ADMIN/NET_RAW
	cmd += " --cap-add=MKNOD"

	for key, value := range config.Env {
		cmd += fmt.Sprintf(" -e %s", shellSingleQuote(key+"="+value))
	}

	// --pull=never: 确保使用本地已加载的镜像，不尝试远程拉取
	runImageRef := containerdRuntimeImageRef(imageNameWithPrefix)
	cmd += fmt.Sprintf(" --pull=never %s", shellSingleQuote(runImageRef))
	global.APP_LOG.Debug("Containerd使用本地镜像引用创建容器",
		zap.String("name", utils.TruncateString(config.Name, 32)),
		zap.String("image", utils.TruncateString(imageNameWithPrefix, 64)),
		zap.String("runImageRef", utils.TruncateString(runImageRef, 80)))

	// 若使用 registry 回退拉取的原始镜像（无持久进程），追加 keep-alive 命令
	if registryFallback {
		cmd += " sh -c " + shellSingleQuote(containerdRegistryFallbackCommand)
		global.APP_LOG.Debug("使用 registry 回退镜像，附加 keep-alive 命令",
			zap.String("name", utils.TruncateString(config.Name, 32)))
	}

	updateProgress(95, "执行Containerd创建命令...")
	global.APP_LOG.Debug("开始执行Containerd创建命令",
		zap.String("name", utils.TruncateString(config.Name, 32)))

	instanceInitDeadline := time.Now().Add(utils.ResolveImageLifecycleTimeout(
		config.InstanceInitTimeoutSeconds,
		utils.DefaultImageLifecycleTimeouts("containerd", config.InstanceType).InstanceInit,
	))
	runInstanceInit := func(command string) (string, error) {
		return utils.ExecuteShellCommandWithLifecycleDeadline(ctx, c.sshClient, command, instanceInitDeadline, "Containerd实例创建")
	}
	effectiveCmd := cmd
	output, err := runInstanceInit(effectiveCmd)
	if ctx.Err() != nil {
		return ctx.Err()
	}
	if err != nil && gpuOptStr != "" {
		global.APP_LOG.Warn("Containerd GPU参数创建失败，自动回退为无GPU创建",
			zap.String("name", utils.TruncateString(config.Name, 32)),
			zap.String("output", utils.TruncateString(output, 300)),
			zap.Error(err))
		if cleanupErr := utils.RemoveOwnedRuntimeContainer(ctx, c.sshClient, cliName, config.Name, createOwner); cleanupErr != nil {
			return fmt.Errorf("创建回退前清理失败: %w", cleanupErr)
		}
		effectiveCmd = strings.Replace(cmd, gpuOptStr, "", 1)
		output, err = runInstanceInit(effectiveCmd)
	}
	if ctx.Err() != nil {
		return ctx.Err()
	}
	if err != nil {
		// nerdctl can create the container before a post-create validation
		// fails. Remove only this attempt's verified container before diagnostics.
		if cleanupErr := c.cleanupFailedCreateContainer(ctx, config.Name, createOwner); cleanupErr != nil {
			return fmt.Errorf("create failed: %w; cleanup: %v", err, cleanupErr)
		}
		diagnostics := c.collectCreateDiagnostics(config.Name)
		global.APP_LOG.Error("Containerd创建容器失败",
			zap.String("name", utils.TruncateString(config.Name, 32)),
			zap.String("output", utils.TruncateString(output, 2000)),
			zap.String("diagnostics", utils.TruncateString(diagnostics, 4000)),
			zap.Error(err))
		details := []string{}
		if strings.TrimSpace(output) != "" {
			details = append(details, "output: "+utils.TruncateString(strings.TrimSpace(output), 8000))
		}
		if strings.TrimSpace(diagnostics) != "" {
			details = append(details, "diagnostics: "+utils.TruncateString(strings.TrimSpace(diagnostics), 8000))
		}
		if len(details) == 0 {
			details = append(details, "diagnostics: containerd命令无stdout/stderr，且未采集到容器日志；请检查节点nerdctl/containerd运行状态与journalctl日志")
		}
		return fmt.Errorf("failed to create container: %w; %s", err, strings.Join(details, "; "))
	}
	if err := c.connectContainerdAdditionalNetworks(config.Name, networkSelection, ctx); err != nil {
		if cleanupErr := utils.RemoveOwnedRuntimeContainer(ctx, c.sshClient, cliName, config.Name, createOwner); cleanupErr != nil {
			return fmt.Errorf("%w; cleanup: %v", err, cleanupErr)
		}
		return err
	}

	updateProgress(96, "等待容器完全启动...")
	if err := c.ensureContainerRunning(ctx, config.Name, config.GuestBootTimeoutSeconds); err != nil {
		return fmt.Errorf("新建容器未就绪: %w", err)
	}

	c.ensureContainerNetworkRouting()

	updateProgress(97, "配置SSH密码...")
	if err := c.configureInstanceSSHPassword(ctx, config); err != nil {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		return fmt.Errorf("配置SSH密码失败，实例保留以供排障: %w", err)
	}

	updateProgress(97, "获取实例内网IP...")
	if privateIP, err := c.getContainerPrivateIP(config.Name); err == nil && privateIP != "" {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		var instance providerModel.Instance
		if err := global.GetDB().Where("name = ? AND provider_id = ?", config.Name, c.config.ID).First(&instance).Error; err == nil {
			global.GetDB().Model(&instance).Update("private_ip", privateIP)
		}
	}

	if ctx.Err() != nil {
		return ctx.Err()
	}
	updateProgress(98, "初始化流量监控...")
	if err := c.initializePmacctMonitoring(ctx, config); err != nil {
		global.APP_LOG.Warn("初始化流量监控失败", zap.Error(err))
	}

	if ctx.Err() != nil {
		return ctx.Err()
	}
	updateProgress(100, "Containerd实例创建完成")
	global.APP_LOG.Info("Containerd容器实例创建成功", zap.String("name", utils.TruncateString(config.Name, 32)))
	return nil
}

// cleanupFailedCreateContainer preserves resources from all other attempts.
func (c *ContainerdProvider) cleanupFailedCreateContainer(ctx context.Context, name, owner string) error {
	if !utils.IsValidContainerRuntimeName(name) {
		return fmt.Errorf("invalid container name")
	}
	return utils.RemoveOwnedRuntimeContainer(ctx, c.sshClient, cliName, name, owner)
}

func appendContainerdNetworkOptions(command string, selection utils.ContainerNetworkSelection) string {
	if selection.Network != "" {
		command += fmt.Sprintf(" --network=%s", shellSingleQuote(selection.Network))
	}
	if selection.StaticIPv6 != "" && !selection.RoutedVeth && (selection.IPv6Network == "" || selection.IPv6Network == selection.Network) {
		command += fmt.Sprintf(" --ip6=%s", shellSingleQuote(selection.StaticIPv6))
	}
	return command
}

func (c *ContainerdProvider) connectContainerdAdditionalNetworks(name string, selection utils.ContainerNetworkSelection, contexts ...context.Context) error {
	ctx := context.Background()
	if len(contexts) > 0 && contexts[0] != nil {
		ctx = contexts[0]
	}
	if selection.RoutedVeth {
		command, err := provider.RoutedIPv6VethAttachCommand(cliName, name, selection)
		if err != nil {
			return fmt.Errorf("构造隧道路由IPv6 veth命令失败: %w", err)
		}
		output, execErr := utils.ExecuteShellCommandContext(ctx, c.sshClient, command)
		if execErr == nil {
			return nil
		}
		if ctx.Err() != nil {
			return ctx.Err()
		}
		diagnostics := c.collectCreateDiagnostics(name)
		return fmt.Errorf("附加隧道路由IPv6 veth失败，保留容器供排障: %w; output: %s; diagnostics: %s",
			execErr, utils.TruncateString(strings.TrimSpace(output), 4000), utils.TruncateString(strings.TrimSpace(diagnostics), 6000))
	}
	for _, network := range selection.AdditionalNetworks {
		if strings.TrimSpace(network) == "" {
			continue
		}
		command := fmt.Sprintf("%s network connect", cliName)
		if network == selection.IPv6Network && selection.StaticIPv6 != "" {
			command += fmt.Sprintf(" --ip6=%s", shellSingleQuote(selection.StaticIPv6))
		}
		command += fmt.Sprintf(" %s %s", shellSingleQuote(network), shellSingleQuote(name))
		output, err := utils.ExecuteShellCommandContext(ctx, c.sshClient, command)
		if err == nil {
			continue
		}
		if ctx.Err() != nil {
			return ctx.Err()
		}
		diagnostics := c.collectCreateDiagnostics(name)
		return fmt.Errorf("附加隧道路由IPv6网络失败，保留容器供排障: %w; output: %s; diagnostics: %s",
			err, utils.TruncateString(strings.TrimSpace(output), 4000), utils.TruncateString(strings.TrimSpace(diagnostics), 6000))
	}
	return nil
}

func containerdManagedImageName(image string) string {
	image = strings.TrimSpace(image)
	if strings.HasPrefix(image, "oneclickvirt_") || strings.Contains(image, "/oneclickvirt_") {
		return image
	}
	return "oneclickvirt_" + image
}

func (c *ContainerdProvider) collectCreateDiagnostics(name string) string {
	commands := []struct {
		label string
		cmd   string
	}{
		{"runtime", fmt.Sprintf("%s version 2>&1; echo '---'; %s info 2>&1; echo '---'; %s network ls 2>&1; echo '---'; %s images --no-trunc 2>&1 | head -80", cliName, cliName, cliName, cliName)},
		{"containers", fmt.Sprintf("%s ps -a --filter %s --no-trunc", cliName, containerNameFilter(name))},
		{"logs", fmt.Sprintf("%s logs --tail 80 %s 2>&1", cliName, shellSingleQuote(name))},
		{"inspect", fmt.Sprintf("%s inspect %s 2>&1", cliName, shellSingleQuote(name))},
		{"containerd journal", "journalctl -u containerd -n 80 --no-pager 2>/dev/null"},
	}
	var parts []string
	for _, command := range commands {
		output, err := c.sshClient.Execute(command.cmd)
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
func (c *ContainerdProvider) ensureContainerNetworkRouting() {
	rules := []string{
		fmt.Sprintf("iptables -t nat -C POSTROUTING -s %s ! -d %s -j MASQUERADE 2>/dev/null || iptables -t nat -A POSTROUTING -s %s ! -d %s -j MASQUERADE", ipv4Subnet, ipv4Subnet, ipv4Subnet, ipv4Subnet),
		fmt.Sprintf("iptables -C FORWARD -s %s -j ACCEPT 2>/dev/null || iptables -A FORWARD -s %s -j ACCEPT", ipv4Subnet, ipv4Subnet),
		fmt.Sprintf("iptables -C FORWARD -d %s -j ACCEPT 2>/dev/null || iptables -A FORWARD -d %s -j ACCEPT", ipv4Subnet, ipv4Subnet),
	}
	for _, rule := range rules {
		if _, err := c.sshClient.Execute(rule); err != nil {
			global.APP_LOG.Warn("iptables路由规则设置失败（非致命）",
				zap.String("subnet", ipv4Subnet),
				zap.Error(err))
		}
	}
}
