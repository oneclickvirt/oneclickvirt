package docker

import (
	"context"
	"errors"
	"net"
	"net/http"
	"net/http/httptest"
	"os/exec"
	"strings"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"oneclickvirt/utils"
)

type consoleSequence struct {
	utils.ShellExecutor
	signals []string
	calls   int
	command string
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

func (c *consoleSequence) ExecuteWithTimeout(command string, _ time.Duration) (string, error) {
	c.command = command
	c.calls++
	return c.signals[min(c.calls, len(c.signals))-1], nil
}

func TestMobileConsoleReadinessLifecycle(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		probe := func(ctx context.Context, signals ...string) (int, error) {
			client := &consoleSequence{signals: signals}
			err := waitRuntimeConsole(ctx, client, "docker", "guest", 28000, idroidConsole, time.Minute)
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
		probe runtimeConsoleProbe
		text  string
		want  bool
	}{
		{"ReDroid viewer without a display", redroidConsole, "viewer-ready", false},
		{"ReDroid launcher", redroidConsole, "1\nmCurrentFocus=Window{abc u0 com.android.launcher/.Launcher}", true},
		{"ReDroid custom app", redroidConsole, "1\nmCurrentFocus=Window{abc u0 com.example.app/.Main}", true},
		{"ReDroid no window service", redroidConsole, "1\nCan't find service: window", false},
		{"ReDroid still booting", redroidConsole, "1\nmCurrentFocus=Window{abc u0 com.android.settings/.FallbackHome}", false},
		{"ReDroid ANR", redroidConsole, "1\nmCurrentFocus=Window{abc u0 Application Not Responding: com.example.app/.Main}", false},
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

func TestMappedViewerHTTP(t *testing.T) {
	if _, err := exec.LookPath("curl"); err != nil {
		t.Skip("needs curl")
	}
	var requests atomic.Int32
	for _, status := range []int{200, 301, 401, 502} {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			requests.Add(1)
			if r.URL.Path != "/" {
				t.Errorf("followed redirect to %q", r.URL.Path)
			}
			w.Header().Set("Location", "/redirect")
			w.WriteHeader(status)
		}))
		port := srv.Listener.Addr().(*net.TCPAddr).Port
		cmd := exec.Command("sh", "-c", viewerLoopbackProbe(port)+"\necho viewer-ready")
		cmd.Env = append(cmd.Environ(), "http_proxy=http://127.0.0.1:1", "no_proxy=", "NO_PROXY=")
		out, err := cmd.CombinedOutput()
		srv.Close()
		if got := err == nil && viewerReady(strings.TrimSpace(string(out))); got != (status == 200) {
			t.Fatalf("viewer returned %d, probe %q %v", status, out, err)
		}
	}
	if requests.Load() != 4 {
		t.Fatalf("unexpected HTTP requests: %d", requests.Load())
	}
}
func TestDockurrViewerFailsClosed(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		client := &consoleSequence{signals: []string{"viewer HTTP 502", "viewer-ready", "viewer HTTP 000", "viewer-ready", "viewer-ready"}}
		check := func(port int) error {
			return waitRuntimeConsole(context.Background(), client, "docker", "vm", port, dockurrConsole, 2*time.Minute)
		}
		if check(65536) == nil || client.calls != 0 {
			t.Fatal("invalid port probed")
		}
		if err := check(40000); err != nil || client.calls != 5 {
			t.Fatalf("viewer readiness: %d %v", client.calls, err)
		}
		client.signals = []string{"viewer-probe-unavailable"}
		if err := check(40000); err == nil || !strings.Contains(err.Error(), "curl") {
			t.Fatalf("missing host probe returned %v", err)
		}
	})
}

func TestAndroidProbeBoundsContainerProcesses(t *testing.T) {
	// BusyBox timeout does not kill a shell's descendants. Each ADB
	// invocation must have its own timeout, including during bootstrap.
	if strings.Count(redroidViewerEntrypoint(0), "timeout -k 1 4 adb ") != 2 ||
		strings.Count(redroidConsole.script, "timeout -k 1 4 adb ") != 3 ||
		!strings.Contains(redroidConsole.script, "exec node ") {
		t.Fatal("ReDroid probes must not leave unbounded child processes")
	}
	synctest.Test(t, func(t *testing.T) {
		for _, probe := range []runtimeConsoleProbe{redroidConsole, emulatorConsole, idroidConsole, dockurrConsole} {
			client := &consoleSequence{signals: []string{"guest-stopped"}}
			_ = waitRuntimeConsole(context.Background(), client, "docker", "guest", 30000, probe, time.Minute)
			if strings.Contains(client.command, "timeout -k 1 9 sh -c") != (probe.label == redroidConsole.label || probe.label == emulatorConsole.label) {
				t.Errorf("incorrect exec timeout for %s", probe.label)
			}
		}
	})
}

func TestEmulatorSkipsWindowProbeBeforeBoot(t *testing.T) {
	if _, err := exec.LookPath("sh"); err != nil {
		t.Skip("requires sh")
	}
	cmd := exec.Command("sh", "-c", `adb(){ case "$2" in getprop) echo 0;; *) echo premature >&2;exit 2;; esac; }
`+emulatorConsole.script)
	if out, err := cmd.CombinedOutput(); err == nil || strings.TrimSpace(string(out)) != "Android boot: 0" {
		t.Fatalf("unexpected early window probe: %q %v", out, err)
	}
}
