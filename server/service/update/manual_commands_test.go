package update

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func commandMap(commands []Command) map[string]Command {
	result := make(map[string]Command, len(commands))
	for _, command := range commands {
		result[command.Key] = command
	}
	return result
}

func TestManualCommandsAreLimitedToDeploymentMode(t *testing.T) {
	tests := []struct {
		name       string
		mode       string
		wantKeys   []string
		forbidText []string
	}{
		{
			name:       "systemd exposes installer actions",
			mode:       ModeSystemd,
			wantKeys:   []string{"script-upgrade", "script-rollback", "restart"},
			forbidText: []string{"docker pull", "docker rm", "docker compose"},
		},
		{
			name:       "docker only exposes image and inspection commands",
			mode:       ModeDocker,
			wantKeys:   []string{"docker-list", "docker-inspect", "docker-pull-full", "docker-pull-no-db"},
			forbidText: []string{"install.sh", "docker rm", "docker run", ":latest"},
		},
		{
			name:       "compose exposes compose workflow only",
			mode:       ModeCompose,
			wantKeys:   []string{"compose"},
			forbidText: []string{"install.sh", "docker rm", "docker pull"},
		},
		{
			name:       "source exposes build workflow only",
			mode:       ModeSource,
			wantKeys:   []string{"source"},
			forbidText: []string{"install.sh", "docker rm", "docker pull"},
		},
		{
			name: "unknown mode exposes no host commands",
			mode: ModeUnknown,
		},
		{
			name: "disabled mode exposes no commands",
			mode: ModeDisabled,
		},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			commands := manualCommands(runtimeConfig{Mode: test.mode, Repo: "oneclickvirt/oneclickvirt", ServiceName: "oneclickvirt"})
			byKey := commandMap(commands)
			for _, key := range test.wantKeys {
				if _, ok := byKey[key]; !ok {
					t.Errorf("expected command %q, got keys %#v", key, byKey)
				}
			}
			for _, command := range commands {
				for _, forbidden := range test.forbidText {
					if strings.Contains(command.Command, forbidden) {
						t.Errorf("mode %s command %q unexpectedly contains %q: %s", test.mode, command.Key, forbidden, command.Command)
					}
				}
			}
		})
	}
}

func TestDockerManualCommandsUseSelectedVersionAndDocumentVariant(t *testing.T) {
	commands := commandMap(manualCommands(runtimeConfig{Mode: ModeDocker}))
	full := commands["docker-pull-full"]
	noDB := commands["docker-pull-no-db"]

	if !strings.Contains(full.Command, "oneclickvirt/oneclickvirt:<版本号>") {
		t.Fatalf("full image pull command must use the selected release: %s", full.Command)
	}
	if !strings.Contains(noDB.Command, "oneclickvirt/oneclickvirt:no-db-<版本号>") {
		t.Fatalf("no-db image pull command must use the selected release: %s", noDB.Command)
	}
	for _, command := range []Command{full, noDB} {
		if !strings.Contains(command.Description, "不会替换正在运行的容器") {
			t.Errorf("command %q does not explain that pulling alone does not recreate a container", command.Key)
		}
	}
}

func TestComposeManualCommandChecksOutSelectedReleaseAndPreservesDatabaseService(t *testing.T) {
	commands := manualCommands(runtimeConfig{Mode: ModeCompose})
	if len(commands) != 1 {
		t.Fatalf("compose commands = %#v", commands)
	}
	command := commands[0]
	for _, want := range []string{"git fetch --tags", "git checkout --detach '<版本号>'", "docker compose up -d --build --force-recreate api web"} {
		if !strings.Contains(command.Command, want) {
			t.Errorf("compose command %q is missing %q", command.Command, want)
		}
	}
	if strings.Contains(command.Command, "mysql") {
		t.Fatalf("compose command should leave the database service and volume untouched: %s", command.Command)
	}
}

func TestSystemdManualCommandsUseConfiguredInstallerAndSelectedTarget(t *testing.T) {
	temp := t.TempDir()
	scriptPath := filepath.Join(temp, "install.sh")
	if err := os.WriteFile(scriptPath, []byte("#!/usr/bin/env bash\n"), 0600); err != nil {
		t.Fatal(err)
	}
	commands := commandMap(manualCommands(runtimeConfig{
		Mode:        ModeSystemd,
		ScriptPath:  scriptPath,
		ServiceName: "oneclickvirt",
	}))
	for _, key := range []string{"script-upgrade", "script-rollback"} {
		if command := commands[key]; !strings.Contains(command.Command, "INSTALL_VERSION='<版本号>'") || !strings.Contains(command.Command, scriptPath) {
			t.Errorf("%s command does not use the selected version and configured installer: %#v", key, command)
		}
	}
}
