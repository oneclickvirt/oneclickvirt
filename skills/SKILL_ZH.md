---
name: oneclickvirt
description: OneClickVirt 操作 Skill，通过 MCP 管理容器、虚拟机、节点、健康检查和监控指标。
metadata:
  version: "20270102-171355"
  author: oneclickvirt
  homepage: https://github.com/oneclickvirt/oneclickvirt
---

# OneClickVirt Skill

## 概述

此 Skill 帮助 AI 助手通过 OneClickVirt 内置 MCP Server 操作 OneClickVirt 部署，适用于实例管理、节点巡检、平台健康检查和故障排查。

在 DSH 里，未连接主控时可直接打开“插件设置”调整侧栏显示，或打开“关于本项目”查看安装文档和仓库链接。连接主控时请切回“登录”，由用户在插件内填写凭据。

在 DSH 中使用“概览”查看配额，在“节点”确认可用类型，在“创建实例”核对镜像和最低配置。“实例”提供电源操作、别名、端口映射、快照、资源监控、诊断和控制台。Linux 实例的“打开控制台”可直接使用主控 SSH。创建原生工作区时，可在实例详情启用主机服务。请在“任务”确认最终结果，展开对话工具卡片可返回对应页面。确认运行中的 SSH 实例和已存在的绝对路径后，才能调用 `oneclickvirt_prepare_remote_workspace`。优先启用 DSH 的“主机”扩展并选择 `mode=native`，使用本机 SSH 密钥或 SSH Agent。新主机指纹需由用户在实例详情页面与客户机控制台独立核对，禁止从对话授信。登记后在该工作区新建对话，执行命令前核对隔离能力与访问策略。可选的 `mode=remote` 需要 dsh-remote，可能改写 ~/.ssh/config。不要在对话中传递密码、Token 或控制台票据。

