package utils

import (
	"net/url"
	"os"
	"path"
	"strings"
)

// These are the SHA-256 object IDs of the published installer archives.
// CNB raw URLs return Git LFS pointers, not the archives themselves.
const macOSReleasePrefix = "https://github.com/oneclickvirt/macos/releases/download/images/"

var macOSInstallerDigests = map[string]string{
	"high-sierra.iso.7z": "81ae1e766f12f94a283ee51a2b3a0c274ce31b578acdce7eddd22c5ff8cd045e",
	"mojave.iso.7z":      "4145b12588e14c933ad0d3e527b4e1f701b882d505d9dae463349f5062f7b6b1",
	"catalina.iso.7z":    "660078c8a258c8bcde62c49897e5415751f5a17d30d40749a06ae81dc9b1c424",
	"big-sur.iso.7z":     "e15404924199bcf92c6421980a74ad5fdde1dd18a83551726648bd0a1417133a",
	"monterey.iso.7z":    "520f9e35fb4981bc171945d398f4587f780ab2f8dbfb4bf3a9463b2401ccb148",
	"ventura.iso.7z":     "5f735c627d352f0677b6594e3e5f783467a35e34512fc8c6ae31349fce0c9677",
	"sonoma.iso.7z":      "b35ff92067171d72519df05a066d3494b7fdb0eac1603b0a8803c98716707e9c",
	"sequoia.iso.7z":     "f22ad0a9eba713645b566fd6a45f55a0daf9f481e6872cca2407856c6fd33b45",
}

// MacOSInstallerSHA256 only recognizes exact built-in releases. Callers may
// prepend a configured CDN to the full original URL.
func MacOSInstallerSHA256(raw string) string {
	prefix, asset, found := strings.Cut(raw, macOSReleasePrefix)
	if !found || (prefix != "" && !strings.HasSuffix(prefix, "/")) {
		return ""
	}
	return macOSInstallerDigests[asset]
}

func imageMirrorBaseURL() string {
	base := strings.TrimRight(strings.TrimSpace(os.Getenv("ONECLICKVIRT_IMAGE_MIRROR_URL")), "/")
	if base == "" {
		base = "https://www.spiritlhl.com"
	}
	return base
}

func ImageMirrorURL(originalURL string) string {
	base := imageMirrorBaseURL()
	if strings.EqualFold(os.Getenv("ONECLICKVIRT_IMAGE_MIRROR_DISABLE"), "true") {
		return ""
	}
	if index := strings.Index(originalURL, "https://cnb.cool/oneclickvirt/template/-/"); index >= 0 {
		parsed, err := url.Parse(originalURL[index:])
		if err != nil {
			return ""
		}
		if strings.Contains(parsed.Path, "/git/raw/") && strings.Contains(parsed.Path, "/macos/") {
			asset := path.Base(parsed.Path)
			if strings.HasSuffix(asset, ".iso.7z") {
				return base + "/pve/kvm/macos/amd64/" + url.PathEscape(asset)
			}
		}
		if strings.Contains(parsed.Path, "/-/lfs/") {
			return base + "/__mirror/resolve?source=" + url.QueryEscape(parsed.String())
		}
		return ""
	}

	githubURL := originalURL
	if index := strings.Index(githubURL, "https://github.com/oneclickvirt/"); index >= 0 {
		githubURL = githubURL[index:]
	}
	parsed, err := url.Parse(githubURL)
	if err != nil || !strings.EqualFold(parsed.Host, "github.com") {
		return ""
	}
	parts := strings.Split(strings.Trim(parsed.Path, "/"), "/")
	if len(parts) != 6 || parts[0] != "oneclickvirt" || parts[2] != "releases" || parts[3] != "download" {
		return ""
	}
	repo, tag, asset := parts[1], parts[4], path.Base(strings.Join(parts[5:], "/"))
	if asset == "." || asset == "/" || asset == "" {
		return ""
	}
	image := false
	for _, suffix := range []string{".qcow2", ".raw", ".img", ".iso", ".iso.7z", ".7z", ".zip", ".tar.xz", ".tar.zst", ".tar.gz"} {
		if strings.HasSuffix(strings.ToLower(asset), suffix) {
			image = true
			break
		}
	}
	if !image {
		return ""
	}

	root := ""
	switch repo {
	case "macos":
		if MacOSInstallerSHA256(originalURL) == "" {
			return ""
		}
		if asset == "big-sur.iso.7z" {
			asset = "big‑sur.iso.7z"
		} // Upstream uses U+2011.
		return base + "/pve/kvm/macos/amd64/" + url.PathEscape(asset)
	case "pve_kvm_images", "kvm_images":
		root = "pve/kvm"
	case "pve_lxc_images", "lxc_amd64_images", "lxc_arm_images":
		root = "pve/lxc"
	case "incus_images", "lxd_images":
		kind := "lxc"
		if strings.Contains(strings.ToLower(tag), "kvm") || strings.Contains(strings.ToLower(asset), "_kvm") {
			kind = "kvm"
		}
		root = strings.TrimSuffix(repo, "_images") + "/" + kind
	case "docker", "containerd", "podman":
		root = "runtime/" + repo
	default:
		return ""
	}

	lower := strings.ToLower(strings.ReplaceAll(asset, "-", "_"))
	system := "misc"
	for _, candidate := range []string{"rockylinux", "almalinux", "openwrt", "openeuler", "opensuse", "archlinux", "debian", "ubuntu", "alpine", "centos", "oracle", "fedora", "gentoo", "kali", "void", "freebsd", "devuan", "windows", "macos"} {
		if strings.Contains(lower, candidate) {
			system = candidate
			break
		}
	}
	architecture := "amd64"
	if strings.Contains(lower, "arm64") || strings.Contains(lower, "aarch64") {
		architecture = "arm64"
	} else if strings.Contains(lower, "armv7") || strings.Contains(lower, "armhf") || strings.Contains(lower, "arm_") {
		architecture = "arm"
	}

	return base + "/" + root + "/" + system + "/" + architecture + "/" + url.PathEscape(asset)
}

