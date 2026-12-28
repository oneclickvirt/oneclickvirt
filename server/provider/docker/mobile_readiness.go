package docker

import (
	"context"
	"fmt"
	"strings"
	"time"

	"oneclickvirt/utils"
)

type mobileConsoleProbe struct {
	label, execUser, script string
	ready                   func(string) bool
}

func viewerReady(output string) bool { return output == "viewer-ready" }

// The viewer and ReDroid share a network namespace. Check the actual guest
// framework and HTTP listener, not merely a running npm/ADB bootstrap process.
var redroidConsole = mobileConsoleProbe{
	label: "ReDroid Web Console",
	script: `boot=$(adb -s 127.0.0.1:5555 shell getprop sys.boot_completed | tr -d '\r')
[ "$boot" = 1 ] || { echo "Android boot: $boot"; exit 1; }
node -e 'const req = require("http").get("http://127.0.0.1:8000/", res => {
  res.resume()
  if (res.statusCode === 200) console.log("viewer-ready")
  else process.exitCode = 1
})
req.setTimeout(4000, () => req.destroy())'`,
	ready: viewerReady,
}

var emulatorConsole = mobileConsoleProbe{
	label:    "Android Emulator",
	execUser: "1300:1301",
	script: `adb shell getprop sys.boot_completed || exit 1
windows=$(adb shell 'dumpsys window displays | grep -iE "mCurrentFocus=|mFocusedApp=" | head -2') || exit 1
case "$windows" in
  *mCurrentFocus=*) printf '%s\n' "$windows" ;;
  *) adb shell 'dumpsys window | grep -iE "mCurrentFocus=|mFocusedApp=" | head -2' || exit 1 ;;
esac
wget -q -T 4 -O /dev/null http://127.0.0.1:6080/`,
	ready: emulatorDesktopReady,
}

func emulatorDesktopReady(output string) bool {
	boot, windows, ok := strings.Cut(strings.ToLower(output), "\n")
	if !ok || strings.TrimSpace(boot) != "1" {
		return false
	}
	var focus, app string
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
		}
	}
	if !strings.HasPrefix(focus, "mcurrentfocus=window{") {
		return false
	}
	// Android 13 can leave its first-use fullscreen hint over a working
	// launcher indefinitely. Never dismiss a dialog on behalf of the user.
	fields := strings.Fields(focus)
	if len(fields) == 3 && fields[1] == "u0" && fields[2] == "immersivemodeconfirmation}" {
		record := strings.Fields(app)
		if len(record) < 3 || record[1] != fields[1] {
			return false
		}
		focus = record[2]
	}
	return strings.Contains(focus, "launcher") && strings.Contains(focus, "/") &&
		!strings.Contains(focus, "fallbackhome") && !strings.Contains(focus, "not responding") &&
		!strings.Contains(focus, "application error")
}

// iDroid only increments frames when the display changes. Its Web Panel
// already uses Pillow. Decode the current JPEG in the container so a static
// desktop works and neither screenshots nor firmware cross the SSH channel.
var idroidConsole = mobileConsoleProbe{
	label: "iDroid Web Console",
	script: `python3 -c '
import io, json, urllib.request
from PIL import Image
def get(path, limit):
    with urllib.request.urlopen("http://127.0.0.1:8080/" + path, timeout=4) as res:
        return res.read(limit)
s = json.loads(get("api/status", 4096))
if not (s["connected"] and s["power"] and s["width"] > 0 and s["height"] > 0 and s["frames"] > 0):
    print("waiting for guest display")
    raise SystemExit(1)
with Image.open(io.BytesIO(get("frame.jpg", 8*1024*1024)), formats=["JPEG"]) as frame:
    frame.load()
print("viewer-ready")
'`,
	ready: viewerReady,
}

func waitMobileConsole(ctx context.Context, client utils.ShellExecutor, cli, name string, probe mobileConsoleProbe, timeout time.Duration) error {
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	// Distinguish a slow guest from a terminated installer, which cannot
	// recover by waiting for its entire firmware download budget.
	command := fmt.Sprintf(`state=$(%s inspect -f '{{.State.Status}}' %s) || exit 1
case "$state" in
  exited|dead) echo "guest-stopped"; exit 0;;
  running) %s exec%s %s sh -c %s;;
  *) echo "$state"; exit 1;;
esac`, cli, shellSingleQuote(name), cli, func() string {
		if probe.execUser == "" {
			return ""
		}
		return " --user " + shellSingleQuote(probe.execUser)
	}(), shellSingleQuote(name), shellSingleQuote(probe.script))
	last := ""
	previousOK := false
	for ctx.Err() == nil {
		output, err := utils.ExecuteShellCommandTimeoutContext(ctx, client, command, 12*time.Second)
		if ctx.Err() != nil {
			break
		}
		last = strings.TrimSpace(utils.StripTerminalCSI(output))
		if err == nil && last == "guest-stopped" {
			return fmt.Errorf("%s 就绪前容器已退出", probe.label)
		}
		ready := err == nil && probe.ready(last)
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
