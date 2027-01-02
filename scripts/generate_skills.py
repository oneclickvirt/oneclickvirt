#!/usr/bin/env python3
"""
Auto-generate skills/SKILL.md and skills/SKILL_ZH.md from MCP server source code.
Parses server/mcp/server.go and server/constant/version.go.
"""

import re
import sys
import os
from pathlib import Path

ROOT = Path(__file__).resolve().parent.parent

# ── Chinese translations for tool/resource/prompt descriptions ──
TOOL_DESC_ZH = {
    "list_instances":      "列出所有虚拟机和容器实例",
    "create_instance":     "创建新的虚拟机或容器实例",
    "start_instance":      "启动已停止的实例",
    "stop_instance":       "停止正在运行的实例",
    "restart_instance":    "重启实例",
    "delete_instance":     "删除实例（危险：不可逆）",
    "get_instance_detail": "获取指定实例的详细信息",
    "catalog":             "查询所选节点和实例类型可用的镜像及最低资源",
    "list_images":         "超级管理员查询镜像目录，包含禁用项和已确认的启动兼容性备注",
    "list_providers":      "列出所有虚拟化节点",
    "health_check":        "对节点执行健康检查",
    "get_instance_logs":   "获取实例的最近日志",
    "get_system_status":   "获取系统整体状态，包括实例计数和资源用量",
    "get_metrics":         "获取系统、节点或实例的监控指标",
}

TOOL_PARAM_DESC_ZH = {
    "page":        "页码（默认：1）",
    "pageSize":    "每页数量（默认：20）",
    "status":      "按状态筛选：running、stopped、deleted",
    "os_type":     "操作系统，如 android、ios 或 macos",
    "architecture": "镜像架构，如 amd64 或 arm64",
    "search":      "搜索镜像名称、描述或操作系统",
    "provider_type": "节点类型，如 proxmox",
    "provider_id": "节点 ID",
    "instance_id": "实例 ID",
    "instance_type": "container 或 vm",
    "image":       "所选节点 catalog 返回的完整镜像名称",
    "cpu":         "CPU 核心数",
    "memory":      "内存大小（MB）",
    "disk":        "磁盘大小（GB）",
    "name":        "实例名称（可选）",
    "confirm":     "必须为 true 才能确认删除",
    "lines":       "日志行数（默认：50）",
    "metric_type": "指标范围：system、provider 或 instance",
    "hours":       "实例指标的时间范围（小时，默认：24）",
}

RESOURCE_DESC_ZH = {
    "oneclickvirt://instances/list":   "当前所有实例的列表",
    "oneclickvirt://providers/list":   "当前所有节点的列表",
    "oneclickvirt://system/status":    "系统整体健康和指标",
    "oneclickvirt://health/status":    "公开的 OneClickVirt API 健康状态",
    "oneclickvirt://config/system":    "管理员可见的系统配置",
}

PROMPT_DESC_ZH = {
    "create_debian_container": "用于创建 Debian Linux 容器的模板",
    "create_ubuntu_vm":        "用于创建 Ubuntu 虚拟机的模板",
    "troubleshoot_instance":   "用于排查无法启动实例的模板",
    "quick_status_check":      "用于检查实例、节点和平台健康的模板",
}

PROMPT_ARG_DESC_ZH = {
    "provider_id": "节点 ID",
    "instance_id": "故障排查的实例 ID",
    "name":        "实例名称",
}



INSTALL_EN = r"""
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
"""

