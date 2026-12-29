package provider

import (
	"context"
	"encoding/json"
	"gorm.io/driver/sqlite"
	"gorm.io/gorm"
	"oneclickvirt/global"
	"oneclickvirt/provider"
	"oneclickvirt/utils"
	"strings"
	"testing"
	"time"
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

func TestParseAshmemCompatIsNotJustModulePresence(t *testing.T) {
	for _, value := range []string{"0", "1", "", "unknown"} {
		got, ok := parseHostCapabilitiesProbe("ARCH=x86_64\nKERNEL=6.8.0\nASHMEM=1\nASHMEM_COMPAT=" + value)
		if !ok || (got.AshmemCompat != nil) != (value == "0" || value == "1") || (got.AshmemCompat != nil && *got.AshmemCompat != (value == "1")) {
			t.Fatalf("unexpected compatibility result for %q: %+v", value, got)
		}
	}
}

func TestParseHostCapabilitiesProbeReportsArm32EL0(t *testing.T) {
	yes, no := true, false
	for _, tc := range []struct {
		value string
		want  *bool
	}{{"1", &yes}, {"0", &no}, {"", nil}} {
		got, ok := parseHostCapabilitiesProbe("ARCH=aarch64\nKERNEL=6.8.0\nCPU=8\nMEMORY=8388608\nDISK=104857600\nARM32_EL0=" + tc.value + "\n")
		if !ok || (got.ARM32EL0 == nil) != (tc.want == nil) || (tc.want != nil && *got.ARM32EL0 != *tc.want) {
			t.Fatalf("ARM32_EL0=%q parsed as %+v, found=%v", tc.value, got.ARM32EL0, ok)
		}
	}
}

func TestParseHostCapabilitiesProbeRejectsIncompleteOutput(t *testing.T) {
	if _, ok := parseHostCapabilitiesProbe("ARCH=amd64\nKVM=1\n"); ok {
		t.Fatal("incomplete probe output should be rejected")
	}
}

type capabilityTestNode struct {
	provider.Provider
	during func()
	probes int
}

func (node *capabilityTestNode) ExecuteSSHCommand(context.Context, string) (string, error) {
	node.probes++
	if node.during != nil {
		node.during()
	}
	return "ARCH=x86_64\nCPU=8\nKERNEL=6.8\nKVM=1\nMEMORY=4194304\nDISK=12345678\n", nil
}

func TestAgentCapabilityFallbackAndConcurrentUpdate(t *testing.T) {
	for _, raw := range []string{"", "null", "{}", `{"architecture":"arm64","kernelVersion":"5.15"}`} {
		if AgentCapabilities([]byte(raw), time.Now(), "lxd") != "" {
			t.Fatalf("expected fallback for %s", raw)
		}
	}
	now := time.Now()
	frame := `{"architecture":"aarch64","kernelVersion":"6.1","observedAt":"1","kvmReadableWritable":false,"privilegedContainers":false,"binderLinux":true,"arm32EL0":false,"seccompUnconfined":true,"availableDiskMB":51200,"totalMemoryMB":8192,"totalCpuCores":4}`
	if AgentCapabilities([]byte(frame), now, "lxd") != "" {
		t.Fatal("legacy module-only binder capability must trigger the remote probe")
	}
	if AgentCapabilities([]byte(strings.Replace(frame, `"arm32EL0":false`, `"arm32EL0":null`, 1)), now, "lxd") != "" {
		t.Fatal("an inconclusive arm32EL0 capability must trigger the remote probe")
	}
	var got utils.HostCapabilities
	withFS := func(value string) string {
		return AgentCapabilities([]byte(strings.Replace(frame, `"binderLinux":true`, `"binderLinux":true,"binderFS":`+value, 1)), now, "lxd")
	}
	if json.Unmarshal([]byte(withFS("false")), &got) != nil || got.BinderLinux {
		t.Fatal("a module without binderfs cannot host isolated Android devices")
	}
	if withFS("true") != "" {
		t.Fatal("binder-capable agents without ashmem compatibility need a remote probe")
	}
	frame = strings.Replace(frame, `"binderLinux":true`, `"binderLinux":true,"ashmemCompat":false`, 1)
	caps := withFS("true")
	if json.Unmarshal([]byte(caps), &got) != nil || !got.BinderLinux || got.AshmemCompat == nil || *got.AshmemCompat {
		t.Fatal("binderfs-capable agent rejected")
	}
	if json.Unmarshal([]byte(caps), &got) != nil || got.Architecture != "arm64" || got.Source != "agent" || got.ObservedAt != now.UTC().Format(time.RFC3339Nano) {
		t.Fatalf("bad normalization: %s", caps)
	}
	db, err := gorm.Open(sqlite.Open(":memory:"), &gorm.Config{})
	if err != nil {
		t.Fatal(err)
	}
	sqlDB, _ := db.DB()
	defer sqlDB.Close()
	old := global.GetDB()
	global.SetDB(db)
	defer global.SetDB(old)
	if err := db.Exec("CREATE TABLE providers(id INTEGER PRIMARY KEY, type TEXT, connection_type TEXT, architecture TEXT, capabilities TEXT, deleted_at DATETIME, updated_at DATETIME); INSERT INTO providers(id,connection_type) VALUES(1,'agent')").Error; err != nil {
		t.Fatal(err)
	}
	save := func() {
		if err := db.Exec("UPDATE providers SET capabilities=?,architecture='arm64' WHERE id=1", caps).Error; err != nil {
			t.Fatal(err)
		}
	}
	read := func() utils.HostCapabilities {
		var raw string
		var c utils.HostCapabilities
		if db.Raw("SELECT capabilities FROM providers WHERE id=1").Scan(&raw).Error != nil || json.Unmarshal([]byte(raw), &c) != nil {
			t.Fatal("missing capabilities")
		}
		return c
	}
	node := &capabilityTestNode{}
	DetectAndUpdateHostCapabilities(1, node)
	if c := read(); c.Source != "remote-probe" || c.TotalMemoryMB != 4096 {
		t.Fatalf("first probe: %+v", c)
	}
	save()
	DetectAndUpdateHostCapabilities(1, node)
	if node.probes != 1 {
		t.Fatal("fresh agent frame was ignored")
	}
	ProbeLegacyAgent(1, node)
	if c := read(); c.Architecture != "amd64" {
		t.Fatal("downgraded agent failed to fall back")
	}
	node.during = save
	DetectAndUpdateHostCapabilities(1, node)
	if read().Source != "agent" {
		t.Fatal("delayed response overwrote a new agent frame")
	}
}

func TestDockerVolumeSpaceOverridesRootOnlyForDocker(t *testing.T) {
	const legacy = `{"architecture":"aarch64","kernelVersion":"6.1","kvmReadableWritable":false,"privilegedContainers":true,"binderLinux":false,"seccompUnconfined":true,"availableDiskMB":35000,"totalMemoryMB":16384,"totalCpuCores":8}`
	for _, kind := range []string{"docker", "orbstack", "lxd", "proxmox", "podman"} {
		docker := kind == "docker" || kind == "orbstack"
		if (AgentCapabilities([]byte(legacy), time.Now(), kind) == "") != docker {
			t.Fatal(kind, "incorrect legacy fallback")
		}
		frame := strings.TrimSuffix(legacy, "}") + `,"dockerVolumeAvailableMB":206000}`
		var got utils.HostCapabilities
		if err := json.Unmarshal([]byte(AgentCapabilities([]byte(frame), time.Now(), kind)), &got); err != nil {
			t.Fatal(err)
		}
		want := int64(35000)
		if docker {
			want = 206000
		}
		if got.AvailableDiskMB != want {
			t.Fatal(kind, got)
		}
	}
	got, ok := parseHostCapabilitiesProbe("ARCH=arm64\nKERNEL=6.1\nDISK=35000000\nDISK=210944000\n")
	if !ok || got.AvailableDiskMB != 206000 {
		t.Fatal(got)
	}
}
