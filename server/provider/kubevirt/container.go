package kubevirt

import (
	"context"
	"encoding/json"
	"fmt"
	"path"
	"regexp"
	"strconv"
	"strings"
	"time"

	"oneclickvirt/global"
	"oneclickvirt/provider"
	"oneclickvirt/utils"

	"go.uber.org/zap"
)

type kubeVirtContainerPort struct {
	Name          string
	Protocol      string
	HostPort      int
	ContainerPort int
}

func (p *KubeVirtProvider) sshListK3sContainers(ctx context.Context) ([]provider.Instance, error) {
	if ctx != nil {
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		default:
		}
	}
	output, err := p.sshClient.Execute(fmt.Sprintf(
		"kubectl get deploy -n %s -l %s -o json 2>/dev/null",
		shellSingleQuote(Namespace), shellSingleQuote("oneclickvirt.io/type=container")))
	if err != nil {
		return nil, err
	}
	if strings.TrimSpace(output) == "" {
		return nil, nil
	}

	var result struct {
		Items []struct {
			Metadata struct {
				Name              string            `json:"name"`
				UID               string            `json:"uid"`
				CreationTimestamp time.Time         `json:"creationTimestamp"`
				Labels            map[string]string `json:"labels"`
			} `json:"metadata"`
			Spec struct {
				Replicas *int `json:"replicas"`
				Template struct {
					Spec struct {
						Containers []struct {
							Image     string `json:"image"`
							Resources struct {
								Limits struct {
									CPU    string `json:"cpu"`
									Memory string `json:"memory"`
								} `json:"limits"`
								Requests struct {
									CPU    string `json:"cpu"`
									Memory string `json:"memory"`
								} `json:"requests"`
							} `json:"resources"`
						} `json:"containers"`
					} `json:"spec"`
				} `json:"template"`
			} `json:"spec"`
			Status struct {
				ReadyReplicas int `json:"readyReplicas"`
				Replicas      int `json:"replicas"`
			} `json:"status"`
		} `json:"items"`
	}
	if err := json.Unmarshal([]byte(output), &result); err != nil {
		return nil, fmt.Errorf("failed to parse container deployment list: %w", err)
	}

	instances := make([]provider.Instance, 0, len(result.Items))
	for _, item := range result.Items {
		status := "stopped"
		desiredReplicas := 1
		if item.Spec.Replicas != nil {
			desiredReplicas = *item.Spec.Replicas
		}
		if desiredReplicas > 0 && item.Status.ReadyReplicas > 0 {
			status = "running"
		} else if desiredReplicas > 0 {
			status = "starting"
		}

		inst := provider.Instance{
			ID:       item.Metadata.UID,
			Name:     item.Metadata.Name,
			Type:     "container",
			Status:   status,
			Created:  item.Metadata.CreationTimestamp,
			Metadata: map[string]string{"backend": "k3s"},
		}
		if len(item.Spec.Template.Spec.Containers) > 0 {
			ctr := item.Spec.Template.Spec.Containers[0]
			inst.Image = ctr.Image
			if ctr.Resources.Limits.CPU != "" {
				inst.CPU = ctr.Resources.Limits.CPU
			} else {
				inst.CPU = ctr.Resources.Requests.CPU
			}
			if mem := ctr.Resources.Limits.Memory; mem != "" {
				inst.Memory = fmt.Sprintf("%d", parseMemoryString(mem))
			} else if mem := ctr.Resources.Requests.Memory; mem != "" {
				inst.Memory = fmt.Sprintf("%d", parseMemoryString(mem))
			}
		}
		instances = append(instances, inst)
	}
	return instances, nil
}

