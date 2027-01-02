package docker

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"oneclickvirt/provider"
)

func TestAndroidEmulatorSeparatesDisplayLocksFromPersistentData(t *testing.T) {
	for _, p := range []provider.Provider{NewDockerProvider(), NewOrbstackProvider()} {
		cfg := provider.InstanceConfig{Name: "android", CPU: "8", Memory: "12g"}
		image := &dockerSpecialRuntimeImage{Image: "budtmo/docker-android:emulator_14.0"}
		cmd := p.(*DockerProvider).androidEmulatorCommand(cfg, image, " --network lab", 31000, "avd-data", 30*time.Minute)
		for _, part := range []string{
			"--network lab", "--restart unless-stopped", "--tmpfs /tmp:rw,nosuid,nodev,mode=1777,size=256m",
			"--device=/dev/kvm", "-v 'avd-data':/home/androidusr", "-p '127.0.0.1:31000:6080/tcp'",
			"DEVICE_INTERVAL_WAITING=32", "-no-snapshot", "os.setuid(1300)",
		} {
			if !strings.Contains(cmd, part) {
				t.Errorf("%s: missing %q", p.GetType(), part)
			}
		}
		if strings.Contains(cmd, "-wipe-data") || strings.Contains(cmd, "--privileged") {
			t.Fatalf("%s: unsafe emulator startup", p.GetType())
		}
	}
}

func TestAndroidEmulatorSettingsPreserveDataAndCustomDevice(t *testing.T) {
	config := provider.InstanceConfig{CPU: "8", Memory: "12g"}
	device, args := androidEmulatorSettings(config)
	if device != "Nexus 4" || args != "-cores 8 -memory 8192 -no-snapshot" {
		t.Fatalf("unexpected Android defaults: %q %q", device, args)
	}
	config.Metadata = map[string]string{"android_emulator_device": "Samsung Galaxy S10"}
	if device, _ := androidEmulatorSettings(config); device != "Samsung Galaxy S10" {
		t.Fatalf("unexpected custom device: %q", device)
	}
}

func TestAndroidEmulatorPollSecondsUsesGuestBudget(t *testing.T) {
	for _, tc := range []struct {
		seconds, budget, interval int
	}{
		{0, 1800, 32}, {90, 90, 2}, {114, 114, 2}, {115, 115, 3},
		{600, 600, 11}, {3600, 3600, 64}, {7200, 7200, 64},
		{-1, 1800, 32}, {172801, 1800, 32},
	} {
		cfg := provider.InstanceConfig{
			ImageURL:                  "docker://budtmo/docker-android:emulator_playstore_12.0",
			ImageImportTimeoutSeconds: 30, InstanceInitTimeoutSeconds: 90,
			GuestBootTimeoutSeconds: tc.seconds,
		}
		budget := dockerSpecialGuestBootTimeout(cfg)
		if got := androidEmulatorPollSeconds(budget); got != tc.interval || budget != time.Duration(tc.budget)*time.Second {
			t.Errorf("override %d: controller budget %s, image poll %ds", tc.seconds, budget, got)
		}
	}
}

func TestAndroidEmulatorGuestMemoryMB(t *testing.T) {
	for _, tc := range []struct {
		value string
		want  int64
	}{
		{"4g", 4096}, {"4gb", 4096}, {"4096m", 4096}, {"4096mb", 4096},
		{"4000000000", 3814}, {"8589934592", 8192}, {"", 0}, {"bad", 0},
	} {
		if got := androidEmulatorGuestMemoryMB(tc.value); got != tc.want {
			t.Errorf("androidEmulatorGuestMemoryMB(%q) = %d, want %d", tc.value, got, tc.want)
		}
	}
}

func TestAndroidEmulatorGuestMemoryLeavesRuntimeHeadroom(t *testing.T) {
	for _, tc := range []struct {
		container, guest int64
	}{
		{0, 0}, {4096, 2048}, {6144, 2048}, {8192, 4096},
		{12288, 8192}, {16384, 12288}, {32768, 12288},
	} {
		if got := androidEmulatorGuestMemoryLimitMB(tc.container); got != tc.guest {
			t.Errorf("guest RAM for %d MB container = %d MB, want %d MB", tc.container, got, tc.guest)
		}
	}
}

func TestAndroidEmulatorGuestCoreCountFollowsContainerCPU(t *testing.T) {
	for _, tc := range []struct {
		value string
		want  int
	}{
		{"4", 4}, {"8", 8}, {"8.0", 8}, {"", 0}, {"0", 0}, {"33", 0}, {"bad", 0},
	} {
		if got := androidEmulatorGuestCoreCount(tc.value); got != tc.want {
			t.Errorf("androidEmulatorGuestCoreCount(%q) = %d, want %d", tc.value, got, tc.want)
		}
	}
}

