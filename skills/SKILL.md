---
name: oneclickvirt
description: OneClickVirt operations skill for managing containers, virtual machines, provider nodes, health checks, and metrics through MCP.
metadata:
  version: "20270102-171355"
  author: oneclickvirt
  homepage: https://github.com/oneclickvirt/oneclickvirt
---

# OneClickVirt Skill

## Overview

This skill helps an AI assistant operate a OneClickVirt deployment through the built-in MCP server. It is useful for routine instance management, provider inspection, platform health checks, and guided troubleshooting.

In DSH, **Plugin settings** controls sidebar visibility and **About this project** links to installation guides and repositories. Both work while signed out. Have the user enter credentials on the **Sign in** tab to connect the controller.

In DSH, use Overview for quotas, Nodes for compatible instance types, and Create instance to review the selected image and resource minimums. Use Instances for power actions, aliases, port mappings, snapshots, metrics, diagnostics and consoles. For Linux, Open console uses controller SSH directly. Enable Execution Host from the instance details for a native workspace. Verify queued work in Tasks. Expand a chat tool result to return to the panel. For a running SSH guest, confirm the instance and an existing absolute directory before calling `oneclickvirt_prepare_remote_workspace`. Prefer `mode=native` with Execution Host and local SSH keys or an agent. Only the user may verify new SSH fingerprints against the guest console in the instance panel. Never trust a key from chat. Open a new chat in the registered workspace and check isolation support and access policy before running commands. Optional `mode=remote` requires dsh-remote and can modify ~/.ssh/config. Never send passwords, tokens or console tickets in chat.

Before creation, super administrators can use `list_images` to check image status and boot notes. Check `setupMode` for the expected next step. Only `unattended` indicates a hands-off workflow. Activating another source with the same name, provider, instance type and architecture replaces the active choice. New Android and iDroid images start inactive. In System Images, activate the chosen version for the target provider and architecture before creating an instance. An archive marked `bootWarning=requires_cgroup_v1` fails to boot on cgroup v2-only hosts. Select a compatible host or a newer image. For `bootWarning=idroid_display_unavailable`, ARM64 boot tests produced no display. Prefer iDroid v0.8 or newer. For `bootWarning=android_emulator_nested_anr`, System UI stopped responding during nested KVM boot tests. Try bare-metal KVM or ReDroid on a node with Binder support. Check the selected archive, provider and architecture individually. Do not infer a warning from the OS version. A missing warning does not guarantee compatibility. Filter with `os_type` and `architecture`. If an image starts slowly, check `imageImportTimeoutSeconds` (download and import), `instanceInitTimeoutSeconds` (creation), and `guestBootTimeoutSeconds` (boot and SSH readiness). These are wait limits in seconds. Zero or absence uses the provider default. Administrators can edit the affected step in System Images. Do not send these fields to instance creation. ReDroid needs binderfs for device isolation. The two ReDroid 16.0.0 tags also need /dev/ashmem or a memfd that supports ASHMEM_GET_SIZE. Check ashmemCompat or choose ReDroid 15. Mixed-ABI ReDroid is hidden on ARM64 hosts without AArch32 EL0; select _64only tags there. Its Web Console checks the boot flag, a focused window and the viewer, and the default boot limit is 1800 seconds for those two ReDroid 16.0.0 tags and 180 seconds for other ReDroid tags. Android Emulator needs KVM, 8 vCPUs, 12 GiB of RAM and 16 GiB of disk. It requires a stable launcher plus reachable noVNC before creation succeeds, with a 30-minute fallback. The emulator_9.0 seed allows 3600 seconds for first-boot encryption and app optimization. The controller sets the Docker-Android startup helper’s polling interval from the guest boot budget and checks the desktop independently for the full budget. If the sole local emulator stays offline, the controller attempts up to two ADB reconnects within that budget. iDroid requires native ARM64, kernel 5.13 or newer, seccomp=unconfined, at least 8 GB and 40 GB, then waits up to two hours for its Web Console. The controller checks the iDroid display twice and keeps waiting on a blank frame or a centered boot logo on black. A still desktop can pass without the frame counter increasing. Confirm input by opening Settings and using Home Swipe in Web Console. For supported Dockurr Windows images, the firmware watchdog defaults to 300 seconds on nested hosts. Per-image boot limits override these waits. Docker and OrbStack check the node's loopback viewer before saving access. Allow five minutes by default for a Dockurr progress page. Confirm guest installation in the console. A running Proxmox, LXD or Incus installer VM only confirms VM startup. LXD prefers lxd-imagebuilder and falls back to distrobuilder. Incus uses distrobuilder. Use Proxmox for the stock Windows XP SP3 x86 CD. It uses an IDE disk and RTL8139 NIC and has no WIM files for LXD or Incus. For Windows 11 check virtual TPM support. On Proxmox, BlissOS uses Q35 and UEFI. Windows, Android-x86 and BlissOS try the system disk before the ISO. OpenCore stays first for macOS. On existing PVE 5.4 and 6.4 nodes the controller uses the legacy EFI disk for BlissOS. PVE 5.4 also needs the legacy boot order. For new hosts prefer Debian 12 or 13. Windows 11 and macOS installation media require a newer PVE node with virtual TPM or OpenCore disk import support. On supported nested hosts, Android-x86 8.1-r6, 8.1-r6-k49 and 9.0-r2 offer an optional Install (VESA) menu entry. It erases the selected disk after confirmation. Leave the default Live entry selected for a temporary session. The VESA entries skip the setup wizard for 8.1-r6-k49 and for standard 9.0-r2 with managed Proxmox IPv4 NAT. Choose a launcher on first boot. For the latter, keep the OCV_NET CD attached through first boot. Check that eth0 matches ipconfig0 before using port forwarding. For a stock supported Windows x64 ISO on managed Proxmox IPv4 NAT, verify that Windows applied the network answer file. Docker disk checks prefer the data volume when visible. For `step.installerStarted`, open the console to finish setup. For `step.viewerReady`, open the Web Console. Neither step assigns a root password. In MCP and DSH, use `catalog` with `provider_id` and `instance_type` to check node-specific choices. For Android, iOS (iDroid) and macOS, use the exact returned name and check `minMemoryMB` and `minDiskMB`. The admin create API takes memory in MB and disk in GB. Open supported web consoles from the panel and keep session tickets private.

