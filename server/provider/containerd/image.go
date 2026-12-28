package containerd

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"time"

	"oneclickvirt/global"
	"oneclickvirt/provider"
	"oneclickvirt/utils"

	"go.uber.org/zap"
)

func containerdPlatformFromArch(arch string) string {
	a := strings.ToLower(strings.TrimSpace(arch))
	switch a {
	case "amd64", "x86_64":
		return "linux/amd64"
	case "arm64", "aarch64":
		return "linux/arm64"
	case "arm", "armv7", "armv7l":
		return "linux/arm/v7"
	default:
		return "linux/amd64"
	}
}

func (c *ContainerdProvider) containerdPlatform() string {
	return containerdPlatformFromArch(c.config.Architecture)
}

// sshListImages 列出所有镜像
func (c *ContainerdProvider) sshListImages(ctx context.Context) ([]provider.Image, error) {
	output, err := c.sshClient.ExecuteWithLogging(cliName+" images --format '{{.Repository}}|{{.Tag}}|{{.ID}}|{{.Size}}|{{.CreatedAt}}'", "CONTAINERD_IMAGES")
	if err != nil {
		return nil, err
	}

	images := parseContainerdImageList(output)
	global.APP_LOG.Info("获取Containerd镜像列表成功", zap.Int("count", len(images)))
	return images, nil
}