func TestAndroidEmulatorVolumeLock(t *testing.T) {
	if _, err := exec.LookPath("python3"); err != nil {
		t.Skip("requires python3")
	}
	const exercise = `import fcntl, os, pathlib, subprocess, sys
home = pathlib.Path(os.environ["HOME"])
avd = home / "emulator"
avd.mkdir()
pid = avd / "hardware-qemu.ini.lock"
data = avd / "userdata-qemu.img"
pid.write_text("62")
data.write_text("keep")
def launch():
    return subprocess.run([sys.executable, "-IS", "-c", "import os, pathlib\n"+sys.argv[1]], capture_output=True)
with (avd / "multiinstance.lock").open("w") as active:
    fcntl.lockf(active, fcntl.LOCK_EX)
    assert launch().returncode != 0 and pid.exists()
guard = os.open(home, os.O_RDONLY)
fcntl.flock(guard, fcntl.LOCK_EX)
assert launch().returncode != 0 and pid.exists()
os.close(guard)
result = launch()
assert result.returncode == 0, result.stderr
assert not pid.exists() and data.read_text() == "keep"
`
	cmd := exec.Command("python3", "-IS", "-c", exercise, androidEmulatorVolumeLock)
	cmd.Env = append(cmd.Environ(), "HOME="+t.TempDir())
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("emulator volume lock: %v %s", err, out)
	}
}

func TestDockerAndroidEmulatorBootstrapPreservesDataAndDropsPrivileges(t *testing.T) {
	bootstrap := androidEmulatorRootlessBootstrap()
	for _, required := range []string{
		"pathlib.Path(\"/etc/passwd\")",
		"p.write_text(\"root:x:0:0:root:/root:/bin/bash\" + chr(10) + data)",
		"os.setgroups([1301])",
		"os.setgid(1301)",
		"os.setuid(1300)",
		`os.environ["HOME"] = "/home/androidusr"`,
		`os.environ["USER"] = "androidusr"`,
		`shutil.rmtree("/home/androidusr/.android/avd/running", ignore_errors=True)`,
		"mixins/scripts/run.sh",
	} {
		if !strings.Contains(bootstrap, required) {
			t.Fatalf("emulator bootstrap must contain %q", required)
		}
	}
	if strings.Contains(bootstrap, "docker-android start") {
		t.Fatal("emulator bootstrap must preserve the upstream start script")
	}
}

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
		cmd := d.redroidCommand(provider.InstanceConfig{Name: "phone"}, &dockerSpecialRuntimeImage{Image: "redroid/redroid:12.0.0-latest"}, "", port, dockerBinderMountPath("phone"))
		if strings.Count(cmd, " -p ") != 1 || !strings.Contains(cmd, binding) || !strings.Contains(cmd, "androidboot.use_memfd=1") {
			t.Fatalf("unexpected launch: %s", cmd)
		}
		for _, device := range []string{"binder", "hwbinder", "vndbinder"} {
			if !strings.Contains(cmd, "source=/var/lib/oneclickvirt/binderfs/mounts/phone/"+device+",target=/dev/"+device) {
				t.Fatalf("missing binderfs bind mount for %s: %s", device, cmd)
			}
		}
	}
}

func TestRedroidBinderFSSetupAndCleanupAreScoped(t *testing.T) {
	setup := dockerBinderMountSetupCommand("phone-1", "test-owner")
	for _, want := range []string{
		"mount -t binder binder",
		"BINDER_CTL_ADD",
		"0xC1086201",
		"chmod 0666",
		"oneclickvirt-binderfs.service",
		"Before=docker.service",
	} {
		if !strings.Contains(setup, want) {
			t.Errorf("binderfs setup missing %q", want)
		}
	}
	cleanup := dockerBinderMountCleanupCommand("phone-1", "")
	if !strings.Contains(cleanup, "rm -f '/var/lib/oneclickvirt/binderfs/instances/phone-1'") || !strings.Contains(cleanup, "umount '/var/lib/oneclickvirt/binderfs/mounts/phone-1'") {
		t.Fatalf("binderfs cleanup is not scoped to the guest: %s", cleanup)
	}
	if dockerBinderMountPath("../../etc") != "" || !strings.Contains(dockerBinderMountCleanupCommand("../../etc", ""), "exit 0") {
		t.Fatal("invalid guest name escaped the binderfs mount root")
	}
}

