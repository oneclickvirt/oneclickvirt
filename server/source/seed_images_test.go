package source

import (
	"strings"
	"testing"

	"oneclickvirt/model/system"

	"oneclickvirt/global"
	"oneclickvirt/utils"

	"go.uber.org/zap"
)

func init() {
	global.APP_LOG = zap.NewNop()
}

func TestOnlyLegacyOracleArm64LXDArchiveGetsInitOverride(t *testing.T) {
	const prefix = "https://github.com/oneclickvirt/lxd_images/releases/download/oracle/"
	const legacy = prefix + "oracle_7_7_arm64_default.zip"
	images := buildDesiredSystemImages([]string{legacy, prefix + "oracle_7_7_amd64_default.zip", prefix + "oracle_8_8_arm64_default.zip"})
	if len(images) != 3 {
		t.Fatalf("expected all three distinct archives, got %+v", images)
	}
	for _, img := range images {
		want := 0
		if img.URL == legacy {
			want = 360
		}
		if img.InstanceInitTimeoutSeconds != want || img.ImageImportTimeoutSeconds != 0 || img.GuestBootTimeoutSeconds != 0 {
			t.Fatalf("unexpected defaults for %s, want only init=%d: %+v", img.URL, want, img)
		}
	}
}

func TestParseDockerRuntimeImageURL(t *testing.T) {
	tests := []struct {
		url       string
		name      string
		osType    string
		osVersion string
		arch      string
	}{
		{"docker://spiritlhl/wds:10", "windows-10", "windows", "10", "amd64"},
		{"docker://spiritlhl/wds:2022", "windows-2022", "windows", "2022", "amd64"},
		{"docker://redroid/redroid:12.0.0-latest", "android-12.0.0-latest", "android", "12.0.0-latest", "multi"},
		{"docker://budtmo/docker-android:emulator_14.0", "android-emulator-emulator_14.0", "android", "emulator_14.0", "amd64"},
		{"docker://ghcr.io/tiann/idroid:latest", "idroid-latest", "ios", "latest", "arm64"},
		{"docker://dockurr/macos:15", "macos-15", "macos", "15", "amd64"},
	}

	for _, tt := range tests {
		got := parseImageURL(tt.url)
		if got == nil {
			t.Fatalf("parseImageURL(%q) returned nil", tt.url)
		}
		if got.ProviderType != "docker" || got.InstanceType != "container" || got.Architecture != tt.arch {
			t.Fatalf("parseImageURL(%q) provider/type/arch = %s/%s/%s", tt.url, got.ProviderType, got.InstanceType, got.Architecture)
		}
		if got.Name != tt.name || got.OSType != tt.osType || got.OSVersion != tt.osVersion {
			t.Fatalf("parseImageURL(%q) = name=%s os=%s version=%s", tt.url, got.Name, got.OSType, got.OSVersion)
		}
	}
}

func TestDockerRuntimeImagesDefaultInactiveAndHighRequirement(t *testing.T) {
	images := buildDesiredSystemImages([]string{
		"docker://spiritlhl/wds:2022",
		"docker://redroid/redroid:12.0.0-latest",
		"docker://budtmo/docker-android:emulator_14.0",
		"docker://ghcr.io/tiann/idroid:latest",
		"docker://dockurr/macos:15",
	})
	if len(images) != 12 {
		t.Fatalf("len(images) = %d, want 12 for Docker and OrbStack", len(images))
	}

	for _, img := range images {
		if img.Status != "inactive" {
			t.Fatalf("%s status = %s, want inactive", img.Name, img.Status)
		}
		switch img.OSType {
		case "windows", "macos":
			if img.MinMemoryMB < 6144 || img.MinDiskMB < 40960 {
				t.Fatalf("%s requirement = %d/%d, want high desktop-class limits", img.Name, img.MinMemoryMB, img.MinDiskMB)
			}
		case "android":
			if img.MinMemoryMB < 2048 || img.MinDiskMB < 15360 {
				t.Fatalf("%s requirement = %d/%d, want Android runtime limits", img.Name, img.MinMemoryMB, img.MinDiskMB)
			}
			if img.Architecture != "amd64" && img.Architecture != "arm64" {
				t.Fatalf("%s architecture = %s, want amd64 or arm64", img.Name, img.Architecture)
			}
		case "ios":
			if img.Architecture != "arm64" || img.MinMemoryMB < 8192 || img.MinDiskMB < 40960 {
				t.Fatalf("%s requirement = arch:%s memory:%d disk:%d, want arm64 and iDroid limits", img.Name, img.Architecture, img.MinMemoryMB, img.MinDiskMB)
			}
		default:
			t.Fatalf("unexpected OS type: %s", img.OSType)
		}
	}
}