func (p *KubeVirtProvider) sshCreateK3sContainer(ctx context.Context, config provider.InstanceConfig, updateProgress func(int, string)) error {
	name := k8sResourceName(config.Name)
	if name == "" {
		return fmt.Errorf("invalid container name: %s", config.Name)
	}
	ipv6Plan, err := p.preflightKubeVirtIPv6(config)
	if err != nil {
		return err
	}
	if ipv6Plan.NetworkType == "ipv6_only" {
		return fmt.Errorf("KubeVirt Kubernetes 容器始终需要集群主 CNI，当前不支持严格的 ipv6_only；请使用 nat_ipv4_ipv6 或 KubeVirt 虚拟机")
	}
	nadReady := false
	creationSucceeded := false
	defer func() {
		if !creationSucceeded && nadReady {
			p.deleteRoutedKubeVirtNAD(ipv6Plan)
		}
	}()
	updateProgress(5, "开始创建KubeVirt容器")

	cpu := strings.TrimSpace(config.CPU)
	if cpu == "" {
		cpu = "1"
	}
	memoryMB := parseConfigMB(config.Memory)
	if memoryMB <= 0 {
		memoryMB = 256
	}
	password := "password"
	if config.Metadata != nil {
		if pw := strings.TrimSpace(config.Metadata["password"]); pw != "" {
			password = pw
		}
	}

	updateProgress(10, "确保K3s命名空间存在")
	p.sshClient.Execute(fmt.Sprintf("kubectl create namespace %s 2>/dev/null || true", shellSingleQuote(Namespace)))
	p.sshClient.Execute(fmt.Sprintf("mkdir -p %s", shellSingleQuote(VMLogDir)))
	if ipv6Plan.Routed != nil {
		nadYAML, nadErr := kubeVirtRoutedNADYAML(ipv6Plan)
		if nadErr != nil {
			return nadErr
		}
		updateProgress(15, "创建Multus隧道IPv6网络")
		nadCmd := fmt.Sprintf("cat << 'NADEOF' | kubectl apply -f - 2>&1\n%s\nNADEOF", nadYAML)
		if output, applyErr := p.sshClient.Execute(nadCmd); applyErr != nil {
			return fmt.Errorf("创建KubeVirt容器隧道IPv6网络失败: %w (kubectl output: %s)", applyErr, utils.TruncateString(strings.TrimSpace(output), 2000))
		}
		nadReady = true
	}

	updateProgress(20, "准备容器镜像")
	imageRef, err := p.prepareK3sContainerImage(ctx, config, name, updateProgress)
	if err != nil {
		return err
	}

	ports := parseKubeVirtContainerPorts(config.Ports)
	deploymentYAML := kubeVirtContainerDeploymentYAML(name, imageRef, password, cpu, memoryMB, ports, ipv6Plan)

	updateProgress(45, "创建K3s Deployment")
	p.sshClient.Execute(fmt.Sprintf("kubectl delete deploy %s -n %s --ignore-not-found=true 2>/dev/null", shellSingleQuote(name), shellSingleQuote(Namespace)))
	deployCmd := fmt.Sprintf("cat << 'DEPLOYEOF' | kubectl apply -f - 2>&1\n%s\nDEPLOYEOF", deploymentYAML)
	initDeadline := time.Now().Add(utils.ResolveImageLifecycleTimeout(config.InstanceInitTimeoutSeconds, utils.DefaultImageLifecycleTimeouts("kubevirt", "container").InstanceInit))
	output, err := utils.ExecuteShellCommandWithLifecycleDeadline(ctx, p.sshClient, deployCmd, initDeadline, "KubeVirt Deployment")
	if err != nil {
		global.APP_LOG.Error("KubeVirt容器Deployment创建失败", zap.String("name", config.Name), zap.String("output", utils.TruncateString(output, 500)), zap.Error(err))
		return fmt.Errorf("failed to create k3s deployment: %w (kubectl output: %s)", err, utils.TruncateString(strings.TrimSpace(output), 1200))
	}

	if len(ports) > 0 {
		updateProgress(60, "创建K3s NodePort Service")
		svcYAML := buildKubeVirtContainerServiceYAML(name, ports)
		p.sshClient.Execute(fmt.Sprintf("kubectl delete svc %s -n %s --ignore-not-found=true 2>/dev/null", shellSingleQuote(name+"-ports"), shellSingleQuote(Namespace)))
		svcCmd := fmt.Sprintf("cat << 'SVCEOF' | kubectl apply -f - 2>&1\n%s\nSVCEOF", svcYAML)
		output, err = utils.ExecuteShellCommandWithLifecycleDeadline(ctx, p.sshClient, svcCmd, initDeadline, "KubeVirt Service")
		if err != nil {
			global.APP_LOG.Warn("KubeVirt容器Service创建失败", zap.String("name", config.Name), zap.String("output", utils.TruncateString(output, 500)), zap.Error(err))
			return fmt.Errorf("failed to create k3s service: %w (kubectl output: %s)", err, utils.TruncateString(strings.TrimSpace(output), 1200))
		}
	}

	updateProgress(80, "等待K3s容器就绪")
	bootTimeout := utils.ResolveImageLifecycleTimeout(config.GuestBootTimeoutSeconds, kubeVirtGuestBootTimeout)
	rolloutCmd := fmt.Sprintf("kubectl rollout status deploy/%s -n %s --timeout=%ds 2>&1", shellSingleQuote(name), shellSingleQuote(Namespace), int(bootTimeout.Seconds()))
	output, err = utils.ExecuteShellCommandTimeoutContext(ctx, p.sshClient, rolloutCmd, bootTimeout)
	if err != nil {
		diagnostics := p.collectK3sContainerDiagnostics(ctx, name)
		_ = p.sshDeleteK3sContainer(context.Background(), name)
		return fmt.Errorf("container %s did not become ready: %w (output: %s; diagnostics: %s)", name, err, utils.TruncateString(strings.TrimSpace(output), 1200), utils.TruncateString(strings.TrimSpace(diagnostics), 8000))
	}

	logLine := fmt.Sprintf("%s %s %s", name, "***", imageRef)
	p.sshClient.Execute(fmt.Sprintf("printf '%%s\\n' %s >> /root/vmlog", shellSingleQuote(logLine)))
	creationSucceeded = true
	updateProgress(100, "KubeVirt容器创建完成")
	return nil
}