func TestBinderRollbackChecksCreateToken(t *testing.T) {
	dir := t.TempDir()
	marker := filepath.Join(dir, "instances/phone")
	if err := os.MkdirAll(filepath.Dir(marker), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(marker, []byte("new-owner"), 0600); err != nil {
		t.Fatal(err)
	}
	for _, owner := range []string{"failed-owner", "new-owner"} {
		cleanup := strings.ReplaceAll(dockerBinderMountCleanupCommand("phone", owner), "/var/lib/oneclickvirt/binderfs", dir)
		if err := exec.Command("sh", "-c", cleanup).Run(); err != nil {
			t.Fatal(err)
		}
		if _, err := os.Stat(marker); (owner == "new-owner") != os.IsNotExist(err) {
			t.Fatalf("owner %q marker: %v", owner, err)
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
	d.rollbackSpecialRuntimeCreate(provider.InstanceConfig{Name: "phone", ContainerCreateToken: "ours"}, "android")
	if len(e.commands) != 6 || !strings.Contains(e.commands[4], "rm -f 'def'") || !strings.Contains(e.commands[5], "binderfs/instances/phone") || strings.Contains(strings.Join(e.commands, "\n"), "rm -f 'abc'") {
		t.Fatalf("rollback: %v", e.commands)
	}
}

func TestViewerStartsAfterADBIsConnected(t *testing.T) {
	dir := t.TempDir()
	deadline, err := exec.LookPath("timeout")
	if err != nil {
		t.Skip("requires timeout")
	}
	for name, body := range map[string]string{
		// Keep the outer safety deadline. The mocked commands are instantaneous
		// once scheduled, but a busy race build can delay exec past four seconds.
		// Check the per-call limit without timing the build host's scheduler.
		"timeout": `if [ "$1" = "-k" ]; then
    case "$2 $3 $4" in
      "1 4 adb"|"1 9 adb"|"1 20 adb") ;;
      *) exit 2 ;;
    esac
    shift 3
    exec "$@"
fi
exec "$REAL_TIMEOUT" "$@"`,
		"adb": `echo "$*" >> "$TRACE"
	case "$1" in
	connect|push|forward) exit 0;;
	-s) if [ "$4" = service ]; then echo "Service display: found"
	  elif [ "$3" = shell ] && [ "${4#CLASSPATH=}" != "$4" ]; then
	    case "$4" in *" </dev/null >/dev/null 2>&1 &") ;; *) exit 2;; esac
	    [ -z "$REJECT_LAUNCH" ] || exit 1
	    echo accepted >> "$TRACE"
	  elif [ "$3" = shell ] && [ "$4" = getprop ]; then
    if [ -f "$TRACE.boot" ]; then printf '1\r\n'; else touch "$TRACE.boot"; echo 0; fi
  elif [ -f "$TRACE.tried" ]; then echo device; else touch "$TRACE.tried";echo offline;fi;;
esac`,
		"sleep": "exit 0",
		"npm":   `echo "$*" >> "$TRACE"`,
	} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte("#!/bin/sh\n"+body+"\n"), 0700); err != nil {
			t.Fatal(err)
		}
	}
	cmd := exec.Command("sh", "-c", redroidViewerEntrypoint(0))
	jar := filepath.Join(dir, "scrcpy-server.jar")
	if err := os.WriteFile(jar, []byte("fixture"), 0600); err != nil {
		t.Fatal(err)
	}
	cmd.Env = append(os.Environ(), "PATH="+dir+":"+os.Getenv("PATH"), "TRACE="+filepath.Join(dir, "trace"), "REAL_TIMEOUT="+deadline, "SCRCPY_SERVER_JAR="+jar)
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("%v: %s", err, out)
	}
	body, err := os.ReadFile(filepath.Join(dir, "trace"))
	trace := string(body)
	bootCheck := "-s 127.0.0.1:5555 shell getprop sys.boot_completed"
	displayCheck := "-s 127.0.0.1:5555 shell service check display"
	orderedCommands := []string{
		"connect 127.0.0.1:5555",
		"-s 127.0.0.1:5555 get-state",
		bootCheck,
		displayCheck,
		"push " + jar + " /data/local/tmp/scrcpy-server.jar",
		"forward --remove-all",
		"forward tcp:8001 tcp:8886",
		"-s 127.0.0.1:5555 shell CLASSPATH=/data/local/tmp/scrcpy-server.jar nohup app_process / com.genymobile.scrcpy.Server 1.19-ws8 web ERROR 8886 true",
		"accepted",
		"start",
	}
	previousCommand := -1
	for _, command := range orderedCommands {
		commandIndex := strings.Index(trace, command)
		if commandIndex <= previousCommand {
			err = fmt.Errorf("command %q was missing or out of order", command)
			break
		}
		previousCommand = commandIndex
	}
	firstBootCheck := strings.Index(trace, bootCheck)
	displayIndex := strings.Index(trace, displayCheck)
	// Readiness polling may repeat getprop after a successful display check.
	// The launch contract requires a successful boot/display sample before the
	// server starts, not that no later polling ever checks boot_completed.
	if err != nil || strings.Count(trace, bootCheck) < 2 || firstBootCheck >= displayIndex || !strings.HasSuffix(trace, "start\n") {
		t.Fatalf("unexpected launch order: %q (%v)", trace, err)
	}

	rejected := exec.Command("sh", "-c", redroidViewerEntrypoint(0))
	rejected.Env = append(cmd.Env, "REJECT_LAUNCH=1")
	if err := rejected.Run(); err == nil {
		t.Fatal("viewer started despite a rejected ADB launch")
	}
	body, err = os.ReadFile(filepath.Join(dir, "trace"))
	if err != nil || strings.Count(string(body), "shell CLASSPATH=") != 2 || strings.Count(string(body), "\nstart\n") != 1 {
		t.Fatalf("rejected launch must not start npm: %q (%v)", body, err)
	}
}