func TestIDroidDefaultsInactiveButRequiresKnownArm64Capabilities(t *testing.T) {
	images := buildDesiredSystemImages([]string{"docker://ghcr.io/tiann/idroid:latest"})
	if len(images) != 2 || images[0].Status != "inactive" || images[0].Architecture != "arm64" || images[1].ProviderType != "orbstack" || images[1].Status != "inactive" || images[1].Architecture != "arm64" {
		t.Fatalf("iDroid image should be inactive by default and arm64-specific: %#v", images)
	}
	profile, ok := utils.GuestProfileForImage(images[0].OSType, images[0].InstanceType, images[0].Name, images[0].URL)
	if !ok || !profile.RequiresKnownHost || profile.MinKernelVersion != "5.13" || profile.MinMemoryMB != 8192 || profile.MinDiskMB != 40960 {
		t.Fatalf("iDroid must stay behind its normal capability gate: %+v, found=%v", profile, ok)
	}
}

func TestDefaultImageActivationMatchesLegacyProvidersAndOptInsNewOnes(t *testing.T) {
	tests := []struct {
		name, url  string
		wantActive bool
	}{
		{"legacy maintained Alpine version stays enabled after rebuild", "https://github.com/oneclickvirt/lxc_amd64_images/releases/download/alpine/alpine_3.25_3.25_x86_64_cloud.tar.xz", true},
		{"new Alpine version in the same archive family is opt-in", "https://github.com/oneclickvirt/lxc_amd64_images/releases/download/alpine/alpine_3.26_3.26_x86_64_cloud.tar.xz", false},
		{"older maintained Alpine publication keeps its legacy default", "https://github.com/oneclickvirt/pve_lxc_images/releases/download/maintained/alpine_3.22_3.22_x86_64_default_20261220_amd64.tar.zst", true},
		{"recent maintained Alpine publication is opt-in", "https://github.com/oneclickvirt/pve_lxc_images/releases/download/maintained/alpine_3.25_3.25_x86_64_default_20261227_amd64.tar.zst", false},
		{"new maintained Alpine version is opt-in", "https://github.com/oneclickvirt/pve_lxc_images/releases/download/maintained/alpine_3.26_3.26_x86_64_default_20270102_amd64.tar.zst", false},
		{"new maintained Debian version is opt-in", "https://github.com/oneclickvirt/pve_lxc_images/releases/download/maintained/debian_14_forky_x86_64_default_20270102_amd64.tar.zst", false},
		{"recent Debian PVE template is opt-in", "https://github.com/oneclickvirt/lxc_amd64_images/releases/download/debian/debian_13_trixie_x86_64_cloud.tar.xz", false},
		{"old QEMU Debian VM stays enabled", "https://github.com/oneclickvirt/pve_kvm_images/releases/download/debian/debian10.qcow2", true},
		{"new LXD Alpine version is opt-in", "https://github.com/oneclickvirt/lxd_images/releases/download/alpine/alpine_3.26_3.26_amd64_cloud.zip", false},
		{"legacy LXD Alpine version stays enabled", "https://github.com/oneclickvirt/lxd_images/releases/download/alpine/alpine_3.25_3.25_amd64_cloud.zip", true},
		{"new Incus Alpine version is opt-in", "https://github.com/oneclickvirt/incus_images/releases/download/alpine/alpine_3.26_3.26_x86_64_cloud.zip", false},
		{"legacy Incus Alpine version stays enabled", "https://github.com/oneclickvirt/incus_images/releases/download/alpine/alpine_3.25_3.25_x86_64_cloud.zip", true},
		{"old Debian release stays enabled", "https://github.com/oneclickvirt/lxc_amd64_images/releases/download/debian/debian_11_bullseye_x86_64_cloud.tar.xz", true},
		{"old ARM Debian release stays enabled", "https://github.com/oneclickvirt/lxc_arm_images/releases/download/debian/debian_13_trixie_arm64_cloud.tar.xz", true},
		{"old Incus Alpine release stays enabled", "https://github.com/oneclickvirt/incus_images/releases/download/alpine/alpine_3.23_3.23_x86_64_cloud.zip", true},
		{"old QEMU Debian VM stays enabled", "https://github.com/oneclickvirt/pve_kvm_images/releases/download/debian/debian12.qcow2", true},
		{"administrator-selected iDroid stays opt-in", "docker://ghcr.io/tiann/idroid:v0.15.0", false},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			images := buildDesiredSystemImages([]string{tc.url})
			if len(images) == 0 {
				t.Fatalf("no image generated for %s", tc.url)
			}
			for _, image := range images {
				got := image.Status == "active"
				if got != tc.wantActive {
					t.Errorf("%s/%s %s active=%t, want %t", image.ProviderType, image.Architecture, image.URL, got, tc.wantActive)
				}
			}
		})
	}
}