func (p *KubeVirtProvider) prepareK3sContainerImage(ctx context.Context, config provider.InstanceConfig, name string, updateProgress func(int, string)) (string, error) {
	if ctx != nil {
		select {
		case <-ctx.Done():
			return "", ctx.Err()
		default:
		}
	}
	if strings.TrimSpace(config.ImageURL) == "" {
		return normalizeK3sImageRef(config.Image), nil
	}
	resolvedURL := config.ImageURL
	if config.UseCDN && (strings.Contains(config.ImageURL, "github.com/") || strings.Contains(config.ImageURL, "raw.githubusercontent.com/")) {
		if cdnURL := utils.GetCDNURL(p.sshClient, config.ImageURL, "KubeVirt-K3s"); cdnURL != "" {
			resolvedURL = cdnURL
		}
	}
	targetRef := fmt.Sprintf("localhost/oneclickvirt/%s:latest", name)
	dest := path.Join("/var/lib/oneclickvirt/k3s-images", name+".tar.gz")
	importTimeout := utils.ResolveImageLifecycleTimeout(config.ImageImportTimeoutSeconds, kubeVirtDataVolumeImportTimeout)
	script := fmt.Sprintf(`set -e
umask 077
image_dir=%s
dest=%s
target_ref=%s
load_log="${dest}.import.log"
mkdir -p "$image_dir"
rm -f "$load_log"
if command -v curl >/dev/null 2>&1; then
  curl -fsSL --connect-timeout 15 --max-time %[4]d --retry 2 --retry-delay 2 --retry-max-time %[4]d -o "$dest" %s
else
  timeout %[4]d wget -q --timeout=30 --tries=3 -O "$dest" %s
fi
if [ ! -s "$dest" ]; then
  echo "downloaded container image is empty: $dest" >&2
  exit 1
fi
import_src="$dest"
case "$dest" in
  *.gz)
    if gzip -t "$dest" >/dev/null 2>&1; then
      import_src="${dest%%.gz}"
      gzip -dc "$dest" > "$import_src"
    else
      echo "downloaded container image is not a valid gzip archive: $dest" >&2
      file "$dest" 2>&1 || true
      exit 1
    fi
    ;;
esac
%s
if command -v k3s >/dev/null 2>&1; then
  run_ctr_import "k3s ctr" k3s ctr -n k8s.io
elif command -v ctr >/dev/null 2>&1; then
  run_ctr_import "ctr" ctr -n k8s.io
elif command -v nerdctl >/dev/null 2>&1; then
  run_loader "nerdctl -n k8s.io load" nerdctl -n k8s.io load -i "$import_src"
  loaded=$(awk '/Loaded image:/ {print $3; exit}' "$load_log")
  [ -n "$loaded" ] || { echo "nerdctl did not identify an imported image" >&2; exit 1; }
  run_loader "nerdctl -n k8s.io tag" nerdctl -n k8s.io tag "$loaded" "$target_ref"
  nerdctl -n k8s.io image inspect "$target_ref" >/dev/null
else
  echo "container image runtime not found" >&2
  exit 1
fi
printf '%%s' "$target_ref"`, shellSingleQuote("/var/lib/oneclickvirt/k3s-images"), shellSingleQuote(dest), shellSingleQuote(targetRef),
		int(importTimeout.Seconds()), shellSingleQuote(resolvedURL), kubeVirtContainerImageLoaderFunction())
	updateProgress(30, "下载并导入K3s容器镜像")
	output, err := utils.ExecuteShellCommandTimeoutContext(ctx, p.sshClient, script, importTimeout)
	if err != nil {
		return "", fmt.Errorf("failed to import k3s container image: %w (output: %s)", err, utils.TruncateString(output, 1200))
	}
	return targetRef, nil
}

