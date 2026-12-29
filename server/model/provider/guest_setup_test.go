package provider

import (
	"encoding/json"
	"testing"
)

func TestOnlyVerifiedConsoleCreationSkipsSSH(t *testing.T) {
	for _, mode := range []GuestSetup{SetupSSH, SetupInstaller, SetupViewer, 99} {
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
