package utils

import (
	"context"
	"errors"
	"strings"
	"testing"
	"testing/synctest"
	"time"
)

func TestExecuteShellCommandWithLifecycleDeadlineUsesRemainingBudget(t *testing.T) {
	deadline := time.Now().Add(40 * time.Millisecond)
	started := time.Now()
	_, err := ExecuteShellCommandWithLifecycleDeadline(context.Background(), NewLocalShellExecutor(time.Second), "exec sleep 2", deadline, "guest init")
	if err == nil {
		t.Fatal("command exceeding the remaining lifecycle budget should fail")
	}
	if elapsed := time.Since(started); elapsed > time.Second {
		t.Fatalf("command ignored lifecycle deadline and took %s", elapsed)
	}
	if _, err := ExecuteShellCommandWithLifecycleDeadline(context.Background(), NewLocalShellExecutor(time.Second), "true", time.Now().Add(-time.Second), "guest init"); err == nil {
		t.Fatal("expired lifecycle deadline should reject command before execution")
	}
}

func TestMobileGuestBootFallbacksAreProviderAndImageSpecific(t *testing.T) {
	for _, tc := range []struct {
		backend, image string
		wait           time.Duration
	}{
		{"docker", "docker://budtmo/docker-android:emulator_14.0", 30 * time.Minute},
		{"orbstack", "android-emulator-emulator_14.0", 30 * time.Minute},
		{"docker", "docker://ghcr.io/tiann/idroid:v0.12.0", 2 * time.Hour},
		{"docker", "docker://ghcr.io/tiann/idroid", 2 * time.Hour},
		{"orbstack", "idroid-latest", 2 * time.Hour},
		{"docker", "docker://redroid/redroid:12.0.0-latest", 3 * time.Minute},
		{"docker", "docker://redroid/redroid:16.0.0-latest", 30 * time.Minute},
		{"orbstack", "docker://redroid/redroid:16.0.0_64only-latest?mirror=test", 30 * time.Minute},
		{"docker", "android-16.0.0_64only-latest", 30 * time.Minute},
		{"docker", "docker://redroid/redroid:16.0.0-latest-custom", 3 * time.Minute},
		{"docker", "docker://other/redroid:16.0.0-latest", time.Minute},
		{"docker", "docker://other/guest?name=ghcr.io/tiann/idroid", time.Minute},
		{"docker", "docker://dockurr/windows:10l", 5 * time.Minute},
		{"orbstack", "docker://dockurr/macos:14", 5 * time.Minute},
		{"docker", "docker://dockurr/windows-helper:11", time.Minute},
		{"docker", "docker://ghcr.io/tiann/idroid-helper:latest", time.Minute},
		{"incus", "idroid-latest", 30 * time.Second},
	} {
		if got := DefaultImageLifecycleTimeouts(tc.backend, "container", tc.image).GuestBoot; got != tc.wait {
			t.Errorf("%s %s boot fallback = %s, want %s", tc.backend, tc.image, got, tc.wait)
		}
	}
}

func TestRedroid16BootBudget(t *testing.T) {
	for _, image := range []string{"android-16.0.0-latest", "docker://redroid/redroid:16.0.0_64only-latest"} {
		for _, tc := range []struct{ override, want int }{{0, 1800}, {123, 123}, {-1, 1800}} {
			got := CreateTaskLifecycleTimeoutSeconds("docker", "container", image, 40, 50, tc.override, 0)
			if got != 2*(40+50+tc.want)+45*60 {
				t.Errorf("wrong viewer and guest budget for %s override %d: %d", image, tc.override, got)
			}
		}
	}
}

func TestResolveImageLifecycleTimeout(t *testing.T) {
	tests := []struct {
		name     string
		override int
		fallback time.Duration
		want     time.Duration
	}{
		{name: "override wins", override: 900, fallback: 5 * time.Minute, want: 15 * time.Minute},
		{name: "zero uses provider fallback", override: 0, fallback: 15 * time.Minute, want: 15 * time.Minute},
		{name: "negative uses provider fallback", override: -1, fallback: 2 * time.Minute, want: 2 * time.Minute},
		{name: "too large uses provider fallback", override: MaxImageLifecycleTimeoutSeconds + 1, fallback: time.Hour, want: time.Hour},
		{name: "missing fallback uses safe default", override: 0, want: 5 * time.Minute},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := ResolveImageLifecycleTimeout(tt.override, tt.fallback); got != tt.want {
				t.Fatalf("ResolveImageLifecycleTimeout(%d, %s) = %s, want %s", tt.override, tt.fallback, got, tt.want)
			}
		})
	}
}

func TestRemainingImageLifecycleTimeoutStopsAtSharedStageDeadline(t *testing.T) {
	deadline := time.Now().Add(20 * time.Millisecond)
	remaining, err := RemainingImageLifecycleTimeout(deadline, "image import")
	if err != nil || remaining <= 0 || remaining > 20*time.Millisecond {
		t.Fatalf("remaining stage budget = %s, error=%v", remaining, err)
	}
	if _, err := RemainingImageLifecycleTimeout(time.Now().Add(-time.Second), "image import"); err == nil {
		t.Fatal("expired image import deadline should return an error")
	}
}

func TestStageTimeoutCanExtendLocalExecutorDefault(t *testing.T) {
	executor := NewSafeShellExecutor(NewLocalShellExecutor(time.Millisecond))
	out, err := ExecuteShellCommandWithLifecycleDeadline(context.Background(), executor, "sleep 0.05 && printf done", time.Now().Add(3*time.Second), "instance init")
	if err != nil || out != "done" {
		t.Fatalf("stage deadline ignored: %q %v", out, err)
	}
}

func TestGuestExecIsReadOnlyAndBoundedByParent(t *testing.T) {
	exec := &runtimeLifecycleExecutor{outputs: []string{"agent-ready\r\n", "echo agent-ready"}}
	if err := WaitForGuestExec(context.Background(), exec, "probe", time.Hour); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 25*time.Millisecond)
	defer cancel()
	if err := WaitForGuestExec(ctx, exec, "probe", time.Hour); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("probe deadline: %v", err)
	}
	if len(exec.commands) != 2 || exec.commands[1] != "probe" {
		t.Fatalf("unexpected mutation: %v", exec.commands)
	}
}

func TestInteractiveInstallerRequiresStableRunning(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		ex := &runtimeLifecycleExecutor{
			outputs: []string{"RUNNING", "STOPPED", "running", "running", "RUNNING\r\n", "RUNNING"},
			errors:  []error{nil, nil, nil, errors.New("status query failed")},
		}
		if err := WaitForInstallerRunning(context.Background(), ex, "status", time.Minute); err != nil || len(ex.commands) != 6 {
			t.Fatalf("accepted an isolated sample or a failed command: %v %v", ex.commands, err)
		}
		ctx, cancel := context.WithTimeout(context.Background(), 7*time.Second)
		defer cancel()
		ex = &runtimeLifecycleExecutor{outputs: []string{"RUNNING", "STOPPED"}}
		if err := WaitForInstallerRunning(ctx, ex, "status", time.Minute); !errors.Is(err, context.DeadlineExceeded) || !strings.Contains(err.Error(), "STOPPED") || len(ex.commands) != 2 {
			t.Fatalf("ignored shared start deadline or last status: %v %v", ex.commands, err)
		}
		cancelled, stop := context.WithCancel(context.Background())
		stop()
		if err := WaitForInstallerRunning(cancelled, ex, "status", time.Minute); !errors.Is(err, context.Canceled) || len(ex.commands) != 2 {
			t.Fatalf("ignored cancellation: %v", err)
		}
	})
}
