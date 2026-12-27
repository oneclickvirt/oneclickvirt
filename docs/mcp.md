# OneClickVirt MCP Integration Guide

> Use AI assistants (Claude, Copilot, Cursor) to manage your virtualization resources.

## What is MCP?

[MCP (Model Context Protocol)](https://modelcontextprotocol.io/) is an open standard that enables AI assistants to interact with external tools and services through a standardized interface. OneClickVirt implements an MCP server that exposes virtualization management capabilities as AI-callable tools.

## Available Tools

| Tool | Description | Required Parameters |
|------|-------------|-------------------|
| `list_instances` | List all VM/container instances | `page` (optional), `pageSize` (optional), `status` (optional) |
| `create_instance` | Create a new instance | `provider_id`, `instance_type`, `image`, `cpu`, `memory`, `disk` |
| `start_instance` | Start a stopped instance | `instance_id` |
| `stop_instance` | Stop a running instance | `instance_id` |
| `restart_instance` | Restart an instance | `instance_id` |
| `delete_instance` | Delete an instance ⚠️ | `instance_id`, `confirm` |
| `get_instance_detail` | Get instance details | `instance_id` |
| `catalog` | List eligible images for a node, including minimum memory and disk in MB. | `provider_id`, `instance_type` |
| `list_images` | Read image status and confirmed boot warnings as a super administrator. `requires_cgroup_v1` means the archive fails on a cgroup v2-only host. | `page`, `pageSize`, `search`, `provider_type`, `instance_type`, `os_type`, `architecture` |
| `list_providers` | List provider nodes | _(none)_ |
| `health_check` | Check provider health | `provider_id` |
| `get_instance_logs` | Get instance logs | `instance_id`, `lines` (optional) |
| `get_system_status` | System overview | _(none)_ |
| `get_metrics` | System/provider/instance metrics | `metric_type`, `provider_id`, `instance_id`, `hours` (all optional by scope) |

## Available Resources

| Resource URI | Description |
|--------------|-------------|
| `oneclickvirt://instances/list` | Current instance list |
| `oneclickvirt://providers/list` | Current provider list |
| `oneclickvirt://system/status` | Admin dashboard status |
| `oneclickvirt://health/status` | Public API health status |
| `oneclickvirt://config/system` | Administrator-visible system configuration |

## Prompt Templates

| Prompt | Purpose |
|--------|---------|
| `create_debian_container` | Create a Debian container with sensible defaults |
| `create_ubuntu_vm` | Create an Ubuntu VM with sensible defaults |
| `quick_status_check` | Check overall platform, instance, and provider health |
| `troubleshoot_instance` | Diagnose a specific instance before taking action |

## Setup

### Prerequisites

- OneClickVirt server running (locally or remotely)
- API token with admin privileges (get from Web UI → Profile → API Tokens)

### Claude Desktop

Add to your `claude_desktop_config.json`:

```json
{
  "mcpServers": {
    "oneclickvirt": {
      "command": "/opt/oneclickvirt/server/oneclickvirt",
      "args": ["mcp"],
      "env": {
        "ONE_CLICK_VIRT_API_URL": "http://localhost:8888",
        "ONE_CLICK_VIRT_API_TOKEN": "YOUR_API_TOKEN"
      }
    }
  }
}
```

### GitHub Copilot / VS Code

Add to `.vscode/mcp.json` in your project:

```json
{
  "servers": {
    "OneClickVirt": {
      "type": "stdio",
      "command": "/opt/oneclickvirt/server/oneclickvirt",
      "args": ["mcp"],
      "env": {
        "ONE_CLICK_VIRT_API_URL": "http://localhost:8888",
        "ONE_CLICK_VIRT_API_TOKEN": "YOUR_API_TOKEN"
      }
    }
  }
}
```

Or use the provided `mcp.json` template from the repository root.

### Cursor

Same configuration as VS Code. Place `mcp.json` in your project's `.cursor/` directory.

### Remote Server

If OneClickVirt runs on a remote server, keep the MCP transport as stdio and point the local MCP process at the remote API:

```json
{
  "mcpServers": {
    "oneclickvirt": {
      "command": "/opt/oneclickvirt/server/oneclickvirt",
      "args": ["mcp"],
      "env": {
        "ONE_CLICK_VIRT_API_URL": "https://your-domain.com",
        "ONE_CLICK_VIRT_API_TOKEN": "YOUR_API_TOKEN"
      }
    }
  }
}
```

## Example Interactions

After setting up MCP, you can ask your AI assistant:

- "List all my running instances"
- "Create a new Debian 12 container with 2 CPU, 1GB RAM, and 20GB disk on provider 1"
- "Show me the logs for instance 42"
- "What's the health status of all my providers?"
- "Run a quick status check"
- "Restart the instance named 'web-server'"

## Security

- The MCP server respects existing OneClickVirt authentication
- Use a dedicated API token with minimal required permissions
- Prefer environment variables over command-line token arguments
- For remote access, always use HTTPS
- Consider restricting MCP access to localhost only for sensitive environments

## Troubleshooting

**MCP server not starting:**
```bash
# Check if the binary path is correct
ls -la /opt/oneclickvirt/server/oneclickvirt

# Run manually to see errors
/opt/oneclickvirt/server/oneclickvirt mcp --help
```

**Tools not appearing in AI assistant:**
- Ensure the MCP server process is accessible and running
- Check AI assistant logs for connection errors
- Verify the API token is valid: `curl -H "Authorization: Bearer TOKEN" http://localhost:8888/api/v1/admin/instances`