INSTALL_ZH = r"""
从 GitHub 安装或更新最新正式版：

```bash
curl -fL --retry 3 https://raw.githubusercontent.com/oneclickvirt/oneclickvirt/main/scripts/install_skill.py -o install_skill.py
python3 install_skill.py --client claude
```

也可从 CNB 公共源码镜像下载安装器：

```bash
curl -fL --retry 3 https://cnb.cool/oneclickvirt/oneclickvirt/-/git/raw/main/scripts/install_skill.py -o install_skill.py
python3 install_skill.py --client claude
```

使用其他客户端时，将参数改为 `--client codex` 或 `--client openclaw`。默认目录分别为 `~/.claude/skills/oneclickvirt`、`~/.agents/skills/oneclickvirt` 和 `~/.openclaw/skills/oneclickvirt`，也可用 `--skill-dir` 指定目录。Windows 下载同一个脚本，使用 Python 3.9 以上版本执行 `py -3 install_skill.py --client claude`。

两个入口都会解析一次 GitHub 正式 Release，校验同版本 Skill 和二进制后一起安装。CNB 提供源码镜像，Release 压缩包仍从 GitHub 下载。安装后 `SKILL.md` 直接位于 Skill 目录，独立 MCP 程序 `oneclickvirt-mcp` 放在 `~/.local/bin`。安装器不启动主控，不修改系统服务、数据库、客户端设置或已有 API Token。

后续更新时重复下载及安装命令即可。需要固定或返回某个版本时，用 `--version` 指定完整的已发布标签，Skill 和二进制会使用同一版本；已安装版本记录在 `install.json`。复用已有主控二进制时可加 `--mcp-command /opt/oneclickvirt/server/oneclickvirt-server`，只安装 Skill 文件时加 `--skip-binary`。仅安装 Skill 不会自动配置或启动 MCP。

安装器生成的 `mcp.codex.toml` 合并到 `~/.codex/config.toml`，`mcp.claude.json` 合并到项目 `.mcp.json`，`mcp.openclaw.json` 合并到 `~/.openclaw/openclaw.json`。保留已有条目和二进制绝对路径，填写 API 地址和 Token。`mcp.example.json` 保留为 Claude 格式的兼容示例。下面为 Claude Code 的结构：

```json
{
  "mcpServers": {
    "oneclickvirt": {
      "command": "oneclickvirt-mcp",
      "args": ["mcp"],
      "env": {
        "ONE_CLICK_VIRT_API_URL": "https://your-domain.com",
        "ONE_CLICK_VIRT_API_TOKEN": "你的API_TOKEN"
      }
    }
  }
}
```

客户端必须能够找到该命令，图形界面客户端可能不会继承终端的 `PATH`。项目安装的主控路径为 `/opt/oneclickvirt/server/oneclickvirt-server`，不是 `/opt/oneclickvirt/server/oneclickvirt`。macOS 没有预编译主控产物，可用 `--skip-binary` 安装 Skill，再配置已有的原生编译版本或到 Linux 的 SSH MCP 连接。配置后重启 MCP 客户端。压缩包安装及 SSH 示例见[安装说明](https://www.spiritlhl.net/guide/oneclickvirt/oneclickvirt_advanced_install.html#skill-与-mcp)。
"""


def read_file(path):
    with open(path, "r", encoding="utf-8") as f:
        return f.read()


def parse_version(go_src, override=None):
    """Extract ServerVersion from constant/version.go."""
    if override is not None:
        override = override.strip()
        if override.startswith("v"):
            override = override[1:]
        if override:
            return override
    m = re.search(r'ServerVersion\s*=\s*"([^"]+)"', go_src)
    if not m:
        return "0.0.0"
    # Release tags carry the controller's leading `v`; Skill metadata keeps
    # the historical unprefixed value because archive examples add `v`.
    return m.group(1).removeprefix("v")


def parse_tools(go_src):
    """Extract tools from registerTools() in server/mcp/server.go."""
    tools = []
    # Find registerTools function body
    func_match = re.search(
        r'func\s+\(s\s+\*MCPServer\)\s+registerTools\(\)\s*\{.*?\n\}',
        go_src, re.DOTALL
    )
    if not func_match:
        return tools

    body = func_match.group(0)
    # Match each tool block: Name, Description, then InputSchema (which may contain nested braces)
    # We extract at the tool level by matching the struct literal pattern
    tool_blocks = re.finditer(
        r'\{\s*\n\s*Name:\s*"([^"]+)",\s*\n\s*Description:\s*"([^"]+)",\s*\n\s*InputSchema:\s*InputSchema\{(.*?)\},?\s*\n\s*\}',
        body, re.DOTALL
    )

    for m in tool_blocks:
        name = m.group(1)
        desc = m.group(2)
        schema_block = m.group(3)

        # Parse Type and Properties from InputSchema
        type_match = re.search(r'Type:\s*"([^"]+)"', schema_block)
        schema_type = type_match.group(1) if type_match else "object"

        # Parse required fields
        required_block = re.search(r'Required:\s*\[\]string\{(.*?)\}', schema_block, re.DOTALL)
        required = []
        if required_block:
            required = re.findall(r'"([^"]+)"', required_block.group(1))

        # Parse properties
        props = {}
        prop_blocks = re.finditer(
            r'"(\w+)":\s*map\[string\]interface\{\}\{(.*?)\}',
            schema_block, re.DOTALL
        )
        for pm in prop_blocks:
            pname = pm.group(1)
            pblock = pm.group(2)
            ptype = re.search(r'"type":\s*"([^"]+)"', pblock)
            pdesc = re.search(r'"description":\s*"([^"]+)"', pblock)
            props[pname] = {
                "type": ptype.group(1) if ptype else "string",
                "description": pdesc.group(1) if pdesc else "",
            }

        tools.append({
            "name": name,
            "description": desc,
            "schema_type": schema_type,
            "properties": props,
            "required": required,
        })
    return tools