func TestDockurrMacOSUsesBoundedWebPortPersistentDataAndScopedCleanup(t *testing.T) {
	image, ok := detectDockerSpecialRuntimeImage(provider.InstanceConfig{ImageURL: "docker://dockurr/macos:14"})
	if !ok || image.Kind != "macos" || image.Image != "dockurr/macos:latest" || image.Version != "14" {
		t.Fatalf("unexpected Dockurr mapping: %#v, found=%v", image, ok)
	}
	config := provider.InstanceConfig{Name: "mac-test", CPU: "8", Memory: "10g", Disk: "100G", ContainerCreateToken: "create-token"}
	volume := macOSDataVolumeName(config.Name)
	command := dockerMacOSRunCommand("docker", config, image, " --label create-token", 38042, volume, dockurrHost{knownEntrypoint: true})
	for _, want := range []string{"--device=/dev/kvm", "--device=/dev/net/tun", "--cap-add=NET_ADMIN", "-p '127.0.0.1:38042:8006/tcp'", "-v '" + volume + "':/storage", "'VERSION=14'", "'DISK_TYPE=sata'", "'CPU_CORES=8'", "'RAM_SIZE=10g'", "'DISK_SIZE=100G'"} {
		if !strings.Contains(command, want) {
			t.Errorf("missing %q in %s", want, command)
		}
	}
	for _, forbidden := range []string{"--privileged", "0.0.0.0:", "5900/tcp"} {
		if strings.Contains(command, forbidden) {
			t.Errorf("unsafe/unneeded listener or privilege %q in %s", forbidden, command)
		}
	}
	if !strings.Contains(volume, "mac-test") || len(macOSDataVolumeName(strings.Repeat("x", 180))) > 120 {
		t.Fatalf("invalid persistent volume name %s", macOSDataVolumeName(strings.Repeat("x", 180)))
	}
}

func TestDockurrMacOSAcceptsOnlyDocumentedVersionSelectors(t *testing.T) {
	for version, expected := range map[string]string{
		"11": "11", "12": "12", "13": "13", "14": "14", "15": "15", "26": "26",
		"big-sur": "11", "monterey": "12", "ventura": "13", "sonoma": "14", "sequoia": "15", "tahoe": "26",
	} {
		image, ok := detectDockerSpecialRuntimeImage(provider.InstanceConfig{ImageURL: "docker://dockurr/macos:" + version})
		if !ok || image.Kind != "macos" || image.Version != expected || !isSupportedDockurrMacOSVersion(image.Version) {
			t.Errorf("Dockurr selector %q mapped to %#v, found=%v", version, image, ok)
		}
	}
	image, ok := detectDockerSpecialRuntimeImage(provider.InstanceConfig{ImageURL: "docker://dockurr/macos:10.15"})
	if !ok || image.Kind != "macos" || isSupportedDockurrMacOSVersion(image.Version) {
		t.Fatalf("unsupported Catalina selector was accepted: %#v, found=%v", image, ok)
	}
}

