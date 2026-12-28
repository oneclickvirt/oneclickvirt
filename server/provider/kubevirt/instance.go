package kubevirt

import (
	"context"
	"encoding/json"
	"fmt"
	"strconv"
	"strings"
	"time"

	"oneclickvirt/global"
	"oneclickvirt/provider"
	"oneclickvirt/utils"

	"go.uber.org/zap"
)

const (
	kubeVirtDataVolumeImportTimeout      = 60 * time.Minute
	kubeVirtDataVolumeImportPollInterval = 3 * time.Second
	kubeVirtGuestBootTimeout             = 3 * time.Minute
	kubeVirtDefaultStorageClass          = "local-path"
)

func (p *KubeVirtProvider) ListInstances(ctx context.Context) ([]provider.Instance, error) {
	if !p.connected {
		return nil, fmt.Errorf("not connected")
	}
	return p.sshListInstances(ctx)
}

func (p *KubeVirtProvider) CreateInstance(ctx context.Context, config provider.InstanceConfig) error {
	if !p.connected {
		return fmt.Errorf("not connected")
	}
	return p.sshCreateInstance(ctx, config, nil)
}

func (p *KubeVirtProvider) CreateInstanceWithProgress(ctx context.Context, config provider.InstanceConfig, progressCallback provider.ProgressCallback) error {
	if !p.connected {
		return fmt.Errorf("not connected")
	}
	return p.sshCreateInstance(ctx, config, progressCallback)
}

func (p *KubeVirtProvider) GetInstance(ctx context.Context, id string) (*provider.Instance, error) {
	if !p.connected {
		return nil, fmt.Errorf("not connected")
	}
	instances, err := p.sshListInstances(ctx)
	if err != nil {
		return nil, err
	}
	sanitizedID := k8sResourceName(id)
	for _, inst := range instances {
		if inst.Name == id || inst.ID == id || (sanitizedID != "" && inst.Name == sanitizedID) {
			return &inst, nil
		}
	}
	return nil, fmt.Errorf("instance %s not found", id)
}

// sshListInstances 通过kubectl列出所有KubeVirt虚拟机
func (p *KubeVirtProvider) sshListInstances(ctx context.Context) ([]provider.Instance, error) {
	output, err := p.sshClient.Execute(fmt.Sprintf(
		"kubectl get vm -n %s -o json 2>/dev/null", Namespace))
	if err != nil {
		return nil, fmt.Errorf("failed to list VMs: %w", err)
	}

	var result struct {
		Items []struct {
			Metadata struct {
				Name string `json:"name"`
				UID  string `json:"uid"`
			} `json:"metadata"`
			Spec struct {
				Running  *bool `json:"running"`
				Template struct {
					Spec struct {
						Domain struct {
							CPU struct {
								Cores int `json:"cores"`
							} `json:"cpu"`
							Resources struct {
								Requests struct {
									Memory string `json:"memory"`
								} `json:"requests"`
							} `json:"resources"`
						} `json:"domain"`
					} `json:"spec"`
				} `json:"template"`
			} `json:"spec"`
			Status struct {
				Ready           bool   `json:"ready"`
				PrintableStatus string `json:"printableStatus"`
			} `json:"status"`
		} `json:"items"`
	}

	if err := json.Unmarshal([]byte(output), &result); err != nil {
		return nil, fmt.Errorf("failed to parse VM list: %w", err)
	}

	var instances []provider.Instance
	for _, item := range result.Items {
		status := mapKubeVirtStatus(item.Status.PrintableStatus)

		inst := provider.Instance{
			ID:     item.Metadata.UID,
			Name:   item.Metadata.Name,
			Type:   "vm",
			Status: status,
			CPU:    fmt.Sprintf("%d", item.Spec.Template.Spec.Domain.CPU.Cores),
		}
		// 将 K8s 内存字符串（如 "512Mi", "1Gi"）转换为 MB 整数字符串，与其他 Provider 保持一致
		rawMem := item.Spec.Template.Spec.Domain.Resources.Requests.Memory
		if memMB := parseMemoryString(rawMem); memMB > 0 {
			inst.Memory = fmt.Sprintf("%d", memMB)
		} else {
			inst.Memory = rawMem
		}

		instances = append(instances, inst)
	}

	containers, containerErr := p.sshListK3sContainers(ctx)
	if containerErr != nil {
		global.APP_LOG.Warn("KubeVirt容器实例列表读取失败", zap.Error(containerErr))
	} else {
		instances = append(instances, containers...)
	}

	return instances, nil
}

