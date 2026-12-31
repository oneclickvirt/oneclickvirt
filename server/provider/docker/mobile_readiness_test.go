package docker

import (
	"context"
	"encoding/binary"
	"errors"
	"image"
	"image/color"
	"image/draw"
	"image/jpeg"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"oneclickvirt/utils"

	"github.com/gorilla/websocket"
)

var redroidConsole = redroidProbe(defaultAndroidWebConsoleImage)

type consoleSequence struct {
	utils.ShellExecutor
	signals        []string
	calls          int
	command        string
	reconnects     []string
	firmwareStarts int
	firmwareCmds   []string
	firmwareResume bool
}

func TestIDroidDisplayProbe(t *testing.T) {
	python := os.Getenv("OCV_TEST_PYTHON")
	if python == "" {
		python = "python3"
		if err := exec.Command(python, "-c", "from PIL import Image").Run(); err != nil {
			t.Skip("requires Python and Pillow from the iDroid viewer")
		}
	}
	for _, tc := range []struct {
		name string
		lit  image.Rectangle
		want string
	}{
		{"black", image.Rectangle{}, "waiting for guest display content"},
		{"white", image.Rect(0, 0, 360, 780), "waiting for guest display content"},
		{"boot logo", image.Rect(145, 325, 218, 416), "waiting for guest to leave boot logo"},
		{"dark static desktop", image.Rect(27, 21, 75, 35), "viewer-ready"},
		{"light static desktop", image.Rect(0, 80, 360, 740), "viewer-ready"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			frame := image.NewGray(image.Rect(0, 0, 360, 780))
			draw.Draw(frame, tc.lit, image.NewUniform(color.White), image.Point{}, draw.Src)
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				switch r.URL.Path {
				case "/api/status":
					// The actual boot logo and a static home screen can both
					// keep a positive frame counter unchanged across polls.
					_, _ = w.Write([]byte(`{"connected":true,"power":true,"width":1170,"height":2532,"frames":1}`))
				case "/frame.jpg":
					if err := jpeg.Encode(w, frame, nil); err != nil {
						t.Error(err)
					}
				default:
					http.NotFound(w, r)
				}
			}))
			defer srv.Close()
			script := strings.TrimSuffix(strings.TrimPrefix(idroidConsole.script, "python3 -c '"), "'")
			script = strings.Replace(script, `"127.0.0.1", 8080`, `"`+srv.Listener.Addr().String()+`"`, 1)
			output, err := exec.Command(python, "-c", script).CombinedOutput()
			if (err == nil) != (tc.want == "viewer-ready") || strings.TrimSpace(string(output)) != tc.want {
				t.Fatalf("display check: %q, %v, want %q", output, err, tc.want)
			}
		})
	}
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
        "date +%s;"*) echo 1000 ;;
        getprop) echo 1 ;;
        "dumpsys window displays "*) echo "$DISPLAYS" ;;
        "dumpsys window |"*) echo "$FULL" ;;
        "dumpsys window windows"*) echo "$WINDOWS" ;;
        *) return 1 ;;
    esac
}
`+strings.TrimSuffix(emulatorConsole.script, emulatorVNCCheck))
			cmd.Env = append(cmd.Environ(), "DISPLAYS="+tc.displays, "FULL="+tc.full, "WINDOWS=")
			output, err := cmd.Output()
			if err != nil || emulatorDesktopReady(string(output)) != tc.ready {
				t.Fatalf("window probe: %q, %v", output, err)
			}
		})
	}
}

func TestAndroidDelaysReadinessWhileANRDialogIsPending(t *testing.T) {
	if _, err := exec.LookPath("sh"); err != nil {
		t.Skip("requires sh")
	}
	for _, tc := range []struct {
		event string
		ready bool
	}{
		{"  990.125  531  1667 I am_anr  : [0,732,com.android.systemui,43,executing service]", false},
		{"  995.012  500  1600 I am_crash: [0,732,com.android.launcher3,43]", false},
		{"  999.010  500  1600 I am_anr: [0,123,com.google.android.apps.nexuslauncher,43]", false},
		{"  999.010  578  1848 I am_anr  : [0,578,system,818462217,Timed out while trying to bind]", false},
		{"  999.010  578  1848 I am_crash: [578,0,system_server,43]", false},
		{"  909.010  578  1848 I am_anr  : [0,578,system,43]", true},
		{"  999.010  578  1848 I am_anr  : [0,578,system.helper,43]", true},
		{"  999.010  578  1848 I am_anr  : [0,578,com.android.phone,43,waiting for system]", true},
		{"  955.123  578  1848 I am_anr  : [0,578,system,43]" +
			strings.Repeat("\n  960.000  578  1234 I am_crash: [0,100,com.example.app,43]", 30), false},
		{"  900.125  531  1667 I am_anr  : [0,732,com.android.systemui,43,executing service]", true},
		{"  998.120  531  1667 I am_anr  : [0,732,com.android.phone,43]", true},
		{"", true},
	} {
		// Run the actual guest pipeline, including its output limit.
		cmd := exec.Command("sh", "-c", `adb() (
  date() { echo 1000; }
  logcat() { printf '%s\n' "$EVENT"; }
  eval "$2"
)
`+androidCrashCheck)
		cmd.Env = append(cmd.Environ(), "EVENT="+tc.event)
		if err := cmd.Run(); (err == nil) != tc.ready {
			t.Errorf("event %q: %v", tc.event, err)
		}
	}
}

func TestEmulatorVNCGreeting(t *testing.T) {
	for _, name := range []string{"sh", "python3"} {
		if _, err := exec.LookPath(name); err != nil {
			t.Skipf("requires %s", name)
		}
	}
	for _, tc := range []struct {
		greeting string
		want     bool
	}{
		{"RFB 003.008\n", true},
		{"RFB 003.003\n", true},
		{"RFB 003.", false},
		{"HTTP/1.1 200 OK\r\n", false},
		{"", false},
	} {
		ln, err := net.Listen("tcp4", "127.0.0.1:0")
		if err != nil {
			t.Fatal(err)
		}
		go func() {
			if c, err := ln.Accept(); err == nil {
				defer c.Close()
				for _, b := range []byte(tc.greeting) {
					_, _ = c.Write([]byte{b})
				}
			}
		}()
		_, port, _ := net.SplitHostPort(ln.Addr().String())
		script := strings.Replace(emulatorVNCCheck, ", 5900)", ", "+port+")", 1)
		cmd := exec.Command("sh", "-c", "wget() { return 0; }\n"+script)
		out, err := cmd.CombinedOutput()
		ln.Close()
		if (err == nil) != tc.want {
			t.Fatalf("VNC greeting %q: %q %v", tc.greeting, out, err)
		}
	}
}

func (c *consoleSequence) ExecuteWithTimeout(command string, _ time.Duration) (string, error) {
	if strings.Contains(command, "logs --since") {
		c.firmwareStarts++
		c.firmwareCmds = append(c.firmwareCmds, command)
		if c.firmwareResume {
			return "resumed", nil
		}
		return "not-resumable", nil
	}
	if strings.Contains(command, "reconnect offline") || strings.Contains(command, "adb disconnect 127.0.0.1:5555") {
		c.reconnects = append(c.reconnects, command)
		return "viewer-ready", nil // should never count towards the two required samples
	}
	c.command = command
	c.calls++
	return c.signals[min(c.calls, len(c.signals))-1], nil
}

func TestFirmwareResumeCommandIsBoundToInterruptedContainer(t *testing.T) {
	const containerID = "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"
	command := firmwareResumeCommand("docker", containerID)
	for _, part := range []string{
		"docker inspect",
		"{{.State.Status}} {{.State.OOMKilled}} {{.State.ExitCode}} {{.State.StartedAt}}",
		"docker logs --since",
		"--tail 200",
		"[fetch]",
		"grep -Eiq",
		"docker start",
		containerID,
	} {
		if !strings.Contains(command, part) {
			t.Fatalf("resume command is missing %q", part)
		}
	}
	if strings.Contains(command, "tail -n 8") {
		t.Fatalf("transient download errors must be checked across the retained log window: %s", command)
	}
	if strings.Contains(command, "rm -f") || strings.Contains(command, "volume rm") {
		t.Fatalf("resume command must preserve resumable firmware: %s", command)
	}
	if !strings.Contains(firmwareResumeCommand("docker", "unsafe; id"), "id='unsafe; id'") {
		t.Fatal("untrusted identifiers must be shell-quoted")
	}
}

func TestIDroidRetriesOnlyOneKnownFirmwareDownloadFailure(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		const id = "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"
		probe := idroidConsole
		probe.retryFirmwareByID = id
		client := &consoleSequence{signals: []string{"guest-stopped", "viewer-ready", "viewer-ready"}, firmwareResume: true}
		if err := waitRuntimeConsole(context.Background(), client, "docker", "guest", 28080, probe, time.Minute); err != nil {
			t.Fatal(err)
		}
		if client.firmwareStarts != 1 || client.calls != 3 || len(client.firmwareCmds) != 1 ||
			!strings.Contains(client.firmwareCmds[0], "docker logs --since") || !strings.Contains(client.firmwareCmds[0], id) {
			t.Fatalf("firmware recovery used %d retries across %d probes, recovery commands %#v", client.firmwareStarts, client.calls, client.firmwareCmds)
		}
	})

	synctest.Test(t, func(t *testing.T) {
		probe := idroidConsole
		probe.retryFirmwareByID = "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"
		client := &consoleSequence{signals: []string{"guest-stopped"}}
		if err := waitRuntimeConsole(context.Background(), client, "docker", "guest", 28081, probe, time.Minute); err == nil || client.firmwareStarts != 1 {
			t.Fatalf("a completed or corrupt download must fail after one bounded check: starts=%d err=%v", client.firmwareStarts, err)
		}
	})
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
	const hintFocus = "  mCurrentFocus=Window{9123e52 u0 ImmersiveModeConfirmation}"
	const hint = hintFocus + "\n  Window #4 Window{9123e52 u0 ImmersiveModeConfirmation}:"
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
		{"missing window list", emulatorConsole, "1\n" + hintFocus + "\n" + home, false},
		{"ANR under tutorial", emulatorConsole, "1\n" + hint + "\n" + home + "\n  Window #7 Window{985f94 u0 Application Not Responding: com.android.systemui}:", false},
		{"crash under tutorial", redroidConsole, "1\n" + hint + "\n" + home + "\n  Window #7 Window{985f94 u0 Application Error: com.android.systemui}:", false},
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
	// invocation must have its own timeout, including viewer bootstrap and
	// the automatic scrcpy server launch.
	if strings.Count(redroidViewerEntrypoint(0), "timeout -k 1 4 adb ") != 6 ||
		strings.Count(redroidConsole.script, "timeout -k 1 4 adb ") != 5 ||
		!strings.Contains(redroidViewerEntrypoint(0), "scrcpy-server.jar") ||
		!strings.Contains(redroidViewerEntrypoint(0), "app_process / com.genymobile.scrcpy.Server 1.19-ws8 web ERROR 8886 true") ||
		!strings.Contains(redroidViewerEntrypoint(0), "exec npm start") ||
		!strings.Contains(redroidConsole.script, "exec node ") {
		t.Fatal("ReDroid probes must not leave unbounded child processes")
	}
	customViewer := redroidViewerEntrypoint(0, false)
	if strings.Contains(customViewer, "scrcpy-server.jar") ||
		strings.Count(customViewer, "timeout -k 1 4 adb ") != 4 ||
		!strings.HasSuffix(customViewer, "exec npm start") {
		t.Fatal("custom ReDroid viewers must not depend on the pinned scrcpy image")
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

func TestEmulatorOfflineRecovery(t *testing.T) {
	const offline = "adb: device offline"
	const launcher = "1\nmCurrentFocus=Window{abc u0 com.android.launcher/.Launcher}"
	synctest.Test(t, func(t *testing.T) {
		check := func(client *consoleSequence, probe runtimeConsoleProbe, d time.Duration) error {
			return waitRuntimeConsole(context.Background(), client, "docker", "guest", 30000, probe, d)
		}
		// A healthy sample, or even an ADB transition to pending, restarts the grace period.
		client := &consoleSequence{signals: []string{offline, offline, offline, offline, offline, offline, offline, offline, "Android boot: 0", offline, offline, launcher, launcher}}
		if err := check(client, emulatorConsole, 4*time.Minute); err != nil || len(client.reconnects) != 0 {
			t.Fatalf("transient disconnect: %v, retries %d", err, len(client.reconnects))
		}
		client = &consoleSequence{signals: []string{offline, offline, offline, offline, offline, offline, offline, offline, offline, launcher, launcher}}
		if err := check(client, emulatorConsole, 3*time.Minute); err != nil || len(client.reconnects) != 1 || client.calls != 11 {
			t.Fatalf("stable recovery: %v calls=%d retries=%d", err, client.calls, len(client.reconnects))
		}
		if !strings.Contains(client.reconnects[0], "docker exec --user '1300:1301' 'guest' timeout -k 1 5 sh -c ") {
			t.Fatal(client.reconnects[0])
		}
		for _, tc := range []struct {
			probe  runtimeConsoleProbe
			signal string
			want   int
		}{
			{emulatorConsole, offline, 2}, {emulatorConsole, "adb: unauthorized", 0}, {redroidConsole, offline, 0}, {dockurrConsole, offline, 0}, {idroidConsole, offline, 0},
		} {
			client = &consoleSequence{signals: []string{tc.signal}}
			start := time.Now()
			if err := check(client, tc.probe, 30*time.Minute); !errors.Is(err, context.DeadlineExceeded) || len(client.reconnects) != tc.want || time.Since(start) != 30*time.Minute {
				t.Fatalf("%s %q: %v retries=%d elapsed=%s", tc.probe.label, tc.signal, err, len(client.reconnects), time.Since(start))
			}
		}
	})
}

func TestEmulatorADBSelection(t *testing.T) {
	if _, err := exec.LookPath("sh"); err != nil {
		t.Skip("requires sh")
	}
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "adb"), []byte(`#!/bin/sh
case "$*" in
  "shell getprop sys.boot_completed") echo "adb: device offline" >&2; exit 1;;
  "-H 127.0.0.1 -P 5037 devices") printf 'List of devices attached\n%s\n\n' "$DEVICES";;
  "-H 127.0.0.1 -P 5037 reconnect offline") echo reconnected;;
  *) echo unexpected >&2; exit 2;;