func TestDockurrMacOSNestedKVMUsesSingleGuestCPUAndInvariantTSC(t *testing.T) {
	image := &dockerSpecialRuntimeImage{Kind: "macos", Image: "dockurr/macos:latest", Version: "14"}
	config := provider.InstanceConfig{Name: "mac-nested", CPU: "8", Memory: "10g", Disk: "100G"}
	command := dockerMacOSRunCommand("docker", config, image, " --label create-token", 38042, macOSDataVolumeName(config.Name), dockurrHost{knownEntrypoint: true, nested: true, invariantTSC: true})
	for _, want := range []string{"'CPU_CORES=1'", "'CPU_FLAGS=-xsaves,+invtsc'", "'VERSION=14'", "--cpus='8'"} {
		if !strings.Contains(command, want) {
			t.Errorf("missing nested macOS setting %q in %s", want, command)
		}
	}
	if strings.Contains(command, "'CPU_CORES=8'") {
		t.Fatalf("nested macOS guest was not capped to one vCPU: %s", command)
	}

	withoutStableTSC := dockerSpecialMacOSEnvFlags(config, "14", true, false, false)
	if !strings.Contains(withoutStableTSC, "'CPU_CORES=1'") || !strings.Contains(withoutStableTSC, "'CPU_FLAGS=-xsaves'") || strings.Contains(withoutStableTSC, "+invtsc") {
		t.Fatalf("nested guest without invariant TSC got unsafe CPU flags: %s", withoutStableTSC)
	}
	withXSAVES := dockerSpecialMacOSEnvFlags(config, "14", true, false, true)
	if strings.Contains(withXSAVES, "CPU_FLAGS=-xsaves") {
		t.Fatalf("nested guest with XSAVES support had the feature masked: %s", withXSAVES)
	}
	nativeWithoutXSAVES := dockerSpecialMacOSEnvFlags(config, "14", false, false, false)
	if !strings.Contains(nativeWithoutXSAVES, "'CPU_FLAGS=-xsaves'") {
		t.Fatalf("host without XSAVES was not protected from QEMU's unsupported feature warning: %s", nativeWithoutXSAVES)
	}
}

func TestDockurrMacOSHostCPUProbeRequiresInvTSC(t *testing.T) {
	probe := dockerVirtualizationProbeScript()
	for _, feature := range []string{"grep -qw invtsc /proc/cpuinfo", "grep -qw xsaves /proc/cpuinfo"} {
		if !strings.Contains(probe, feature) {
			t.Fatalf("macOS CPU probe does not check exact feature %q: %s", feature, probe)
		}
	}
	if strings.Contains(probe, "grep -qw constant_tsc") {
		t.Fatalf("macOS CPU probe incorrectly treats constant_tsc as proof of invtsc support: %s", probe)
	}
}

type windowsStageExecutor struct {
	routedDockerExecutor
	path, content string
	perm          os.FileMode
	reject        bool
}

func (e *windowsStageExecutor) UploadContent(content, path string, perm os.FileMode) error {
	e.path, e.content, e.perm = path, content, perm
	if e.reject {
		return os.ErrPermission
	}
	return nil
}

func TestWindowsInstallerSecretStaging(t *testing.T) {
	const password = "test-password-must-stay-out-of-command-lines"
	id := strings.Repeat("c", 64)
	for _, reject := range []bool{true, false} {
		c := &windowsStageExecutor{reject: reject}
		d := NewDockerProvider().(*DockerProvider)
		d.sshClient.SetExecutor(c)
		if d.startWindowsInstaller(context.Background(), "reused-name", password, time.Minute) == nil || len(c.commands) > 0 {
			t.Fatal("copied credentials to a mutable container name")
		}
		err := d.startWindowsInstaller(context.Background(), id, password, time.Minute)
		cmd := strings.Join(c.commands, "\n")
		if (err != nil) != reject || c.content != password || c.perm != 0600 || !strings.HasPrefix(c.path, "/tmp/ocv-win-") ||
			strings.Contains(cmd, password) || !strings.HasPrefix(cmd, "mkdir -m 700 ") ||
			!strings.Contains(c.commands[len(c.commands)-1], "rm -f "+c.path+" && rmdir ") {
			t.Fatal("incorrect Windows credential delivery or cleanup")
		}
		if strings.Contains(cmd, "docker start") == reject || (!reject && !strings.Contains(cmd, "docker cp "+c.path+" "+id+":/run/.ocv-password && docker start "+id)) {
			t.Fatal("installer must start only after a successful copy")
		}
	}
}