// sshCreateInstance 直接通过 kubectl 命令创建 KubeVirt 虚拟机（不依赖外部 shell 脚本）
func (p *KubeVirtProvider) sshCreateInstance(ctx context.Context, config provider.InstanceConfig, progressCallback provider.ProgressCallback) error {
	updateProgress := func(pct int, msg string) {
		if progressCallback != nil {
			progressCallback(pct, msg)
		}
		global.APP_LOG.Debug(msg, zap.String("instance", config.Name), zap.Int("progress", pct))
	}

	if strings.EqualFold(config.InstanceType, "container") {
		return p.sshCreateK3sContainer(ctx, config, updateProgress)
	}

	updateProgress(5, "开始创建KubeVirt虚拟机")
	ipv6Plan, err := p.preflightKubeVirtIPv6(config)
	if err != nil {
		return err
	}

	// 解析资源配置
	cpu, _ := strconv.Atoi(config.CPU)
	if cpu <= 0 {
		cpu = 1
	}
	memoryMB := parseConfigMB(config.Memory)
	if memoryMB <= 0 {
		memoryMB = 512
	}
	diskGB := parseConfigGB(config.Disk)
	if diskGB <= 0 {
		diskGB = 10
	}

	password := "password"
	if pw, ok := config.Metadata["password"]; ok && pw != "" {
		password = pw
	}

	sshPort := 0
	startPort := 0
	endPort := 0
	if len(config.Ports) >= 1 {
		sshPort, _ = strconv.Atoi(config.Ports[0])
	}
	if len(config.Ports) >= 2 {
		startPort, _ = strconv.Atoi(config.Ports[1])
	}
	if len(config.Ports) >= 3 {
		endPort, _ = strconv.Atoi(config.Ports[2])
	}

	system := config.Image
	if system == "" {
		system = "ubuntu22"
	}

	updateProgress(10, "确保命名空间存在")

	// 确保命名空间和目录存在
	p.sshClient.Execute(fmt.Sprintf("kubectl create namespace %s 2>/dev/null || true", shellSingleQuote(Namespace)))
	if output, err := p.sshClient.Execute("if [ -d /root/vmlog ]; then rmdir /root/vmlog || exit 1; fi; umask 077; touch /root/vmlog && chmod 600 /root/vmlog"); err != nil {
		return fmt.Errorf("prepare VM log: %w: %s", err, output)
	}

	updateProgress(20, "解析镜像地址")

	// 直接使用 seed 数据库中的 ImageURL，对GitHub链接尝试CDN加速
	if config.ImageURL == "" {
		return fmt.Errorf("no image URL configured for system: %s", system)
	}
	resolvedURL := config.ImageURL
	if config.UseCDN && (strings.Contains(config.ImageURL, "github.com/") || strings.Contains(config.ImageURL, "raw.githubusercontent.com/")) {
		cdnURL := utils.GetCDNURL(p.sshClient, config.ImageURL, "KubeVirt")
		if cdnURL != "" {
			resolvedURL = cdnURL
		}
	}
	global.APP_LOG.Info("KubeVirt镜像地址已解析",
		zap.String("system", system),
		zap.String("url", utils.TruncateString(resolvedURL, 200)))

	updateProgress(25, "创建 CDI DataVolume")
	instanceInitDeadline := time.Now().Add(utils.ResolveImageLifecycleTimeout(
		config.InstanceInitTimeoutSeconds,
		utils.DefaultImageLifecycleTimeouts("kubevirt", config.InstanceType).InstanceInit,
	))
	runInstanceInit := func(command string) (string, error) {
		remaining := time.Until(instanceInitDeadline)
		if remaining <= 0 {
			return "", context.DeadlineExceeded
		}
		return p.sshClient.ExecuteWithTimeout(command, remaining)
	}

	storageClassName, err := p.resolveDataVolumeStorageClass()
	if err != nil {
		return err
	}
	if ipv6Plan.Routed != nil {
		nadYAML, nadErr := kubeVirtRoutedNADYAML(ipv6Plan)
		if nadErr != nil {
			return nadErr
		}
		updateProgress(27, "创建Multus隧道IPv6网络")
		nadCmd := fmt.Sprintf("cat << 'NADEOF' | kubectl apply -f - 2>&1\n%s\nNADEOF", nadYAML)
		if output, applyErr := p.sshClient.Execute(nadCmd); applyErr != nil {
			return fmt.Errorf("创建KubeVirt隧道IPv6网络失败: %w (kubectl output: %s)", applyErr, utils.TruncateString(strings.TrimSpace(output), 2000))
		}
	}

	// 使用 CDI DataVolume 代替空 PVC，CDI 会自动从 HTTP URL 下载镜像到 PVC
	dvName := fmt.Sprintf("%s-dv", config.Name)
	dvYAML := kubeVirtDataVolumeYAML(dvName, config.Name, resolvedURL, diskGB, storageClassName)

	// 先清理可能存在的同名 DataVolume
	p.sshClient.Execute(fmt.Sprintf("kubectl delete datavolume %s -n %s 2>/dev/null || true", shellSingleQuote(dvName), shellSingleQuote(Namespace)))

	dvCmd := fmt.Sprintf("cat << 'DVEOF' | kubectl apply -f - 2>&1\n%s\nDVEOF", dvYAML)
	output, err := runInstanceInit(dvCmd)
	if err != nil {
		p.deleteRoutedKubeVirtNAD(ipv6Plan)
		global.APP_LOG.Error("DataVolume创建失败",
			zap.String("name", config.Name),
			zap.String("output", utils.TruncateString(output, 500)),
			zap.Error(err))
		return fmt.Errorf("failed to create DataVolume: %w (kubectl output: %s)", err, utils.TruncateString(output, 300))
	}

	updateProgress(30, "创建 VirtualMachine 资源")

	// local-path 等 WaitForFirstConsumer 存储类需要先有 VM 消费者，
	// DataVolume/PVC 才会绑定并开始导入。
	vmYAML := kubeVirtVMYAML(config.Name, cpu, memoryMB, dvName, password, ipv6Plan)

	vmCmd := fmt.Sprintf("cat << 'VMEOF' | kubectl apply -f - 2>&1\n%s\nVMEOF", vmYAML)
	output, err = runInstanceInit(vmCmd)
	if err != nil {
		global.APP_LOG.Error("VirtualMachine创建失败",
			zap.String("name", config.Name),
			zap.String("output", utils.TruncateString(output, 2000)),
			zap.Error(err))
		// 清理 DataVolume
		p.sshClient.Execute(fmt.Sprintf("kubectl delete datavolume %s -n %s 2>/dev/null || true", shellSingleQuote(dvName), shellSingleQuote(Namespace)))
		p.deleteRoutedKubeVirtNAD(ipv6Plan)
		return fmt.Errorf("failed to create VM: %w; kubectl output: %s", err, utils.TruncateString(strings.TrimSpace(output), 8000))
	}

	updateProgress(45, "等待镜像导入完成")
	importTimeout := utils.ResolveImageLifecycleTimeout(config.ImageImportTimeoutSeconds, kubeVirtDataVolumeImportTimeout)
	if err := p.waitForDataVolumeImport(ctx, config.Name, dvName, importTimeout, updateProgress); err != nil {
		global.APP_LOG.Warn("KubeVirt DataVolume导入失败，开始清理远端资源",
			zap.String("name", utils.TruncateString(config.Name, 32)),
			zap.String("datavolume", utils.TruncateString(dvName, 64)),
			zap.Error(err))
		updateProgress(60, "导入失败，正在清理KubeVirt资源")
		if cleanupErr := p.sshDeleteInstance(context.Background(), config.Name); cleanupErr != nil {
			global.APP_LOG.Error("KubeVirt DataVolume导入失败后清理失败",
				zap.String("name", utils.TruncateString(config.Name, 32)),
				zap.Error(cleanupErr))
		}
		p.deleteRoutedKubeVirtNAD(ipv6Plan)
		return err
	}

	updateProgress(75, "创建 SSH NodePort Service")

	// 创建 SSH Service (NodePort)
	if sshPort > 0 && ipv6Plan.NetworkType != "ipv6_only" {
		sshSvcYAML := kubeVirtSSHServiceYAML(config.Name, sshPort)

		sshSvcCmd := fmt.Sprintf("cat << 'SVCEOF' | kubectl apply -f - 2>&1\n%s\nSVCEOF", sshSvcYAML)
		output, err = p.sshClient.Execute(sshSvcCmd)
		if err != nil {
			global.APP_LOG.Error("SSH Service创建失败",
				zap.String("output", utils.TruncateString(output, 1000)),
				zap.Error(err))
			if cleanupErr := p.sshDeleteInstance(context.Background(), config.Name); cleanupErr != nil {
				global.APP_LOG.Error("SSH Service创建失败后的KubeVirt资源清理失败",
					zap.String("name", utils.TruncateString(config.Name, 32)), zap.Error(cleanupErr))
			}
			p.deleteRoutedKubeVirtNAD(ipv6Plan)
			return fmt.Errorf("创建SSH Service失败: %w (kubectl output: %s)", err, utils.TruncateString(strings.TrimSpace(output), 2000))
		}
	}

	updateProgress(80, "配置端口转发")

	// Kubernetes Services track launcher Pod replacements; static Pod-IP DNAT does not.
	if startPort > 0 && endPort >= startPort && ipv6Plan.NetworkType != "ipv6_only" {
		for port := startPort; port <= endPort; port++ {
			if err := p.SetupStablePortMapping(ctx, config.Name, port, port, "both"); err != nil {
				_ = p.sshDeleteInstance(context.Background(), config.Name)
				_ = p.deleteRoutedKubeVirtNAD(ipv6Plan)
				return fmt.Errorf("create VM port Service: %w", err)
			}
		}
	}

	updateProgress(85, "等待虚拟机启动")

	// 等待VM进入Running状态。每镜像可覆写本阶段等待时间，旧记录继续
	// 使用原有180秒默认值。
	guestBootTimeout := utils.ResolveImageLifecycleTimeout(config.GuestBootTimeoutSeconds, kubeVirtGuestBootTimeout)
	guestBootDeadline := time.Now().Add(guestBootTimeout)
	var vmStarted bool
	for time.Now().Before(guestBootDeadline) {
		pollTimeout := min(time.Until(guestBootDeadline), 10*time.Second)
		statusOutput, err := p.sshClient.ExecuteWithTimeout(fmt.Sprintf(
			"kubectl get vmi %s -n %s -o jsonpath='{.status.phase}' 2>/dev/null", shellSingleQuote(config.Name), shellSingleQuote(Namespace)), pollTimeout)
		if err == nil && strings.TrimSpace(statusOutput) == "Running" {
			vmStarted = true
			break
		}
		if err := sleepWithContext(ctx, min(time.Until(guestBootDeadline), 3*time.Second)); err != nil {
			global.APP_LOG.Warn("KubeVirt虚拟机创建等待启动被取消，开始清理远端资源",
				zap.String("name", utils.TruncateString(config.Name, 32)),
				zap.Error(err))
			updateProgress(90, "创建已取消，正在清理KubeVirt资源")
			if cleanupErr := p.sshDeleteInstance(context.Background(), config.Name); cleanupErr != nil {
				global.APP_LOG.Error("KubeVirt虚拟机取消后清理失败",
					zap.String("name", utils.TruncateString(config.Name, 32)),
					zap.Error(cleanupErr))
			}
			return fmt.Errorf("waiting for KubeVirt VM start cancelled: %w", err)
		}
	}
	if !vmStarted {
		diagnostics := p.collectVMDiagnostics(ctx, config.Name)
		global.APP_LOG.Warn("KubeVirt虚拟机创建等待启动超时，开始清理远端资源",
			zap.String("name", utils.TruncateString(config.Name, 32)),
			zap.String("diagnostics", utils.TruncateString(diagnostics, 4000)))
		updateProgress(90, "启动超时，正在清理KubeVirt资源")
		if cleanupErr := p.sshDeleteInstance(context.Background(), config.Name); cleanupErr != nil {
			global.APP_LOG.Error("KubeVirt虚拟机启动超时后清理失败",
				zap.String("name", utils.TruncateString(config.Name, 32)),
				zap.Error(cleanupErr))
		}
		p.deleteRoutedKubeVirtNAD(ipv6Plan)
		return fmt.Errorf("VM '%s' did not reach Running state within %s; diagnostics: %s", config.Name, guestBootTimeout, utils.TruncateString(strings.TrimSpace(diagnostics), 8000))
	}

	updateProgress(95, "虚拟机创建完成")

	// 写入vmlog（不写入密码）
	logLine := fmt.Sprintf("%s %d %s %d %d %d %d %d %s",
		config.Name, sshPort, "***", cpu, memoryMB, diskGB, startPort, endPort, system)
	logCmd := fmt.Sprintf("printf '%%s\\n' %s >> /root/vmlog", shellSingleQuote(logLine))
	p.sshClient.Execute(logCmd)

	updateProgress(100, "KubeVirt虚拟机创建完成")
	return nil
}

