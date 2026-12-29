package proxmox

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"oneclickvirt/global"
	providerModel "oneclickvirt/model/provider"
	"oneclickvirt/provider"
	"oneclickvirt/utils"

	"go.uber.org/zap"
)

// proxmoxTemplateVolumeID returns the PVE storage-volume form accepted by the
// LXC API for an OS template.  Passing the equivalent absolute path is only
// permitted for root@pam and makes normal API tokens fail with
// "Only root can pass arbitrary filesystem paths".
func proxmoxTemplateVolumeID(storage, fileName string) string {
	storage = strings.TrimSpace(storage)
	fileName = strings.TrimSpace(fileName)
	if storage == "" || fileName == "" || fileName == "." {
		return ""
	}
	// The caller must provide a single file name, never a path or a volume ID.
	if filepath.Base(fileName) != fileName || strings.ContainsAny(storage, "/:\\") || strings.ContainsAny(fileName, "/:\\") {
		return ""
	}
	return fmt.Sprintf("%s:vztmpl/%s", storage, fileName)
}

// apiCreateContainer 通过API创建LXC容器
func (p *ProxmoxProvider) apiCreateContainer(ctx context.Context, vmid int, config provider.InstanceConfig, updateProgress func(int, string)) error {
	updateProgress(50, "通过API创建LXC容器...")

	// 获取系统镜像配置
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

	// 生成本地镜像文件路径
	fileName := p.generateRemoteFileName(config.Image, systemConfig.ImageURL, p.config.Architecture)
	localImagePath := filepath.Join("/var/lib/vz/template/cache", fileName)
	imageImportDeadline := time.Now().Add(proxmoxImageImportTimeout(config, systemConfig.ImageURL))

	// 确保镜像文件存在（通过SSH下载）
	checkCmd := fmt.Sprintf("[ -f %s ] && echo 'exists' || echo 'missing'", shellSingleQuote(localImagePath))
	output, err := p.sshClient.Execute(checkCmd)
	if err != nil {
		return fmt.Errorf("检查镜像文件失败: %v", err)
	}

	if strings.TrimSpace(output) == "missing" {
		updateProgress(30, "下载容器镜像...")
		_, err = p.sshClient.Execute("mkdir -p /var/lib/vz/template/cache")
		if err != nil {
			return fmt.Errorf("创建缓存目录失败: %v", err)
		}

		tmpPath := localImagePath + ".tmp"
		downloadURL := p.getDownloadURL(systemConfig.ImageURL, config.UseCDN)
		imageImportTimeout, timeoutErr := remainingLifecycleTimeout(imageImportDeadline, "PVE容器镜像导入阶段")
		if timeoutErr != nil {
			return timeoutErr
		}
		output, err := p.downloadRemoteFileWithFallback(downloadURL, systemConfig.ImageURL, tmpPath, localImagePath, imageImportTimeout)
		if err != nil {
			p.sshClient.Execute(fmt.Sprintf("rm -f %s", shellSingleQuote(tmpPath)))
			return fmt.Errorf("下载镜像失败: %s: %w", utils.TruncateString(output, 300), err)
		}
	}

	prepareTimeout, timeoutErr := remainingLifecycleTimeout(imageImportDeadline, "PVE容器镜像导入阶段")
	if timeoutErr != nil {
		return timeoutErr
	}
	if err := withLifecycleTimeout(ctx, prepareTimeout, func(prepareCtx context.Context) error {
		return p.prepareUnprivilegedTemplate(prepareCtx, localImagePath, systemConfig.ImageURL)
	}); err != nil {
		return err
	}

	// 获取存储配置
	var providerRecord providerModel.Provider
	if err := global.GetDB().Where("id = ?", p.config.ID).First(&providerRecord).Error; err != nil {
		global.APP_LOG.Warn("获取Provider记录失败，使用默认存储", zap.Error(err))
	}

	storage := providerRecord.StoragePool
	if storage == "" {
		storage = "local"
	}
	// The template is downloaded into Proxmox's local template cache above.
	// API callers other than root@pam are not allowed to pass an arbitrary
	// filesystem path as ostemplate (PVE::Storage::check_volume_access rejects
	// it).  Use the storage volume form instead; it resolves to
	// /var/lib/vz/template/cache/<fileName> for the local storage while still
	// allowing the API token to have the normal Datastore permissions.
	templateStorage := "local"
	templateVolume := proxmoxTemplateVolumeID(templateStorage, fileName)
	if templateVolume == "" {
		return fmt.Errorf("生成容器模板卷标识失败")
	}

	// 转换参数格式
	cpuFormatted := convertCPUFormat(config.CPU)
	memoryFormatted := convertMemoryFormat(config.Memory)
	diskFormatted := convertDiskFormat(config.Disk)

	// 构造API请求创建容器
	networkConfig := p.parseNetworkConfigFromInstanceConfig(config)
	if err := p.preflightIPv6Create(ctx, config, networkConfig.NetworkType); err != nil {
		return err
	}

	url := p.apiEndpoint(fmt.Sprintf("/api2/json/nodes/%s/lxc", p.nodeName()))

	payload := map[string]interface{}{
		"vmid":         vmid,
		"storage":      templateStorage,
		"ostemplate":   templateVolume,
		"cores":        cpuFormatted,
		"memory":       memoryFormatted,
		"swap":         "128",
		"rootfs":       fmt.Sprintf("%s:%s", storage, diskFormatted),
		"onboot":       "1",
		"features":     "nesting=1",
		"hostname":     config.Name,
		"unprivileged": "1",
	}

	// PVE holds the per-CT config lock for a short period after its create task
	// reports completion.  Send the deterministic NAT IPv4 interface as part of
	// that create request instead of immediately issuing a second /config PUT;
	// on busy nodes the latter can time out despite a successfully created CT.
	userIP := p.vmidToInternalIP(vmid)
	netConfigStr := fmt.Sprintf("name=eth0,ip=%s/24,bridge=%s,gw=%s", userIP, p.getBridgeName("nat"), p.getInternalGateway())
	if networkConfig.OutSpeed > 0 {
		// Proxmox rate is MB/s while the controller configuration is Mbps.
		rateMBps := networkConfig.OutSpeed / 8
		if rateMBps < 1 {
			rateMBps = 1
		}
		netConfigStr = fmt.Sprintf("%s,rate=%d", netConfigStr, rateMBps)
	}
	payload["net0"] = netConfigStr

	jsonData, err := json.Marshal(payload)
	if err != nil {
		return fmt.Errorf("序列化请求失败: %w", err)
	}

	upid, err := p.submitProxmoxAPITask(ctx, http.MethodPost, url, jsonData)
	if err != nil {
		return proxmoxAPICreateRequestError(vmid, fmt.Errorf("执行创建容器API请求失败: %w", err))
	}
	if upid != "" {
		initTimeout := proxmoxInstanceInitTimeout(config)
		if err := p.waitForProxmoxAPITask(ctx, upid, "创建容器", initTimeout); err != nil {
			return proxmoxAPICreateMutationError(vmid, err)
		}
	}

	updateProgress(80, "启动容器...")

	global.APP_LOG.Info("通过API成功创建LXC容器",
		zap.Int("vmid", vmid),
		zap.String("name", config.Name))

	return nil
}

