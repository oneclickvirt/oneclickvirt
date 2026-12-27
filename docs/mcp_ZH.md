# OneClickVirt MCP 集成指南

> 使用 AI 助手（Claude、Copilot、Cursor）管理你的虚拟化资源。

## 什么是 MCP？

[MCP（模型上下文协议）](https://modelcontextprotocol.io/) 是一个开放标准，允许 AI 助手通过标准化接口与外部工具和服务交互。OneClickVirt 实现了 MCP 服务器，将虚拟化管理能力暴露为 AI 可调用的工具。

## 可用工具

| 工具 | 描述 | 必需参数 |
|------|------|---------|
| `list_instances` | 列出所有虚拟机/容器实例 | `page`（可选）、`pageSize`（可选）、`status`（可选） |
| `create_instance` | 创建新实例 | `provider_id`、`instance_type`、`image`、`cpu`、`memory`、`disk` |
| `start_instance` | 启动实例 | `instance_id` |
| `stop_instance` | 停止实例 | `instance_id` |
| `restart_instance` | 重启实例 | `instance_id` |
| `delete_instance` | 删除实例 ⚠️ | `instance_id`、`confirm` |
| `get_instance_detail` | 获取实例详情 | `instance_id` |
| `catalog` | 查询指定节点可创建的镜像和最低内存、磁盘规格。 | `provider_id`, `instance_type` |
| `list_images` | 超级管理员查询镜像状态与已确认的启动备注。`requires_cgroup_v1` 表示该归档在纯 cgroup v2 宿主机上无法启动。 | `page`, `pageSize`, `search`, `provider_type`, `instance_type`, `os_type`, `architecture` |
| `list_providers` | 列出节点 | _(无)_ |
| `health_check` | 节点健康检查 | `provider_id` |
| `get_instance_logs` | 获取实例日志 | `instance_id`、`lines`（可选） |
| `get_system_status` | 系统概览 | _(无)_ |
| `get_metrics` | 系统/节点/实例监控指标 | `metric_type`、`provider_id`、`instance_id`、`hours`（按范围可选） |

## 可用资源

| Resource URI | 描述 |
|--------------|------|
| `oneclickvirt://instances/list` | 当前实例列表 |
| `oneclickvirt://providers/list` | 当前节点列表 |
| `oneclickvirt://system/status` | 管理员仪表盘状态 |
| `oneclickvirt://health/status` | 公开 API 健康状态 |
| `oneclickvirt://config/system` | 管理员可见系统配置 |

## Prompt 模板

| Prompt | 用途 |
|--------|------|
| `create_debian_container` | 使用合理默认值创建 Debian 容器 |
| `create_ubuntu_vm` | 使用合理默认值创建 Ubuntu 虚拟机 |
| `quick_status_check` | 检查平台、实例、节点整体健康 |
| `troubleshoot_instance` | 操作前诊断指定实例 |

## 配置

### 前提条件

- OneClickVirt 服务运行中（本地或远程）
- 具有管理员权限的 API Token（在 Web 界面 → 个人中心 → API Tokens 获取）

### Claude Desktop

在 `claude_desktop_config.json` 中添加：

```json
{
  "mcpServers": {
    "oneclickvirt": {
      "command": "/opt/oneclickvirt/server/oneclickvirt",
      "args": ["mcp"],
      "env": {
        "ONE_CLICK_VIRT_API_URL": "http://localhost:8888",
        "ONE_CLICK_VIRT_API_TOKEN": "你的API_TOKEN"
      }
    }
  }
}
```

### GitHub Copilot / VS Code

在项目中的 `.vscode/mcp.json` 添加：

```json
{
  "servers": {
    "OneClickVirt": {
      "type": "stdio",
      "command": "/opt/oneclickvirt/server/oneclickvirt",
      "args": ["mcp"],
      "env": {
        "ONE_CLICK_VIRT_API_URL": "http://localhost:8888",
        "ONE_CLICK_VIRT_API_TOKEN": "你的API_TOKEN"
      }
    }
  }
}
```

或直接使用仓库根目录提供的 `mcp.json` 模板。

### Cursor

配置与 VS Code 相同，将 `mcp.json` 放在项目的 `.cursor/` 目录中。

### 远程服务器

如果 OneClickVirt 运行在远程服务器，仍使用 stdio 传输，并让本地 MCP 进程访问远程 API：

```json
{
  "mcpServers": {
    "oneclickvirt": {
      "command": "/opt/oneclickvirt/server/oneclickvirt",
      "args": ["mcp"],
      "env": {
        "ONE_CLICK_VIRT_API_URL": "https://your-domain.com",
        "ONE_CLICK_VIRT_API_TOKEN": "你的API_TOKEN"
      }
    }
  }
}
```

## 示例交互

配置好 MCP 后，你可以对 AI 助手说：

- "列出我所有运行中的实例"
- "在节点1上创建一个 Debian 12 容器，2核CPU，1GB内存，20GB硬盘"
- "显示实例42的日志"
- "所有节点的健康状态如何？"
- "快速检查平台状态"
- "重启名为 web-server 的实例"

## 安全性

- MCP 服务器遵循 OneClickVirt 现有的认证体系
- 建议使用专门的 API Token，权限最小化
- 优先使用环境变量传递 Token，避免放在命令行参数中
- 远程访问务必使用 HTTPS
- 敏感环境建议将 MCP 访问限制为仅本地

## 故障排查

**MCP 服务器无法启动：**
```bash
# 检查二进制文件路径是否正确
ls -la /opt/oneclickvirt/server/oneclickvirt

# 手动运行查看错误
/opt/oneclickvirt/server/oneclickvirt mcp --help
```

**AI 助手中看不到工具：**
- 确保 MCP 服务器进程可访问且正在运行
- 检查 AI 助手日志中的连接错误
- 验证 API Token 是否有效：`curl -H "Authorization: Bearer TOKEN" http://localhost:8888/api/v1/admin/instances`
