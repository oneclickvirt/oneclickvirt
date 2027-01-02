package source

import (
	"regexp"
	"strings"

	"oneclickvirt/model/system"
	"oneclickvirt/utils"

	"gorm.io/gorm"
)

// Only exact URLs emitted by older built-in catalogues are migrated. Custom
// images, external URLs and other OS versions are never rewritten.
func seededImageURLReplacements() map[string]string {
	manual := "https://github.com/oneclickvirt/kvm_images/releases/download/"
	pve := "https://github.com/oneclickvirt/pve_kvm_images/releases/download/"
	replacements := map[string]string{
		"https://mirrors.tuna.tsinghua.edu.cn/osdn/android-x86/71931/android-x86_64-9.0-r2-k49.iso": "https://sourceforge.net/projects/android-x86/files/Release%209.0/android-x86_64-9.0-r2-k49.iso/download",
		"https://mirrors.tuna.tsinghua.edu.cn/osdn/android-x86/71931/android-x86_64-9.0-r2.iso":     "https://sourceforge.net/projects/android-x86/files/Release%209.0/android-x86_64-9.0-r2.iso/download",
	}
	for name, target := range map[string]string{
		"debian11": "v2.0/debian11", "debian12": "v2.0/debian12",
		"ubuntu22": "v2.0/ubuntu22", "centos7": "v2.0/centos7",
		"opensuse-leap-15": "v1.0/opensuse-leap-15",
	} {
		replacements[manual+name+"/"+name+".qcow2"] = manual + target + ".qcow2"
	}
	for name, target := range map[string]string{
		"ubuntu24": "ubuntu/ubuntu2404", "almalinux9": "almalinux/almalinux9",
		"rockylinux9": "rockylinux/rockylinux9",
	} {
		replacements[manual+name+"/"+name+".qcow2"] = pve + target + ".qcow2"
	}
	for name, target := range map[string]string{
		"ubuntu18": "ubuntu/ubuntu1804", "ubuntu20": "ubuntu/ubuntu2004",
		"ubuntu22": "ubuntu/ubuntu2204", "ubuntu24": "ubuntu/ubuntu2404",
		"almalinux8": "almalinux/almalinux8", "almalinux9": "almalinux/almalinux9",
		"rockylinux8": "rockylinux/rockylinux8", "rockylinux9": "rockylinux/rockylinux9",
		"debian11": "debian/debian11", "debian12": "debian/debian12",
		"centos9-stream": "centos/centos9",
	} {
		replacements[pve+"images/"+name+".qcow2"] = pve + target + ".qcow2"
	}
	return replacements
}

const blissOfficialURL = "https://sourceforge.net/projects/blissos-x86/files/Official/"

var blissSeedDate = regexp.MustCompile(`-20[0-9]{6}$`)