func normalizeK3sImageRef(image string) string {
	image = strings.TrimSpace(image)
	if image == "" {
		return "alpine:latest"
	}
	if strings.Contains(image, "/") || strings.Contains(image, ":") {
		return image
	}
	if strings.HasPrefix(image, "spiritlhl-") {
		system := strings.TrimPrefix(image, "spiritlhl-")
		switch system {
		case "ubuntu", "debian", "alpine", "almalinux", "rockylinux", "openeuler":
			// Maintained SSH-capable images moved to the organization GHCR
			// manifest; the legacy Docker Hub per-system repositories are gone.
			return "ghcr.io/oneclickvirt/docker:" + system
		}
		return "spiritlhl/" + system + ":latest"
	}
	return image + ":latest"
}

func parseKubeVirtContainerPorts(ports []string) []kubeVirtContainerPort {
	seen := map[string]bool{}
	parsed := make([]kubeVirtContainerPort, 0, len(ports))
	for _, raw := range ports {
		raw = strings.TrimSpace(raw)
		if raw == "" {
			continue
		}
		proto := "TCP"
		if before, after, ok := strings.Cut(raw, "/"); ok {
			raw = before
			proto = strings.ToUpper(strings.TrimSpace(after))
		}
		if proto != "TCP" && proto != "UDP" {
			proto = "TCP"
		}
		parts := strings.Split(raw, ":")
		if len(parts) < 2 {
			continue
		}
		hostStr := parts[len(parts)-2]
		guestStr := parts[len(parts)-1]
		hostPort, hostErr := strconv.Atoi(hostStr)
		guestPort, guestErr := strconv.Atoi(guestStr)
		if hostErr != nil || guestErr != nil || hostPort <= 0 || guestPort <= 0 {
			continue
		}
		key := fmt.Sprintf("%d/%d/%s", hostPort, guestPort, proto)
		if seen[key] {
			continue
		}
		seen[key] = true
		name := fmt.Sprintf("p%d-%s", guestPort, strings.ToLower(proto))
		parsed = append(parsed, kubeVirtContainerPort{Name: name, Protocol: proto, HostPort: hostPort, ContainerPort: guestPort})
	}
	return parsed
}

