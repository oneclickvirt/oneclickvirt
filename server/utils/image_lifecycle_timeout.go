package utils

import (
	"context"
	"fmt"
	"strings"
	"time"
)

// MaxImageLifecycleTimeoutSeconds bounds administrator-supplied per-image
// timeout overrides. Zero means use the stage's provider-specific default.
const MaxImageLifecycleTimeoutSeconds = 48 * 60 * 60

// ImageLifecycleTimeoutDefaults describes provider-specific fallback budgets
// for image preparation, provider-side instance initialization, and guest boot.
type ImageLifecycleTimeoutDefaults struct {
	ImageImport  time.Duration
	InstanceInit time.Duration
	GuestBoot    time.Duration
}

// DefaultImageLifecycleTimeouts keeps fallback budgets aligned with the
// existing provider create paths while giving task budgeting one common view.
func DefaultImageLifecycleTimeouts(providerType, instanceType string, imageURL ...string) ImageLifecycleTimeoutDefaults {
	providerType = NormalizeSystemImageProviderType(providerType)
	instanceType = strings.ToLower(strings.TrimSpace(instanceType))
	url := ""
	if len(imageURL) > 0 {
		url = strings.ToLower(strings.TrimSpace(strings.Split(imageURL[0], "?")[0]))
	}

	defaults := ImageLifecycleTimeoutDefaults{
		ImageImport:  30 * time.Minute,
		InstanceInit: 5 * time.Minute,
		GuestBoot:    30 * time.Second,
	}
	if instanceType == "vm" {
		defaults.InstanceInit = 15 * time.Minute
		defaults.GuestBoot = 5 * time.Minute
	}

	// The special runtime parser accepts references without a tag.
	if strings.HasPrefix(url, "docker://") && !strings.Contains(strings.TrimPrefix(url, "docker://"), ":") {
		url += ":latest"
	}
	switch providerType {
	case "lxd", "incus":
		// Remote downloads, remote imports, and the local image-cache fallback
		// can all take longer than the SSH client's generic command timeout.
		defaults.ImageImport = time.Hour
		if instanceType == "vm" {
			defaults.GuestBoot = 30 * time.Minute
		}
	case "docker", "orbstack":
		defaults.ImageImport = time.Hour
		defaults.InstanceInit = 30 * time.Minute
		if instanceType == "container" {
			switch {
			case strings.HasPrefix(url, "docker://budtmo/docker-android:"), strings.HasPrefix(url, "android-emulator-"):
				defaults.GuestBoot = 30 * time.Minute
			case strings.HasPrefix(url, "docker://ghcr.io/tiann/idroid:"), strings.HasPrefix(url, "idroid-"):
				// First boot downloads and prepares the guest firmware.
				defaults.GuestBoot = 2 * time.Hour
			case strings.HasPrefix(url, "docker://dockurr/windows:"), strings.HasPrefix(url, "docker://dockurr/macos:"):
				// The installer serves its progress page before the guest OS boots.
				defaults.GuestBoot = 5 * time.Minute
			case url == "docker://redroid/redroid:16.0.0-latest", url == "docker://redroid/redroid:16.0.0_64only-latest",
				url == "android-16.0.0-latest", url == "android-16.0.0_64only-latest":
				// On nested hosts Android 16 may restart system_server while
				// the launcher is loading, well after ADB becomes reachable.
				defaults.GuestBoot = 30 * time.Minute
			case strings.HasPrefix(url, "docker://redroid/redroid:"):
				defaults.GuestBoot = 3 * time.Minute
			default:
				defaults.GuestBoot = time.Minute
			}
		}
	case "proxmox", "proxmoxve":
		defaults.ImageImport = 30 * time.Minute
		defaults.InstanceInit = 10 * time.Minute
		defaults.GuestBoot = 2 * time.Minute
		if instanceType == "vm" {
			// Installer media can require a long remote download and extraction.
			if strings.Contains(url, ".iso") && !strings.HasSuffix(url, ".qcow2") {
				defaults.ImageImport = 8 * time.Hour
			}
		}
	case "kubevirt":
		defaults.ImageImport = time.Hour
		defaults.GuestBoot = 3 * time.Minute
	case "qemu":
		defaults.ImageImport = time.Hour
		if instanceType == "vm" {
			defaults.ImageImport = 30 * time.Minute
		}
	}

	return defaults
}