esac
`), 0700); err != nil {
		t.Fatal(err)
	}
	run := func(script, devices string) (string, error) {
		cmd := exec.Command("sh", "-c", script)
		cmd.Env = append(cmd.Environ(), "PATH="+dir, "DEVICES="+devices)
		out, err := cmd.CombinedOutput()
		return strings.TrimSpace(string(out)), err
	}
	if out, err := run(emulatorConsole.script, ""); err != nil || out != "adb: device offline" {
		t.Fatalf("offline marker: %q %v", out, err)
	}
	for _, devices := range []string{"emulator-5554\toffline", "emulator-5554\tunauthorized", "emulator-5554\tdevice", "emulator-5554\toffline\nother\toffline", "127.0.0.1:5555\toffline", ""} {
		out, err := run(emulatorConsole.reconnectOffline, devices)
		want := devices == "emulator-5554\toffline"
		if (err == nil) != want || (out == "reconnected") != want {
			t.Errorf("devices=%q output=%q err=%v", devices, out, err)
		}
	}
}

func TestAndroidTutorialWindowStack(t *testing.T) {
	if _, err := exec.LookPath("sh"); err != nil {
		t.Skip("requires sh")
	}
	const script = `adb() {
  case "$2" in
    "date +%s;"*) echo 1000 ;;
    getprop) echo 1 ;;
    "dumpsys window displays "*)
      echo 'mCurrentFocus=Window{4b916cf u0 ImmersiveModeConfirmation}'
      echo 'mFocusedApp=ActivityRecord{bbc2a32 u0 com.google.android.apps.nexuslauncher/.NexusLauncherActivity t10}' ;;
    "dumpsys window windows"*) printf '%s\n' "$WINDOWS" ;;
    *) exit 2 ;;
  esac
}
`
	const tutorial = "  Window #4 Window{4b916cf u0 ImmersiveModeConfirmation}:"
	const dialog = "  Window #7 Window{985f94 u0 Application Not Responding: com.android.systemui}:"
	const launcher = "  Window #8 Window{485c u0 com.google.android.apps.nexuslauncher/.NexusLauncherActivity}:"
	for _, windows := range []string{tutorial, tutorial + "\n" + dialog, dialog + "\n" + tutorial, dialog, tutorial + "\n" + launcher, launcher + "\n" + dialog, ""} {
		cmd := exec.Command("sh", "-c", script+strings.TrimSuffix(emulatorConsole.script, emulatorVNCCheck))
		cmd.Env = append(cmd.Environ(), "WINDOWS="+windows)
		output, err := cmd.Output()
		want := windows == tutorial || windows == tutorial+"\n"+launcher
		if (err == nil && emulatorDesktopReady(string(output))) != want {
			t.Errorf("unexpected window stack result for %q: %q %v", windows, output, err)
		}
	}
}

func TestRedroidViewerRequiresWorkingStream(t *testing.T) {
	if err := exec.Command("node", "-e", "globalThis.WebSocket || require(\"ws\")").Run(); err != nil {
		t.Skip("requires Node with WebSocket or ws")
	}
	if !strings.Contains(redroidConsole.script, "am_anr") || !strings.Contains(redroidConsole.script, redroidWebSocketCheck) {
		t.Fatal("default viewer lost the UI crash or stream check")
	}
	custom := redroidProbe("custom/viewer:1")
	if custom.recoverScrcpy || strings.Contains(custom.script, "8886") || !strings.Contains(custom.script, redroidHTTPCheck) {
		t.Fatal("custom viewer incorrectly requires the bundled scrcpy port")
	}
	for _, tc := range []struct {
		name                         string
		status                       int
		socket, valid, custom, ready bool
	}{
		{"ok", 200, true, true, false, true},
		{"viewer without stream", 200, false, false, false, false},
		{"bad handshake", 200, true, false, false, false},
		{"no display packet", 200, true, true, false, false},
		{"zero dimensions", 200, true, true, false, false},
		{"invalid header", 200, true, true, false, false},
		{"stream without viewer", 503, true, true, false, false},
		{"custom HTTP viewer", 200, false, false, true, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			page := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				w.WriteHeader(tc.status)
			}))
			defer page.Close()
			stream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if !tc.socket {
					w.WriteHeader(200)
					return
				}
				if !tc.valid {
					w.Header().Set("Connection", "Upgrade")
					w.Header().Set("Upgrade", "websocket")
					w.Header().Set("Sec-WebSocket-Accept", "bad")
					w.WriteHeader(101)
					return
				}
				var up websocket.Upgrader
				conn, err := up.Upgrade(w, r, nil)
				if err != nil {
					t.Error(err)
					return
				}
				defer conn.Close()
				if tc.name == "no display packet" {
					return
				}
				b := make([]byte, 179)
				copy(b, "scrcpy_initial")
				binary.BigEndian.PutUint32(b[78:], 1)
				binary.BigEndian.PutUint32(b[86:], 720)
				if tc.name != "zero dimensions" {
					binary.BigEndian.PutUint32(b[90:], 1280)
				}
				if tc.name == "invalid header" {
					b[0] = 0
				}
				if err := conn.WriteMessage(websocket.BinaryMessage, b); err != nil {
					t.Error(err)
				}
				_ = conn.SetReadDeadline(time.Now().Add(5 * time.Second))
				if _, _, err := conn.ReadMessage(); err == nil {
					t.Error("probe sent input to the viewer")
				}
			}))
			defer stream.Close()
			script := redroidHTTPCheck
			if !tc.custom {
				script += redroidWebSocketCheck
			}
			script = strings.NewReplacer("http://127.0.0.1:8000", page.URL, "ws://127.0.0.1:8886", "ws"+strings.TrimPrefix(stream.URL, "http")).Replace(script)
			ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
			defer cancel()
			out, err := exec.CommandContext(ctx, "node", "-e", script).CombinedOutput()
			if ctx.Err() != nil || (err == nil) != tc.ready {
				t.Fatalf("expected ready=%t: %s %v", tc.ready, out, err)
			}
		})
	}
}

func TestRedroidRecoveryIsScoped(t *testing.T) {
	const good = "1\nmCurrentFocus=Window{abc u0 com.android.launcher3/.Launcher}"
	const broken = good + "\nscrcpy display unavailable"
	synctest.Test(t, func(t *testing.T) {
		pending := "1\nmCurrentFocus=null\nscrcpy display unavailable"
		client := &consoleSequence{signals: []string{pending, good, broken, broken, broken, good, good}}
		if err := waitRuntimeConsole(t.Context(), client, "docker", "test-viewer", 8000, redroidConsole, 3*time.Minute); err != nil ||
			len(client.reconnects) != 2 || client.calls != 7 || !strings.Contains(client.reconnects[0], "docker exec 'test-viewer' timeout") {
			t.Fatalf("reconnects %d, samples %d: %v", len(client.reconnects), client.calls, err)
		}
	})
	dir := t.TempDir()
	for _, pid := range []string{"3", "7"} {
		if err := os.Mkdir(filepath.Join(dir, pid), 0700); err != nil {
			t.Fatal(err)
		}
	}
	const server = "app_process / com.genymobile.scrcpy.Server 1.19-ws8 web ERROR 8886 true"
	for _, tc := range []struct {
		argv, since, want string
	}{{server, "100", "TERM 7\nstale\n"}, {server, "200", ""}, {server, "300", ""}, {server + " extra", "100", ""}, {"app_process / other", "55", ""}} {
		for path, data := range map[string]string{
			"3/stat":    strings.Repeat("0 ", 21) + "200\n",
			"7/stat":    strings.Repeat("0 ", 21) + tc.since + "\n",
			"7/cmdline": strings.ReplaceAll(tc.argv, " ", "\x00") + "\x00",
		} {
			if err := os.WriteFile(filepath.Join(dir, path), []byte(data), 0600); err != nil {
				t.Fatal(err)
			}
		}
		cmd := exec.Command("sh", "-c", `pidof() { if [ "$1" = system_server ]; then echo 3; else echo 7; fi; }
kill() { echo "TERM $2"; }
`+strings.ReplaceAll(redroidStaleServer, "/proc/", "./"))
		cmd.Dir = dir
		if out, err := cmd.CombinedOutput(); err != nil || string(out) != tc.want {
			t.Fatalf("%+v: %q %v", tc, out, err)
		}
	}
}