func kubeVirtSSHServiceYAML(vmName string, sshPort int) string {
	return fmt.Sprintf(`apiVersion: v1
kind: Service
metadata:
  name: %s
  namespace: %s
spec:
  type: NodePort
  ipFamilyPolicy: SingleStack
  ipFamilies: [IPv4]
  selector:
    kubevirt.io/vm: %s
  ports:
    - name: ssh
      protocol: TCP
      port: 22
      targetPort: 22
      nodePort: %d`, yamlDoubleQuote(vmName+"-ssh"), yamlDoubleQuote(Namespace), yamlDoubleQuote(vmName), sshPort)
}

func kubeVirtDataVolumeYAML(dvName, vmName, resolvedURL string, diskGB int, storageClassName string) string {
	if storageClassName == "" {
		storageClassName = kubeVirtDefaultStorageClass
	}
	return fmt.Sprintf(`apiVersion: cdi.kubevirt.io/v1beta1
kind: DataVolume
metadata:
  name: %s
  namespace: %s
  labels:
    kubevirt.io/vm: %s
    app: kubevirt-vm
spec:
  source:
    http:
      url: %s
  storage:
    accessModes:
      - ReadWriteOnce
    resources:
      requests:
        storage: %dGi
    storageClassName: %s`,
		yamlDoubleQuote(dvName), yamlDoubleQuote(Namespace), yamlDoubleQuote(vmName), yamlDoubleQuote(resolvedURL), diskGB, yamlDoubleQuote(storageClassName))
}

