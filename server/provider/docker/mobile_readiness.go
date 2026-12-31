package docker

import (
	"context"
	"fmt"
	"strings"
	"time"

	"oneclickvirt/utils"
)

type runtimeConsoleProbe struct {
	label, execUser, script string
	reconnectOffline        string
	retryFirmwareByID       string
	boundADB                bool
	recoverScrcpy           bool
	ready                   func(string) bool
}

func viewerReady(output string) bool { return output == "viewer-ready" }

// Android may report boot_completed before WindowManager is responsive.
// Older builds have no "window displays" subcommand. Retry the full dump
// only if the field is missing, never to override a null focus.
const androidWindowCheck = `boot=$(adb shell getprop sys.boot_completed) || exit 1
` + androidWindowAfterBoot

const androidWindowAfterBoot = `[ "$(printf '%s' "$boot" | tr -d '\r')" = 1 ] || { echo "Android boot: $boot"; exit 1; }
echo 1
windows=$(adb shell 'dumpsys window displays | grep -iE "mCurrentFocus=|mFocusedApp=" | head -2') || exit 1
case "$windows" in
  *mCurrentFocus=*) ;;
  *) windows=$(adb shell 'dumpsys window | grep -iE "mCurrentFocus=|mFocusedApp=" | head -2') || exit 1 ;;
esac
printf '%s\n' "$windows"
window_dump=$(adb shell 'dumpsys window windows') || exit 1
window_status=$(printf '%s\n' "$window_dump" | grep -iE "^ *Window #[0-9]+ Window.*(ImmersiveModeConfirmation|Application Not Responding|Application Error)" || true)
printf '%s\n' "$window_status"
case "$window_status" in
  *Application\ Not\ Responding*|*Application\ Error*) exit 1 ;;
esac
`

// BusyBox timeout signals its direct child only. Bound each ADB call and
// keep the viewer checks in the shared network namespace.
func redroidProbe(image string) runtimeConsoleProbe {
	checks := androidWindowCheck
	viewer := redroidHTTPCheck
	if image == defaultAndroidWebConsoleImage {
		// Android can have a launcher and HTTP 200 even after a System UI
		// timeout or before the device-side scrcpy server is accepting video.
		checks += androidCrashCheck
		viewer += redroidWebSocketCheck
	}
	return runtimeConsoleProbe{
		label:         "ReDroid Web Console",
		recoverScrcpy: image == defaultAndroidWebConsoleImage,
		boundADB:      true,
		script: strings.ReplaceAll(checks, "adb shell", "timeout -k 1 4 adb -s 127.0.0.1:5555 shell") +
			"exec node -e '" + viewer + "'",
		ready: func(output string) bool { return androidWindowReady(output, false) },
	}
}

const redroidHTTPCheck = `const http = require("http")
function fail(msg) { console.error(msg); process.exit(1) }
const req = http.get("http://127.0.0.1:8000/", res => {
  res.resume()
  if (res.statusCode !== 200) fail("viewer HTTP " + res.statusCode)
})
req.on("error", () => fail("viewer unavailable"))
req.setTimeout(4000, () => fail("viewer timeout"))
`

// A stale scrcpy server still returns 101 after Android restarts system_server,
// then fails in DisplayManager. Require the pinned ws8 initial packet (14-byte
// magic, 64-byte device name, display count, display ID, width and height).
// No video or control command is sent. The pinned Node 21 viewer bundles ws.
const redroidWebSocketCheck = `const WS = globalThis.WebSocket || require("ws")
const stream = new WS("ws://127.0.0.1:8886/")
stream.binaryType = "arraybuffer"
let received = false
function unavailable() { fail("scrcpy display unavailable") }
const timer = setTimeout(unavailable, 3500)
stream.onerror = unavailable
stream.onclose = () => { if (!received) unavailable() }
stream.onmessage = event => {
  if (received) return
  if (!(event.data instanceof ArrayBuffer)) unavailable()
  const b = Buffer.from(event.data)
  if (b.length < 94 || b.toString("ascii", 0, 14) !== "scrcpy_initial" ||
      b.readInt32BE(78) < 1 || b.readInt32BE(82) !== 0 ||
      b.readInt32BE(86) <= 0 || b.readInt32BE(90) <= 0) unavailable()
  received = true
  clearTimeout(timer)
  stream.close()
}
`