// CreateTaskLifecycleTimeoutSeconds keeps the task worker alive long enough
// for the effective per-stage budgets, while preserving the historical task
// budget when it is already larger. Guest boot has two sequential waits in
// the create path, provider-state readiness and post-create SSH readiness.
// The extra 45 minutes covers the existing post-create network, credential,
// and accounting work, which runs after the provider operation returns.
func CreateTaskLifecycleTimeoutSeconds(providerType, instanceType, imageURL string, imageImportOverride, instanceInitOverride, guestBootOverride int, baseSeconds int) int {
	defaults := DefaultImageLifecycleTimeouts(providerType, instanceType, imageURL)
	normalizedProviderType := strings.ToLower(strings.TrimSpace(providerType))
	normalizedImageURL := strings.ToLower(strings.TrimSpace(strings.Split(imageURL, "?")[0]))
	importTimeout := ResolveImageLifecycleTimeout(imageImportOverride, defaults.ImageImport)
	initTimeout := ResolveImageLifecycleTimeout(instanceInitOverride, defaults.InstanceInit)
	bootTimeout := ResolveImageLifecycleTimeout(guestBootOverride, defaults.GuestBoot)
	imageImportBudget := importTimeout
	instanceInitBudget := initTimeout
	if (normalizedProviderType == "docker" || normalizedProviderType == "orbstack") &&
		(strings.Contains(normalizedImageURL, "redroid") || strings.HasPrefix(normalizedImageURL, "android-") && !strings.HasPrefix(normalizedImageURL, "android-emulator-")) {
		// ReDroid also imports the Android browser-viewer image after the guest
		// runtime image and creates a second provider-side viewer container.
		// Both operations use their matching image lifecycle overrides.
		imageImportBudget += importTimeout
		instanceInitBudget += initTimeout
	}
	stageTotal := int((imageImportBudget + instanceInitBudget + 2*bootTimeout + 45*time.Minute).Seconds())
	if stageTotal > baseSeconds {
		return stageTotal
	}
	return baseSeconds
}

// ValidImageLifecycleTimeout distinguishes an explicit override from defaults.
func ValidImageLifecycleTimeout(seconds int) bool {
	return seconds > 0 && seconds <= MaxImageLifecycleTimeoutSeconds
}

// ResolveImageLifecycleTimeout applies a per-image override while retaining a
// provider-specific fallback for old records and omitted values. Invalid
// values also fall back, so an incomplete image record cannot disable a stage
// timeout.
func ResolveImageLifecycleTimeout(overrideSeconds int, defaultTimeout time.Duration) time.Duration {
	if ValidImageLifecycleTimeout(overrideSeconds) {
		return time.Duration(overrideSeconds) * time.Second
	}
	if defaultTimeout > 0 {
		return defaultTimeout
	}
	return 5 * time.Minute
}

// RemainingImageLifecycleTimeout returns the remaining budget for a stage
// shared by multiple operations such as download, import, and a retry.
func RemainingImageLifecycleTimeout(deadline time.Time, stage string) (time.Duration, error) {
	remaining := time.Until(deadline)
	if remaining <= 0 {
		return 0, fmt.Errorf("%s等待时长已耗尽", stage)
	}
	return remaining, nil
}

// ExecuteShellCommandWithLifecycleDeadline applies the remaining time in a
// shared image lifecycle stage budget to one remote command. Callers can use
// the same deadline for retries so fallback attempts cannot silently restart
// the full wait window.
func ExecuteShellCommandWithLifecycleDeadline(ctx context.Context, executor ShellExecutor, command string, deadline time.Time, stage string) (string, error) {
	remaining, err := RemainingImageLifecycleTimeout(deadline, stage)
	if err != nil {
		return "", err
	}
	return ExecuteShellCommandTimeoutContext(ctx, executor, command, remaining)
}

// WaitForGuestExec only probes readiness. The caller already started the
// instance, and a slow agent must not cause repeated start requests.
func WaitForGuestExec(ctx context.Context, executor ShellExecutor, probe string, timeout time.Duration) error {
	return WaitForGuestProbe(ctx, executor, probe, "agent-ready", timeout)
}

// WaitForGuestProbe waits for one exact CLI response under a shared deadline.
// A failed command that echoes the probe itself is never accepted as success.
func WaitForGuestProbe(ctx context.Context, executor ShellExecutor, probe, expected string, timeout time.Duration) error {
	return waitForGuestSamples(ctx, executor, probe, expected, timeout, 1)
}

// WaitForInstallerRunning requires two consecutive CLI samples because a VM
// can briefly run before the firmware exits. Interactive media have no agent.
func WaitForInstallerRunning(ctx context.Context, executor ShellExecutor, probe string, timeout time.Duration) error {
	return waitForGuestSamples(ctx, executor, probe, "running", timeout, 2)
}

func waitForGuestSamples(ctx context.Context, executor ShellExecutor, probe, expected string, timeout time.Duration, required int) error {
	if executor == nil || timeout <= 0 {
		return fmt.Errorf("实例就绪探测缺少执行器或等待时长")
	}
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	var last string
	consecutive := 0
	for {
		if err := ctx.Err(); err != nil {
			return err
		}
		output, err := ExecuteShellCommandTimeoutContext(ctx, executor, probe, 10*time.Second)
		last = strings.TrimSpace(StripTerminalCSI(output))
		if err == nil && strings.EqualFold(last, expected) {
			consecutive++
			if consecutive == required {
				return nil
			}
		} else {
			consecutive = 0
			if err != nil {
				last = err.Error()
			}
		}
		if err := SleepContext(ctx, min(5*time.Second, timeout/4)); err != nil {
			return fmt.Errorf("等待实例就绪失败 (上限 %s, 最近状态 %s): %w", timeout, TruncateString(last, 240), err)
		}
	}
}