func kubeVirtVMCloudInitUserData(hostname, password string) string {
	userPassword := strings.ReplaceAll(strings.ReplaceAll(password, "\r", ""), "\n", "")
	return fmt.Sprintf(`#cloud-config
hostname: %s
disable_root: false
ssh_pwauth: true
users:
  - default
  - name: root
    lock_passwd: false
    shell: /bin/bash
chpasswd:
  expire: false
  list:
    - %s
runcmd:
  - sed -i 's/^#*PermitRootLogin.*/PermitRootLogin yes/' /etc/ssh/sshd_config
  - sed -i 's/^#*PasswordAuthentication.*/PasswordAuthentication yes/' /etc/ssh/sshd_config
  - systemctl restart ssh 2>/dev/null || systemctl restart sshd 2>/dev/null || true
`, yamlDoubleQuote(hostname), yamlDoubleQuote("root:"+userPassword))
}

func (p *KubeVirtProvider) resolveDataVolumeStorageClass() (string, error) {
	provisioner, err := p.sshClient.Execute(fmt.Sprintf("kubectl get storageclass %s -o jsonpath='{.provisioner}' 2>/dev/null", shellSingleQuote(kubeVirtDefaultStorageClass)))
	if err != nil || strings.TrimSpace(provisioner) == "" {
		return "", fmt.Errorf("failed to locate %s storageclass for KubeVirt DataVolume imports: %w", kubeVirtDefaultStorageClass, err)
	}
	return kubeVirtDefaultStorageClass, nil
}