func TestDockurrNATModuleSetup(t *testing.T) {
	// Exercise the generated shell without touching the machine's modules
	// or requiring Docker. Even a noisy, failing modprobe must not leak
	// into the immutable ID used for Windows credential delivery.
	run := func(script, image string, alreadyLoaded bool, want string) {
		t.Helper()
		missing := "true"
		if alreadyLoaded {
			missing = "false"
		}
		script = strings.ReplaceAll(script, dockurrNeedsComment, missing)
		cmd := exec.Command("sh", "-ec", `
modprobe() { loaded="$1"; echo noise; echo denied >&2; return 1; }
docker() {
  case "$1" in
    inspect) echo "$IMAGE" ;;
    create|run) printf "%064d" 0 ;;
    *) return 2 ;;
  esac
}
`+script+`
printf "|%s" "$loaded"`)
		cmd.Env = append(os.Environ(), "IMAGE="+image, "loaded=")
		if output, err := cmd.CombinedOutput(); err != nil || string(output) != want {
			t.Fatalf("image %q loaded=%t got %q, %v, want %q", image, alreadyLoaded, output, err, want)
		}
	}
	cfg := provider.InstanceConfig{Name: "test"}
	for _, ref := range []string{"dockurr/windows:11l", "dockurr/windows:2022", "dockurr/macos:14"} {
		image, _ := detectDockerSpecialRuntimeImage(provider.InstanceConfig{ImageURL: "docker://" + ref})
		var cmd string
		if image.Kind == "macos" {
			cmd = dockerMacOSRunCommand("docker", cfg, image, "", 38000, "data", dockurrHost{})
		} else {
			cmd = dockerDockurrWindowsRunCommand("docker", cfg, image, "", 40000, "data", dockurrHost{})
		}
		run(cmd, ref, false, strings.Repeat("0", 64)+"|xt_comment")
		run(cmd, ref, true, strings.Repeat("0", 64)+"|")
	}
	e := &routedDockerExecutor{}
	d := NewDockerProvider().(*DockerProvider)
	d.sshClient.SetExecutor(e)
	d.prepareExistingDockurrNetwork(context.Background(), "test")
	for _, ref := range []string{"dockurr/windows:latest", "dockurr/macos:latest"} {
		run(e.commands[0], ref, false, "|xt_comment")
		run(e.commands[0], ref, true, "|")
	}
	for _, ref := range []string{"debian:12", "other/dockurr/windows:latest", "spiritlhl/wds:2022", ""} {
		run(e.commands[0], ref, false, "|")
	}
}

func TestDockurrUnattendedWindowsEditions(t *testing.T) {
	for _, tag := range []string{"10", "10l", "10e", "11", "11l", "11e", "latest", "xp", "7u", "2022", "custom"} {
		image, _ := detectDockerSpecialRuntimeImage(provider.InstanceConfig{ImageURL: "docker://dockurr/windows:" + tag})
		cmd := dockerDockurrWindowsRunCommand("docker", provider.InstanceConfig{Name: "win"}, image, "", 40211, "data", dockurrHost{knownEntrypoint: true, nested: true})
		want := strings.Contains(" 10 10l 10e 11 11l 11e latest ", " "+tag+" ")
		for _, part := range []string{"docker create ", "USERNAME=OCVUser", "cat /run/.ocv-password", "AutoAdminLogon", "UserAuthentication"} {
			if strings.Contains(cmd, part) != want {
				t.Errorf("edition %s: unexpected %s", tag, part)
			}
		}
		if strings.Contains(cmd, "-e 'PASSWORD=") || strings.Contains(cmd, ":3389/") || !strings.Contains(cmd, "waitForBoot") {
			t.Errorf("edition %s: unexpected password, RDP or watchdog configuration", tag)
		}
	}
}

func TestWindowsRDPRequiresExplicitTCPMapping(t *testing.T) {
	for _, tc := range []struct {
		ports []string
		want  string
	}{
		{nil, ""},
		{[]string{"0.0.0.0:22440:22/tcp", "30100:3389/udp"}, ""},
		{[]string{"0:3389", "65536:3389", "3389", "invalid:31234:3389"}, ""},
		{[]string{"31000:3389/udp", "127.0.0.1:31001:3389/tcp"}, "127.0.0.1:31001:3389/tcp"},
		{[]string{"[::1]:31000:3389"}, "[::1]:31000:3389/tcp"},
		{[]string{"31000:3389"}, "0.0.0.0:31000:3389/tcp"},
	} {
		cfg := provider.InstanceConfig{Name: "windows", Ports: tc.ports}
		wds, _ := detectDockerSpecialRuntimeImage(provider.InstanceConfig{ImageURL: "docker://spiritlhl/wds:2022"})
		dockurr, _ := detectDockerSpecialRuntimeImage(provider.InstanceConfig{ImageURL: "docker://dockurr/windows:11l"})
		for _, cmd := range []string{
			dockerWindowsRuntimeRunCommand("docker", cfg, wds, ""),
			dockerDockurrWindowsRunCommand("docker", cfg, dockurr, "", 40041, "data", dockurrHost{}),
		} {
			if (tc.want == "" && strings.Contains(cmd, ":3389/")) ||
				(tc.want != "" && (!strings.Contains(cmd, " -p '"+tc.want+"'") || strings.Count(cmd, ":3389/") != 1)) {
				t.Errorf("ports %v: unexpected RDP binding in %s", tc.ports, cmd)
			}
		}
	}
}

