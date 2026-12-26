package docker

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"oneclickvirt/provider"
)

func TestDetectDockerAndroidEmulatorRuntime(t *testing.T) {
	for _, config := range []provider.InstanceConfig{
		{ImageURL: "docker://budtmo/docker-android:emulator_14.0"},
		{Image: "android-emulator-emulator_14.0"},
	} {
		image, ok := detectDockerSpecialRuntimeImage(config)
		if !ok {
			t.Fatalf("Android emulator image was not detected for %#v", config)
		}
		if image.Kind != "android-emulator" || image.Image != "budtmo/docker-android:emulator_14.0" {
			t.Fatalf("unexpected Android emulator image mapping: %#v", image)
		}
	}
}

func TestDetectDockerAndroidEmulatorDoesNotMatchRedroid(t *testing.T) {
	image, ok := detectDockerSpecialRuntimeImage(provider.InstanceConfig{
		ImageURL: "docker://redroid/redroid:12.0.0-latest",
		Image:    "android-12.0.0-latest",
	})
	if !ok || image.Kind != "android" || image.Image != "redroid/redroid:12.0.0-latest" {
		t.Fatalf("unexpected Redroid image mapping: %#v, found=%v", image, ok)
	}
}

func TestRedroidLoopbackADB(t *testing.T) {
	d := NewDockerProvider().(*DockerProvider)
	for port, binding := range map[int]string{0: "127.0.0.1::5555/tcp", 12000: "127.0.0.1:12000:5555/tcp"} {
		cmd := d.redroidCommand(provider.InstanceConfig{Name: "phone"}, &dockerSpecialRuntimeImage{Image: "redroid/redroid:12.0.0-latest"}, "", port)
		if strings.Count(cmd, " -p ") != 1 || !strings.Contains(cmd, binding) || !strings.Contains(cmd, "androidboot.use_memfd=1") {
			t.Fatalf("unexpected launch: %s", cmd)
		}
	}
}

func TestViewerLoopbackReservations(t *testing.T) {
	d := NewDockerProvider().(*DockerProvider)
	e := &routedDockerExecutor{outputs: []string{"18000\n18001\n", "18000\n18001\n", "18000\n18001\n"}}
	d.sshClient.SetExecutor(e)
	reserve := func(want int) func() {
		t.Helper()
		port, release, err := d.reserveDockerLoopbackPort(provider.InstanceConfig{}, 18000, 18002)
		if err != nil || port != want {
			t.Fatalf("port = %d, want %d, err = %v", port, want, err)
		}
		return release
	}
	release := reserve(18003)
	defer reserve(18004)()
	release()
	defer reserve(18003)()
	if !strings.Contains(e.commands[0], "ps -aq") || !strings.Contains(e.commands[0], "HostConfig.PortBindings") {
		t.Fatal("stopped container bindings were not included")
	}
}

func TestConcurrentViewerPortReservations(t *testing.T) {
	var wg sync.WaitGroup
	type result struct {
		port    int
		release func()
		err     error
	}
	out := make(chan result, 16)
	for range cap(out) {
		wg.Go(func() {
			d := NewDockerProvider().(*DockerProvider)
			d.sshClient.SetExecutor(&routedDockerExecutor{})
			p, release, err := d.reserveDockerLoopbackPort(provider.InstanceConfig{}, 28000, 0)
			out <- result{p, release, err}
		})
	}
	wg.Wait()
	close(out)
	seen := map[int]bool{}
	for r := range out {
		if r.err != nil || seen[r.port] {
			t.Errorf("port %d assigned twice or failed: %v", r.port, r.err)
		}
		seen[r.port] = true
		if r.release != nil {
			r.release()
		}
	}
}

