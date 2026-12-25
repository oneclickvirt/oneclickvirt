package provider

import (
	"strings"
	"testing"
)

func TestParseHostCapabilitiesProbe(t *testing.T) {
	got, ok := parseHostCapabilitiesProbe(strings.Join([]string{
		"ARCH=x86_64", "KERNEL=6.8.0-31-generic", "KVM=1", "BINDER=0", "ASHMEM=1",
		"PRIV=1", "SECCOMP=1", "DISK=2097152",
	}, "\n"))
	if !ok {
		t.Fatal("probe output should parse")
	}
	if got.Architecture != "amd64" || got.KernelVersion != "6.8.0-31-generic" {
		t.Fatalf("unexpected identity: %+v", got)
	}
	if !got.KVMReadableWritable || got.BinderLinux || !got.AshmemLinux || !got.PrivilegedContainers || !got.SeccompUnconfined {
		t.Fatalf("unexpected boolean capabilities: %+v", got)
	}
	if got.AvailableDiskMB != 2048 {
		t.Fatalf("disk MB = %d, want 2048", got.AvailableDiskMB)
	}
}

func TestParseHostCapabilitiesProbeRejectsIncompleteOutput(t *testing.T) {
	if _, ok := parseHostCapabilitiesProbe("ARCH=amd64\nKVM=1\n"); ok {
		t.Fatal("incomplete probe output should be rejected")
	}
}