For Dockurr Windows 10 and 11 desktop presets, follow Setup in Web Console. Dockurr needs KVM. WDS also needs privileged containers. For RDP, check for an explicit TCP mapping to guest port 3389. If the panel shows OCVUser, read the initial local password in the instance details and change it in Windows. Never relay passwords or console tickets through MCP or DSH. Confirm the desktop after installation. Android Emulator checks the VNC greeting as well as the web page. New containers isolate temporary display locks from persistent Android data.

With the bundled ReDroid viewer, wait for Android startup, a responsive foreground window and a scrcpy WebSocket handshake with valid display dimensions. Verify input by opening Settings and returning Home. On Proxmox, the prepared BlissOS 16.9.7 DVDs from 2024-10-11 support Quick Install for FOSS Generic, GApps Generic and FOSS Go. **Quick Install (erase disk, no OTA)** erases the selected disk after two confirmations and restarts automatically. Use it only on a verified blank disk. Keep the DVD attached until you can boot from disk. If the EFI partition is empty, use **Boot installed BlissOS 16.9.7** when the prepared DVD offers it. Verify the target disk before confirming any installation. Never reinstall to diagnose a missing boot entry.

What this skill can do:

- List, create, start, stop, restart, inspect, and delete instances.
- List providers and run provider health checks.
- Read system status, health, configuration, and monitoring resources.
- Use prompt templates for common container, VM, status, and troubleshooting workflows.

## Prerequisites

- Python 3.9+ for the installer. Prebuilt MCP binaries support Linux/Windows amd64 and ARM64; other platforms can use an existing binary or SSH transport.
- A running OneClickVirt API endpoint.
- An administrator API token from the Web UI under Profile -> API Tokens.
- HTTPS for remote OneClickVirt deployments.

## Installation

Install or update the latest stable release from GitHub:

```bash
curl -fL --retry 3 https://raw.githubusercontent.com/oneclickvirt/oneclickvirt/main/scripts/install_skill.py -o install_skill.py
python3 install_skill.py --client claude
```

The same installer is available from the CNB public source mirror:

```bash
curl -fL --retry 3 https://cnb.cool/oneclickvirt/oneclickvirt/-/git/raw/main/scripts/install_skill.py -o install_skill.py
python3 install_skill.py --client claude
```

Choose `--client codex` or `--client openclaw` for those clients. The default directories are `~/.claude/skills/oneclickvirt`, `~/.agents/skills/oneclickvirt`, and `~/.openclaw/skills/oneclickvirt`; `--skill-dir` overrides the destination. On Windows, download the same script and run it with Python 3.9+ (`py -3 install_skill.py --client claude`).

Both entry points resolve one published GitHub Release, verify its Skill and binary checksums, and install them together. CNB mirrors source; these release archives are downloaded from GitHub. The installer creates `SKILL.md` directly in the Skill directory and a separate `oneclickvirt-mcp` binary in `~/.local/bin`. It does not start the controller or alter services, databases, client settings, or existing API tokens.

