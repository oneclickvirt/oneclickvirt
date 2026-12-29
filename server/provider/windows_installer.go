package provider

import (
	"fmt"
	"regexp"
	"strings"

	"oneclickvirt/utils"
)

var windows11Media = regexp.MustCompile(`(?i)(^|[^a-z0-9])windows[-_ ]?11([^0-9]|$)`)

func IsWindows11Installer(raw string) bool {
	return windows11Media.MatchString(strings.SplitN(strings.SplitN(raw, "?", 2)[0], "#", 2)[0])
}

// WindowsRepackScript never replaces the source ISO. Separate work directories
// let concurrent creates share the finished image without sharing a partial ISO.
func WindowsRepackScript(backend, src, dst, architecture string) string {
	builders := "distrobuilder"
	if backend == "lxd" {
		builders = "lxd-imagebuilder distrobuilder"
	}
	arch := utils.NormalizeArchitecture(architecture)
	return fmt.Sprintf(`set -eu
src=%s
dst=%s
arch=%s
builder=
for candidate in %s; do
  if command -v "$candidate" >/dev/null 2>&1; then
    builder=$candidate
    break
  fi
done
if [ -z "${builder:-}" ]; then
  echo "Missing Windows ISO tool. Install one of these on the node: %s" >&2
  exit 127
fi
work=$(mktemp -d "${dst}.build.XXXXXX")
trap 'rm -rf -- "$work"' EXIT
set -- repack-windows
if "$builder" repack-windows --help 2>&1 | grep -q -- '--windows-arch'; then
  case "$arch" in amd64|arm64) set -- "$@" "--windows-arch=$arch";; esac
elif [ "$arch" = arm64 ]; then
  echo "$builder cannot select ARM64 Windows drivers" >&2
  exit 1
fi
"$builder" "$@" "$src" "$work/install.iso"
test -s "$work/install.iso"
mv -f -- "$work/install.iso" "$dst"
`, utils.ShellSingleQuote(src), utils.ShellSingleQuote(dst), utils.ShellSingleQuote(arch), builders, builders)
}

// The root disk may be local to the new VM (-s) or inherited from a profile.
// Configure this instance only, including the older CLI's split key/value form.
func WindowsInstallerDiskCommand(cli, name, size string) string {
	return windowsRootOption(cli, name, "size", size)
}

// Boot the new, empty disk first and fall through to the installation media.
// Later reboots will prefer Windows without detaching a still-needed DVD.
func WindowsInstallerBootCommand(cli, name string) string {
	return windowsRootOption(cli, name, "boot.priority", "20")
}

func windowsRootOption(cli, name, key, value string) string {
	return fmt.Sprintf(`%[1]s config device override %[2]s root %[3]s=%[4]s ||
%[1]s config device set %[2]s root %[3]s=%[4]s ||
%[1]s config device set %[2]s root %[3]s %[4]s`, utils.ShellSingleQuote(cli), utils.ShellSingleQuote(name), key, utils.ShellSingleQuote(value))
}