func TestIDroidLegacyBootFailuresAreNotedOnlyOnAffectedTags(t *testing.T) {
	for _, tag := range []string{"v0.5", "v0.6", "v0.7", "v0.7.1"} {
		images := buildDesiredSystemImages([]string{"docker://ghcr.io/tiann/idroid:" + tag})
		if len(images) != 2 {
			t.Fatalf("iDroid tag %s should have Docker and OrbStack rows, got %#v", tag, images)
		}
		for _, image := range images {
			if image.BootWarning() != "idroid_display_unavailable" || strings.Contains(image.Description, "未取得可用画面") {
				t.Fatalf("known unready iDroid tag %s must carry its tested limitation, got %#v", tag, images)
			}
		}
	}
	for _, tag := range []string{"latest", "v0.8", "v0.9", "v0.10", "v0.11.0", "v0.12.0", "v0.13.0", "v0.14.0", "v0.14.1", "v0.15.0", "v0.15.1", "v0.15.2"} {
		images := buildDesiredSystemImages([]string{"docker://ghcr.io/tiann/idroid:" + tag})
		if len(images) != 2 {
			t.Fatalf("iDroid tag %s should have Docker and OrbStack rows, got %#v", tag, images)
		}
		for _, image := range images {
			if image.BootWarning() != "" || strings.Contains(image.Description, "未取得可用画面") {
				t.Fatalf("iDroid tag %s must not carry an unsupported limitation, got %#v", tag, images)
			}
		}
	}
}

func TestRedroidMultiArchitectureRows(t *testing.T) {
	images := buildDesiredSystemImages([]string{"docker://redroid/redroid:12.0.0-latest"})
	if len(images) != 4 {
		t.Fatalf("Redroid rows = %d, want 4: %#v", len(images), images)
	}
	seen := map[string]bool{}
	for _, image := range images {
		if (image.ProviderType != "docker" && image.ProviderType != "orbstack") || image.InstanceType != "container" || image.OSType != "android" {
			t.Fatalf("unexpected Redroid identity: %#v", image)
		}
		seen[image.Architecture] = true
	}
	if !seen["amd64"] || !seen["arm64"] {
		t.Fatalf("Redroid architectures = %#v, want amd64 and arm64", seen)
	}
}

