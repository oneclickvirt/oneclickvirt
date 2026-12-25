package docker

import (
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