func buildKubeVirtContainerPortsYAML(ports []kubeVirtContainerPort) string {
	if len(ports) == 0 {
		return ""
	}
	var b strings.Builder
	b.WriteString("\n          ports:")
	seenNames := map[string]int{}
	for _, p := range ports {
		name := p.Name
		if seenNames[name] > 0 {
			name = fmt.Sprintf("%s-%d", name, seenNames[p.Name]+1)
		}
		seenNames[p.Name]++
		b.WriteString(fmt.Sprintf("\n            - name: %s\n              containerPort: %d\n              protocol: %s", yamlDoubleQuote(name), p.ContainerPort, p.Protocol))
	}
	return b.String()
}

func buildKubeVirtContainerResourcesYAML(cpu string, memoryMB int) string {
	limitMemory := fmt.Sprintf("%dMi", memoryMB)
	requestMemoryMB := memoryMB
	if requestMemoryMB <= 0 || requestMemoryMB > 128 {
		requestMemoryMB = 128
	}
	requestMemory := fmt.Sprintf("%dMi", requestMemoryMB)
	return fmt.Sprintf(`
          resources:
            requests:
              cpu: "100m"
              memory: %s
            limits:
              cpu: %s
              memory: %s`, yamlDoubleQuote(requestMemory), yamlDoubleQuote(cpu), yamlDoubleQuote(limitMemory))
}

// kubeVirtContainerDeploymentYAML keeps the optional Multus annotation and
// node selector structurally aligned with the Pod template. It is separate
// from the remote create flow so malformed YAML is caught in unit tests.
func kubeVirtContainerDeploymentYAML(name, imageRef, password, cpu string, memoryMB int, ports []kubeVirtContainerPort, plan routedKubeVirtIPv6Plan) string {
	containerPortsYAML := buildKubeVirtContainerPortsYAML(ports)
	resourcesYAML := buildKubeVirtContainerResourcesYAML(cpu, memoryMB)
	podAnnotations := ""
	if annotation := kubeVirtRoutedNetworkAnnotation(plan); annotation != "" {
		podAnnotations = fmt.Sprintf("\n      annotations:\n        k8s.v1.cni.cncf.io/networks: %s", yamlDoubleQuote(annotation))
	}
	nodeSelector := ""
	if plan.Routed != nil && plan.NodeName != "" {
		nodeSelector = fmt.Sprintf("      nodeSelector:\n        kubernetes.io/hostname: %s\n", yamlDoubleQuote(plan.NodeName))
	}
	return fmt.Sprintf(`apiVersion: apps/v1
kind: Deployment
metadata:
  name: %s
  namespace: %s
  labels:
    app: %s
    oneclickvirt.io/instance: %s
    oneclickvirt.io/type: container
spec:
  replicas: 1
  strategy:
    type: Recreate
  selector:
    matchLabels:
      app: %s
      oneclickvirt.io/instance: %s
  template:
    metadata:
      labels:
        app: %s
        oneclickvirt.io/instance: %s
        oneclickvirt.io/type: container%s
    spec:
%s      containers:
        - name: main
          image: %s
          imagePullPolicy: IfNotPresent
          env:
            - name: ONECLICKVIRT_ROOT_PASSWORD
              value: %s
          command: ["/bin/sh", "-c"]
          args:
            - |
%s%s%s`, yamlDoubleQuote(name), yamlDoubleQuote(Namespace), yamlDoubleQuote(name), yamlDoubleQuote(name),
		yamlDoubleQuote(name), yamlDoubleQuote(name), yamlDoubleQuote(name), yamlDoubleQuote(name), podAnnotations, nodeSelector, yamlDoubleQuote(imageRef), yamlDoubleQuote(password),
		indentBlock(buildKubeVirtContainerStartupScript(), 14), containerPortsYAML, resourcesYAML)
}