func parseContainerdImageList(output string) []provider.Image {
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
func (c *ContainerdProvider) sshPullImage(ctx context.Context, image string) error {
	return c.sshPullImageWithTimeout(ctx, image, 30*time.Minute)
}

func (c *ContainerdProvider) sshPullImageWithTimeout(ctx context.Context, image string, timeout time.Duration) error {
	pullCmd := fmt.Sprintf("%s pull --platform=%s %s", cliName, shellSingleQuote(c.containerdPlatform()), shellSingleQuote(image))
	output, err := c.sshClient.ExecuteWithTimeout(pullCmd, timeout)
	if err != nil {
		global.APP_LOG.Error("Containerd镜像拉取失败",
			zap.String("image", utils.TruncateString(image, 64)),
			zap.String("output", utils.TruncateString(output, 500)),
			zap.Error(err))
		return fmt.Errorf("failed to pull image %s: %w; output: %s", image, err, output)
	}
	global.APP_LOG.Info("Containerd镜像拉取成功", zap.String("image", utils.TruncateString(image, 64)))
	return nil
}

// sshDeleteImage 删除镜像
func (c *ContainerdProvider) sshDeleteImage(ctx context.Context, id string) error {
	output, err := c.sshClient.Execute(fmt.Sprintf("%s rmi -f %s", cliName, shellSingleQuote(id)))
	if err != nil {
		return fmt.Errorf("failed to delete image %s: %w; output: %s", id, err, output)
	}
	global.APP_LOG.Info("Containerd镜像删除成功", zap.String("id", utils.TruncateString(id, 32)))
	return nil
}

// loadImageToContainerd 加载镜像到Containerd
// containerd/nerdctl 2.x 对多架构 archive 必须显式指定 platform，否则可能报
// "unable to initialize unpacker: no unpack platforms defined"。
func (c *ContainerdProvider) loadImageToContainerd(imagePath, targetImageName string, timeoutOverride ...time.Duration) error {
	platform := c.containerdPlatform()
	loadCmd := fmt.Sprintf("%s load --platform=%s --input=%s", cliName, shellSingleQuote(platform), shellSingleQuote(imagePath))
	timeout := 30 * time.Minute
	if len(timeoutOverride) > 0 && timeoutOverride[0] > 0 {
		timeout = timeoutOverride[0]
	}
	importDeadline := time.Now().Add(timeout)
	remaining, remainingErr := utils.RemainingImageLifecycleTimeout(importDeadline, "Containerd镜像导入")
	if remainingErr != nil {
		return remainingErr
	}
	output, err := c.sshClient.ExecuteWithTimeout(loadCmd, remaining)
	if err != nil {
		global.APP_LOG.Warn("Containerd nerdctl load失败，尝试ctr --local导入",
			zap.String("imagePath", utils.TruncateString(imagePath, 64)),
			zap.String("platform", platform),
			zap.String("output", utils.TruncateString(output, 500)),
			zap.Error(err))

		ctrCmd := fmt.Sprintf("command -v ctr >/dev/null 2>&1 && ctr images import --local --platform %s %s", shellSingleQuote(platform), shellSingleQuote(imagePath))
		remaining, remainingErr = utils.RemainingImageLifecycleTimeout(importDeadline, "Containerd镜像导入")
		if remainingErr != nil {
			return fmt.Errorf("nerdctl导入失败且Containerd镜像导入阶段已超时: %w", remainingErr)
		}
		ctrOutput, ctrErr := c.sshClient.ExecuteWithTimeout(ctrCmd, remaining)
		if ctrErr != nil {
			global.APP_LOG.Error("Containerd镜像加载失败",
				zap.String("imagePath", utils.TruncateString(imagePath, 64)),
				zap.String("platform", platform),
				zap.String("nerdctlOutput", utils.TruncateString(output, 500)),
				zap.String("ctrOutput", utils.TruncateString(ctrOutput, 500)),
				zap.Error(ctrErr))
			return fmt.Errorf("failed to load image from %s: nerdctl: %v; nerdctl output: %s; ctr: %w; ctr output: %s", imagePath, err, output, ctrErr, ctrOutput)
		}
		output = ctrOutput
	}

	loadedImageNames := containerdLoadedImageCandidates(output)
	for _, loadedImageName := range loadedImageNames {
		if err := c.ensureContainerdImageTag(loadedImageName, targetImageName); err == nil {
			if c.imageRefExists(containerdRuntimeImageRef(targetImageName)) {
				global.APP_LOG.Debug("Containerd镜像打标成功",
					zap.String("loadedImageName", utils.TruncateString(loadedImageName, 64)),
					zap.String("targetImageName", utils.TruncateString(targetImageName, 64)),
					zap.String("runtimeImageRef", utils.TruncateString(containerdRuntimeImageRef(targetImageName), 80)))
				return nil
			}
		} else {
			global.APP_LOG.Warn("Containerd镜像候选打标失败",
				zap.String("loadedImageName", utils.TruncateString(loadedImageName, 64)),
				zap.String("targetImageName", utils.TruncateString(targetImageName, 64)),
				zap.Error(err))
		}
	}
	if !c.imageRefExists(containerdRuntimeImageRef(targetImageName)) {
		return fmt.Errorf("loaded containerd image did not create expected runtime tag %s; load output: %s", containerdRuntimeImageRef(targetImageName), output)
	}

	global.APP_LOG.Debug("Containerd镜像加载成功",
		zap.String("imagePath", utils.TruncateString(imagePath, 64)),
		zap.Strings("loadedImageNames", loadedImageNames),
		zap.String("targetImageName", utils.TruncateString(targetImageName, 64)),
		zap.String("runtimeImageRef", utils.TruncateString(containerdRuntimeImageRef(targetImageName), 80)))
	return nil
}

func containerdLoadedImageCandidates(output string) []string {
	seen := make(map[string]struct{})
	candidates := make([]string, 0, 4)
	add := func(candidate string) {
		candidate = strings.TrimSpace(candidate)
		candidate = strings.TrimSuffix(candidate, "...")
		candidate = strings.TrimSuffix(candidate, ",")
		if candidate == "" {
			return
		}
		if _, ok := seen[candidate]; ok {
			return
		}
		seen[candidate] = struct{}{}
		candidates = append(candidates, candidate)
	}

	lines := strings.Split(output, "\n")
	for _, line := range lines {
		line = strings.TrimSpace(line)
		if strings.Contains(line, "Loaded image:") {
			parts := strings.SplitN(line, "Loaded image:", 2)
			if len(parts) == 2 {
				add(parts[1])
			}
			continue
		}
		if strings.HasPrefix(line, "unpacking ") {
			parts := strings.Fields(line)
			if len(parts) >= 2 {
				add(parts[1])
			}
		}
	}
	return candidates
}

func containerdRefWithImplicitLatest(imageName string) string {
	if imageName == "" || strings.Contains(imageName, "@") {
		return imageName
	}
	lastSlash := strings.LastIndex(imageName, "/")
	lastColon := strings.LastIndex(imageName, ":")
	if lastColon > lastSlash {
		return imageName
	}
	return imageName + ":latest"
}

func containerdTrimDockerHubPrefix(imageName string) string {
	imageName = strings.TrimSpace(imageName)
	imageName = strings.TrimPrefix(imageName, "docker.io/library/")
	imageName = strings.TrimPrefix(imageName, "docker.io/")
	return imageName
}

func containerdRefPathWithoutTag(imageName string) string {
	if at := strings.Index(imageName, "@"); at >= 0 {
		imageName = imageName[:at]
	}
	lastSlash := strings.LastIndex(imageName, "/")
	lastColon := strings.LastIndex(imageName, ":")
	if lastColon > lastSlash {
		return imageName[:lastColon]
	}
	return imageName
}

func containerdRuntimeImageRef(imageName string) string {
	raw := strings.TrimSpace(imageName)
	if strings.HasPrefix(raw, "docker.io/") && !strings.HasPrefix(raw, "docker.io/library/") {
		return containerdRefWithImplicitLatest(raw)
	}
	ref := containerdRefWithImplicitLatest(containerdTrimDockerHubPrefix(raw))
	if ref == "" || strings.Contains(ref, "@") {
		return ref
	}
	if strings.Contains(containerdRefPathWithoutTag(ref), "/") {
		return ref
	}
	return "docker.io/library/" + ref
}

func containerdImageReferenceVariants(imageName string) []string {
	seen := make(map[string]struct{})
	var refs []string
	add := func(ref string) {
		ref = strings.TrimSpace(ref)
		if ref == "" {
			return
		}
		if _, ok := seen[ref]; ok {
			return
		}
		seen[ref] = struct{}{}
		refs = append(refs, ref)
	}

	add(imageName)
	add(containerdRefWithImplicitLatest(imageName))

	trimmed := containerdTrimDockerHubPrefix(imageName)
	add(trimmed)
	add(containerdRefWithImplicitLatest(trimmed))

	taggedTrimmed := containerdRefWithImplicitLatest(trimmed)
	add("docker.io/" + taggedTrimmed)
	if !strings.Contains(containerdRefPathWithoutTag(taggedTrimmed), "/") {
		add("docker.io/library/" + taggedTrimmed)
	}
	add(containerdRuntimeImageRef(imageName))

	return refs
}

func containerdTagSources(loadedImageName string) []string {
	seen := make(map[string]struct{})
	sources := make([]string, 0, 4)
	add := func(source string) {
		source = strings.TrimSpace(source)
		if source == "" {
			return
		}
		if _, ok := seen[source]; ok {
			return
		}
		seen[source] = struct{}{}
		sources = append(sources, source)
	}
	add(loadedImageName)
	add(strings.TrimPrefix(loadedImageName, "docker.io/"))
	add(containerdTrimDockerHubPrefix(loadedImageName))
	for _, ref := range containerdImageReferenceVariants(loadedImageName) {
		add(ref)
	}
	if strings.HasPrefix(loadedImageName, "import@sha256:") {
		add("sha256:" + strings.TrimPrefix(loadedImageName, "import@sha256:"))
	}
	return sources
}

func (c *ContainerdProvider) ensureContainerdImageTag(loadedImageName, targetImageName string) error {
	if loadedImageName == "" {
		return fmt.Errorf("loaded containerd image name is empty")
	}
	return c.ensureContainerdRuntimeImageRefFromSources(targetImageName, containerdTagSources(loadedImageName))
}

func (c *ContainerdProvider) ensureContainerdRuntimeImageRef(imageName string) error {
	return c.ensureContainerdRuntimeImageRefFromSources(imageName, containerdImageReferenceVariants(imageName))
}

func (c *ContainerdProvider) ensureContainerdRuntimeImageRefFromSources(targetImageName string, sources []string) error {
	targetRef := containerdRuntimeImageRef(targetImageName)
	if c.imageRefExists(targetRef) {
		return nil
	}

	var attempts []string
	for _, source := range sources {
		for _, sourceRef := range containerdImageReferenceVariants(source) {
			if sourceRef == targetRef {
				continue
			}
			nerdctlCmd := fmt.Sprintf("%s tag %s %s 2>&1", cliName, shellSingleQuote(sourceRef), shellSingleQuote(targetRef))
			nerdctlOutput, nerdctlErr := c.sshClient.Execute(nerdctlCmd)
			if nerdctlErr == nil {
				if c.imageRefExists(targetRef) {
					return nil
				}
				attempts = append(attempts, fmt.Sprintf("nerdctl tag %s -> %s succeeded but target was not inspectable", sourceRef, targetRef))
				continue
			}
			attempts = append(attempts, fmt.Sprintf("nerdctl tag %s -> %s failed: %v; output: %s", sourceRef, targetRef, nerdctlErr, nerdctlOutput))

			for _, namespace := range []string{"default", "k8s.io", "moby"} {
				ctrCmd := fmt.Sprintf("command -v ctr >/dev/null 2>&1 && ctr -n %s images tag %s %s 2>&1",
					shellSingleQuote(namespace), shellSingleQuote(sourceRef), shellSingleQuote(targetRef))
				ctrOutput, ctrErr := c.sshClient.Execute(ctrCmd)
				if ctrErr == nil {
					if c.imageRefExists(targetRef) {
						return nil
					}
					attempts = append(attempts, fmt.Sprintf("ctr -n %s images tag %s -> %s succeeded but target was not inspectable", namespace, sourceRef, targetRef))
					continue
				}
				attempts = append(attempts, fmt.Sprintf("ctr -n %s images tag %s -> %s failed: %v; output: %s", namespace, sourceRef, targetRef, ctrErr, ctrOutput))
			}
		}
	}
	return fmt.Errorf("failed to tag image to runtime ref %s from sources %s:\n%s", targetRef, strings.Join(sources, ","), strings.Join(attempts, "\n"))
}

func (c *ContainerdProvider) imageRefExists(imageRef string) bool {
	if imageRef == "" {
		return false
	}
	if _, err := c.sshClient.Execute(fmt.Sprintf("%s image inspect %s >/dev/null 2>&1", cliName, shellSingleQuote(imageRef))); err == nil {
		return true
	}
	output, err := c.sshClient.Execute(fmt.Sprintf("%s images --format '{{.Repository}}:{{.Tag}}' | grep -Fx %s", cliName, shellSingleQuote(imageRef)))
	return err == nil && strings.TrimSpace(output) != ""
}

// cleanupContainerdImage 清理Containerd镜像
func (c *ContainerdProvider) cleanupContainerdImage(imageName string) {
	for _, ref := range containerdImageReferenceVariants(imageName) {
		c.sshClient.Execute(fmt.Sprintf("%s rmi -f %s", cliName, shellSingleQuote(ref)))
	}
	c.sshClient.Execute(fmt.Sprintf("%s image prune -f", cliName))
}

// imageExists 检查Containerd镜像是否已存在
// nerdctl 会自动为镜像名添加 docker.io/ 前缀，所以需要同时检查带前缀和不带前缀的情况
func (c *ContainerdProvider) imageExists(imageName string) bool {
	for _, name := range containerdImageReferenceVariants(imageName) {
		if c.imageRefExists(name) {
			return true
		}
	}
	return false
}

const containerdRegistryFallbackLabel = "oneclickvirt.registry-fallback"

// Older cached shell-only registry images have no marker. Recognize their
// non-daemon default command without overriding an image's real entrypoint.
func containerdCachedImageNeedsKeepAlive(output string) (bool, error) {
	var image struct {
		Image       struct{ Labels map[string]string }
		ImageConfig struct {
			Config struct {
				Entrypoint []string
				Cmd        []string
			}
		}
	}
	data := []byte(strings.TrimSpace(output))
	if len(data) > 0 && data[0] == '[' {
		var images []json.RawMessage
		if err := json.Unmarshal(data, &images); err != nil || len(images) == 0 {
			return false, fmt.Errorf("解析缓存镜像列表失败")
		}
		data = images[0]
	}
	if err := json.Unmarshal(data, &image); err != nil {
		return false, fmt.Errorf("解析缓存镜像启动配置失败: %w", err)
	}
	if image.Image.Labels[containerdRegistryFallbackLabel] == "true" {
		return true, nil
	}
	config := image.ImageConfig.Config
	if len(config.Entrypoint) != 0 || len(config.Cmd) != 1 {
		return false, nil
	}
	switch config.Cmd[0] {
	case "sh", "/bin/sh", "bash", "/bin/bash", "/bin/ash", "ash":
		return true, nil
	}
	return false, nil
}

// Raw registry images have no init system to restart the installed SSH daemon.
const containerdRegistryFallbackCommand = `sshd_path=$(command -v sshd || true); if [ -n "$sshd_path" ]; then mkdir -p /run/sshd && "$sshd_path" -t && "$sshd_path" || exit 1; fi; trap : TERM INT; tail -f /dev/null & wait`