def parse_resources(go_src):
    """Extract resources from registerResources()."""
    resources = []
    func_match = re.search(
        r'func\s+\(s\s+\*MCPServer\)\s+registerResources\(\)\s*\{.*?\n\}',
        go_src, re.DOTALL
    )
    if not func_match:
        return resources

    body = func_match.group(0)
    for m in re.finditer(
        r'\{\s*\n\s*URI:\s*"([^"]+)",\s*\n\s*Name:\s*"([^"]+)",\s*\n\s*Description:\s*"([^"]+)",\s*\n\s*MimeType:\s*"([^"]+)",?\s*\n\s*\}',
        body, re.DOTALL
    ):
        resources.append({
            "uri": m.group(1),
            "name": m.group(2),
            "description": m.group(3),
            "mime_type": m.group(4),
        })
    return resources


def parse_prompts(go_src):
    """Extract prompts from registerPrompts()."""
    prompts = []
    func_match = re.search(
        r'func\s+\(s\s+\*MCPServer\)\s+registerPrompts\(\)\s*\{.*?\n\}',
        go_src, re.DOTALL
    )
    if not func_match:
        return prompts

    body = func_match.group(0)
    # Match each prompt block - may or may not have Arguments
    prompt_blocks = re.finditer(
        r'\{\s*\n\s*Name:\s*"([^"]+)",\s*\n\s*Description:\s*"([^"]+)"',
        body, re.DOTALL
    )

    for m in prompt_blocks:
        name = m.group(1)
        desc = m.group(2)

        # Find arguments after this prompt's description
        # Simple approach: look for Arguments: []PromptArgument{...} after current position
        remaining = body[m.end():]
        args_match = re.search(
            r'Arguments:\s*\[\]PromptArgument\{(.*?)\},?\s*\n\s*\}',
            remaining, re.DOTALL
        )
        arguments = []
        if args_match:
            arg_block = args_match.group(1)
            for am in re.finditer(
                r'\{(.*?)\}',
                arg_block, re.DOTALL
            ):
                arg_text = am.group(1)
                arg_name = re.search(r'Name:\s*"([^"]+)"', arg_text)
                arg_desc = re.search(r'Description:\s*"([^"]+)"', arg_text)
                arg_req = re.search(r'Required:\s*(true|false)', arg_text)
                if arg_name:
                    arguments.append({
                        "name": arg_name.group(1),
                        "description": arg_desc.group(1) if arg_desc else "",
                        "required": arg_req.group(1) == "true" if arg_req else False,
                    })

        prompts.append({
            "name": name,
            "description": desc,
            "arguments": arguments,
        })
    return prompts


