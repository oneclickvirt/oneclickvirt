package provider

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func TestWindows11InstallerName(t *testing.T) {
	for name, want := range map[string]bool{
		"https://example.test/windows/en-us_windows_11_business_x64.iso": true,
		"WINDOWS-11.iso": true, "windows11.iso": true, "": false,
		"windows_10.iso?return=windows11": false, "windows_110.iso": false, "windows_server_2022.iso": false,
	} {
		if got := IsWindows11Installer(name); got != want {
			t.Errorf("unexpected Windows 11 selection for %q", name)
		}
	}
}

func TestWindowsRepackToolsAndPublication(t *testing.T) {
	if _, err := exec.LookPath("sh"); err != nil {
		t.Skip("requires shell")
	}
	for _, tt := range []struct {
		backend string
		tools   []string
		result  string
		fail    bool
	}{
		{"lxd", []string{"lxd-imagebuilder", "distrobuilder"}, "lxd-imagebuilder", false},
		{"lxd", []string{"distrobuilder"}, "distrobuilder", false},
		{"incus", []string{"lxd-imagebuilder", "distrobuilder"}, "distrobuilder", false},
		{"incus", []string{"distrobuilder"}, "previous", true},
	} {
		t.Run(tt.backend+"-"+tt.result, func(t *testing.T) {
			dir := t.TempDir()
			src, dst := filepath.Join(dir, "win 'install'.iso"), filepath.Join(dir, "win patched.iso")
			write := func(name, body string) {
				t.Helper()
				if err := os.WriteFile(name, []byte(body), 0700); err != nil {
					t.Fatal(err)
				}
			}
			write(src, "installer")
			write(dst, "previous")
			for _, tool := range tt.tools {
				write(filepath.Join(dir, tool), `#!/bin/sh
set -eu
[ "$1" = repack-windows ]
if [ "$2" = --help ]; then echo --windows-arch; exit; fi
[ "$2" = --windows-arch=amd64 ]
[ "$(cat "$3")" = installer ]
case "$4" in */install.iso) ;; *) exit 2;; esac
printf '%s' "${0##*/}" > "$4"
[ -z "$FAIL_REPACK" ]`)
			}
			cmd := exec.Command("sh", "-c", WindowsRepackScript(tt.backend, src, dst, "x86_64"))
			fail := ""
			if tt.fail {
				fail = "yes"
			}
			cmd.Env = []string{"PATH=" + dir + ":/bin:/usr/bin", "FAIL_REPACK=" + fail}
			if out, err := cmd.CombinedOutput(); (err != nil) != tt.fail {
				t.Fatalf("%s: %v", out, err)
			}
			got, err := os.ReadFile(dst)
			if err != nil || string(got) != tt.result {
				t.Fatalf("unexpected published ISO %q %v", got, err)
			}
			files, err := os.ReadDir(dir)
			if err != nil {
				t.Fatal(err)
			}
			for _, f := range files {
				if strings.Contains(f.Name(), ".build.") {
					t.Errorf("temporary working directory leaked: %s", f.Name())
				}
			}
		})
	}
}

func TestWindowsInstallerDiskSupportsBothDeviceOrigins(t *testing.T) {
	if _, err := exec.LookPath("sh"); err != nil {
		t.Skip("requires shell")
	}
	for _, cli := range []string{"lxc", "incus"} {
		for mode, expected := range map[string]int{"override": 1, "set": 2, "legacy": 3, "failure": 3} {
			script := cli + `() {
  echo call
  [ "$3" = "$MODE" ] && return 0
  [ "$MODE" = legacy ] && [ "$6" = size ] && [ "$7" = 40GiB ]
}
` + WindowsInstallerDiskCommand(cli, "vm", "40GiB")
			cmd := exec.Command("sh", "-c", script)
			cmd.Env = []string{"MODE=" + mode}
			out, err := cmd.CombinedOutput()
			if (err != nil) != (mode == "failure") || strings.Count(string(out), "call") != expected {
				t.Fatalf("%s %s: %s %v", cli, mode, out, err)
			}
		}
	}
}

func TestWindowsBootOrderSupportsInheritedAndLocalRoot(t *testing.T) {
	for _, cli := range []string{"lxc", "incus"} {
		for _, mode := range []string{"override", "set", "legacy"} {
			script := cli + `() {
    [ "$4" = demo ] && [ "$5" = root ] || return 3
    if [ "$3" = "$MODE" ]; then [ "$6" = boot.priority=20 ];return;fi
    [ "$MODE" = legacy ] && [ "$3" = set ] && [ "$6" = boot.priority ] && [ "$7" = 20 ]
   }
` + WindowsInstallerBootCommand(cli, "demo")
			cmd := exec.Command("sh", "-c", script)
			cmd.Env = []string{"MODE=" + mode}
			if out, err := cmd.CombinedOutput(); err != nil {
				t.Fatalf("%s %s: %s %v", cli, mode, out, err)
			}
		}
	}
}
