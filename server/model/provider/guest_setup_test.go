package provider

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestOnlyVerifiedConsoleCreationSkipsSSH(t *testing.T) {
	for _, mode := range []GuestSetupMode{SetupSSH, SetupInstaller, SetupViewer, 99} {
		var result GuestSetup
		cfg := ProviderInstanceConfig{SetupResult: &result}
		if err := json.Unmarshal([]byte(`{"setupResult":1,"metadata":{"setup":"viewer"}}`), &cfg); err != nil || result.UsesConsole() {
			t.Fatal("request data controlled guest access")
		}
		copyCfg := cfg
		copyCfg.CopyMode = true
		copyCfg.ReportSetup(mode)
		if result.UsesConsole() {
			t.Fatal("copy should retain SSH setup")
		}
		cfg.ReportSetup(mode)
		updates := map[string]interface{}{"username": "root", "password": "pending", "status": "running"}
		result.ApplyLogin(updates)
		console := mode == SetupInstaller || mode == SetupViewer
		if (updates["username"] == "") != console || (updates["password"] == "") != console || updates["status"] != "running" || (result.ProgressStep() == "step.waitingSSHReady") == console {
			t.Fatal(result, updates)
		}
	}
}

func TestWindowsInstallerLoginOnlyForProvisionedGuests(t *testing.T) {
	var result GuestSetup
	cfg := ProviderInstanceConfig{SetupResult: &result, Metadata: map[string]string{"password": "ssh-only"}}
	cfg.ReportWindowsInstaller("unique-password")
	if !result.UsesConsole() || result.ProgressStep() != "step.installerStarted" {
		t.Fatal("Windows installation still needs the viewer")
	}
	updates := map[string]interface{}{"username": "root", "password": "old"}
	result.ApplyLogin(updates)
	if updates["username"] != DockurrWindowsUser || updates["password"] != "unique-password" {
		t.Fatal("installer did not replace the SSH login")
	}
	if out, err := json.Marshal(cfg); err != nil || strings.Contains(string(out), "unique-password") {
		t.Fatal("setup result exposed a secret")
	}
	cfg.ReportSetup(SetupInstaller)
	cfg.CopyMode = true
	cfg.ReportWindowsInstaller("ignored")
	result.ApplyLogin(updates)
	if updates["username"] != "" || updates["password"] != "" {
		t.Fatal("manual installer inherited a login")
	}
}