func TestLXDAlpineVMDefaultsInactiveWhileSupportedImagesStayActive(t *testing.T) {
	images := buildDesiredSystemImages([]string{
		"https://github.com/oneclickvirt/lxd_images/releases/download/kvm_images/alpine_3.19_3.19_amd64_cloud_kvm.zip",
		"https://github.com/oneclickvirt/lxd_images/releases/download/alpine/alpine_3.21_3.21_amd64_cloud.zip",
		"https://github.com/oneclickvirt/lxd_images/releases/download/kvm_images/debian_12_bookworm_amd64_cloud_kvm.zip",
	})

	statuses := map[string]string{}
	for _, img := range images {
		statuses[img.ProviderType+"/"+img.InstanceType+"/"+img.OSType] = img.Status
	}

	if got := statuses["lxd/vm/alpine"]; got != "inactive" {
		t.Fatalf("lxd/vm/alpine status = %q, want inactive", got)
	}
	if got := statuses["lxd/container/alpine"]; got != "active" {
		t.Fatalf("lxd/container/alpine status = %q, want active", got)
	}
	if got := statuses["lxd/vm/debian"]; got != "active" {
		t.Fatalf("lxd/vm/debian status = %q, want active", got)
	}
}

func TestParseInstallerImageURLs(t *testing.T) {
	tests := []struct {
		url          string
		providerType string
		instanceType string
		osType       string
		osVersion    string
	}{
		{
			url:          "https://download.testip.xyz/windows-virtio/virtio_zh-cn_windows_server_2019_x64_dvd_19d65722.iso",
			providerType: "proxmox",
			instanceType: "vm",
			osType:       "windows",
			osVersion:    "2019",
		},
		{
			url:          "https://github.com/oneclickvirt/macos/releases/download/images/sonoma.iso.7z",
			providerType: "proxmox",
			instanceType: "vm",
			osType:       "macos",
			osVersion:    "sonoma",
		},
		{
			url:          "https://sourceforge.net/projects/android-x86/files/Release%209.0/android-x86_64-9.0-r2.iso/download",
			providerType: "proxmox",
			instanceType: "vm",
			osType:       "android",
			osVersion:    "9.0-r2",
		},
		{
			url:          "https://sourceforge.net/projects/blissos-x86/files/Official/BlissOS15/Gapps/Generic/Bliss-v15.9.2-x86_64-OFFICIAL-gapps-20241012.iso/download",
			providerType: "proxmox",
			instanceType: "vm",
			osType:       "android",
			osVersion:    "15.9.2",
		},
	}

	for _, tt := range tests {
		got := parseImageURL(tt.url)
		if got == nil {
			t.Fatalf("parseImageURL(%q) returned nil", tt.url)
		}
		if got.ProviderType != tt.providerType || got.InstanceType != tt.instanceType || got.OSType != tt.osType || got.OSVersion != tt.osVersion {
			t.Fatalf("parseImageURL(%q) = provider=%s type=%s os=%s version=%s", tt.url, got.ProviderType, got.InstanceType, got.OSType, got.OSVersion)
		}
	}
}

func TestParseCompactVersionQcow2ImageURLs(t *testing.T) {
	tests := map[string]string{
		"almalinux8":         "almalinux",
		"alpinelinux_stable": "alpine",
		"centos10-stream":    "centos",
		"debian12":           "debian",
		"fedora34":           "fedora",
		"rockylinux9":        "rockylinux",
		"ubuntu24":           "ubuntu",
	}

	for name, wantOS := range tests {
		for _, repository := range []string{"pve_kvm_images", "kvm_images"} {
			imageURL := "https://github.com/oneclickvirt/" + repository + "/releases/download/images/" + name + ".qcow2"
			got := parseImageURL(imageURL)
			if got == nil {
				t.Fatalf("parseImageURL(%q) returned nil", imageURL)
			}
			if got.OSType != wantOS {
				t.Errorf("parseImageURL(%q).OSType = %q, want %q", imageURL, got.OSType, wantOS)
			}
		}
	}
}