func buildKubeVirtContainerStartupScript() string {
	return `set +e
printf 'root:%s\n' "${ONECLICKVIRT_ROOT_PASSWORD:-password}" | chpasswd 2>/dev/null || true
sed -i 's/^#*PermitRootLogin.*/PermitRootLogin yes/' /etc/ssh/sshd_config 2>/dev/null || true
sed -i 's/^#*PasswordAuthentication.*/PasswordAuthentication yes/' /etc/ssh/sshd_config 2>/dev/null || true
mkdir -p /run/sshd /var/run/sshd 2>/dev/null || true
if command -v sshd >/dev/null 2>&1; then
  /usr/sbin/sshd -D || /usr/sbin/sshd || true
elif command -v dropbear >/dev/null 2>&1; then
  dropbear -F -E || dropbear || true
fi
tail -f /dev/null`
}

func buildKubeVirtContainerServiceYAML(name string, ports []kubeVirtContainerPort) string {
	var b strings.Builder
	b.WriteString(fmt.Sprintf(`apiVersion: v1
kind: Service
metadata:
  name: %s
  namespace: %s
  labels:
    app: %s
    oneclickvirt.io/instance: %s
spec:
  type: NodePort
  selector:
    app: %s
    oneclickvirt.io/instance: %s
  ports:`, yamlDoubleQuote(name+"-ports"), yamlDoubleQuote(Namespace), yamlDoubleQuote(name), yamlDoubleQuote(name), yamlDoubleQuote(name), yamlDoubleQuote(name)))
	seenNames := map[string]int{}
	for _, p := range ports {
		portName := p.Name
		if seenNames[portName] > 0 {
			portName = fmt.Sprintf("%s-%d", portName, seenNames[p.Name]+1)
		}
		seenNames[p.Name]++
		b.WriteString(fmt.Sprintf(`
    - name: %s
      protocol: %s
      port: %d
      targetPort: %d
      nodePort: %d`, yamlDoubleQuote(portName), p.Protocol, p.ContainerPort, p.ContainerPort, p.HostPort))
	}
	return b.String()
}

func (p *KubeVirtProvider) collectK3sContainerDiagnostics(ctx context.Context, name string) string {
	commands := []struct {
		label string
		cmd   string
	}{
		{"pods", fmt.Sprintf("kubectl get pods -n %s -l %s -o wide 2>&1", shellSingleQuote(Namespace), shellSingleQuote("app="+name))},
		{"pod describe", fmt.Sprintf("kubectl describe pods -n %s -l %s 2>&1", shellSingleQuote(Namespace), shellSingleQuote("app="+name))},
		{"pod logs", fmt.Sprintf("kubectl logs -n %s -l %s --all-containers --tail=120 2>&1", shellSingleQuote(Namespace), shellSingleQuote("app="+name))},
		{"namespace events", fmt.Sprintf("kubectl get events -n %s --sort-by=.lastTimestamp 2>&1 | tail -120", shellSingleQuote(Namespace))},
		{"deployment describe", fmt.Sprintf("kubectl describe deploy %s -n %s 2>&1", shellSingleQuote(name), shellSingleQuote(Namespace))},
		{"deployment yaml", fmt.Sprintf("kubectl get deploy %s -n %s -o yaml 2>&1", shellSingleQuote(name), shellSingleQuote(Namespace))},
		{"service yaml", fmt.Sprintf("kubectl get svc %s -n %s -o yaml 2>&1", shellSingleQuote(name+"-ports"), shellSingleQuote(Namespace))},
	}
	var parts []string
	for _, command := range commands {
		output, err := utils.ExecuteShellCommandContext(ctx, p.sshClient, command.cmd)
		if trimmed := strings.TrimSpace(output); trimmed != "" {
			parts = append(parts, fmt.Sprintf("[%s]\n%s", command.label, trimmed))
		}
		if err != nil {
			parts = append(parts, fmt.Sprintf("[%s error]\n%v", command.label, err))
		}
	}
	return strings.Join(parts, "\n\n")
}

func indentBlock(s string, spaces int) string {
	prefix := strings.Repeat(" ", spaces)
	lines := strings.Split(strings.TrimRight(s, "\n"), "\n")
	for i, line := range lines {
		lines[i] = prefix + line
	}
	return strings.Join(lines, "\n")
}