func TestViewerIsNotAGuest(t *testing.T) {
	setupDockerTestLogger(t)
	d := NewDockerProvider().(*DockerProvider)
	d.connected = true
	e := &dockerDiscoveryExecutor{output: `[{"Id":"guest","Name":"/phone"},{"Id":"helper","Name":"/ocv-viewer-phone","Config":{"Labels":{"oneclickvirt.parent-instance":"phone"}}},{"Id":"user","Name":"/ocv-viewer-other"}]`}
	d.sshClient.SetExecutor(e)
	guests, err := d.DiscoverInstances(context.Background())
	if err != nil || len(guests) != 2 || guests[1].Name != "ocv-viewer-other" {
		t.Fatalf("discovery: %#v %v", guests, err)
	}
	e.output = "phone\tExited (0) 3 minutes ago\tredroid/redroid:12\tabc123\t\nocv-viewer-phone\tUp 1 hour\tviewer:latest\tdef456\tphone\nocv-viewer-other\tExited (0) 1 minute ago\tuser:latest\taaaaaa\t"
	list, err := d.ListInstances(context.Background())
	if err != nil || len(list) != 2 || list[0].ID != "abc123" || list[0].Image != "redroid/redroid:12" || list[1].Name != "ocv-viewer-other" {
		t.Fatalf("list: %#v %v", list, err)
	}
}

func TestStopViewerRequiresLabelAndMatchingName(t *testing.T) {
	for _, tc := range []struct {
		output       string
		wantCommands int
	}{
		{"id1\tocv-viewer-phone\tphone", 4},
		{"id2\tuser-container\tphone", 1},
		{"id3\tocv-viewer-phone\tdifferent", 1},
		{"id4\tocv-viewer-phone", 1},
	} {
		e := &routedDockerExecutor{outputs: []string{tc.output, "running", "", "exited"}}
		d := NewDockerProvider().(*DockerProvider)
		d.sshClient.SetExecutor(e)
		if err := d.stopViewer(context.Background(), "phone"); err != nil {
			t.Fatal(err)
		}
		if len(e.commands) != tc.wantCommands || !strings.Contains(e.commands[0], "label=oneclickvirt.parent-instance=$parent") || tc.wantCommands == 4 && !strings.Contains(e.commands[2], "stop 'id1'") {
			t.Fatalf("unsafe viewer lifecycle: %v", e.commands)
		}
	}
}

func TestMobileRollbackPreservesOtherCreateAttempts(t *testing.T) {
	setupDockerTestLogger(t)
	list := "abc\tocv-viewer-phone\ndef\tphone\n"
	e := &routedDockerExecutor{outputs: []string{list, "other", list, "ours", ""}}
	d := NewDockerProvider().(*DockerProvider)
	d.sshClient.SetExecutor(e)
	d.rollbackMobileCreate(provider.InstanceConfig{Name: "phone", ContainerCreateToken: "ours"}, "android")
	if len(e.commands) != 5 || !strings.Contains(e.commands[4], "rm -f 'def'") || strings.Contains(strings.Join(e.commands, "\n"), "rm -f 'abc'") {
		t.Fatalf("rollback: %v", e.commands)
	}
}

func TestViewerStartsAfterADBIsConnected(t *testing.T) {
	dir := t.TempDir()
	for name, body := range map[string]string{
		"adb": `echo "$*" >> "$TRACE"
case "$1" in
connect) exit 0;;
-s) if [ -f "$TRACE.tried" ]; then echo device; else touch "$TRACE.tried";echo offline;fi;;
esac`,
		"sleep": "exit 0",
		"npm":   `echo "$*" >> "$TRACE"`,
	} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte("#!/bin/sh\n"+body+"\n"), 0700); err != nil {
			t.Fatal(err)
		}
	}
	cmd := exec.Command("sh", "-c", redroidViewerEntrypoint)
	cmd.Env = append(os.Environ(), "PATH="+dir+":"+os.Getenv("PATH"), "TRACE="+filepath.Join(dir, "trace"))
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("%v: %s", err, out)
	}
	body, err := os.ReadFile(filepath.Join(dir, "trace"))
	if err != nil || string(body) != strings.Repeat("connect 127.0.0.1:5555\n-s 127.0.0.1:5555 get-state\n", 2)+"start\n" {
		t.Fatalf("unexpected launch order: %q (%v)", body, err)
	}
}