// Only the bundled server in the viewer's private Android device can be
// restarted. Require its exact argv and a start time older than system_server.
// Never match by PID alone or terminate another app_process.
const redroidStaleServer = `system=$(pidof system_server) || exit 1
case "$system" in ""|*[!0-9]*) exit 1;; esac
started=$(awk '{print $22}' "/proc/$system/stat") || exit 1
for pid in $(pidof app_process); do
  args=$(tr '\000' ' ' < "/proc/$pid/cmdline") || continue
  [ "$args" = "app_process / com.genymobile.scrcpy.Server 1.19-ws8 web ERROR 8886 true " ] || continue
  since=$(awk '{print $22}' "/proc/$pid/stat") || continue
  [ "$since" -gt 0 ] && [ "$since" -lt "$started" ] || continue
  kill -TERM "$pid" && echo stale
  break
done`

func redroidRecoveryCommand(cli, name string) string {
	script := `stale=$(timeout -k 1 4 adb -s 127.0.0.1:5555 shell ` + shellSingleQuote(redroidStaleServer) + `) || exit 1
[ "$(printf '%s' "$stale" | tr -d '\r')" = stale ] || exit 1
timeout -k 1 4 adb disconnect 127.0.0.1:5555 >/dev/null
timeout -k 1 4 adb connect 127.0.0.1:5555`
	return fmt.Sprintf("%s exec %s timeout -k 1 14 sh -c %s", cli, shellSingleQuote(name), shellSingleQuote(script))
}

// Launcher can be focused before Android draws the ANR dialog. The framework
// itself reports as "system", separately from System UI. Filter on the guest
// before bounding the output so unrelated crashes cannot evict this signal.
// Older builds without the events buffer still have the window checks.
const androidCrashCheck = `events=$(adb shell 'date +%s; logcat -b events -v epoch -d -s am_anr am_crash 2>/dev/null |
  grep -E "am_(anr|crash)[[:space:]]*:[[:space:]]*\[[0-9]+,[0-9]+,(system|system_server|com\.(android\.(systemui|launcher[0-9]*)|google\.android\.apps\.nexuslauncher))," |
  tail -n 24') || exit 1
printf '%s\n' "$events" | awk '
  NR == 1 { now = $1 + 0; next }
  now > 0 && $1 + 0 >= now - 90 && $1 + 0 <= now + 1 { exit 1 }
' || { echo "Android UI failure during startup"; exit 1; }
`

// The noVNC HTTP server can keep serving its static page after Xvfb or
// x11vnc has failed. Read the server greeting without sending input or
// starting a VNC session. The enclosing exec still has a nine-second limit.
const emulatorVNCCheck = `wget --no-proxy -q -t 1 -T 2 -O /dev/null http://127.0.0.1:6080/ || exit 1
exec python3 -IS -c '
import socket
with socket.create_connection(("127.0.0.1", 5900), timeout=2) as conn:
    greeting = conn.makefile("rb").read(12)
    if greeting not in (b"RFB 003.003\n", b"RFB 003.007\n", b"RFB 003.008\n"):
        raise SystemExit("invalid VNC greeting")
'`

var emulatorConsole = runtimeConsoleProbe{
	label: "Android Emulator", boundADB: true, execUser: "1300:1301",
	script: `boot=$(adb shell getprop sys.boot_completed 2>&1) || {
  [ "$boot" = "adb: device offline" ] || { printf '%s\n' "$boot"; exit 1; }
  echo "adb: device offline"
  exit 0
}
` + androidWindowAfterBoot + androidCrashCheck + emulatorVNCCheck,
	// Only the private ADB server of a single, offline emulator may be
	// reconnected. Never reset an online, unauthorized or extra device.
	reconnectOffline: `devices=$(adb -H 127.0.0.1 -P 5037 devices) || exit 1
[ "$devices" = "$(printf 'List of devices attached\nemulator-5554\toffline')" ] || exit 1
exec adb -H 127.0.0.1 -P 5037 reconnect offline`,
	ready: emulatorDesktopReady,
}

func emulatorDesktopReady(output string) bool {
	return androidWindowReady(output, true)
}