func TestStockXPInstallerOnlySeedsInactivePVE(t *testing.T) {
	const iso = "https://download.testip.xyz/windows/zh-hans_windows_xp_professional_with_service_pack_3_x86_cd_vl_x14-74070.iso"
	got := buildDesiredSystemImages([]string{iso, iso})
	if len(got) != 1 || got[0].ProviderType != "proxmox" || got[0].URL != iso || got[0].Status != "inactive" || got[0].OSVersion != "XP SP3" {
		t.Fatalf("unexpected stock XP installer targets: %+v", got)
	}
	for _, version := range []string{"3", "custom"} {
		old := got[0]
		old.OSVersion = version
		if SystemImageDedupKey(old) != SystemImageDedupKey(got[0]) {
			t.Fatalf("duplicate XP seed after correcting %q", version)
		}
	}
}

func TestOrdinaryWindowsInstallerAddsLXDAndIncusVMImages(t *testing.T) {
	images := buildDesiredSystemImages([]string{
		"https://download.testip.xyz/windows/zh-cn_windows_server_2019_x64_dvd_19d65722.iso",
	})
	seen := map[string]bool{}
	for _, img := range images {
		seen[img.ProviderType+"/"+img.InstanceType+"/"+img.OSType] = true
	}
	for _, want := range []string{
		"proxmox/vm/windows",
		"lxd/vm/windows",
		"incus/vm/windows",
	} {
		if !seen[want] {
			t.Fatalf("expected derived image %s, got %#v", want, seen)
		}
	}
}

func TestBuildDesiredSystemImagesDeduplicatesSameURLWithinNodeType(t *testing.T) {
	url := "https://github.com/oneclickvirt/incus_images/releases/download/images/debian_12_rootfs_x86_64_cloud.zip"
	images := buildDesiredSystemImages([]string{url, url})
	if len(images) != 1 {
		t.Fatalf("len(images) = %d, want 1; images=%#v", len(images), images)
	}
	if images[0].ProviderType != "incus" || images[0].InstanceType != "container" || images[0].Architecture != "amd64" {
		t.Fatalf("unexpected image identity: %s/%s/%s", images[0].ProviderType, images[0].InstanceType, images[0].Architecture)
	}
}

func TestBuildDesiredSystemImagesDeduplicatesSameSystemVersionWithinNodeType(t *testing.T) {
	images := buildDesiredSystemImages([]string{
		"https://github.com/oneclickvirt/incus_images/releases/download/images/debian_12_rootfs_x86_64_cloud.zip",
		"https://github.com/oneclickvirt/incus_images/releases/download/images2/debian_12_rootfs_x86_64_cloud2.zip",
	})
	if len(images) != 1 {
		t.Fatalf("len(images) = %d, want 1; images=%#v", len(images), images)
	}
	if images[0].OSType != "debian" || images[0].OSVersion != "12" {
		t.Fatalf("unexpected OS identity: %s/%s", images[0].OSType, images[0].OSVersion)
	}
}

func TestDefaultImageURLsIncludeDockerRuntimeRefs(t *testing.T) {
	urls := getDefaultImageURLs()
	seen := map[string]bool{}
	for _, url := range urls {
		seen[url] = true
	}
	for _, want := range []string{
		"https://download.testip.xyz/windows-virtio/virtio_zh-cn_windows_server_2019_x64_dvd_19d65722.iso",
		"https://github.com/oneclickvirt/macos/releases/download/images/sonoma.iso.7z",
		"https://sourceforge.net/projects/android-x86/files/Release%209.0/android-x86_64-9.0-r2.iso/download",
		"https://sourceforge.net/projects/blissos-x86/files/Official/BlissOS15/Gapps/Generic/Bliss-v15.9.2-x86_64-OFFICIAL-gapps-20241012.iso/download",
		"docker://spiritlhl/wds:10",
		"docker://spiritlhl/wds:2019",
		"docker://spiritlhl/wds:2022",
		"docker://redroid/redroid:8.1.0-latest",
		"docker://redroid/redroid:9.0.0-latest",
		"docker://redroid/redroid:10.0.0-latest",
		"docker://redroid/redroid:11.0.0-latest",
		"docker://redroid/redroid:12.0.0-latest",
		"docker://budtmo/docker-android:emulator_14.0",
		"docker://ghcr.io/tiann/idroid:latest",
		"docker://ghcr.io/tiann/idroid:v0.13.0",
		"docker://ghcr.io/tiann/idroid:v0.14.0",
		"docker://ghcr.io/tiann/idroid:v0.14.1",
		"docker://dockurr/macos:11",
		"docker://dockurr/macos:12",
		"docker://dockurr/macos:13",
		"docker://dockurr/macos:14",
		"docker://dockurr/macos:15",
		"docker://dockurr/macos:26",
	} {
		if !seen[want] {
			t.Fatalf("default image URL %q not found", want)
		}
	}
}