func k8sResourceName(name string) string {
	name = strings.ToLower(strings.TrimSpace(name))
	re := regexp.MustCompile(`[^a-z0-9-]+`)
	name = re.ReplaceAllString(name, "-")
	name = strings.Trim(name, "-")
	if len(name) > 50 {
		name = strings.Trim(name[:50], "-")
	}
	return name
}

func (p *KubeVirtProvider) sshK3sContainerExists(ctx context.Context, id string) (bool, error) {
	name := k8sResourceName(id)
	if name == "" {
		return false, nil
	}
	output, err := utils.ExecuteShellCommandContext(ctx, p.sshClient, fmt.Sprintf(
		"kubectl get deploy %s -n %s --ignore-not-found=true -o name 2>&1",
		shellSingleQuote(name), shellSingleQuote(Namespace)))
	if err != nil {
		return false, err
	}
	found := strings.TrimSpace(utils.StripTerminalCSI(output))
	if found == "" {
		return false, nil
	}
	if found != "deployment.apps/"+name {
		return false, fmt.Errorf("unexpected backend discovery output: %q", utils.TruncateString(found, 300))
	}
	return true, nil
}

func (p *KubeVirtProvider) sshScaleK3sContainer(ctx context.Context, id string, replicas int) error {
	name := k8sResourceName(id)
	if name == "" {
		return fmt.Errorf("invalid container name: %s", id)
	}
	output, err := utils.ExecuteShellCommandContext(ctx, p.sshClient, fmt.Sprintf(
		"kubectl scale deploy/%s -n %s --replicas=%d 2>&1",
		shellSingleQuote(name), shellSingleQuote(Namespace), replicas))
	if err != nil {
		return fmt.Errorf("failed to scale KubeVirt container %s: %w (output: %s)", id, err, utils.TruncateString(output, 300))
	}
	if replicas <= 0 {
		// Scale is asynchronous. Wait until terminating pods have disappeared
		// before a subsequent start can create overlapping workloads.
		if ctx == nil {
			ctx = context.Background()
		}
		deployment, err := utils.ExecuteShellCommandContext(ctx, p.sshClient, fmt.Sprintf("kubectl get deploy %s -n %s -o json", shellSingleQuote(name), shellSingleQuote(Namespace)))
		if err != nil {
			return fmt.Errorf("read deployment selector: %w", err)
		}
		selector, err := deploymentPodSelector(deployment)
		if err != nil {
			return fmt.Errorf("read deployment selector: %w", err)
		}
		waitCtx, cancel := context.WithTimeout(ctx, 2*time.Minute)
		defer cancel()
		for {
			pods, err := utils.ExecuteShellCommandContext(waitCtx, p.sshClient, fmt.Sprintf("kubectl get pods -n %s -l %s -o name", shellSingleQuote(Namespace), shellSingleQuote(selector)))
			if err != nil {
				return fmt.Errorf("verify container stop: %w", err)
			}
			if strings.TrimSpace(pods) == "" {
				return nil
			}
			if err := utils.SleepContext(waitCtx, time.Second); err != nil {
				return fmt.Errorf("container pods still terminating: %w", err)
			}
		}
	}
	for i := 0; i < 60; i++ {
		ready, err := utils.ExecuteShellCommandContext(ctx, p.sshClient, fmt.Sprintf(
			"kubectl get deploy %s -n %s -o jsonpath='{.status.readyReplicas}' 2>/dev/null",
			shellSingleQuote(name), shellSingleQuote(Namespace)))
		if err == nil && strings.TrimSpace(ready) != "" && strings.TrimSpace(ready) != "0" {
			return nil
		}
		if err := sleepWithContext(ctx, 3*time.Second); err != nil {
			return fmt.Errorf("waiting for KubeVirt container '%s' to start cancelled: %w", id, err)
		}
	}
	return fmt.Errorf("KubeVirt container '%s' did not become ready within timeout; diagnostics: %s", id, utils.TruncateString(strings.TrimSpace(p.collectK3sContainerDiagnostics(ctx, name)), 8000))
}