func TestDockurrWindowsSelectedVersionReachesTheGuest(t *testing.T) {
	image, ok := detectDockerSpecialRuntimeImage(provider.InstanceConfig{ImageURL: "docker://dockurr/windows:10l"})
	if !ok || image.Kind != "windows" || image.Image != "dockurr/windows:latest" || image.Version != "10l" {
		t.Fatalf("unexpected Dockurr Windows mapping: %#v, found=%v", image, ok)
	}
	fromName, found := detectDockerSpecialRuntimeImage(provider.InstanceConfig{Image: "windows-dockurr-10l"})
	if !found || *fromName != *image {
		t.Fatalf("name-only lookup did not preserve the Dockurr runtime: %#v", fromName)
	}
	config := provider.InstanceConfig{Name: "windows-test", CPU: "4", Memory: "8g", Disk: "64g", Ports: []string{"33896:3389/tcp"}}
	command := dockerWindowsRuntimeRunCommand("docker", config, image, " --label test=one")
	for _, want := range []string{"'VERSION=10l'", "'dockurr/windows:latest'", "0.0.0.0:33896:3389/tcp", "--device=/dev/kvm"} {
		if !strings.Contains(command, want) {
			t.Errorf("missing %q in %s", want, command)
		}
	}
	latest := &dockerSpecialRuntimeImage{Kind: "windows", Image: "dockurr/windows:latest", Version: "latest"}
	if flags := dockerSpecialWindowsEnvFlags(latest); flags != "" {
		t.Fatalf("default Dockurr Windows launch unexpectedly overrides VERSION: %q", flags)
	}
	wds := &dockerSpecialRuntimeImage{Kind: "windows", Image: "spiritlhl/wds:2022", Version: "2022"}
	if flags := dockerSpecialWindowsEnvFlags(wds); flags != "" {
		t.Fatalf("WDS launch unexpectedly received a Dockurr-only VERSION: %q", flags)
	}
	volume := dockurrWindowsDataVolumeName(config.Name)
	command = dockerDockurrWindowsRunCommand("docker", config, image, " --label test=one", 40041, volume, dockurrHost{})
	for _, want := range []string{"'VERSION=10l'", "'dockurr/windows:latest'", "0.0.0.0:33896:3389/tcp", "127.0.0.1:40041:8006/tcp", "'" + volume + "':/storage", "oneclickvirt.web-console=dockurr-windows", "CPU_CORES=4", "RAM_SIZE=8g", "DISK_SIZE=64g"} {
		if !strings.Contains(command, want) {
			t.Errorf("missing %q in Dockurr run command %s", want, command)
		}
	}
	if strings.Contains(command, "/sbin/init") || strings.Contains(command, "--privileged") {
		t.Fatalf("Dockurr Windows was launched using the legacy WDS command: %s", command)
	}
	config.Ports = nil
	command = dockerDockurrWindowsRunCommand("docker", config, image, "", 40041, volume, dockurrHost{})
	if strings.Contains(command, ":3389/") || !strings.Contains(command, "127.0.0.1:40041:8006/tcp") {
		t.Fatalf("unexpected port exposure without an RDP mapping: %s", command)
	}
}

func TestViewerADBWaitUsesGuestBootOverride(t *testing.T) {
	for _, tc := range []struct {
		seconds int
		want    string
	}{
		{0, "timeout 180 "}, {467, "timeout 467 "}, {-1, "timeout 180 "}, {172801, "timeout 180 "},
	} {
		if cmd := redroidViewerEntrypoint(tc.seconds); !strings.HasPrefix(cmd, tc.want) || !strings.HasSuffix(cmd, "exec npm start") {
			t.Fatalf("unexpected ADB wait: %s", cmd)
		}
	}
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "adb"), []byte("#!/bin/sh\nexit 1\n"), 0700); err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command("sh", "-c", redroidViewerEntrypoint(1))
	cmd.Env = append(os.Environ(), "PATH="+dir+":"+os.Getenv("PATH"))
	if out, err := cmd.CombinedOutput(); err == nil || !strings.Contains(string(out), "ADB unavailable after 1 seconds") {
		t.Fatalf("offline viewer reported success: %v %s", err, out)
	}
}