// Some SourceForge landing pages return a transient 503 even though
// the ISO remains available from the official download service.
func sourceForgeDirectMirrorURL(raw string) string {
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil || u.Scheme != "https" || u.Host != "sourceforge.net" || u.User != nil || u.RawQuery != "" || u.Fragment != "" {
		return ""
	}
	parts := strings.SplitN(strings.TrimPrefix(u.Path, "/"), "/", 4)
	if len(parts) != 4 || parts[0] != "projects" || parts[2] != "files" ||
		(parts[1] != "blissos-x86" && parts[1] != "android-x86") ||
		!strings.HasSuffix(parts[3], ".iso/download") || path.Clean(u.Path) != u.Path {
		return ""
	}
	u.Host = "master.dl.sourceforge.net"
	u.Path = "/project/" + parts[1] + "/" + strings.TrimSuffix(parts[3], "/download")
	u.RawPath = ""
	return u.String()
}

// ImageDownloadCandidates returns the node mirror first, followed by caller
// supplied fallbacks, a direct SourceForge mirror when applicable, and the
// original source. Duplicate URLs are removed while preserving order.
func ImageDownloadCandidates(originalURL string, fallbacks ...string) []string {
	result := make([]string, 0, len(fallbacks)+2)
	seen := make(map[string]struct{}, len(fallbacks)+2)
	appendURL := func(value string) {
		value = strings.TrimSpace(value)
		if value == "" {
			return
		}
		if _, exists := seen[value]; exists {
			return
		}
		seen[value] = struct{}{}
		result = append(result, value)
	}
	appendURL(ImageMirrorURL(originalURL))
	if digest := MacOSInstallerSHA256(originalURL); digest != "" {
		appendURL("https://cnb.cool/oneclickvirt/template/-/lfs/" + digest)
	}
	direct := sourceForgeDirectMirrorURL(originalURL)
	for _, fallback := range fallbacks {
		if direct != "" && strings.TrimSpace(fallback) == strings.TrimSpace(originalURL) {
			continue // Proxmox supplies the original URL as the CDN candidate when CDN is disabled.
		}
		appendURL(fallback)
	}
	appendURL(direct)
	appendURL(originalURL)
	if index := strings.Index(originalURL, "https://github.com/oneclickvirt/"); index > 0 {
		appendURL(originalURL[index:])
	}
	return result
}