def generate_skill_md(version, tools, resources, prompts, lang="en"):
    """Generate SKILL.md content."""
    is_zh = lang == "zh"

    def t(en_text, zh_text):
        return zh_text if is_zh else en_text

    lines = []
    lines.append("---")
    name = "oneclickvirt"
    desc_en = "OneClickVirt operations skill for managing containers, virtual machines, provider nodes, health checks, and metrics through MCP."
    desc_zh = "OneClickVirt 操作 Skill，通过 MCP 管理容器、虚拟机、节点、健康检查和监控指标。"
    lines.append(f"name: {name}")
    lines.append(f"description: {t(desc_en, desc_zh)}")
    lines.append("metadata:")
    lines.append(f'  version: "{version}"')
    lines.append("  author: oneclickvirt")
    lines.append("  homepage: https://github.com/oneclickvirt/oneclickvirt")
    lines.append("---")
    lines.append("")

    # Title
    lines.append("# OneClickVirt Skill")
    lines.append("")

    # Overview
    overview_title = t("## Overview", "## 概述")
    lines.append(overview_title)
    lines.append("")
    overview_text_en = (
        "This skill helps an AI assistant operate a OneClickVirt deployment through the built-in MCP server. "
        "It is useful for routine instance management, provider inspection, platform health checks, and guided troubleshooting."
    )
    overview_text_zh = (
        "此 Skill 帮助 AI 助手通过 OneClickVirt 内置 MCP Server 操作 OneClickVirt 部署，"
        "适用于实例管理、节点巡检、平台健康检查和故障排查。"
    )
    lines.append(t(overview_text_en, overview_text_zh))
    lines.append("")
    lines.append(t(
        "In DSH, **Plugin settings** controls sidebar visibility and **About this project** links to installation guides and repositories. "
        "Both work while signed out. Have the user enter credentials on the **Sign in** tab to connect the controller.",
        "在 DSH 里，未连接主控时可直接打开“插件设置”调整侧栏显示，或打开“关于本项目”查看安装文档和仓库链接。"
        "连接主控时请切回“登录”，由用户在插件内填写凭据。"
    ))
    lines.append("")
    lines.append(t(
        "In DSH, use Overview for quotas, Nodes for compatible instance types, and Create instance to review the selected image and resource minimums. "
        "Use Instances for power actions, aliases, port mappings, snapshots, metrics, diagnostics and consoles. "
        "For Linux, Open console uses controller SSH directly. Enable Execution Host from the instance details for a native workspace. "
        "Verify queued work in Tasks. Expand a chat tool result to return to the panel. "
        "For a running SSH guest, confirm the instance and an existing absolute directory before calling `oneclickvirt_prepare_remote_workspace`. Prefer `mode=native` with Execution Host and local SSH keys or an agent. "
        "Only the user may verify new SSH fingerprints against the guest console in the instance panel. Never trust a key from chat. Open a new chat in the registered workspace and check isolation support and access policy before running commands. "
        "Optional `mode=remote` requires dsh-remote and can modify ~/.ssh/config. Never send passwords, tokens or console tickets in chat.",
        "在 DSH 中使用“概览”查看配额，在“节点”确认可用类型，在“创建实例”核对镜像和最低配置。"
        "“实例”提供电源操作、别名、端口映射、快照、资源监控、诊断和控制台。"
        "Linux 实例的“打开控制台”可直接使用主控 SSH。创建原生工作区时，可在实例详情启用主机服务。"
        "请在“任务”确认最终结果，展开对话工具卡片可返回对应页面。"
        "确认运行中的 SSH 实例和已存在的绝对路径后，才能调用 `oneclickvirt_prepare_remote_workspace`。优先启用 DSH 的“主机”扩展并选择 `mode=native`，使用本机 SSH 密钥或 SSH Agent。"
        "新主机指纹需由用户在实例详情页面与客户机控制台独立核对，禁止从对话授信。登记后在该工作区新建对话，执行命令前核对隔离能力与访问策略。"
        "可选的 `mode=remote` 需要 dsh-remote，可能改写 ~/.ssh/config。不要在对话中传递密码、Token 或控制台票据。"
    ))
    lines.append("")
    lines.append(t(
        "Before creation, super administrators can use `list_images` to check image status and boot notes. "
        "Check `setupMode` for the expected next step. Only `unattended` indicates a hands-off workflow. "
        "Activating another source with the same name, provider, instance type and architecture replaces the active choice. "
        "New Android and iDroid images start inactive. In System Images, activate the chosen version for the target provider and architecture before creating an instance. "
        "An archive marked `bootWarning=requires_cgroup_v1` fails to boot on cgroup v2-only hosts. "
        "Select a compatible host or a newer image. For `bootWarning=idroid_display_unavailable`, ARM64 boot tests produced no display. Prefer iDroid v0.8 or newer. For `bootWarning=android_emulator_nested_anr`, System UI stopped responding during nested KVM boot tests. Try bare-metal KVM or ReDroid on a node with Binder support. Check the selected archive, provider and architecture individually. Do not infer a warning from the OS version. A missing warning does not guarantee compatibility. "
        "Filter with `os_type` and `architecture`. "
        "If an image starts slowly, check `imageImportTimeoutSeconds` (download and import), `instanceInitTimeoutSeconds` (creation), and `guestBootTimeoutSeconds` (boot and SSH readiness). "
        "These are wait limits in seconds. Zero or absence uses the provider default. Administrators can edit the affected step in System Images. Do not send these fields to instance creation. "
        "ReDroid needs binderfs for device isolation. The two ReDroid 16.0.0 tags also need /dev/ashmem or a memfd that supports ASHMEM_GET_SIZE. Check ashmemCompat or choose ReDroid 15. Mixed-ABI ReDroid is hidden on ARM64 hosts without AArch32 EL0; select _64only tags there. Its Web Console checks the boot flag, a focused window and the viewer, and the default boot limit is 1800 seconds for those two ReDroid 16.0.0 tags and 180 seconds for other ReDroid tags. Android Emulator needs KVM, 8 vCPUs, 12 GiB of RAM and 16 GiB of disk. It requires a stable launcher plus reachable noVNC before creation succeeds, with a 30-minute fallback. The emulator_9.0 seed allows 3600 seconds for first-boot encryption and app optimization. The controller sets the Docker-Android startup helper’s polling interval from the guest boot budget and checks the desktop independently for the full budget. If the sole local emulator stays offline, the controller attempts up to two ADB reconnects within that budget. iDroid requires native ARM64, kernel 5.13 or newer, seccomp=unconfined, at least 8 GB and 40 GB, then waits up to two hours for its Web Console. The controller checks the iDroid display twice and keeps waiting on a blank frame or a centered boot logo on black. A still desktop can pass without the frame counter increasing. Confirm input by opening Settings and using Home Swipe in Web Console. For supported Dockurr Windows images, the firmware watchdog defaults to 300 seconds on nested hosts. Per-image boot limits override these waits. Docker and OrbStack check the node's loopback viewer before saving access. Allow five minutes by default for a Dockurr progress page. Confirm guest installation in the console. A running Proxmox, LXD or Incus installer VM only confirms VM startup. LXD prefers lxd-imagebuilder and falls back to distrobuilder. Incus uses distrobuilder. Use Proxmox for the stock Windows XP SP3 x86 CD. It uses an IDE disk and RTL8139 NIC and has no WIM files for LXD or Incus. For Windows 11 check virtual TPM support. On Proxmox, BlissOS uses Q35 and UEFI. Windows, Android-x86 and BlissOS try the system disk before the ISO. OpenCore stays first for macOS. On existing PVE 5.4 and 6.4 nodes the controller uses the legacy EFI disk for BlissOS. PVE 5.4 also needs the legacy boot order. For new hosts prefer Debian 12 or 13. Windows 11 and macOS installation media require a newer PVE node with virtual TPM or OpenCore disk import support. On supported nested hosts, Android-x86 8.1-r6, 8.1-r6-k49 and 9.0-r2 offer an optional Install (VESA) menu entry. It erases the selected disk after confirmation. Leave the default Live entry selected for a temporary session. The VESA entries skip the setup wizard for 8.1-r6-k49 and for standard 9.0-r2 with managed Proxmox IPv4 NAT. Choose a launcher on first boot. For the latter, keep the OCV_NET CD attached through first boot. Check that eth0 matches ipconfig0 before using port forwarding. For a stock supported Windows x64 ISO on managed Proxmox IPv4 NAT, verify that Windows applied the network answer file. Docker disk checks prefer the data volume when visible. For `step.installerStarted`, open the console to finish setup. For `step.viewerReady`, open the Web Console. Neither step assigns a root password. "
        "In MCP and DSH, use `catalog` with `provider_id` and `instance_type` to check node-specific choices. "
        "For Android, iOS (iDroid) and macOS, use the exact returned name and check `minMemoryMB` and `minDiskMB`. "
        "The admin create API takes memory in MB and disk in GB. Open supported web consoles from the panel and keep session tickets private.",
        "创建前，超级管理员可用 `list_images` 核对镜像状态和启动备注。"
        "查看 `setupMode` 了解开设步骤，只有 `unattended` 表示全程无人值守。"
        "同一后端、实例类型和架构下，启用同名镜像的新来源会停用原来源。"
        "新增的 Android 和 iDroid 镜像默认停用。请在系统镜像中按节点类型和架构激活所需版本，再创建实例。"
        "带有 `bootWarning=requires_cgroup_v1` 的归档在纯 cgroup v2 宿主机上无法启动，请选择兼容节点或较新的镜像。"
        "带有 `bootWarning=idroid_display_unavailable` 的标签在 ARM64 启动测试中未显示画面，建议选择 iDroid v0.8 或更高版本。带有 `bootWarning=android_emulator_nested_anr` 的镜像在嵌套 KVM 测试中出现系统界面无响应，可尝试使用支持 KVM 的物理机，或在支持 Binder 的节点选择 ReDroid。逐个核对归档、节点类型和架构，勿按系统版本推断其他镜像也有同样限制。没有备注也不能保证兼容。可用 `os_type` 和 `architecture` 筛选。"
        "若镜像启动慢，可检查 `imageImportTimeoutSeconds`（下载与导入）、`instanceInitTimeoutSeconds`（实例初始化）和 `guestBootTimeoutSeconds`（启动及 SSH 就绪）。"
        "这些字段是以秒为单位的等待上限，零或缺省使用节点类型对应的默认值。管理员可在系统镜像中单独修改相关步骤，创建实例时无需传入。"
        "ReDroid 需要 binderfs 隔离设备。两个 ReDroid 16.0.0 标签还需要 /dev/ashmem 或支持 ASHMEM_GET_SIZE 的 memfd，请检查 ashmemCompat 或选择 ReDroid 15。ARM64 宿主缺少 AArch32 EL0 时隐藏混合 ABI 版本，请选择 _64only 标签。启动时检查系统启动信号、前台窗口和查看器，两个 ReDroid 16.0.0 标签默认等待 1800 秒，其他 ReDroid 标签默认等待 180 秒。Android Emulator 需要 KVM、8 个虚拟 CPU、12 GiB 内存和 16 GiB 磁盘，并会等待桌面稳定且 noVNC 可访问，默认上限 30 分钟。emulator_9.0 镜像预设 3600 秒，供首启加密和应用优化使用。主控按客体启动时限设置 Docker-Android 内置检查的轮询间隔，并在整个时限内独立检查桌面。若容器内唯一的本地模拟器持续离线，主控会在时限内尝试重连 ADB，最多两次。iDroid 需要原生 ARM64、Linux 5.13 或更新内核、seccomp=unconfined、至少 8 GB 内存和 40 GB 磁盘，然后等待 Web Console 就绪，默认上限两小时。主控连续两次检查 iDroid 画面，纯色画面和黑底中央启动标志都会继续等待。桌面静止时帧数不必增加。请在网页控制台打开设置，再用 Home Swipe 返回主屏确认触控。兼容的 Dockurr Windows 镜像在嵌套虚拟化环境默认等待固件启动 300 秒。单镜像启动时限可覆盖这些等待。Docker 和 OrbStack 会先检查节点本机的浏览器入口，Dockurr 安装进度页默认等待五分钟。Proxmox、LXD、Incus 的安装型虚拟机运行后，仍需打开控制台确认安装进度。LXD 优先使用 lxd-imagebuilder，缺失时使用 distrobuilder。Incus 使用 distrobuilder。目录中的 Windows XP SP3 x86 原版光盘缺少重打包所需的 WIM 文件，请使用 Proxmox，主控会配置 IDE 系统盘和 RTL8139 网卡。Windows 11 还需虚拟 TPM。Proxmox 的 BlissOS 使用 Q35 和 UEFI，Windows、Android-x86 和 BlissOS 优先使用系统盘，空盘时再从 ISO 引导。macOS 保持 OpenCore 优先。已有 PVE 5.4 和 6.4 节点的 BlissOS 使用旧版 EFI 磁盘参数，PVE 5.4 另用旧式启动顺序。新装建议使用 Debian 12 或 13。安装 Windows 11 或 macOS 时请选择支持虚拟 TPM 或 OpenCore 磁盘导入的新版 PVE。满足条件的嵌套节点上，Android-x86 8.1-r6、8.1-r6-k49 和 9.0-r2 可选 Install (VESA)，确认后会清空目标磁盘。临时体验保留默认的 Live 选项。8.1-r6-k49 及 PVE 托管 IPv4 NAT 下的 9.0-r2 标准版在 VESA 模式下会跳过向导，首次启动需选择桌面。后者请保留 OCV_NET 配置盘至首次启动完成，确认 eth0 地址与 ipconfig0 一致后再使用端口转发。PVE 托管 IPv4 NAT 下的受支持 x64 原版 Windows 安装后请核实网络应答配置是否生效。Docker 可读取数据卷时按该盘计算剩余空间。任务提示 `step.installerStarted` 时打开控制台完成安装或首次设置，提示 `step.viewerReady` 时打开网页控制台。两种情况均不设置 root 密码。"
        "在 MCP 或 DSH 中，用 `provider_id` 和 `instance_type` 调用 `catalog`，只从该节点返回的可用镜像中选择。"
        "查询 Android、iOS（iDroid）或 macOS 时，核对完整镜像名称、`minMemoryMB` 和 `minDiskMB`。"
        "管理员创建接口的内存单位为 MB，磁盘单位为 GB。支持网页控制台的实例请从面板打开，勿分享会话票据。"
    ))
    lines.append("")
    lines.append(t(
        "For Dockurr Windows 10 and 11 desktop presets, follow Setup in Web Console. "
        "Dockurr needs KVM. WDS also needs privileged containers. For RDP, check for an explicit TCP mapping to guest port 3389. "
        "If the panel shows OCVUser, read the initial local password in the instance details and change it in Windows. "
        "Never relay passwords or console tickets through MCP or DSH. Confirm the desktop after installation. "
        "Android Emulator checks the VNC greeting as well as the web page. New containers isolate temporary display locks from persistent Android data.",
        "Dockurr Windows 10 和 11 桌面预设可通过网页控制台查看安装进度。"
        "Dockurr 需要 KVM，WDS 还需要特权容器。使用远程桌面时，请核对是否已明确映射到实例的 TCP 3389 端口。"
        "若实例详情显示 OCVUser，请在面板查看本地账户的初始密码，并在 Windows 内修改。"
        "勿通过 MCP 或 DSH 传递密码或会话票据。安装后请实际确认桌面。"
        "Android Emulator 同时检查网页和 VNC 握手，新容器将临时显示锁与持久数据分开。"
    ))
    lines.append("")
    lines.append(t(
        "With the bundled ReDroid viewer, wait for Android startup, a responsive foreground window and a scrcpy WebSocket handshake with valid display dimensions. Verify input by opening Settings and returning Home. On Proxmox, the prepared BlissOS 16.9.7 DVDs from 2024-10-11 support Quick Install for FOSS Generic, GApps Generic and FOSS Go. **Quick Install (erase disk, no OTA)** erases the selected disk after two confirmations and restarts automatically. Use it only on a verified blank disk. Keep the DVD attached until you can boot from disk. If the EFI partition is empty, use **Boot installed BlissOS 16.9.7** when the prepared DVD offers it. Verify the target disk before confirming any installation. Never reinstall to diagnose a missing boot entry.",
        "使用内置 ReDroid 查看器时，等待 Android 启动、前台窗口就绪和 scrcpy 返回有效的屏幕分辨率，再打开设置并返回主页确认触控。PVE 上 2024-10-11 发布的 BlissOS 16.9.7 FOSS Generic、GApps Generic 和 FOSS Go 兼容光盘提供 **Quick Install (erase disk, no OTA)**。仅在核对目标为空盘后使用。两次确认后会清空整盘，跳过双槽 OTA，装完自动重启。确认系统盘可以独立引导前，先保留安装盘。若 EFI 分区为空且兼容光盘提供 **Boot installed BlissOS 16.9.7**，先用它进入已有系统。确认安装前要核对目标盘，切勿为排查引导问题直接重装。"
    ))
    lines.append("")
    what_can_do_title = t("What this skill can do:", "此 Skill 可以完成：")
    lines.append(what_can_do_title)
    lines.append("")
    bullets_en = [
        "List, create, start, stop, restart, inspect, and delete instances.",
        "List providers and run provider health checks.",
        "Read system status, health, configuration, and monitoring resources.",
        "Use prompt templates for common container, VM, status, and troubleshooting workflows.",
    ]
    bullets_zh = [
        "列出、创建、启动、停止、重启、查看和删除实例。",
        "列出节点并执行节点健康检查。",
        "读取系统状态、健康状态、配置和监控资源。",
        "使用提示模板完成容器、虚拟机、状态检查和故障排查工作流。",
    ]
    for i, (b_en, b_zh) in enumerate(zip(bullets_en, bullets_zh)):
        lines.append(f"- {t(b_en, b_zh)}")
    lines.append("")

    # Prerequisites
    prereq_title = t("## Prerequisites", "## 前置条件")
    lines.append(prereq_title)
    lines.append("")
    prereq_items_en = [
        "Python 3.9+ for the installer. Prebuilt MCP binaries support Linux/Windows amd64 and ARM64; other platforms can use an existing binary or SSH transport.",
        "A running OneClickVirt API endpoint.",
        "An administrator API token from the Web UI under Profile -> API Tokens.",
        "HTTPS for remote OneClickVirt deployments.",
    ]
    prereq_items_zh = [
        "安装器需要 Python 3.9 以上版本。预编译 MCP 程序支持 Linux/Windows 的 amd64 和 ARM64；其他平台使用已有二进制或 SSH 连接。",
        "OneClickVirt API 正在运行。",
        "从 Web 界面个人中心的 API Tokens 获取管理员 API Token。",
        "远程部署必须使用 HTTPS。",
    ]
    for i, (pe, pz) in enumerate(zip(prereq_items_en, prereq_items_zh)):
        lines.append(f"- {t(pe, pz)}")
    lines.append("")

    # Installation
    install_title = t("## Installation", "## 安装")
    lines.append(install_title)
    lines.append("")
    lines.extend(t(INSTALL_EN, INSTALL_ZH).strip().splitlines())
    lines.append("")

    # Usage - Tools
    usage_title = t("## Usage", "## 使用方法")
    lines.append(usage_title)
    lines.append("")
    lines.append(t("Available MCP tools:", "可用 MCP Tools："))
    lines.append("")
    for tool in tools:
        name = tool["name"]
        desc = t(tool["description"], TOOL_DESC_ZH.get(name, tool["description"]))
        lines.append(f"- `{name}` — {desc}")
    lines.append("")

    # Usage - Resources
    lines.append(t("Available resources:", "可用资源："))
    lines.append("")
    for res in resources:
        uri = res["uri"]
        desc = t(res["description"], RESOURCE_DESC_ZH.get(uri, res["description"]))
        lines.append(f"- `{uri}` — {desc}")
    lines.append("")

    # Usage - Prompts
    lines.append(t("Available prompt templates:", "可用 Prompt 模板："))
    lines.append("")
    for prompt in prompts:
        name = prompt["name"]
        desc = t(prompt["description"], PROMPT_DESC_ZH.get(name, prompt["description"]))
        lines.append(f"- `{name}` — {desc}")
    lines.append("")

    # Examples
    examples_title = t("## Examples", "## 示例")
    lines.append(examples_title)
    lines.append("")
    examples_en = [
        '"List running instances and summarize anything frozen or stopped."',
        '"Create a Debian 12 container on provider 1 with 2 CPU, 1 GB memory, and 20 GB disk."',
        '"Run a quick status check for the platform."',
        '"Check provider 3 health and summarize capacity concerns."',
        '"Troubleshoot instance 42 and suggest the safest next action."',
    ]
    examples_zh = [
        '“列出运行中的实例，并总结冻结或停止的异常项。”',
        '“在节点 1 创建 Debian 12 容器，2 核 CPU、1 GB 内存、20 GB 磁盘。”',
        '“快速检查平台状态。”',
        '“检查节点 3 健康状态并总结容量风险。”',
        '“排查实例 42，并建议最安全的下一步操作。”',
    ]
    for i, (ee, ez) in enumerate(zip(examples_en, examples_zh)):
        lines.append(f"- {t(ee, ez)}")
    lines.append("")

    # Troubleshooting
    ts_title = t("## Troubleshooting", "## 故障排查")
    lines.append(ts_title)
    lines.append("")
    ts_items_en = [
        "- `command not found: oneclickvirt-mcp`: use the absolute command path from the installed `mcp.example.json` in the client config.",
        "- `401 Unauthorized`: verify `ONE_CLICK_VIRT_API_TOKEN` is an active administrator token.",
        "- `Connection refused`: verify `ONE_CLICK_VIRT_API_URL` and that `/api/v1/health` is reachable.",
        "- Tools do not appear: restart the MCP client and inspect its MCP server logs.",
    ]
    ts_items_zh = [
        "- `command not found: oneclickvirt-mcp`：使用已安装的 `mcp.example.json` 中的二进制绝对路径配置客户端。",
        "- `401 Unauthorized`：确认 `ONE_CLICK_VIRT_API_TOKEN` 是有效管理员 Token。",
        "- `Connection refused`：确认 `ONE_CLICK_VIRT_API_URL` 正确且 `/api/v1/health` 可访问。",
        "- 工具未出现：重启 MCP 客户端并检查 MCP Server 日志。",
    ]
    for i, (te, tz) in enumerate(zip(ts_items_en, ts_items_zh)):
        lines.append(f"{t(te, tz)}")
    lines.append("")

    # Security
    sec_title = t("## Security", "## 安全性")
    lines.append(sec_title)
    lines.append("")
    sec_items_en = [
        "- Prefer environment variables over command-line token arguments.",
        "- Use a dedicated token with the minimum required permissions.",
        "- Review destructive requests such as `delete_instance` before confirming.",
        "- Use HTTPS for remote API endpoints.",
    ]
    sec_items_zh = [
        "- 优先使用环境变量传递 Token，避免放入命令行参数。",
        "- 使用专用 Token，并授予最小必要权限。",
        "- 对 `delete_instance` 等破坏性请求先审阅再确认。",
        "- 远程 API 端点必须使用 HTTPS。",
    ]
    for i, (se, sz) in enumerate(zip(sec_items_en, sec_items_zh)):
        lines.append(f"{t(se, sz)}")
    lines.append("")

    return "\n".join(lines) + "\n"