func TestDockurrFirmwareWatchdogOnlyWrapsKnownBootScript(t *testing.T) {
	const known = `["/usr/bin/tini","-s","/run/entry.sh"]` + "\n"
	for _, tc := range []struct {
		probe    string
		override int
		want     time.Duration
	}{
		{known + "0 1 1", 0, 0}, {known + "1 0 0", 0, 5 * time.Minute},
		{known + "0 0 0", 822, 822 * time.Second}, {known + "1 0 0", 172801, 5 * time.Minute},
		{"other\n1 1 0", 120, 0}, {"", 120, 0},
	} {
		if got := parseDockurrHost(tc.probe).windowsBootWatchdog(tc.override); got != tc.want {
			t.Fatalf("%q watchdog = %v", tc.probe, got)
		}
	}
	for _, tc := range []struct{ source, want string }{{"30", "300"}, {"75", "75"}} {
		path := filepath.Join(t.TempDir(), "entry.sh")
		script := "#!/bin/bash\nwaitForBoot() { echo \"$1 $2\"; }\npid=19\nwaitForBoot \"$pid\" " + tc.source + " &\nwait\n"
		if err := os.WriteFile(path, []byte(script), 0700); err != nil {
			t.Fatal(err)
		}
		cmd := exec.Command("bash", "-ec", strings.ReplaceAll(dockurrEntrypoint(5*time.Minute), "/run/entry.sh", shellSingleQuote(path)))
		if out, err := cmd.CombinedOutput(); err != nil || strings.TrimSpace(string(out)) != "19 "+tc.want {
			t.Fatalf("watchdog output %q: %v", out, err)
		}
		if original, err := os.ReadFile(path); err != nil || string(original) != script {
			t.Fatal("upstream entrypoint changed")
		}
	}
}

func TestDockurrISOPageCacheAccounting(t *testing.T) {
	const entry = `#!/bin/bash
set -Eeuo pipefail
. utils.sh      # Load functions
getMemoryInfo
`
	const helper = `getMemoryInfo() {
    local current=4900 limit=5000
    local available=$(( limit - current ))
    echo "$available"
}
return 0
`
	for _, tc := range []struct {
		name, stat, want    string
		legacy, upstreamFix bool
	}{
		{"clean ISO pages", "file 4500\nfile_mapped 20\nfile_dirty 10\nfile_writeback 5\nshmem 15\n", "4550", false, false},
		{"v1 totals", "total_cache 4500\ntotal_dirty 30\ntotal_writeback 10\ntotal_mapped_file 10\n", "4550", true, false},
		{"anonymous pressure", "anon 4900\n", "100", false, false},
		{"changing sample", "file 5100\n", "100", false, false},
		{"missing statistics", "", "100", false, false},
		{"upstream fixed", "file 4500\n", "100", false, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			write := func(name, data string) {
				t.Helper()
				if err := os.WriteFile(filepath.Join(dir, name), []byte(data), 0700); err != nil {
					t.Fatal(err)
				}
			}
			write("entry.sh", entry)
			source := helper
			if tc.upstreamFix {
				source = "# accounts for memory.stat\n" + source
			}
			write("utils.sh", source)
			stat := "memory.stat"
			if tc.legacy {
				if err := os.Mkdir(filepath.Join(dir, "memory"), 0700); err != nil {
					t.Fatal(err)
				}
				stat = "memory/memory.stat"
			} else {
				write("memory.max", "5000")
			}
			if tc.stat != "" {
				write(stat, tc.stat)
			}
			launch := strings.NewReplacer("/run/entry.sh", "./entry.sh", "/sys/fs/cgroup/", "./").Replace(dockurrEntrypoint(0))
			cmd := exec.CommandContext(t.Context(), "bash", "-ec", launch)
			cmd.Dir = dir
			if out, err := cmd.CombinedOutput(); err != nil || strings.TrimSpace(string(out)) != tc.want {
				t.Fatalf("available = %q, want %s: %v", out, tc.want, err)
			}
			if original, err := os.ReadFile(filepath.Join(dir, "utils.sh")); err != nil || string(original) != source {
				t.Fatal("changed upstream helpers on disk")
			}
		})
	}
}

func TestIDroidChecksVolumeInsideDaemon(t *testing.T) {
	cmd := idroidVolumeProbe("docker", "qa-data", "ghcr.io/tiann/idroid:latest")
	for _, part := range []string{"run --rm", "--network none", "--read-only", "src=qa-data,dst=/data,readonly,volume-nocopy", "--entrypoint python3", "os.statvfs", "f_bavail"} {
		if !strings.Contains(cmd, part) {
			t.Fatalf("missing %q in %q", part, cmd)
		}
	}
	for value, ok := range map[string]bool{"42949672960\r\n": true, "42949672959": false, "0": false, "-1": false, "": false, "df: no such file": false, "123\n456": false} {
		if got := checkIDroidVolumeSpace(value); (got == nil) != ok {
			t.Errorf("unexpected space result %q: %v", value, got)
		}
	}
}