创建前，超级管理员可用 `list_images` 核对镜像状态和启动备注。查看 `setupMode` 了解开设步骤，只有 `unattended` 表示全程无人值守。同一后端、实例类型和架构下，启用同名镜像的新来源会停用原来源。新增的 Android 和 iDroid 镜像默认停用。请在系统镜像中按节点类型和架构激活所需版本，再创建实例。带有 `bootWarning=requires_cgroup_v1` 的归档在纯 cgroup v2 宿主机上无法启动，请选择兼容节点或较新的镜像。带有 `bootWarning=idroid_display_unavailable` 的标签在 ARM64 启动测试中未显示画面，建议选择 iDroid v0.8 或更高版本。带有 `bootWarning=android_emulator_nested_anr` 的镜像在嵌套 KVM 测试中出现系统界面无响应，可尝试使用支持 KVM 的物理机，或在支持 Binder 的节点选择 ReDroid。逐个核对归档、节点类型和架构，勿按系统版本推断其他镜像也有同样限制。没有备注也不能保证兼容。可用 `os_type` 和 `architecture` 筛选。若镜像启动慢，可检查 `imageImportTimeoutSeconds`（下载与导入）、`instanceInitTimeoutSeconds`（实例初始化）和 `guestBootTimeoutSeconds`（启动及 SSH 就绪）。这些字段是以秒为单位的等待上限，零或缺省使用节点类型对应的默认值。管理员可在系统镜像中单独修改相关步骤，创建实例时无需传入。ReDroid 需要 binderfs 隔离设备。两个 ReDroid 16.0.0 标签还需要 /dev/ashmem 或支持 ASHMEM_GET_SIZE 的 memfd，请检查 ashmemCompat 或选择 ReDroid 15。ARM64 宿主缺少 AArch32 EL0 时隐藏混合 ABI 版本，请选择 _64only 标签。启动时检查系统启动信号、前台窗口和查看器，两个 ReDroid 16.0.0 标签默认等待 1800 秒，其他 ReDroid 标签默认等待 180 秒。Android Emulator 需要 KVM、8 个虚拟 CPU、12 GiB 内存和 16 GiB 磁盘，并会等待桌面稳定且 noVNC 可访问，默认上限 30 分钟。emulator_9.0 镜像预设 3600 秒，供首启加密和应用优化使用。主控按客体启动时限设置 Docker-Android 内置检查的轮询间隔，并在整个时限内独立检查桌面。若容器内唯一的本地模拟器持续离线，主控会在时限内尝试重连 ADB，最多两次。iDroid 需要原生 ARM64、Linux 5.13 或更新内核、seccomp=unconfined、至少 8 GB 内存和 40 GB 磁盘，然后等待 Web Console 就绪，默认上限两小时。主控连续两次检查 iDroid 画面，纯色画面和黑底中央启动标志都会继续等待。桌面静止时帧数不必增加。请在网页控制台打开设置，再用 Home Swipe 返回主屏确认触控。兼容的 Dockurr Windows 镜像在嵌套虚拟化环境默认等待固件启动 300 秒。单镜像启动时限可覆盖这些等待。Docker 和 OrbStack 会先检查节点本机的浏览器入口，Dockurr 安装进度页默认等待五分钟。Proxmox、LXD、Incus 的安装型虚拟机运行后，仍需打开控制台确认安装进度。LXD 优先使用 lxd-imagebuilder，缺失时使用 distrobuilder。Incus 使用 distrobuilder。目录中的 Windows XP SP3 x86 原版光盘缺少重打包所需的 WIM 文件，请使用 Proxmox，主控会配置 IDE 系统盘和 RTL8139 网卡。Windows 11 还需虚拟 TPM。Proxmox 的 BlissOS 使用 Q35 和 UEFI，Windows、Android-x86 和 BlissOS 优先使用系统盘，空盘时再从 ISO 引导。macOS 保持 OpenCore 优先。已有 PVE 5.4 和 6.4 节点的 BlissOS 使用旧版 EFI 磁盘参数，PVE 5.4 另用旧式启动顺序。新装建议使用 Debian 12 或 13。安装 Windows 11 或 macOS 时请选择支持虚拟 TPM 或 OpenCore 磁盘导入的新版 PVE。满足条件的嵌套节点上，Android-x86 8.1-r6、8.1-r6-k49 和 9.0-r2 可选 Install (VESA)，确认后会清空目标磁盘。临时体验保留默认的 Live 选项。8.1-r6-k49 及 PVE 托管 IPv4 NAT 下的 9.0-r2 标准版在 VESA 模式下会跳过向导，首次启动需选择桌面。后者请保留 OCV_NET 配置盘至首次启动完成，确认 eth0 地址与 ipconfig0 一致后再使用端口转发。PVE 托管 IPv4 NAT 下的受支持 x64 原版 Windows 安装后请核实网络应答配置是否生效。Docker 可读取数据卷时按该盘计算剩余空间。任务提示 `step.installerStarted` 时打开控制台完成安装或首次设置，提示 `step.viewerReady` 时打开网页控制台。两种情况均不设置 root 密码。在 MCP 或 DSH 中，用 `provider_id` 和 `instance_type` 调用 `catalog`，只从该节点返回的可用镜像中选择。查询 Android、iOS（iDroid）或 macOS 时，核对完整镜像名称、`minMemoryMB` 和 `minDiskMB`。管理员创建接口的内存单位为 MB，磁盘单位为 GB。支持网页控制台的实例请从面板打开，勿分享会话票据。

Dockurr Windows 10 和 11 桌面预设可通过网页控制台查看安装进度。Dockurr 需要 KVM，WDS 还需要特权容器。使用远程桌面时，请核对是否已明确映射到实例的 TCP 3389 端口。若实例详情显示 OCVUser，请在面板查看本地账户的初始密码，并在 Windows 内修改。勿通过 MCP 或 DSH 传递密码或会话票据。安装后请实际确认桌面。Android Emulator 同时检查网页和 VNC 握手，新容器将临时显示锁与持久数据分开。

