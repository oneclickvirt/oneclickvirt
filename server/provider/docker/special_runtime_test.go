package docker

import (
	"strings"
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
