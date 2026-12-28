package docker

import (
	"context"
	"errors"
	"os/exec"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"oneclickvirt/utils"
)

type consoleSequence struct {
	utils.ShellExecutor
	signals []string
	calls   int
}

func TestEmulatorWindowProbe(t *testing.T) {
	if _, err := exec.LookPath("sh"); err != nil {
		t.Skip("requires sh")
	}
	for _, tc := range []struct {
		name, displays, full string
		ready                bool
	}{
		{"display focus", "mCurrentFocus=Window{abc u0 com.android.launcher3/.Launcher}", "", true},
		{"older Android", "", "mCurrentFocus=Window{abc u0 com.android.launcher3/.Launcher}", true},
		{"do not override null focus", "mCurrentFocus=null", "mCurrentFocus=Window{abc u0 com.android.launcher3/.Launcher}", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			cmd := exec.Command("sh", "-c", `
adb() {
    case "$2" in
        getprop) echo 1 ;;
        "dumpsys window displays "*) echo "$DISPLAYS" ;;
        "dumpsys window |"*) echo "$FULL" ;;
        *) return 1 ;;
    esac
}
wget() { return 0; }
`+emulatorConsole.script)
			cmd.Env = append(cmd.Environ(), "DISPLAYS="+tc.displays, "FULL="+tc.full)
			output, err := cmd.Output()
			if err != nil || emulatorDesktopReady(string(output)) != tc.ready {
				t.Fatalf("window probe: %q, %v", output, err)
			}
		})
	}
}

func (c *consoleSequence) ExecuteWithTimeout(_ string, _ time.Duration) (string, error) {
	c.calls++
	return c.signals[min(c.calls, len(c.signals))-1], nil
}

func TestMobileConsoleReadinessLifecycle(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		probe := func(ctx context.Context, signals ...string) (int, error) {
			client := &consoleSequence{signals: signals}
			err := waitMobileConsole(ctx, client, "docker", "guest", idroidConsole, time.Minute)
			return client.calls, err
		}
		ctx := context.Background()
		if n, err := probe(ctx, "viewer-ready", "waiting", "viewer-ready", "viewer-ready"); n != 4 || err != nil {
			t.Errorf("need two consecutive good probes: %d %v", n, err)
		}
		if n, err := probe(ctx, "viewer-ready", "guest-stopped"); n != 2 || err == nil || !strings.Contains(err.Error(), "容器已退出") {
			t.Errorf("guest exit should stop polling: %d %v", n, err)
		}
		if _, err := probe(ctx, "waiting"); !errors.Is(err, context.DeadlineExceeded) {
			t.Errorf("timeout: %v", err)
		}
		cancelled, cancel := context.WithCancel(ctx)
		cancel()
		if n, err := probe(cancelled, "viewer-ready"); n != 0 || !errors.Is(err, context.Canceled) {
			t.Errorf("cancelled: %d %v", n, err)
		}
	})
}

func TestMobileReadinessSignals(t *testing.T) {
	const hint = "  mCurrentFocus=Window{9123e52 u0 ImmersiveModeConfirmation}"
	const home = "  mFocusedApp=ActivityRecord{af51c49 u0 com.google.android.apps.nexuslauncher/.NexusLauncherActivity} t8}"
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
		{"fullscreen tutorial over home", emulatorConsole, "1\r\n" + hint + "\r\n" + home, true},
		{"reversed window order", emulatorConsole, "1\n" + home + "\n" + hint, true},
		{"fullscreen tutorial before boot", emulatorConsole, "0\n" + hint + "\n" + home, false},
		{"fullscreen tutorial alone", emulatorConsole, "1\n" + hint, false},
		{"fullscreen tutorial during setup", emulatorConsole, "1\n" + hint + "\nmFocusedApp=ActivityRecord{abc u0 com.android.settings/.FallbackHome}", false},
		{"different user", emulatorConsole, "1\n" + hint + "\n" + strings.Replace(home, "u0", "u1", 1), false},
		{"ordinary app over home", emulatorConsole, "1\nmCurrentFocus=Window{abc u0 com.android.settings/.Main}\n" + home, false},
		{"ANR over home", emulatorConsole, "1\nmCurrentFocus=Window{abc u0 Application Not Responding: com.android.systemui}\n" + home, false},
		{"null over home", emulatorConsole, "1\nmCurrentFocus=null\n" + home, false},
		{"conflicting focus", emulatorConsole, "1\n" + hint + "\nmCurrentFocus=null\n" + home, false},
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
	if !strings.Contains(emulatorConsole.script, "127.0.0.1:6080") || !strings.Contains(emulatorConsole.script, "mFocusedApp=") {
		t.Fatal("Android readiness must verify noVNC and check the app behind the fullscreen hint")
	}
	if emulatorConsole.execUser != "1300:1301" {
		t.Fatalf("Android probes must use the non-root guest user, got %q", emulatorConsole.execUser)
	}
}