使用内置 ReDroid 查看器时，等待 Android 启动、前台窗口就绪和 scrcpy 返回有效的屏幕分辨率，再打开设置并返回主页确认触控。PVE 上 2024-10-11 发布的 BlissOS 16.9.7 FOSS Generic、GApps Generic 和 FOSS Go 兼容光盘提供 **Quick Install (erase disk, no OTA)**。仅在核对目标为空盘后使用。两次确认后会清空整盘，跳过双槽 OTA，装完自动重启。确认系统盘可以独立引导前，先保留安装盘。若 EFI 分区为空且兼容光盘提供 **Boot installed BlissOS 16.9.7**，先用它进入已有系统。确认安装前要核对目标盘，切勿为排查引导问题直接重装。

此 Skill 可以完成：

- 列出、创建、启动、停止、重启、查看和删除实例。
- 列出节点并执行节点健康检查。
- 读取系统状态、健康状态、配置和监控资源。
- 使用提示模板完成容器、虚拟机、状态检查和故障排查工作流。

## 前置条件

- 安装器需要 Python 3.9 以上版本。预编译 MCP 程序支持 Linux/Windows 的 amd64 和 ARM64；其他平台使用已有二进制或 SSH 连接。
- OneClickVirt API 正在运行。
- 从 Web 界面个人中心的 API Tokens 获取管理员 API Token。
- 远程部署必须使用 HTTPS。

## 安装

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

## 使用方法

可用 MCP Tools：

- `list_instances` — 列出所有虚拟机和容器实例
- `create_instance` — 创建新的虚拟机或容器实例
- `start_instance` — 启动已停止的实例
- `stop_instance` — 停止正在运行的实例
- `restart_instance` — 重启实例
- `delete_instance` — 删除实例（危险：不可逆）
- `get_instance_detail` — 获取指定实例的详细信息
- `catalog` — 查询所选节点和实例类型可用的镜像及最低资源
- `list_images` — 超级管理员查询镜像目录，包含禁用项和已确认的启动兼容性备注
- `list_providers` — 列出所有虚拟化节点
- `health_check` — 对节点执行健康检查
- `get_instance_logs` — 获取实例的最近日志
- `get_system_status` — 获取系统整体状态，包括实例计数和资源用量
- `get_metrics` — 获取系统、节点或实例的监控指标

可用资源：

- `oneclickvirt://instances/list` — 当前所有实例的列表
- `oneclickvirt://providers/list` — 当前所有节点的列表
- `oneclickvirt://system/status` — 系统整体健康和指标
- `oneclickvirt://health/status` — 公开的 OneClickVirt API 健康状态
- `oneclickvirt://config/system` — 管理员可见的系统配置

可用 Prompt 模板：

- `create_debian_container` — 用于创建 Debian Linux 容器的模板
- `create_ubuntu_vm` — 用于创建 Ubuntu 虚拟机的模板
- `troubleshoot_instance` — 用于排查无法启动实例的模板
- `quick_status_check` — 用于检查实例、节点和平台健康的模板

## 示例

- “列出运行中的实例，并总结冻结或停止的异常项。”
- “在节点 1 创建 Debian 12 容器，2 核 CPU、1 GB 内存、20 GB 磁盘。”
- “快速检查平台状态。”
- “检查节点 3 健康状态并总结容量风险。”
- “排查实例 42，并建议最安全的下一步操作。”

## 故障排查

- `command not found: oneclickvirt-mcp`：使用已安装的 `mcp.example.json` 中的二进制绝对路径配置客户端。
- `401 Unauthorized`：确认 `ONE_CLICK_VIRT_API_TOKEN` 是有效管理员 Token。
- `Connection refused`：确认 `ONE_CLICK_VIRT_API_URL` 正确且 `/api/v1/health` 可访问。
- 工具未出现：重启 MCP 客户端并检查 MCP Server 日志。

## 安全性

- 优先使用环境变量传递 Token，避免放入命令行参数。
- 使用专用 Token，并授予最小必要权限。
- 对 `delete_instance` 等破坏性请求先审阅再确认。
- 远程 API 端点必须使用 HTTPS。