func androidWindowReady(output string, requireLauncher bool) bool {
	boot, windows, ok := strings.Cut(strings.ToLower(output), "\n")
	if !ok || strings.TrimSpace(boot) != "1" {
		return false
	}
	var focus, app string
	hintWindow := false
	for _, line := range strings.Split(windows, "\n") {
		line = strings.TrimSpace(line)
		switch {
		case strings.HasPrefix(line, "mcurrentfocus="):
			if focus != "" {
				return false
			}
			focus = line
		case strings.HasPrefix(line, "mfocusedapp=activityrecord{"):
			app = line
		case strings.HasPrefix(line, "window #"):
			// A full-screen tutorial can obscure the System UI crash/ANR
			// dialog even when Android reports the launcher as focused.
			if strings.Contains(line, "application not responding:") || strings.Contains(line, "application error:") {
				return false
			}
			if strings.Contains(line, " immersivemodeconfirmation}:") {
				hintWindow = true
			}
		}
	}
	if !strings.HasPrefix(focus, "mcurrentfocus=window{") {
		return false
	}
	// Android can leave its first-use fullscreen hint over a working
	// launcher indefinitely. Never dismiss a dialog on behalf of the user.
	fields := strings.Fields(focus)
	if len(fields) == 3 && fields[1] == "u0" && fields[2] == "immersivemodeconfirmation}" {
		record := strings.Fields(app)
		if !hintWindow || len(record) < 3 || record[1] != fields[1] {
			return false
		}
		focus = record[2]
	}
	// A customized ReDroid image can launch an application at boot.
	return (!requireLauncher || strings.Contains(focus, "launcher")) && strings.Contains(focus, "/") &&
		!strings.Contains(focus, "fallbackhome") && !strings.Contains(focus, "not responding") &&
		!strings.Contains(focus, "application error")
}

// Only a failed, interrupted fetch is resumable. Reuse the original
// container ID, never a potentially recycled name or an old log entry.
func firmwareResumeCommand(cli, id string) string {
	return fmt.Sprintf(`set -eu
id=%s
state=$(%s inspect -f '{{.State.Status}} {{.State.OOMKilled}} {{.State.ExitCode}} {{.State.StartedAt}}' "$id")
set -- $state
[ "$1" = exited ] && [ "$2" = false ] && [ "$3" = 1 ] || exit 1
log=$(%s logs --since "$4" --tail 200 "$id" 2>&1)
printf '%%s\n' "$log" | grep -Fq '[fetch]' || exit 1
printf '%%s\n' "$log" | grep -Eiq 'timed? out|IncompleteRead|connection (reset|aborted)|temporary failure in name resolution|HTTP Error (429|50[0234])' || exit 1
%s start "$id" >/dev/null
echo resumed`, shellSingleQuote(id), cli, cli, cli)
}

// The panel counts the boot logo as a frame, but only increments the counter
// when pixels change. Inspect each JPEG inside the container with the panel's
// Pillow dependency, so a still desktop works without exporting screenshots.
var idroidConsole = runtimeConsoleProbe{
	label: "iDroid Web Console",
	script: `python3 -c '
import http.client, io, json, signal
signal.alarm(10)
from PIL import Image
def get(path, limit):
    c = http.client.HTTPConnection("127.0.0.1", 8080, timeout=4)
    try:
        c.request("GET", "/" + path)
        with c.getresponse() as res:
            if res.status != 200:
                raise SystemExit(1)
            return res.read(limit)
    finally:
        c.close()
s = json.loads(get("api/status", 4096))
if not (s["connected"] and s["power"] and s["width"] > 0 and s["height"] > 0 and s["frames"] > 0):
    print("waiting for guest display")
    raise SystemExit(1)
with Image.open(io.BytesIO(get("frame.jpg", 8*1024*1024)), formats=["JPEG"]) as frame:
    frame.load()
    # On the boot screen only the central logo is lit. Ignore near-black
    # JPEG noise. Even a dark home screen has a status bar or dock.
    gray = frame.convert("L")
    width, height = gray.size
    lit = gray.point(lambda v: 255 if v > 24 else 0).getbbox()
    low, high = gray.getextrema()
    if not lit or low == high:
        raise SystemExit("waiting for guest display content")
    left, top, right, bottom = lit
    if left >= width//3 and right <= width*2//3 and top >= height//3 and bottom <= height*2//3:
        raise SystemExit("waiting for guest to leave boot logo")
print("viewer-ready")
'`,
	ready: viewerReady,
}

// Test the same loopback binding the controller will tunnel to. Never use a
// configured HTTP proxy, follow a redirect or fetch a user-supplied address.
func viewerLoopbackProbe(port int) string {
	return fmt.Sprintf(`if command -v curl >/dev/null 2>&1; then
  code=$(curl -q --noproxy '*' -s --connect-timeout 2 --max-time 4 -o /dev/null -w '%%{http_code}' http://127.0.0.1:%[1]d/) || code=000
elif command -v python3 >/dev/null 2>&1; then
  code=$(python3 -IS -c 'import http.client
c = http.client.HTTPConnection("127.0.0.1", %[1]d, timeout=4)
c.request("GET", "/")
print(c.getresponse().status)' 2>/dev/null) || code=000
else
  echo viewer-probe-unavailable
  exit 0
fi
[ "$code" = 200 ] || { echo "viewer HTTP $code"; exit 1; }`, port)
}