def main():
    server_go = ROOT / "server" / "mcp" / "server.go"
    version_go = ROOT / "server" / "constant" / "version.go"

    if not server_go.exists():
        print(f"ERROR: {server_go} not found", file=sys.stderr)
        sys.exit(1)
    if not version_go.exists():
        print(f"ERROR: {version_go} not found", file=sys.stderr)
        sys.exit(1)

    server_src = read_file(server_go)
    version_src = read_file(version_go)

    override = None
    if len(sys.argv) > 1:
        if len(sys.argv) != 3 or sys.argv[1] != "--version":
            print("usage: generate_skills.py [--version VERSION]", file=sys.stderr)
            sys.exit(2)
        override = sys.argv[2]
    version = parse_version(version_src, override)
    tools = parse_tools(server_src)
    resources = parse_resources(server_src)
    prompts = parse_prompts(server_src)

    print(f"Parsed: {len(tools)} tools, {len(resources)} resources, {len(prompts)} prompts, version={version}")

    # Validate we got meaningful data
    if len(tools) < 5:
        print(f"ERROR: Only {len(tools)} tools parsed — parsing may have failed", file=sys.stderr)
        sys.exit(1)
    if len(resources) < 3:
        print(f"ERROR: Only {len(resources)} resources parsed", file=sys.stderr)
        sys.exit(1)

    # Generate SKILL.md (English)
    en_content = generate_skill_md(version, tools, resources, prompts, lang="en")
    en_path = ROOT / "skills" / "SKILL.md"
    en_path.parent.mkdir(parents=True, exist_ok=True)
    with open(en_path, "w", encoding="utf-8") as f:
        f.write(en_content)
    print(f"Wrote {en_path}")

    # Generate SKILL_ZH.md (Chinese)
    zh_content = generate_skill_md(version, tools, resources, prompts, lang="zh")
    zh_path = ROOT / "skills" / "SKILL_ZH.md"
    with open(zh_path, "w", encoding="utf-8") as f:
        f.write(zh_content)
    print(f"Wrote {zh_path}")


if __name__ == "__main__":
    main()