func (p *KubeVirtProvider) waitForDataVolumeImport(ctx context.Context, vmName, dvName string, timeout time.Duration, updateProgress func(int, string)) error {
	if timeout <= 0 {
		timeout = kubeVirtDataVolumeImportTimeout
	}
	startedAt := time.Now()
	deadline := startedAt.Add(timeout)
	executePoll := func(command string) (string, error) {
		remaining := time.Until(deadline)
		if remaining <= 0 {
			return "", context.DeadlineExceeded
		}
		return p.sshClient.ExecuteWithTimeout(command, min(remaining, 10*time.Second))
	}
	for attempt := 0; time.Now().Before(deadline); attempt++ {
		phaseOutput, phaseErr := executePoll(fmt.Sprintf(
			"kubectl get datavolume %s -n %s -o jsonpath='{.status.phase}' 2>/dev/null", shellSingleQuote(dvName), shellSingleQuote(Namespace)))
		if phaseErr == nil {
			phase := strings.TrimSpace(phaseOutput)
			if phase == "Succeeded" {
				updateProgress(65, "镜像导入完成")
				return nil
			}
			if phase == "Failed" {
				msgOutput, _ := p.sshClient.Execute(fmt.Sprintf(
					"kubectl get datavolume %s -n %s -o jsonpath='{.status.conditions[*].message}' 2>/dev/null", shellSingleQuote(dvName), shellSingleQuote(Namespace)))
				diagnostics := p.collectVMDiagnostics(ctx, vmName)
				return fmt.Errorf("DataVolume import failed: %s; diagnostics: %s", strings.TrimSpace(msgOutput), utils.TruncateString(strings.TrimSpace(diagnostics), 8000))
			}
		}

		if attempt%20 == 0 && attempt > 0 {
			elapsed := time.Since(startedAt)
			pct := 45 + int(elapsed*20/timeout)
			if pct > 65 {
				pct = 65
			}
			progressOutput, _ := executePoll(fmt.Sprintf(
				"kubectl get datavolume %s -n %s -o jsonpath='{.status.progress}' 2>/dev/null", shellSingleQuote(dvName), shellSingleQuote(Namespace)))
			progress := strings.TrimSpace(progressOutput)
			if progress == "" || progress == "N/A" {
				phaseOutput, _ := executePoll(fmt.Sprintf(
					"kubectl get datavolume %s -n %s -o jsonpath='{.status.phase}' 2>/dev/null", shellSingleQuote(dvName), shellSingleQuote(Namespace)))
				progress = strings.TrimSpace(phaseOutput)
			}
			if progress != "" {
				updateProgress(pct, fmt.Sprintf("镜像导入中 %s", progress))
			}
		}

		waitFor := min(time.Until(deadline), kubeVirtDataVolumeImportPollInterval)
		if waitFor <= 0 {
			break
		}
		if err := sleepWithContext(ctx, waitFor); err != nil {
			return fmt.Errorf("waiting for DataVolume import cancelled: %w", err)
		}
	}

	diagnostics := p.collectVMDiagnostics(ctx, vmName)
	return fmt.Errorf("DataVolume import timed out for '%s' (%s); diagnostics: %s", dvName, timeout, utils.TruncateString(strings.TrimSpace(diagnostics), 8000))
}