// Dockurr displays installation progress through the Web console. A reachable
// viewer is useful before the guest has an OS, so no guest login is required.
var dockurrConsole = runtimeConsoleProbe{label: "Dockurr Web Console", ready: viewerReady}

func waitRuntimeConsole(ctx context.Context, client utils.ShellExecutor, cli, name string, port int, probe runtimeConsoleProbe, timeout time.Duration) error {
	if port < 1 || port > 65535 {
		return fmt.Errorf("无效的 Web Console 端口 %d", port)
	}
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	guestCheck := "echo viewer-ready"
	if probe.script != "" {
		user := ""
		if probe.execUser != "" {
			user = " --user " + shellSingleQuote(probe.execUser)
		}
		// Killing the local docker CLI leaves an exec process running in
		// the container. Bound ADB inside both Android viewers as well.
		limit := ""
		if probe.boundADB {
			limit = "timeout -k 1 9 "
		}
		guestCheck = fmt.Sprintf("%s exec%s %s %ssh -c %s", cli, user, shellSingleQuote(name), limit, shellSingleQuote(probe.script))
	}
	command := fmt.Sprintf(`state=$(%s inspect -f '{{.State.Status}}' %s) || exit 1
case "$state" in
  exited|dead) echo "guest-stopped"; exit 0;;
  running) ;;
  *) echo "$state"; exit 1;;
esac
%s
%s`, cli, shellSingleQuote(name), viewerLoopbackProbe(port), guestCheck)
	last := ""
	previousOK := false
	var offlineSince time.Time
	firmwareRetries, scrcpyRetries := 0, 0
	retryDelays := []time.Duration{2 * time.Minute, 6 * time.Minute}
	for ctx.Err() == nil {
		output, err := utils.ExecuteShellCommandTimeoutContext(ctx, client, command, 16*time.Second)
		if ctx.Err() != nil {
			break
		}
		last = strings.TrimSpace(utils.StripTerminalCSI(output))
		if err == nil && last == "viewer-probe-unavailable" {
			return fmt.Errorf("%s 入口检查需要宿主机有 curl 或 python3", probe.label)
		}
		if err == nil && last == "guest-stopped" {
			if id := probe.retryFirmwareByID; id != "" && firmwareRetries < 2 {
				if err := utils.SleepContext(ctx, time.Duration(5<<firmwareRetries)*time.Second); err != nil {
					return err
				}
				started, startErr := utils.ExecuteShellCommandTimeoutContext(ctx, client, firmwareResumeCommand(cli, id), 20*time.Second)
				if startErr == nil && strings.TrimSpace(started) == "resumed" {
					firmwareRetries++
					previousOK = false
					continue
				}
			}
			return fmt.Errorf("%s 就绪前容器已退出", probe.label)
		}
		// A slow first boot may leave ADB offline after noVNC is already
		// listening. Allow normal startup first, then at most two bounded
		// attempts within the same guest budget. A reconnect is never a
		// readiness sample, and any change of state resets the grace period.
		if probe.reconnectOffline != "" && err == nil && last == "adb: device offline" && len(retryDelays) != 0 {
			if offlineSince.IsZero() {
				offlineSince = time.Now()
			} else if time.Since(offlineSince) >= retryDelays[0] {
				reconnect := fmt.Sprintf("%s exec --user %s %s timeout -k 1 5 sh -c %s",
					cli, shellSingleQuote(probe.execUser), shellSingleQuote(name), shellSingleQuote(probe.reconnectOffline))
				_, _ = utils.ExecuteShellCommandTimeoutContext(ctx, client, reconnect, 8*time.Second)
				retryDelays = retryDelays[1:]
				offlineSince = time.Time{}
			}
		} else {
			offlineSince = time.Time{}
		}
		streamFailed := probe.recoverScrcpy && strings.HasSuffix(last, "scrcpy display unavailable")
		if streamFailed && scrcpyRetries < 2 && probe.ready(last) {
			scrcpyRetries++
			_, _ = utils.ExecuteShellCommandTimeoutContext(ctx, client, redroidRecoveryCommand(cli, name), 16*time.Second)
		}
		ready := err == nil && !streamFailed && probe.ready(last)
		if ready && previousOK {
			return nil
		}
		previousOK = ready
		if err != nil {
			last = fmt.Sprintf("%v %s", err, last)
		}
		if utils.SleepContext(ctx, min(15*time.Second, timeout/4)) != nil {
			break
		}
	}
	return fmt.Errorf("等待 %s 就绪失败 (上限 %s, 最近状态 %s): %w", probe.label, timeout, utils.TruncateString(last, 500), ctx.Err())
}