func repairSeededImageURLs(db *gorm.DB, desired []system.SystemImage) error {
	replacements := seededImageURLReplacements()
	virtio := legacyVirtIOURLs()
	currentTemplates := map[string]system.SystemImage{}
	for _, image := range desired {
		if publishedImageBuildDate(image.URL) != "" {
			currentTemplates[SystemImageDedupKey(image)] = image
		}
	}
	broken := "https://github.com/oneclickvirt/kvm_images/releases/download/centos8-stream/centos8-stream.qcow2"
	return db.Transaction(func(tx *gorm.DB) error {
		var images []system.SystemImage
		if err := repairMobileRuntimeDefaults(tx, desired); err != nil {
			return err
		}
		// Correct the generated label in place. Old LXD and Incus rows
		// stay available to administrators and keep their original status.
		if err := tx.Model(&system.SystemImage{}).
			Where("created_by IS NULL AND created_at = updated_at AND url = ? AND name = ?", utils.StockXPInstallerURL, installerImageNameFromFile(imageURLBaseForParsing(utils.StockXPInstallerURL))).
			Where("os_type = ? AND os_version = ? AND architecture = ? AND instance_type = ?", "windows", "3", "amd64", "vm").
			Where("provider_type IN ?", []string{"proxmox", "lxd", "incus"}).
			UpdateColumn("os_version", xpSP3Version).Error; err != nil {
			return err
		}
		if err := tx.Where("created_by IS NULL AND (url LIKE ? OR url LIKE ? OR url = ? OR url LIKE ? OR url LIKE ? OR url LIKE ?)", "https://github.com/oneclickvirt/%/releases/download/%", "https://mirrors.tuna.tsinghua.edu.cn/osdn/android-x86/71931/%", oldOpenCoreImageURL, blissOfficialURL+"%", "docker://dockurr/macos:%", legacyWindowsVirtIODirectory+"%").Find(&images).Error; err != nil {
			return err
		}
		for _, image := range images {
			// MySQL usually compares URLs case-insensitively. Match the exact
			// bytes and original seed identity in Go before writing by primary key.
			targetURL, isVirtIO := virtio[image.URL]
			if image.URL == oracle7Arm64LXDURL || isVirtIO {
				parsed := parseImageURL(image.URL)
				if parsed == nil || image.Name != parsed.Name || image.ProviderType != parsed.ProviderType ||
					image.InstanceType != parsed.InstanceType || image.Architecture != parsed.Architecture ||
					image.OSType != parsed.OSType || image.OSVersion != parsed.OSVersion ||
					!image.CreatedAt.Equal(image.UpdatedAt) {
					continue
				}
				row := tx.Model(&system.SystemImage{}).
					Where("id = ? AND created_by IS NULL AND created_at = updated_at AND url = ?", image.ID, image.URL)
				if isVirtIO {
					// Only the directory changed. The same asset retains its size and digest.
					if err := row.UpdateColumn("url", targetURL).Error; err != nil {
						return err
					}
				} else if err := row.Where("instance_init_timeout_seconds = 0").
					UpdateColumn("instance_init_timeout_seconds", oracle7Arm64InitSeconds).Error; err != nil {
					return err
				}
				continue
			}
			updates := map[string]interface{}{}
			target, hasTemplate := currentTemplates[SystemImageDedupKey(image)]
			date := publishedImageBuildDate(image.URL)
			if strings.HasPrefix(image.URL, blissOfficialURL) {
				if !hasTemplate || date == "" || publishedImageBuildDate(target.URL) <= date ||
					!image.UpdatedAt.Equal(image.CreatedAt) {
					continue
				}
				// Preserve legacy names (including their original date) referenced
				// by existing instances. Never replace a renamed or edited seed.
				legacy := installerImageNameFromFile(imageURLBaseForParsing(image.URL))
				if image.Name != target.Name && image.Name != legacy &&
					!(len(image.Name) == len(legacy) && strings.HasPrefix(image.Name, strings.TrimSuffix(legacy, date)) &&
						blissSeedDate.MatchString(image.Name)) {
					continue
				}
				// Keep the untouched marker for future automatic refreshes. A
				// concurrent manual edit must invalidate this write as well.
				if err := tx.Model(&system.SystemImage{}).
					Where("id = ? AND created_by IS NULL AND created_at = updated_at AND name = ? AND url = ?", image.ID, image.Name, image.URL).
					UpdateColumns(map[string]any{"url": target.URL, "description": target.Description, "checksum": "", "size": 0}).Error; err != nil {
					return err
				}
				continue
			}
			if hasTemplate && date != "" {
				// Only the Debian/Alpine family defaults previously enabled new
				// templates automatically. Never retire an existing identity
				// because the publisher rebuilt the archive.
				if (image.OSType == "debian" || image.OSType == "alpine") &&
					target.Status == "inactive" && image.Status == "active" &&
					image.CreatedAt.Equal(image.UpdatedAt) {
					updates["status"] = "inactive"
				}
				if publishedImageBuildDate(target.URL) > date {
					replacements[image.URL] = target.URL
				}
			}
			if target, ok := replacements[image.URL]; ok {
				updates["url"] = target
				// Checksums and sizes belong to the old asset.
				updates["checksum"], updates["size"] = "", 0
				parsed := parseImageURL(target)
				if parsed != nil && strings.EqualFold(image.OSType, parsed.OSType) {
					updates["os_version"] = parsed.OSVersion
				}
			} else if (image.URL == broken || image.URL == oldOpenCoreImageURL || strings.HasPrefix(image.URL, "https://mirrors.tuna.tsinghua.edu.cn/osdn/android-x86/71931/android-x86")) && image.Status == "active" {
				// Keep history for retired media without a matching release.
				updates["status"] = "inactive"
			}
			if strings.HasPrefix(image.URL, "docker://dockurr/macos:") && !isSupportedDockurrMacOSCatalogVersion(strings.TrimPrefix(image.URL, "docker://dockurr/macos:")) && image.Status == "active" && image.UpdatedAt.Equal(image.CreatedAt) {
				// Retire non-selectable values such as Catalina and codename aliases.
				// The version selector accepts only upstream's documented values.
				updates["status"] = "inactive"
			}
			// Older parsers split x86_64 into x86 + 64 and treated some VM
			// archives as containers. Repair only the known invalid identities.
			if parsed := parseImageURL(image.URL); parsed != nil {
				if image.Architecture == "x86" && parsed.Architecture == "amd64" {
					updates["architecture"] = parsed.Architecture
					updates["instance_type"] = parsed.InstanceType
				}
				if strings.EqualFold(image.OSType, parsed.OSType) &&
					(strings.HasPrefix(image.OSVersion, parsed.OSVersion+".") ||
						(parsed.OSType == "ubuntu" && image.OSVersion != parsed.OSVersion &&
							strings.ReplaceAll(parsed.OSVersion, ".", "") == image.OSVersion) ||
						(parsed.OSType == "ubuntu" && parsed.OSVersion == image.OSVersion+".04")) {
					updates["os_version"] = parsed.OSVersion
				}
			}
			if len(updates) > 0 {
				query := tx.Model(&system.SystemImage{}).Where("id = ? AND created_by IS NULL AND url = ? AND os_version = ? AND architecture = ? AND instance_type = ?", image.ID, image.URL, image.OSVersion, image.Architecture, image.InstanceType)
				if updates["status"] == "inactive" {
					query = query.Where("status = ? AND created_at = updated_at", image.Status)
				}
				if err := query.Updates(updates).Error; err != nil {
					return err
				}
			}
		}
		return nil
	})
}