func (p *KubeVirtProvider) sshDeleteK3sContainer(ctx context.Context, id string) error {
	name := k8sResourceName(id)
	if name == "" {
		return fmt.Errorf("invalid container name: %s", id)
	}
	global.APP_LOG.Info("开始删除KubeVirt容器", zap.String("id", utils.TruncateString(id, 32)))
	if err := p.deleteKubeVirtResource(ctx, fmt.Sprintf("kubectl delete deploy %s -n %s --ignore-not-found=true 2>&1", shellSingleQuote(name), shellSingleQuote(Namespace)), "删除KubeVirt容器Deployment"); err != nil {
		return err
	}
	if err := p.deleteKubeVirtResource(ctx, fmt.Sprintf("kubectl delete svc %s -n %s --ignore-not-found=true 2>&1", shellSingleQuote(name+"-ports"), shellSingleQuote(Namespace)), "删除KubeVirt容器Service"); err != nil {
		return err
	}
	if _, err := utils.ExecuteShellCommandContext(ctx, p.sshClient, fmt.Sprintf("grep -Fv %s /root/vmlog > /root/vmlog.tmp 2>/dev/null && mv /root/vmlog.tmp /root/vmlog || true", shellSingleQuote(name+" "))); err != nil && ctx.Err() != nil {
		return ctx.Err()
	}
	if err := sleepWithContext(ctx, 2*time.Second); err != nil {
		return fmt.Errorf("waiting after deleting KubeVirt container cancelled: %w", err)
	}
	output, err := utils.ExecuteShellCommandContext(ctx, p.sshClient, fmt.Sprintf("kubectl get deploy %s -n %s 2>&1", shellSingleQuote(name), shellSingleQuote(Namespace)))
	if kubeVirtNotFound(output, err) {
		if cleanupErr := p.deleteRoutedKubeVirtNADByInstance(ctx, name); cleanupErr != nil {
			return cleanupErr
		}
		global.APP_LOG.Info("KubeVirt容器删除成功", zap.String("id", utils.TruncateString(id, 32)))
		return nil
	}
	if err != nil {
		return fmt.Errorf("验证KubeVirt容器删除状态失败: %w (output: %s)", err, utils.TruncateString(strings.TrimSpace(output), 1000))
	}
	return fmt.Errorf("KubeVirt container %s still exists after deletion", id)
}

// Preserve the failed loader status before the shell if statement resets it.
func kubeVirtContainerImageLoaderFunction() string {
	return `run_loader() {
  desc="$1"
  shift
  rm -f "$load_log"
  if "$@" >"$load_log" 2>&1; then
    return 0
  else
    rc=$?
  fi
  echo "loader failed: $desc (rc=$rc)" >&2
  if [ -s "$load_log" ]; then cat "$load_log" >&2; fi
  return "$rc"
}
run_ctr_import() {
  description="$1"
  shift
  # Modern containerd can name the imported OCI index directly. This avoids
  # relying on progress text (old: unpacking; new: saved).
  if "$@" images import --help 2>/dev/null | grep -q -- '--index-name'; then
    run_loader "$description images import" "$@" images import --index-name "$target_ref" "$import_src" || return $?
  else
    run_loader "$description images import" "$@" images import "$import_src" || return $?
    loaded=$(awk '/^[[:space:]]*unpacking[[:space:]]/ {print $2; exit}' "$load_log")
    [ -n "$loaded" ] || { echo "legacy ctr did not identify an imported image" >&2; return 1; }
    run_loader "$description images tag" "$@" images tag "$loaded" "$target_ref" || return $?
  fi
  # A successful import is insufficient if the name the Pod will use is absent.
  references=$("$@" images list -q) || return $?
  printf '%s\n' "$references" | grep -Fqx -- "$target_ref" || {
    echo "imported image target reference is unavailable" >&2
    return 1
  }
}`
}