// apiCreateVM 通过API创建QEMU虚拟机
func (p *ProxmoxProvider) apiCreateVM(ctx context.Context, vmid int, config provider.InstanceConfig, updateProgress func(int, string)) error {
	updateProgress(50, "通过API创建QEMU虚拟机...")

	// 获取系统镜像配置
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

	// 生成本地镜像文件路径
	fileName := p.generateRemoteFileName(config.Image, systemConfig.ImageURL, p.config.Architecture)
	localImagePath := fmt.Sprintf("/root/qcow/%s", fileName)
	imageImportDeadline := time.Now().Add(proxmoxImageImportTimeout(config, systemConfig.ImageURL))

	// 确保镜像文件存在（通过SSH下载）
	checkCmd := fmt.Sprintf("[ -f %s ] && echo 'exists' || echo 'missing'", shellSingleQuote(localImagePath))
	output, err := p.sshClient.Execute(checkCmd)
	if err != nil {
		return fmt.Errorf("检查镜像文件失败: %v", err)
	}

	if strings.TrimSpace(output) == "missing" {
		updateProgress(30, "下载虚拟机镜像...")
		_, err = p.sshClient.Execute("mkdir -p /root/qcow")
		if err != nil {
			return fmt.Errorf("创建目录失败: %v", err)
		}

		tmpPath := localImagePath + ".tmp"
		downloadURL := p.getDownloadURL(systemConfig.ImageURL, config.UseCDN)
		imageImportTimeout, timeoutErr := remainingLifecycleTimeout(imageImportDeadline, "PVE虚拟机镜像导入阶段")
		if timeoutErr != nil {
			return timeoutErr
		}
		output, err := p.downloadRemoteFileWithFallback(downloadURL, systemConfig.ImageURL, tmpPath, localImagePath, imageImportTimeout)
		if err != nil {
			p.sshClient.Execute(fmt.Sprintf("rm -f %s", shellSingleQuote(tmpPath)))
			return fmt.Errorf("下载镜像失败: %s: %w", utils.TruncateString(output, 300), err)
		}
	}

	// 检测系统架构和KVM支持
	archCmd := "uname -m"
	archOutput, _ := p.sshClient.Execute(archCmd)
	systemArch := strings.TrimSpace(archOutput)

	kvmFlag := 1
	cpuType := "host"
	kvmCheckCmd := "[ -e /dev/kvm ] && [ -r /dev/kvm ] && [ -w /dev/kvm ] && echo 'kvm_available' || echo 'kvm_unavailable'"
	kvmOutput, _ := p.sshClient.Execute(kvmCheckCmd)
	if strings.TrimSpace(kvmOutput) != "kvm_available" {
		kvmFlag = 0
		p.kvmUnavailable = true // 标记KVM不可用，后续等待时间将翻倍
		switch systemArch {
		case "aarch64", "armv7l", "armv8", "armv8l":
			cpuType = "max"
		case "i386", "i686", "x86":
			cpuType = "qemu32"
		default:
			cpuType = "qemu64"
		}
	}

	// 将KVM可用性状态持久化到数据库（每次创建VM时更新，确保状态准确）
	kvmAvailable := !p.kvmUnavailable
	if err := global.GetDB().Model(&providerModel.Provider{}).Where("id = ?", p.config.ID).Update("pve_kvm_available", &kvmAvailable).Error; err != nil {
		global.APP_LOG.Warn("更新KVM可用性状态失败", zap.Error(err))
	}

	// 获取存储配置
	var providerRecord providerModel.Provider
	if err := global.GetDB().Where("id = ?", p.config.ID).First(&providerRecord).Error; err != nil {
		global.APP_LOG.Warn("获取Provider记录失败，使用默认存储", zap.Error(err))
	}

	storage := providerRecord.StoragePool
	if storage == "" {
		storage = "local"
	}

	// 转换参数格式
	cpuFormatted := convertCPUFormat(config.CPU)
	memoryFormatted := convertMemoryFormat(config.Memory)

	// 获取网络配置用于带宽限制与IPv6网卡判断
	networkConfig := p.parseNetworkConfigFromInstanceConfig(config)
	if err := p.preflightIPv6Create(ctx, config, networkConfig.NetworkType); err != nil {
		return err
	}
	var net1Bridge string
	if proxmoxVMUsesIPv6SecondNIC(networkConfig.NetworkType) {
		ipv6Mode, err := p.resolveProxmoxIPv6ModeForConfig(ctx, config)
		if err != nil {
			if networkConfig.NetworkType == "ipv6_only" || requestedProxmoxIPv6(config) != "" {
				return fmt.Errorf("IPv6环境检查失败（ipv6_only模式要求IPv6环境）: %w", err)
			}
			global.APP_LOG.Warn("获取IPv6信息失败，将先创建单网卡虚拟机，后续网络配置会回退",
				zap.Error(err),
				zap.String("networkType", networkConfig.NetworkType))
		} else {
			net1Bridge = ipv6Mode.BridgeName
		}
		if net1Bridge == "" {
			global.APP_LOG.Warn("未检测到可用IPv6网桥，将先创建单网卡虚拟机",
				zap.String("networkType", networkConfig.NetworkType))
		}
	}

	// 通过API创建虚拟机
	url := p.apiEndpoint(fmt.Sprintf("/api2/json/nodes/%s/qemu", p.nodeName()))

	// 根据 PVE 版本决定是否使用 fstrim_cloned_disks 参数
	agentParam := "1"
	if p.supportsCloneFstrim() {
		agentParam = "1,fstrim_cloned_disks=1"
	}

	// 构建网络配置字符串，包含 rate 参数
	net0Config := fmt.Sprintf("virtio,bridge=%s,firewall=0", p.getBridgeName("nat"))
	if networkConfig.OutSpeed > 0 {
		// Proxmox rate 参数单位为 MB/s，配置中的 OutSpeed 单位为 Mbps，需要转换：MB/s = Mbps ÷ 8
		rateMBps := networkConfig.OutSpeed / 8
		if rateMBps < 1 {
			rateMBps = 1 // 最小1MB/s
		}
		net0Config = fmt.Sprintf("%s,rate=%d", net0Config, rateMBps)
	}

	payload := map[string]interface{}{
		"vmid":    vmid,
		"name":    config.Name,
		"agent":   agentParam,
		"scsihw":  "virtio-scsi-single",
		"serial0": "socket",
		"onboot":  "1",
		"cores":   cpuFormatted,
		"sockets": "1",
		"cpu":     cpuType,
		"net0":    net0Config,
		"ostype":  "l26",
		"kvm":     fmt.Sprintf("%d", kvmFlag),
		"memory":  memoryFormatted,
	}
	if net1Bridge != "" {
		payload["net1"] = fmt.Sprintf("virtio,bridge=%s,firewall=0", net1Bridge)
	}

	jsonData, err := json.Marshal(payload)
	if err != nil {
		return fmt.Errorf("序列化请求失败: %w", err)
	}

	upid, err := p.submitProxmoxAPITask(ctx, http.MethodPost, url, jsonData)
	if err != nil {
		return proxmoxAPICreateRequestError(vmid, fmt.Errorf("执行创建虚拟机API请求失败: %w", err))
	}
	if upid != "" {
		if err := p.waitForProxmoxAPITask(ctx, upid, "创建虚拟机", proxmoxInstanceInitTimeout(config)); err != nil {
			return proxmoxAPICreateMutationError(vmid, err)
		}
	}

	updateProgress(60, "导入磁盘镜像...")

	// 导入磁盘镜像（需要通过SSH执行，因为没有直接的API）
	if systemArch == "aarch64" || systemArch == "armv7l" || systemArch == "armv8" || systemArch == "armv8l" {
		_, err = p.sshClient.Execute(fmt.Sprintf("qm set %d --bios ovmf", vmid))
		if err != nil {
			return fmt.Errorf("设置ARM BIOS失败: %w", err)
		}
	}

	importCmd := fmt.Sprintf("qm importdisk %d %s %s", vmid, shellSingleQuote(localImagePath), shellSingleQuote(storage))
	importTimeout, timeoutErr := remainingLifecycleTimeout(imageImportDeadline, "PVE虚拟机镜像导入阶段")
	if timeoutErr != nil {
		return timeoutErr
	}
	_, err = p.sshClient.ExecuteWithTimeout(importCmd, importTimeout)
	if err != nil {
		return proxmoxAPICreateMutationError(vmid, fmt.Errorf("导入磁盘失败: %w", err))
	}

	updateProgress(70, "配置虚拟机磁盘和启动...")

	// 配置磁盘和启动（通过SSH，因为这些配置复杂且没有直接的简单API）
	// 这部分使用SSH来完成剩余的配置
	time.Sleep(p.waitScale(3 * time.Second))

	// 查找并设置磁盘
	findDiskCmd := fmt.Sprintf("pvesm list %s | awk -v vmid=\"%d\" '$5 == vmid && $1 ~ /\\.raw$/ {print $1}' | tail -n 1", shellSingleQuote(storage), vmid)
	diskOutput, findErr := p.sshClient.Execute(findDiskCmd)
	if findErr != nil {
		return proxmoxAPICreateMutationError(vmid, fmt.Errorf("查找导入磁盘失败: %w", findErr))
	}
	volid := strings.TrimSpace(diskOutput)

	if volid == "" {
		findDiskCmd = fmt.Sprintf("pvesm list %s | awk -v vmid=\"%d\" '$5 == vmid {print $1}' | tail -n 1", shellSingleQuote(storage), vmid)
		diskOutput, findErr = p.sshClient.Execute(findDiskCmd)
		if findErr != nil {
			return proxmoxAPICreateMutationError(vmid, fmt.Errorf("查找导入磁盘失败: %w", findErr))
		}
		volid = strings.TrimSpace(diskOutput)
	}

	if volid == "" {
		return proxmoxAPICreateMutationError(vmid, fmt.Errorf("找不到VM %d导入的磁盘卷", vmid))
	}
	if _, err = p.sshClient.Execute(fmt.Sprintf("qm set %d --scsihw virtio-scsi-pci --scsi0 %s", vmid, shellSingleQuote(volid))); err != nil {
		return proxmoxAPICreateMutationError(vmid, fmt.Errorf("设置VM磁盘失败: %w", err))
	}

	if _, err = p.sshClient.Execute(fmt.Sprintf("qm set %d --bootdisk scsi0", vmid)); err != nil {
		return proxmoxAPICreateMutationError(vmid, fmt.Errorf("设置VM启动磁盘失败: %w", err))
	}
	if _, err = p.sshClient.Execute(fmt.Sprintf("qm set %d %s", vmid, vmBootArgs(p.vmCreationVersion(), "scsi0"))); err != nil {
		return proxmoxAPICreateMutationError(vmid, fmt.Errorf("设置VM启动顺序失败: %w", err))
	}

	// 配置云初始化
	if systemArch == "aarch64" || systemArch == "armv7l" || systemArch == "armv8" || systemArch == "armv8l" {
		if _, err = p.sshClient.Execute(fmt.Sprintf("qm set %d --scsi1 %s", vmid, shellSingleQuote(fmt.Sprintf("%s:cloudinit", storage)))); err != nil {
			return proxmoxAPICreateMutationError(vmid, fmt.Errorf("设置ARM云初始化磁盘失败: %w", err))
		}
	} else {
		if _, err = p.sshClient.Execute(fmt.Sprintf("qm set %d --ide1 %s", vmid, shellSingleQuote(fmt.Sprintf("%s:cloudinit", storage)))); err != nil {
			return proxmoxAPICreateMutationError(vmid, fmt.Errorf("设置云初始化磁盘失败: %w", err))
		}
	}

	// 调整磁盘大小
	// Proxmox 不支持缩小磁盘，所以需要先检查当前磁盘大小，只在需要扩大时才resize
	diskFormatted := convertDiskFormat(config.Disk)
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
				return proxmoxAPICreateMutationError(vmid, fmt.Errorf("读取VM当前磁盘大小失败: %w", currentSizeErr))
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
				_, err := p.sshClient.Execute(resizeCmd)
				if err != nil {
					// 尝试以MB为单位重试
					diskMB := targetDiskGB * 1024
					resizeCmd = fmt.Sprintf("qm resize %d scsi0 %dM", vmid, diskMB)
					_, err = p.sshClient.Execute(resizeCmd)
					if err != nil {
						return proxmoxAPICreateMutationError(vmid, fmt.Errorf("调整VM磁盘大小失败: %w", err))
					}
				}
			}
		}
	}

	// 配置IP（使用VMID到IP的映射函数）
	userIP := p.vmidToInternalIP(vmid)
	if _, err = p.sshClient.Execute(fmt.Sprintf("qm set %d --ipconfig0 %s", vmid, shellSingleQuote(fmt.Sprintf("ip=%s/24,gw=%s", userIP, p.getInternalGateway())))); err != nil {
		return proxmoxAPICreateMutationError(vmid, fmt.Errorf("设置VM IPv4网络配置失败: %w", err))
	}

	if err := p.configureVMDNS(vmid, networkConfig.NetworkType); err != nil {
		return proxmoxAPICreateMutationError(vmid, err)
	}
	updateProgress(80, "虚拟机配置完成...")

	// 启动虚拟机（通过API创建后不会自动启动）
	updateProgress(85, "启动虚拟机...")
	startCmd := fmt.Sprintf("qm start %d", vmid)
	_, err = p.sshClient.Execute(startCmd)
	if err != nil {
		return fmt.Errorf("启动虚拟机失败: %w", err)
	} else {
		updateProgress(90, "等待虚拟机启动...")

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

		updateProgress(95, "检测Guest Agent...")

		// 智能等待QEMU Guest Agent就绪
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

			// 如果快速检测失败，进行较短的等待
			if !agentSupported {
				global.APP_LOG.Debug("镜像可能未安装QEMU Guest Agent，进行短时等待...",
					zap.Int("vmid", vmid))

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
	}

	updateProgress(100, "虚拟机创建完成")

	global.APP_LOG.Info("通过API成功创建QEMU虚拟机",
		zap.Int("vmid", vmid),
		zap.String("name", config.Name))

	return nil
}