func TestMergeDefaultImageURLsBackfillsNewBuiltInTypes(t *testing.T) {
	remoteURL := "https://github.com/oneclickvirt/pve_kvm_images/releases/download/images/debian-12.qcow2"
	urls := mergeDefaultImageURLs([]string{remoteURL})

	if len(urls) == 0 || urls[0] != remoteURL {
		t.Fatalf("remote URL order not preserved: %#v", urls)
	}

	seen := map[string]bool{}
	for _, url := range urls {
		seen[url] = true
	}
	for _, want := range []string{
		"docker://spiritlhl/wds:2022",
		"docker://redroid/redroid:12.0.0-latest",
		"docker://budtmo/docker-android:emulator_14.0",
		"docker://ghcr.io/tiann/idroid:latest",
		"docker://ghcr.io/tiann/idroid:v0.13.0",
		"docker://ghcr.io/tiann/idroid:v0.14.0",
		"docker://ghcr.io/tiann/idroid:v0.14.1",
		"docker://dockurr/macos:15",
		"https://download.testip.xyz/windows-virtio/virtio_zh-cn_windows_server_2019_x64_dvd_19d65722.iso",
	} {
		if !seen[want] {
			t.Fatalf("merged default image URL %q not found", want)
		}
	}
}

func TestMergeDefaultImageURLsDeduplicatesExactURLs(t *testing.T) {
	defaultURL := "docker://spiritlhl/wds:2022"
	urls := mergeDefaultImageURLs([]string{defaultURL, defaultURL})
	count := 0
	for _, url := range urls {
		if url == defaultURL {
			count++
		}
	}
	if count != 1 {
		t.Fatalf("URL %q count = %d, want 1", defaultURL, count)
	}
}

