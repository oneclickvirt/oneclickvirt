package proxmox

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

	"go.uber.org/zap"
)

func (p *ProxmoxProvider) createVM(ctx context.Context, vmid int, config provider.InstanceConfig, updateProgress func(int, string)) error {
	updateProgress(10, "准备虚拟机系统镜像...")

	// 获取系统镜像 - 从数据库驱动
	systemConfig := &provider.InstanceConfig{
		Image:                      config.Image,
		InstanceType:               config.InstanceType,
		ImageURL:                   config.ImageURL,
		UseCDN:                     config.UseCDN,
		ImageImportTimeoutSeconds:  config.ImageImportTimeoutSeconds,
		InstanceInitTimeoutSeconds: config.InstanceInitTimeoutSeconds,
		GuestBootTimeoutSeconds:    config.GuestBootTimeoutSeconds,
	}

	err := p.queryAndSetSystemImage(ctx, systemConfig)
	if err != nil {
		return fmt.Errorf("获取系统镜像失败: %v", err)
	}
	config.ImageImportTimeoutSeconds = systemConfig.ImageImportTimeoutSeconds
	config.InstanceInitTimeoutSeconds = systemConfig.InstanceInitTimeoutSeconds
	config.GuestBootTimeoutSeconds = systemConfig.GuestBootTimeoutSeconds
	if isProxmoxInstallerImageURL(systemConfig.ImageURL) {
		return p.createInstallerVM(ctx, vmid, config, systemConfig.ImageURL, systemConfig.UseCDN, updateProgress)
	}

	// 生成本地镜像文件路径
	fileName := p.generateRemoteFileName(config.Image, systemConfig.ImageURL, p.config.Architecture)
	localImagePath := fmt.Sprintf("/root/qcow/%s", fileName)
	imageImportDeadline := time.Now().Add(proxmoxImageImportTimeout(config, systemConfig.ImageURL))

	// 检查镜像是否已存在，不存在则下载（用 singleflight 防止并发重复下载）
	checkCmd2 := fmt.Sprintf("[ -f %s ] && echo 'exists' || echo 'missing'", shellSingleQuote(localImagePath))
	output2, err := p.sshClient.Execute(checkCmd2)
	if err != nil {
		return fmt.Errorf("检查镜像文件失败: %v", err)
	}

	if strings.TrimSpace(output2) == "missing" {
		_, sfErr, _ := p.imageImportGroup.Do(localImagePath, func() (interface{}, error) {
			// 等待期间可能已由并发协程下载完毕，再次检查
			checkAgain, _ := p.sshClient.Execute(checkCmd2)
			if strings.TrimSpace(checkAgain) == "exists" {
				return nil, nil
			}

			updateProgress(20, "下载系统镜像...")
			// 创建qcow目录
			_, err = p.sshClient.Execute("mkdir -p /root/qcow")
			if err != nil {
				return nil, fmt.Errorf("创建qcow目录失败: %v", err)
			}

			// 确定下载URL（支持CDN）
			downloadURL := p.getDownloadURL(systemConfig.ImageURL, config.UseCDN)
			global.APP_LOG.Debug("下载虚拟机镜像",
				zap.String("downloadURL", utils.TruncateString(downloadURL, 100)),
				zap.Bool("useCDN", config.UseCDN))

			// 下载镜像文件（先下载到临时文件，再 mv，避免并发写冲突）
			tmpPath := localImagePath + ".tmp"
			downloadTimeout, timeoutErr := remainingLifecycleTimeout(imageImportDeadline, "PVE虚拟机镜像导入阶段")
			if timeoutErr != nil {
				return nil, timeoutErr
			}
			output, err := p.downloadRemoteFileWithFallback(downloadURL, systemConfig.ImageURL, tmpPath, localImagePath, downloadTimeout)
			if err != nil {
				p.sshClient.Execute(fmt.Sprintf("rm -f %s", shellSingleQuote(tmpPath)))
				return nil, fmt.Errorf("下载镜像失败: %s: %w", utils.TruncateString(output, 300), err)
			}
			global.APP_LOG.Debug("虚拟机镜像下载完成",
				zap.String("image_path", localImagePath),
				zap.String("url", systemConfig.ImageURL))
			return nil, nil
		})
		if sfErr != nil {
			return sfErr
		}
	}

	updateProgress(30, "获取系统架构和KVM支持...")

	// 检测系统架构（参考脚本 get_system_arch）
	archCmd := "uname -m"
	archOutput, err := p.sshClient.Execute(archCmd)
	if err != nil {
		return fmt.Errorf("获取系统架构失败: %v", err)
	}
	systemArch := strings.TrimSpace(archOutput)

	// 检测KVM支持（参考脚本 check_kvm_support）
	kvmFlag := "--kvm 1"
	cpuType := "host"
	kvmCheckCmd := "[ -e /dev/kvm ] && [ -r /dev/kvm ] && [ -w /dev/kvm ] && echo 'kvm_available' || echo 'kvm_unavailable'"
	kvmOutput, _ := p.sshClient.Execute(kvmCheckCmd)
	if strings.TrimSpace(kvmOutput) != "kvm_available" {
		// 如果KVM不可用，使用软件模拟
		kvmFlag = "--kvm 0"
		p.kvmUnavailable = true // 标记KVM不可用，后续等待时间将翻倍
		switch systemArch {
		case "aarch64", "armv7l", "armv8", "armv8l":
			cpuType = "max"
		case "i386", "i686", "x86":
			cpuType = "qemu32"
		default:
			cpuType = "qemu64"
		}
		global.APP_LOG.Warn("KVM不可用，使用软件模拟", zap.String("cpu_type", cpuType))
	}

	// 将KVM可用性状态持久化到数据库（每次创建VM时更新，确保状态准确）
	kvmAvailable := !p.kvmUnavailable
	if err := global.GetDB().Model(&providerModel.Provider{}).Where("id = ?", p.config.ID).Update("pve_kvm_available", &kvmAvailable).Error; err != nil {
		global.APP_LOG.Warn("更新KVM可用性状态失败", zap.Error(err))
	}

	updateProgress(40, "创建虚拟机基础配置...")

	// 转换参数格式以适配Proxmox VE命令要求
	cpuFormatted := convertCPUFormat(config.CPU)
	memoryFormatted := convertMemoryFormat(config.Memory)
	diskFormatted := convertDiskFormat(config.Disk)

	global.APP_LOG.Debug("转换虚拟机参数格式",
		zap.String("原始CPU", config.CPU), zap.String("转换后CPU", cpuFormatted),
		zap.String("原始Memory", config.Memory), zap.String("转换后Memory", memoryFormatted),
		zap.String("原始Disk", config.Disk), zap.String("转换后Disk", diskFormatted))

	// 获取存储盘配置 - 从数据库查询Provider记录
	var providerRecord providerModel.Provider
	if err := global.GetDB().Where("id = ?", p.config.ID).First(&providerRecord).Error; err != nil {
		global.APP_LOG.Warn("获取Provider记录失败，使用默认存储", zap.Error(err))
	}

	storage := providerRecord.StoragePool
	if storage == "" {
		storage = "local" // 默认存储
	}

	// 获取网络类型配置
	networkConfig := p.parseNetworkConfigFromInstanceConfig(config)
	if err := p.preflightIPv6Create(ctx, config, networkConfig.NetworkType); err != nil {
		return err
	}
	hasIPv6 := hasProxmoxIPv6(networkConfig.NetworkType)

	// 根据NetworkType选择第二个网络桥接
	// 仅在配置了IPv6时才添加第二个网络接口
	var net1Bridge string
	if proxmoxVMUsesIPv6SecondNIC(networkConfig.NetworkType) {
		ipv6Mode, err := p.resolveProxmoxIPv6ModeForConfig(ctx, config)
		if err != nil {
			if networkConfig.NetworkType == "ipv6_only" || requestedProxmoxIPv6(config) != "" {
				return fmt.Errorf("IPv6环境检查失败（ipv6_only模式要求IPv6环境）: %w", err)
			}
			global.APP_LOG.Warn("获取IPv6信息失败",
				zap.Error(err),
				zap.String("networkType", networkConfig.NetworkType))
		} else {
			net1Bridge = ipv6Mode.BridgeName
		}
		if net1Bridge != "" {
			global.APP_LOG.Debug("检测到IPv6环境，使用IPv6网桥",
				zap.String("bridge", net1Bridge),
				zap.Bool("useNATMapping", ipv6Mode != nil && ipv6Mode.UseNATMapping))
		} else {
			global.APP_LOG.Warn("未检测到可用IPv6网桥，将使用单网络接口",
				zap.String("networkType", networkConfig.NetworkType))
		}
	} else if hasIPv6 {
		global.APP_LOG.Debug("IPv6-only虚拟机将在最终网络配置阶段使用net0",
			zap.String("networkType", networkConfig.NetworkType))
	} else {
		// 纯IPv4模式，只使用NAT网桥
		net1Bridge = ""
		global.APP_LOG.Debug("使用IPv4-only配置，不创建IPv6接口",
			zap.String("networkType", networkConfig.NetworkType))
	}

	// 创建虚拟机
	var createCmd string
	// 根据 PVE 版本决定是否使用 fstrim_cloned_disks 参数
	agentParam := "1"
	if p.supportsCloneFstrim() {
		agentParam = "1,fstrim_cloned_disks=1"
	}

	// 构建网络配置字符串，包含 rate 参数
	net0Config := fmt.Sprintf("virtio,bridge=%s,firewall=0", p.getBridgeName("nat"))
	net0ConfigWithRate := net0Config
	useRateLimit := false

	if networkConfig.OutSpeed > 0 {
		// Proxmox rate 参数单位为 MB/s，配置中的 OutSpeed 单位为 Mbps，需要转换：MB/s = Mbps ÷ 8
		rateMBps := networkConfig.OutSpeed / 8
		if rateMBps < 1 {
			rateMBps = 1 // 最小1MB/s
		}
		net0ConfigWithRate = fmt.Sprintf("%s,rate=%d", net0Config, rateMBps)
		useRateLimit = true
	}

	if net1Bridge != "" {
		// 双网络接口模式（IPv6）
		if useRateLimit {
			createCmd = fmt.Sprintf(
				"qm create %d --onboot 1 --agent %s --scsihw virtio-scsi-single --serial0 socket --cores %s --sockets 1 --cpu %s --net0 %s --net1 %s --ostype l26 %s",
				vmid, shellSingleQuote(agentParam), shellSingleQuote(cpuFormatted), shellSingleQuote(cpuType), shellSingleQuote(net0ConfigWithRate), shellSingleQuote(fmt.Sprintf("virtio,bridge=%s,firewall=0", net1Bridge)), kvmFlag,
			)
		} else {
			createCmd = fmt.Sprintf(
				"qm create %d --onboot 1 --agent %s --scsihw virtio-scsi-single --serial0 socket --cores %s --sockets 1 --cpu %s --net0 %s --net1 %s --ostype l26 %s",
				vmid, shellSingleQuote(agentParam), shellSingleQuote(cpuFormatted), shellSingleQuote(cpuType), shellSingleQuote(net0Config), shellSingleQuote(fmt.Sprintf("virtio,bridge=%s,firewall=0", net1Bridge)), kvmFlag,
			)
		}
	} else {
		// 单网络接口模式（纯IPv4或IPv6环境缺失）
		if useRateLimit {
			createCmd = fmt.Sprintf(
				"qm create %d --onboot 1 --agent %s --scsihw virtio-scsi-single --serial0 socket --cores %s --sockets 1 --cpu %s --net0 %s --ostype l26 %s",
				vmid, shellSingleQuote(agentParam), shellSingleQuote(cpuFormatted), shellSingleQuote(cpuType), shellSingleQuote(net0ConfigWithRate), kvmFlag,
			)
		} else {
			createCmd = fmt.Sprintf(
				"qm create %d --onboot 1 --agent %s --scsihw virtio-scsi-single --serial0 socket --cores %s --sockets 1 --cpu %s --net0 %s --ostype l26 %s",
				vmid, shellSingleQuote(agentParam), shellSingleQuote(cpuFormatted), shellSingleQuote(cpuType), shellSingleQuote(net0Config), kvmFlag,
			)
		}
	}

	instanceInitDeadline := time.Now().Add(proxmoxInstanceInitTimeout(config))
	runInstanceInit := func(command string) (string, error) {
		remaining, timeoutErr := remainingLifecycleTimeout(instanceInitDeadline, "PVE虚拟机初始化")
		if timeoutErr != nil {
			return "", timeoutErr
		}
		return p.sshClient.ExecuteWithTimeout(command, remaining)
	}
	_, err = runInstanceInit(createCmd)
	if err != nil && useRateLimit {
		// 带rate参数创建失败，尝试不带rate重试
		global.APP_LOG.Warn("虚拟机创建（带rate）失败，尝试不带rate的创建",
			zap.Int("vmid", vmid),
			zap.Error(err))

		// 重新构建不带rate的命令
		if net1Bridge != "" {
			createCmd = fmt.Sprintf(
				"qm create %d --onboot 1 --agent %s --scsihw virtio-scsi-single --serial0 socket --cores %s --sockets 1 --cpu %s --net0 %s --net1 %s --ostype l26 %s",
				vmid, shellSingleQuote(agentParam), shellSingleQuote(cpuFormatted), shellSingleQuote(cpuType), shellSingleQuote(net0Config), shellSingleQuote(fmt.Sprintf("virtio,bridge=%s,firewall=0", net1Bridge)), kvmFlag,
			)
		} else {
			createCmd = fmt.Sprintf(
				"qm create %d --onboot 1 --agent %s --scsihw virtio-scsi-single --serial0 socket --cores %s --sockets 1 --cpu %s --net0 %s --ostype l26 %s",
				vmid, shellSingleQuote(agentParam), shellSingleQuote(cpuFormatted), shellSingleQuote(cpuType), shellSingleQuote(net0Config), kvmFlag,
			)
		}
		_, err = runInstanceInit(createCmd)
	}

	if err != nil {
		return fmt.Errorf("创建虚拟机失败: %v", err)
	}

	updateProgress(50, "导入系统镜像到虚拟机...")

	// 导入磁盘镜像（参考脚本）
	var importCmd string
	if systemArch == "aarch64" || systemArch == "armv7l" || systemArch == "armv8" || systemArch == "armv8l" {
		// ARM架构需要设置BIOS
		_, err = p.sshClient.Execute(fmt.Sprintf("qm set %d --bios ovmf", vmid))
		if err != nil {
			return fmt.Errorf("设置ARM BIOS失败: %v", err)
		}
		importCmd = fmt.Sprintf("qm importdisk %d %s %s", vmid, shellSingleQuote(localImagePath), shellSingleQuote(storage))
	} else {
		// x86/x64架构
		importCmd = fmt.Sprintf("qm importdisk %d %s %s", vmid, shellSingleQuote(localImagePath), shellSingleQuote(storage))
	}

	importTimeout, timeoutErr := remainingLifecycleTimeout(imageImportDeadline, "PVE虚拟机镜像导入阶段")
	if timeoutErr != nil {
		return timeoutErr
	}
	_, err = p.sshClient.ExecuteWithTimeout(importCmd, importTimeout)
	if err != nil {
		return fmt.Errorf("导入磁盘镜像失败: %v", err)
	}

	updateProgress(60, "配置虚拟机磁盘...")

	// 等待导入完成
	time.Sleep(p.waitScale(3 * time.Second))

	// 查找导入的磁盘文件（参考脚本逻辑）
	findDiskCmd := fmt.Sprintf("pvesm list %s | awk -v vmid=\"%d\" '$5 == vmid && $1 ~ /\\.raw$/ {print $1}' | tail -n 1", shellSingleQuote(storage), vmid)
	diskOutput, err := p.sshClient.Execute(findDiskCmd)
	if err != nil {
		return fmt.Errorf("查找导入磁盘失败: %v", err)
	}

	volid := strings.TrimSpace(diskOutput)
	if volid == "" {
		// 如果没找到.raw文件，查找其他格式
		findDiskCmd = fmt.Sprintf("pvesm list %s | awk -v vmid=\"%d\" '$5 == vmid {print $1}' | tail -n 1", shellSingleQuote(storage), vmid)
		diskOutput, err = p.sshClient.Execute(findDiskCmd)
		if err != nil {
			return fmt.Errorf("查找导入磁盘失败: %v", err)
		}
		volid = strings.TrimSpace(diskOutput)
		if volid == "" {
			return fmt.Errorf("找不到导入的磁盘文件")
		}
	}

	// 设置SCSI磁盘（参考脚本逻辑，优先尝试标准命名）
	scsiSetCmds := []string{
		fmt.Sprintf("qm set %d --scsihw virtio-scsi-pci --scsi0 %s", vmid, shellSingleQuote(fmt.Sprintf("%s:%d/vm-%d-disk-0.raw", storage, vmid, vmid))),
		fmt.Sprintf("qm set %d --scsihw virtio-scsi-pci --scsi0 %s", vmid, shellSingleQuote(volid)),
	}

	var scsiSetErr error
	for _, cmd := range scsiSetCmds {
		_, scsiSetErr = p.sshClient.Execute(cmd)
		if scsiSetErr == nil {
			break
		}
	}
	if scsiSetErr != nil {
		return fmt.Errorf("设置SCSI磁盘失败: %v", scsiSetErr)
	}

	updateProgress(70, "配置虚拟机启动...")

	// 设置启动磁盘
	_, err = p.sshClient.Execute(fmt.Sprintf("qm set %d --bootdisk scsi0", vmid))
	if err != nil {
		return fmt.Errorf("设置启动磁盘失败: %v", err)
	}

	// 设置启动顺序
	_, err = p.sshClient.Execute(fmt.Sprintf("qm set %d %s", vmid, vmBootArgs(p.vmCreationVersion(), "scsi0")))
	if err != nil {
		return fmt.Errorf("设置启动顺序失败: %v", err)
	}

	// 设置内存
	_, err = p.sshClient.Execute(fmt.Sprintf("qm set %d --memory %s", vmid, shellSingleQuote(memoryFormatted)))
	if err != nil {
		return fmt.Errorf("设置内存失败: %v", err)
	}

	updateProgress(80, "配置云初始化...")

	// 配置云初始化磁盘（参考脚本）
	if systemArch == "aarch64" || systemArch == "armv7l" || systemArch == "armv8" || systemArch == "armv8l" {
		_, err = p.sshClient.Execute(fmt.Sprintf("qm set %d --scsi1 %s", vmid, shellSingleQuote(fmt.Sprintf("%s:cloudinit", storage))))
	} else {
		_, err = p.sshClient.Execute(fmt.Sprintf("qm set %d --ide1 %s", vmid, shellSingleQuote(fmt.Sprintf("%s:cloudinit", storage))))
	}
	if err != nil {
		return fmt.Errorf("设置云初始化失败: %v", err)
	}

	updateProgress(85, "调整磁盘大小...")

	// 调整磁盘大小
	// Proxmox 不支持缩小磁盘，所以需要先检查当前磁盘大小，只在需要扩大时才resize
	if diskFormatted != "" {
		// 尝试解析目标磁盘大小（单位：GB）
		targetDiskGB := 0
		if diskNum, parseErr := strconv.Atoi(diskFormatted); parseErr == nil {
			targetDiskGB = diskNum
		}

		if targetDiskGB > 0 {
			// 获取当前磁盘大小
			getCurrentSizeCmd := fmt.Sprintf("qm config %d | grep 'scsi0' | awk -F'size=' '{print $2}' | awk '{print $1}'", vmid)
			currentSizeOutput, currentSizeErr := p.sshClient.Execute(getCurrentSizeCmd)
			if currentSizeErr != nil {
				return fmt.Errorf("读取当前磁盘大小失败: %v", currentSizeErr)
			}
			currentSize := strings.TrimSpace(currentSizeOutput)

			shouldResize := true
			if currentSize != "" {
				// 解析当前磁盘大小（可能是 10G, 1024M 等格式）
				currentGB := 0
				if strings.HasSuffix(currentSize, "G") {
					if num, err := strconv.Atoi(strings.TrimSuffix(currentSize, "G")); err == nil {
						currentGB = num
					}
				} else if strings.HasSuffix(currentSize, "M") {
					if num, err := strconv.Atoi(strings.TrimSuffix(currentSize, "M")); err == nil {
						currentGB = (num + 1023) / 1024 // 向上取整
					}
				}

				// 只有当目标大小大于当前大小时才resize
				if currentGB > 0 && targetDiskGB <= currentGB {
					shouldResize = false
					global.APP_LOG.Debug("磁盘无需调整",
						zap.Int("vmid", vmid),
						zap.Int("current_gb", currentGB),
						zap.Int("target_gb", targetDiskGB))
				}
			}

			if shouldResize {
				resizeCmd := fmt.Sprintf("qm resize %d scsi0 %s", vmid, shellSingleQuote(diskFormatted+"G"))
				_, err = p.sshClient.Execute(resizeCmd)
				if err != nil {
					// 尝试以MB为单位重试
					diskMB := targetDiskGB * 1024
					resizeCmd = fmt.Sprintf("qm resize %d scsi0 %s", vmid, shellSingleQuote(fmt.Sprintf("%dM", diskMB)))
					_, err = p.sshClient.Execute(resizeCmd)
					if err != nil {
						return fmt.Errorf("调整磁盘大小失败: %v", err)
					}
				}
			}
		}
	}

	updateProgress(90, "配置网络...")

	// 配置网络（使用VMID到IP的映射函数，充分利用IP地址空间）
	userIP := p.vmidToInternalIP(vmid)
	_, err = p.sshClient.Execute(fmt.Sprintf("qm set %d --ipconfig0 %s", vmid, shellSingleQuote(fmt.Sprintf("ip=%s/24,gw=%s", userIP, p.getInternalGateway()))))
	if err != nil {
		return fmt.Errorf("设置IP配置失败: %v", err)
	}

	if err := p.configureVMDNS(vmid, networkConfig.NetworkType); err != nil {
		return err
	}

	// 设置搜索域
	_, err = p.sshClient.Execute(fmt.Sprintf("qm set %d --searchdomain local", vmid))
	if err != nil {
		global.APP_LOG.Warn("设置搜索域失败", zap.Int("vmid", vmid), zap.Error(err))
	}

	// 设置用户密码 - 从config.Metadata获取或生成新密码
	var password string
	if config.Metadata != nil {
		if metadataPassword, ok := config.Metadata["password"]; ok && metadataPassword != "" {
			password = metadataPassword
		}
	}
	if password == "" {
		// 如果metadata中没有密码，生成新密码
		password = utils.GenerateInstancePassword()
	}

	_, err = p.sshClient.Execute(fmt.Sprintf("qm set %d --cipassword=%s --ciuser root", vmid, shellSingleQuote(password)))
	if err != nil {
		return fmt.Errorf("设置用户密码失败: %v", err)
	}

	// 设置虚拟机名称，以便后续能够通过名称查找
	_, err = p.sshClient.Execute(fmt.Sprintf("qm set %d --name %s", vmid, shellSingleQuote(config.Name)))
	if err != nil {
		return fmt.Errorf("设置虚拟机名称失败: %v", err)
	} else {
		global.APP_LOG.Debug("虚拟机名称设置成功", zap.Int("vmid", vmid), zap.String("name", config.Name))
	}

	updateProgress(95, "启动虚拟机...")

	// 启动虚拟机（参考脚本）
	_, err = p.sshClient.Execute(fmt.Sprintf("qm start %d", vmid))
	if err != nil {
		return fmt.Errorf("启动虚拟机失败: %v", err)
	}

	updateProgress(96, "等待虚拟机启动...")

	// 等待虚拟机状态变为running
	maxWaitTime := p.waitScale(90 * time.Second)
	checkInterval := p.waitScale(3 * time.Second)
	startTime := time.Now()
	vmRunning := false

	for time.Since(startTime) < maxWaitTime {
		statusCmd := fmt.Sprintf("qm status %d", vmid)
		statusOutput, err := p.sshClient.Execute(statusCmd)
		if err == nil && strings.Contains(statusOutput, "status: running") {
			vmRunning = true
			global.APP_LOG.Debug("虚拟机已启动",
				zap.Int("vmid", vmid),
				zap.Duration("elapsed", time.Since(startTime)))
			break
		}
		time.Sleep(checkInterval)
	}

	if !vmRunning {
		statusOutput, statusErr := p.sshClient.Execute(fmt.Sprintf("qm status %d", vmid))
		if statusErr != nil {
			return fmt.Errorf("等待虚拟机 %d 启动超时（最后状态查询失败: %v）", vmid, statusErr)
		}
		return fmt.Errorf("等待虚拟机 %d 启动超时（最后状态: %s）", vmid, strings.TrimSpace(statusOutput))
	}

	updateProgress(98, "检测Guest Agent...")

	// 智能等待QEMU Guest Agent就绪（可选，失败不影响创建流程）
	if vmRunning {
		// 先快速检测3次，判断镜像是否支持Guest Agent
		agentSupported := false
		for i := 0; i < 3; i++ {
			agentCmd := fmt.Sprintf("qm agent %d ping 2>/dev/null", vmid)
			_, err := p.sshClient.Execute(agentCmd)
			if err == nil {
				agentSupported = true
				global.APP_LOG.Debug("检测到QEMU Guest Agent已安装并就绪",
					zap.Int("vmid", vmid))
				break
			}
			time.Sleep(p.waitScale(2 * time.Second))
		}

		// 如果快速检测失败，说明镜像可能没有安装Agent，进行较短的等待
		if !agentSupported {
			global.APP_LOG.Debug("镜像可能未安装QEMU Guest Agent，进行短时等待...",
				zap.Int("vmid", vmid))

			// 只再等待15秒，给系统更多启动时间
			agentWaitTime := p.waitScale(15 * time.Second)
			agentStartTime := time.Now()

			for time.Since(agentStartTime) < agentWaitTime {
				agentCmd := fmt.Sprintf("qm agent %d ping 2>/dev/null", vmid)
				_, err := p.sshClient.Execute(agentCmd)
				if err == nil {
					global.APP_LOG.Debug("QEMU Guest Agent已就绪",
						zap.Int("vmid", vmid),
						zap.Duration("elapsed", time.Since(agentStartTime)))
					agentSupported = true
					break
				}
				time.Sleep(p.waitScale(3 * time.Second))
			}

			if !agentSupported {
				global.APP_LOG.Warn("镜像未安装QEMU Guest Agent或Agent启动较慢",
					zap.Int("vmid", vmid),
					zap.String("建议", "如需使用Agent功能，请在镜像中安装qemu-guest-agent软件包"))
			}
		}
	}

	updateProgress(100, "虚拟机创建完成")
	global.APP_LOG.Info("虚拟机创建成功",
		zap.Int("vmid", vmid),
		zap.String("image", config.Image),
		zap.String("storage", storage),
		zap.String("cpu_type", cpuType))

	return nil
}