const oldOpenCoreImageURL = "https://github.com/oneclickvirt/macos/raw/refs/heads/main/EFI/opencore.iso"

// Correct only untouched, system-created records matching the original seed
// identity and old defaults. An explicit admin edit must survive every sync.
func repairMobileRuntimeDefaults(tx *gorm.DB, desired []system.SystemImage) error {
	const emulator = "docker://budtmo/docker-android:"
	const idroidPrefix = "docker://ghcr.io/tiann/idroid:"
	builtins := map[string]bool{}
	for _, u := range getDefaultImageURLs() {
		if strings.HasPrefix(u, emulator) || strings.HasPrefix(u, idroidPrefix) {
			builtins[u] = true
		}
	}
	type key struct{ provider, url string }
	seeds := make(map[key]system.SystemImage)
	for _, seed := range desired {
		if (builtins[seed.URL] || (seed.OSType == "ios" && strings.HasPrefix(seed.URL, idroidPrefix))) &&
			seed.InstanceType == "container" && (seed.ProviderType == "docker" || seed.ProviderType == "orbstack") {
			seeds[key{seed.ProviderType, seed.URL}] = seed
		}
	}
	if len(seeds) == 0 {
		return nil
	}
	var rows []system.SystemImage
	if err := tx.Where("created_by IS NULL AND created_at = updated_at AND instance_type = ?", "container").
		Where("(url LIKE ? OR url LIKE ?)", idroidPrefix+"%", emulator+"%").Find(&rows).Error; err != nil {
		return err
	}
	for _, row := range rows {
		// Compare byte-for-byte even when the database collation ignores case.
		seed, ok := seeds[key{row.ProviderType, row.URL}]
		if !ok || row.Architecture != seed.Architecture || row.OSType != seed.OSType ||
			row.OSVersion != seed.OSVersion || row.Name != seed.Name {
			continue
		}
		change := map[string]any{}
		switch {
		case strings.HasPrefix(row.URL, idroidPrefix) && row.Status == "active":
			change["status"] = seed.Status
		case row.URL == emulator+"emulator_14.0" && row.Status == "inactive" && row.MinMemoryMB == 2048 && row.MinDiskMB == 15360,
			strings.HasPrefix(row.URL, emulator) && row.MinMemoryMB == 4096 && row.MinDiskMB == 16384:
			change["min_memory_mb"], change["min_disk_mb"] = seed.MinMemoryMB, seed.MinDiskMB
		}
		if row.URL == android9EmulatorURL && row.GuestBootTimeoutSeconds == 0 &&
			(len(change) != 0 || (row.MinMemoryMB == seed.MinMemoryMB && row.MinDiskMB == seed.MinDiskMB)) {
			change["guest_boot_timeout_seconds"] = seed.GuestBootTimeoutSeconds
		}
		if len(change) == 0 {
			continue
		}
		// Keep the seed eligible for later upgrades, but skip concurrent edits.
		if err := tx.Model(&system.SystemImage{}).
			Where("id = ? AND created_by IS NULL AND created_at = updated_at AND status = ?", row.ID, row.Status).
			Where("guest_boot_timeout_seconds = ?", row.GuestBootTimeoutSeconds).
			Where("name = ? AND url = ? AND min_memory_mb = ? AND min_disk_mb = ?", row.Name, row.URL, row.MinMemoryMB, row.MinDiskMB).
			UpdateColumns(change).Error; err != nil {
			return err
		}
	}
	return nil
}