// mapKubeVirtStatus 映射KubeVirt状态
func mapKubeVirtStatus(status string) string {
	status = strings.ToLower(strings.TrimSpace(status))
	switch {
	case status == "running":
		return "running"
	case status == "stopped" || status == "off":
		return "stopped"
	case status == "starting":
		return "starting"
	case status == "provisioning":
		return "creating"
	case status == "terminating":
		return "stopping"
	case status == "error" || status == "crashloopbackoff":
		return "error"
	case status == "paused":
		return "paused"
	default:
		return "unknown"
	}
}

// parseConfigMB 解析实例配置中的内存/磁盘字符串为MB数值
// 支持格式: "512m", "512M", "512MB", "1g", "1G", "1GB", "512"（纯数字视为MB）
func parseConfigMB(s string) int {
	s = strings.TrimSpace(s)
	if s == "" {
		return 0
	}
	lower := strings.ToLower(s)
	switch {
	case strings.HasSuffix(lower, "mb"):
		n, _ := strconv.Atoi(strings.TrimSuffix(lower, "mb"))
		return n
	case strings.HasSuffix(lower, "m"):
		n, _ := strconv.Atoi(strings.TrimSuffix(lower, "m"))
		return n
	case strings.HasSuffix(lower, "gb"):
		n, _ := strconv.Atoi(strings.TrimSuffix(lower, "gb"))
		return n * 1024
	case strings.HasSuffix(lower, "g"):
		n, _ := strconv.Atoi(strings.TrimSuffix(lower, "g"))
		return n * 1024
	default:
		n, _ := strconv.Atoi(s)
		return n
	}
}

// parseConfigGB 解析实例配置中的磁盘字符串为GB数值（向上取整）
// 支持格式: "10240m", "10g", "10G", "10"（纯数字视为MB）
func parseConfigGB(s string) int {
	mb := parseConfigMB(s)
	if mb <= 0 {
		return 0
	}
	gb := (mb + 1023) / 1024
	if gb < 1 {
		gb = 1
	}
	return gb
}
