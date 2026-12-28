package docker

import (
	"strings"
	"testing"
)

func TestMobileReadinessSignals(t *testing.T) {
	for _, tc := range []struct {
		name  string
		probe mobileConsoleProbe
		text  string
		want  bool
	}{
		{"ReDroid viewer", redroidConsole, "viewer-ready", true},
		{"ReDroid guest booting", redroidConsole, "Android boot: 0", false},
		{"Android launcher", emulatorConsole, "1\nmCurrentFocus=Window{abc u0 com.android.launcher3/.QuickstepLauncher}", true},
		{"Android setup still active", emulatorConsole, "1\nmCurrentFocus=Window{abc u0 com.android.settings/.FallbackHome", false},
		{"Android blank focus", emulatorConsole, "1\nmCurrentFocus=null", false},
		{"iDroid static frame", idroidConsole, "viewer-ready", true},
		{"iDroid waiting for frames", idroidConsole, "waiting for guest display", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := tc.probe.ready(tc.text); got != tc.want {
				t.Fatalf("readiness(%q) = %v, want %v", tc.text, got, tc.want)
			}
		})
	}
	if !strings.Contains(idroidConsole.script, "Image.open") || !strings.Contains(idroidConsole.script, "get(\"frame.jpg\"") {
		t.Fatal("iDroid readiness must verify a decodable static frame")
	}
	if !strings.Contains(emulatorConsole.script, "127.0.0.1:6080") {
		t.Fatal("Android readiness must verify the noVNC endpoint")
	}
	if emulatorConsole.execUser != "1300:1301" {
		t.Fatalf("Android probes must use the non-root guest user, got %q", emulatorConsole.execUser)
	}
}