Repeat the download and installation commands to update. Pass `--version` with an exact published tag to pin a release or return to it; the Skill and binary use that same tag. `install.json` records the installed version. Reuse an existing controller binary with `--mcp-command /opt/oneclickvirt/server/oneclickvirt-server`, or use `--skip-binary` to install only the Skill files. A Skill alone does not configure or start MCP.

The installer generates `mcp.codex.toml` for `~/.codex/config.toml`, `mcp.claude.json` for the project `.mcp.json`, and `mcp.openclaw.json` for `~/.openclaw/openclaw.json`. Merge the matching file while keeping existing entries, retain the absolute binary path, and set your API URL/token. `mcp.example.json` remains a Claude-format compatibility example. The Claude Code structure is:

```json
{
  "mcpServers": {
    "oneclickvirt": {
      "command": "oneclickvirt-mcp",
      "args": ["mcp"],
      "env": {
        "ONE_CLICK_VIRT_API_URL": "https://your-domain.com",
        "ONE_CLICK_VIRT_API_TOKEN": "YOUR_API_TOKEN"
      }
    }
  }
}
```

The command must be visible to the MCP client; GUI clients may not inherit your shell's `PATH`. A controller installed by the project uses `/opt/oneclickvirt/server/oneclickvirt-server`, not `/opt/oneclickvirt/server/oneclickvirt`. macOS has no prebuilt controller asset: use `--skip-binary` and configure an existing native build or an SSH MCP transport to Linux. Restart the MCP client after configuration. See the [installation guide](https://www.spiritlhl.net/en/guide/oneclickvirt/oneclickvirt_advanced_install.html#skill-and-mcp) for release archives and SSH examples.

## Usage

Available MCP tools:

- `list_instances` — List all virtual machine and container instances in OneClickVirt
- `create_instance` — Create a new virtual machine or container instance
- `start_instance` — Start a stopped instance
- `stop_instance` — Stop a running instance
- `restart_instance` — Restart an instance
- `delete_instance` — Delete an instance (DANGER: irreversible)
- `get_instance_detail` — Get detailed information about a specific instance
- `catalog` — Read active images filtered for the selected provider and instance type before creating an instance. Use the exact returned name and check minMemoryMB and minDiskMB.
- `list_images` — Read the global image catalog including inactive images (super administrator only). Use catalog for node-specific choices. A bootWarning of requires_cgroup_v1 identifies an archive that fails to boot on cgroup v2-only hosts. idroid_display_unavailable identifies an iDroid tag that produced no display in ARM64 tests. Prefer v0.8 or newer. The android_emulator_nested_anr warning means System UI stopped responding during nested KVM boot tests. Prefer a bare-metal KVM host or ReDroid on a Binder-capable node.
- `list_providers` — List all virtualization provider nodes
- `health_check` — Run a health check on a provider node
- `get_instance_logs` — Get recent OneClickVirt operation records for an instance
- `get_system_status` — Get overall system status including instance counts and resource usage
- `get_metrics` — Get monitoring metrics for the system, a provider, or an instance

Available resources:

- `oneclickvirt://instances/list` — Current list of all instances
- `oneclickvirt://providers/list` — Current list of all provider nodes
- `oneclickvirt://system/status` — Overall system health and metrics
- `oneclickvirt://health/status` — Public OneClickVirt API health status
- `oneclickvirt://config/system` — Administrator-visible system configuration

Available prompt templates:

- `create_debian_container` — Template for creating a Debian Linux container
- `create_ubuntu_vm` — Template for creating an Ubuntu virtual machine
- `troubleshoot_instance` — Template for troubleshooting an instance that won't start
- `quick_status_check` — Template for checking instance, provider, and platform health

## Examples

- "List running instances and summarize anything frozen or stopped."
- "Create a Debian 12 container on provider 1 with 2 CPU, 1 GB memory, and 20 GB disk."
- "Run a quick status check for the platform."
- "Check provider 3 health and summarize capacity concerns."
- "Troubleshoot instance 42 and suggest the safest next action."

## Troubleshooting

- `command not found: oneclickvirt-mcp`: use the absolute command path from the installed `mcp.example.json` in the client config.
- `401 Unauthorized`: verify `ONE_CLICK_VIRT_API_TOKEN` is an active administrator token.
- `Connection refused`: verify `ONE_CLICK_VIRT_API_URL` and that `/api/v1/health` is reachable.
- Tools do not appear: restart the MCP client and inspect its MCP server logs.

## Security

- Prefer environment variables over command-line token arguments.
- Use a dedicated token with the minimum required permissions.
- Review destructive requests such as `delete_instance` before confirming.
- Use HTTPS for remote API endpoints.