func TestMobileInstallerAndRuntimeCatalogCoversEveryPublishedVariant(t *testing.T) {
	urls := getDefaultImageURLs()
	desired := buildDesiredSystemImages(urls)
	counts := map[string]int{}
	seenImages, seenURLs := map[string]bool{}, map[string]bool{}
	for _, url := range urls {
		if seenURLs[url] {
			t.Fatalf("duplicate default image URL: %s", url)
		}
		seenURLs[url] = true
	}
	for _, image := range desired {
		switch {
		case strings.Contains(image.URL, "/projects/blissos-x86/"):
			counts["bliss"]++
		case strings.Contains(image.URL, "/projects/android-x86/"):
			counts["android-x86"]++
		case strings.HasPrefix(image.URL, "https://github.com/oneclickvirt/macos/releases/download/images/"):
			counts["macos-installer"]++
		}
		switch {
		case strings.HasPrefix(image.URL, "docker://redroid/redroid:"):
			counts["redroid/"+image.ProviderType+"/"+image.Architecture]++
		case strings.HasPrefix(image.URL, "docker://budtmo/docker-android:"):
			counts["emulator/"+image.ProviderType+"/"+image.Architecture]++
		case strings.HasPrefix(image.URL, "docker://ghcr.io/tiann/idroid:"):
			counts["idroid/"+image.ProviderType+"/"+image.Architecture]++
		case strings.HasPrefix(image.URL, "docker://dockurr/macos:"):
			counts["macos/"+image.ProviderType+"/"+image.Architecture]++
		case strings.HasPrefix(image.URL, "docker://dockurr/windows:"):
			counts["dockurr-windows/"+image.ProviderType+"/"+image.Architecture]++
		}
		identity := strings.Join([]string{image.Name, image.ProviderType, image.InstanceType, image.Architecture}, "\x00")
		if seenImages[identity] {
			t.Errorf("duplicate selectable image identity: %s", identity)
		}
		seenImages[identity] = true
	}
	for name, minimum := range map[string]int{
		"bliss": 64, "android-x86": 6, "macos-installer": 8,
		"redroid/docker/amd64": 14, "redroid/docker/arm64": 14, "redroid/orbstack/amd64": 14, "redroid/orbstack/arm64": 14,
		"emulator/docker/amd64": 10, "emulator/orbstack/amd64": 10,
		"idroid/docker/arm64": 16, "idroid/orbstack/arm64": 16,
		"macos/docker/amd64": 6, "macos/orbstack/amd64": 6,
		"dockurr-windows/docker/amd64": 24, "dockurr-windows/orbstack/amd64": 24,
	} {
		if counts[name] < minimum {
			t.Errorf("%s selectable image rows = %d, want at least %d", name, counts[name], minimum)
		}
	}
	for _, url := range urls {
		if !strings.HasPrefix(url, "https://github.com/oneclickvirt/macos/releases/download/images/") {
			continue
		}
		info := parseImageURL(url)
		if info == nil || info.OSType != "macos" || info.OSVersion == "" || info.ProviderType != "proxmox" || info.InstanceType != "vm" {
			t.Errorf("invalid macOS installer identity for %q: %#v", url, info)
		}
	}
	for _, url := range urls {
		if !strings.Contains(url, "/projects/blissos-x86/") || !strings.Contains(url, "/Official/") {
			continue
		}
		info := parseImageURL(url)
		if info == nil || info.OSType != "android" || info.OSVersion == "" || info.Architecture != "amd64" || info.InstanceType != "vm" {
			t.Errorf("invalid BlissOS identity: %#v", info)
		}
	}
}

func TestBlissReleaseVariantsDeduplicateOnlyDatedBuilds(t *testing.T) {
	old := "https://sourceforge.net/projects/blissos-x86/files/Official/BlissOS15/FOSS/Generic/Bliss-v15.9.2-x86_64-OFFICIAL-foss-20240602.iso/download"
	newer := "https://sourceforge.net/projects/blissos-x86/files/Official/BlissOS15/FOSS/Generic/Bliss-v15.9.2-x86_64-OFFICIAL-foss-20241011.iso/download"
	gapps := "https://sourceforge.net/projects/blissos-x86/files/Official/BlissOS15/Gapps/Generic/Bliss-v15.9.2-x86_64-OFFICIAL-gapps-20241012.iso/download"
	goEdition := "https://sourceforge.net/projects/blissos-x86/files/Official/BlissOS15/FOSS/Go/Bliss-Go-v15.9.2-x86_64-OFFICIAL-foss-20241012.iso/download"
	images := buildDesiredSystemImages([]string{old, gapps, goEdition, newer})
	got := map[string]system.SystemImage{}
	for _, img := range images {
		got[img.URL] = img
	}
	if len(got) != 3 || got[newer].URL == "" {
		t.Fatalf("release variants lost: %#v", got)
	}
	if got[old].URL != "" || got[newer].Name != "bliss-v15.9.2-x86-64-official-foss" {
		t.Fatalf("newest build or stable identity is incorrect: %#v", got[newer])
	}
}

func TestDockurrMacOSCatalogContainsOnlyPublishedVersionSelectors(t *testing.T) {
	for _, version := range []string{"11", "12", "13", "14", "15", "26"} {
		image := parseImageURL("docker://dockurr/macos:" + version)
		if image == nil || image.OSType != "macos" || image.OSVersion != version {
			t.Errorf("supported Dockurr macOS selector %q was not catalogued: %#v", version, image)
		}
	}
	for _, version := range []string{"10.15", "sonoma", "sequoia", "unknown"} {
		if image := parseImageURL("docker://dockurr/macos:" + version); image != nil {
			t.Errorf("unsupported Dockurr macOS selector %q was catalogued: %#v", version, image)
		}
	}
}
