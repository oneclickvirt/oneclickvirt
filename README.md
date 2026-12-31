# OneClickVirt Virtualization Management Platform

[![Build and Release oneclickvirt](https://github.com/oneclickvirt/oneclickvirt/actions/workflows/build.yml/badge.svg)](https://github.com/oneclickvirt/oneclickvirt/actions/workflows/build.yml)

[![Build and Push Docker Images](https://github.com/oneclickvirt/oneclickvirt/actions/workflows/build_docker.yml/badge.svg)](https://github.com/oneclickvirt/oneclickvirt/actions/workflows/build_docker.yml)

[![Integration Tests](https://github.com/oneclickvirt/oneclickvirt/actions/workflows/integration-tests.yml/badge.svg)](https://github.com/oneclickvirt/oneclickvirt/actions/workflows/integration-tests.yml)

[![FOSSA Status](https://app.fossa.com/api/projects/git%2Bgithub.com%2Foneclickvirt%2Foneclickvirt.svg?type=shield&issueType=license)](https://app.fossa.com/projects/git%2Bgithub.com%2Foneclickvirt%2Foneclickvirt?ref=badge_shield&issueType=license) [![FOSSA Status](https://app.fossa.com/api/projects/git%2Bgithub.com%2Foneclickvirt%2Foneclickvirt.svg?type=shield&issueType=security)](https://app.fossa.com/projects/git%2Bgithub.com%2Foneclickvirt%2Foneclickvirt?ref=badge_shield&issueType=security)

An extensible universal virtualization management platform that supports LXD, Incus, Docker, Podman, Containerd, Proxmox VE, QEMU/KVM, and KubeVirt.

The web console uses Vue 3, Vite, and Element Plus, with responsive layouts checked for desktop, tablet, Android-sized, and iOS-sized viewports.

## **Language**

[English Docs](README.md) | [中文文档](README_ZH.md)

## Detailed Description

[www.spiritlhl.net](https://www.spiritlhl.net/en/guide/oneclickvirt/oneclickvirt_precheck.html)

## Integration Test Report

The automated integration test report is available at: [oneclickvirt.github.io/oneclickvirt](https://oneclickvirt.github.io/oneclickvirt/)

The report supports bilingual display (Chinese/English), light/dark theme switching, Git ref/SHA/run metadata, and server log expansion for failed cases, covering 200+ API endpoint tests including functional, permission, boundary, and security tests. See [`action_tests/`](action_tests/) for details.

## Supported Virtualization Platforms

| Type ID | Platform | Instance Types | Repository |
|---------|----------|----------------|------------|
| `lxd` | LXD | container, vm | [oneclickvirt/lxd](https://github.com/oneclickvirt/lxd) |
| `incus` | Incus | container, vm | [oneclickvirt/incus](https://github.com/oneclickvirt/incus) |
| `docker` | Docker | container | [oneclickvirt/docker](https://github.com/oneclickvirt/docker) |
| `podman` | Podman | container | [oneclickvirt/podman](https://github.com/oneclickvirt/podman) |
| `containerd` | Containerd (nerdctl) | container | [oneclickvirt/containerd](https://github.com/oneclickvirt/containerd) |
| `proxmox` | Proxmox VE | container, vm | [oneclickvirt/pve](https://github.com/oneclickvirt/pve) |
| `qemu` | QEMU | vm | [oneclickvirt/qemu](https://github.com/oneclickvirt/qemu) |
| `kubevirt` | KubeVirt | vm | [oneclickvirt/kubevirt](https://github.com/oneclickvirt/kubevirt) |

Additional backend adapters are available for local or desktop virtualization experiments, including `orbstack`, `multipass`, `vagrant`, `virtualbox`, and `vmware`. See [`server/provider/README.md`](server/provider/README.md) for implementation details and support scope.

## Quick Deployment

Avoid compiling from source whenever possible. We recommend deploying using separate binary files or directly pulling the Docker image for deployment.

### Method 0: Using the 1Panel Third-Party App Store

[okxlin/appstore](https://github.com/okxlin/appstore) now includes OneClickVirt. If you already use 1Panel, follow that repository's instructions to add or synchronize the local app store, then deploy `oneclickvirt` from the local app list.

### Method 1: Using Pre-built Images

Use pre-built multi-architecture images that automatically downloads the appropriate version for your system architecture.

**Image Tags:**

| Image Tag | Description | Use Case |
|-----------|-------------|----------|
| `oneclickvirt/oneclickvirt:latest` | All-in-one version (built-in database) | Quick deployment |
| `oneclickvirt/oneclickvirt:20261231` | All-in-one version with specific date | Fixed version requirement |
| `oneclickvirt/oneclickvirt:no-db` | Standalone database version | Without database |
| `oneclickvirt/oneclickvirt:no-db-20261231` | Standalone database version with date | Without database |

All images support both `linux/amd64` and `linux/arm64` architectures.

<details>
<summary>View All-in-One Version (Built-in Database)</summary>

**Basic Usage (without domain configuration):**

```bash
docker run -d \
  --name oneclickvirt \
  -p 80:80 \
  -p 10000-10099:10000-10099 \
  -e OCV_CONTROLLER_PORT_RANGE_START=10000 \
  -e OCV_CONTROLLER_PORT_RANGE_END=10099 \
  -v oneclickvirt-data:/var/lib/mysql \
  -v oneclickvirt-storage:/app/storage \
  --restart unless-stopped \
  oneclickvirt/oneclickvirt:latest
```

**Configure Domain Access:**

If you need to configure a domain, set the `FRONTEND_URL` environment variable:

```bash
docker run -d \
  --name oneclickvirt \
  -p 80:80 \
  -p 10000-10099:10000-10099 \
  -e OCV_CONTROLLER_PORT_RANGE_START=10000 \
  -e OCV_CONTROLLER_PORT_RANGE_END=10099 \
  -e FRONTEND_URL="https://your-domain.com" \
  -v oneclickvirt-data:/var/lib/mysql \
  -v oneclickvirt-storage:/app/storage \
  --restart unless-stopped \
  oneclickvirt/oneclickvirt:latest
```

Or using GitHub Container Registry:

```bash
docker run -d \
  --name oneclickvirt \
  -p 80:80 \
  -p 10000-10099:10000-10099 \
  -e OCV_CONTROLLER_PORT_RANGE_START=10000 \
  -e OCV_CONTROLLER_PORT_RANGE_END=10099 \
  -e FRONTEND_URL="https://your-domain.com" \
  -v oneclickvirt-data:/var/lib/mysql \
  -v oneclickvirt-storage:/app/storage \
  --restart unless-stopped \
  ghcr.io/oneclickvirt/oneclickvirt:latest
```

</details>

<details>
<summary>View Standalone Database Version</summary>

Use external database for smaller image size and faster startup:

```bash
docker run -d \
  --name oneclickvirt \
  -p 80:80 \
  -p 10000-10099:10000-10099 \
  -e OCV_CONTROLLER_PORT_RANGE_START=10000 \
  -e OCV_CONTROLLER_PORT_RANGE_END=10099 \
  -e FRONTEND_URL="https://your-domain.com" \
  -e DB_HOST="your-mysql-host" \
  -e DB_PORT="3306" \
  -e DB_NAME="oneclickvirt" \
  -e DB_USER="root" \
  -e DB_PASSWORD="your-password" \
  -v oneclickvirt-storage:/app/storage \
  --restart unless-stopped \
  oneclickvirt/oneclickvirt:no-db
```

**Environment Variables:**
- `FRONTEND_URL`: Frontend access URL (required, supports http/https)
- `DB_HOST`: Database host address
- `DB_PORT`: Database port (default 3306)
- `DB_NAME`: Database name
- `DB_USER`: Database username
- `DB_PASSWORD`: Database password
- `OCV_CONTROLLER_PORT_RANGE_START` / `OCV_CONTROLLER_PORT_RANGE_END`: TCP range used by controller-side Agent tunnels. Publish the identical host/container range; the documented default is `10000-10099`. Increase it only when the expected concurrent tunnel count requires more ports, because Docker expands published ranges into per-port bindings.

Controller-side forwarding listens inside the panel container. The Docker `-p` range and both `OCV_CONTROLLER_PORT_RANGE_*` values must stay identical. Ports outside the configured range are rejected instead of being recorded as active but unreachable. Source or bare-metal deployments that omit both variables retain the historical `10000-65535` allocation range.

The `no-db` image stores its runtime configuration at `/app/storage/config.yaml` in the `oneclickvirt-storage` volume. Reuse the same storage volume when updating the image or recreating the container; database settings entered on the initialization page and other system-level settings then survive replacement. Non-empty `DB_*` environment variables take precedence over the file, so recreations may also keep passing the same database environment. Deployments that explicitly mount `/app/config.yaml` continue to use that file first.

</details>

> **Note**: `FRONTEND_URL` is used to configure the frontend access address, affecting features like CORS and OAuth2 callbacks. The system will automatically detect HTTP/HTTPS protocol and adjust configurations accordingly. The protocol prefix can be either http or https.

### Method 2: Using Docker Compose

<details>
<summary>View Docker Compose Deployment</summary>

Use Docker Compose to deploy the complete development environment with one command, using **multi-container deployment** architecture with separate frontend, backend, and database containers:

```bash
git clone https://github.com/oneclickvirt/oneclickvirt.git
cd oneclickvirt
cat > .env << 'EOF'
MYSQL_ROOT_PASSWORD=change-this-root-password
MYSQL_PASSWORD=change-this-app-password
EOF
docker-compose up -d --build || docker compose up -d --build
```

**Default Configuration:**

- Frontend service: `http://localhost:8888`
- Backend API: Accessed via frontend proxy
- MariaDB database: Port 3306, database name `oneclickvirt`
- Database credentials: `MYSQL_ROOT_PASSWORD` and `MYSQL_PASSWORD` from `.env`
- Data persistence:
  - Database data: Docker volume `mysql_data`
  - Application storage: `./data/app/`

**Initialization Configuration:**

When accessing for the first time, you will enter the initialization interface. Please fill in the database configuration as follows:
- Database Host: `mysql` (container name, not 127.0.0.1)
- Database Port: `3306`
- Database Name: `oneclickvirt`
- Database User: `oneclickvirt`
- Database Password: Use the `MYSQL_PASSWORD` value from `.env`

**Custom Port (Optional):**

To modify the frontend access port, edit the ports configuration in `docker-compose.yaml`:

```yaml
services:
  web:
    ports:
      - "your-port:80"  # e.g., "80:80" or "8080:80"
```

For controller-side Agent tunnels, set both `OCV_CONTROLLER_PORT_RANGE_START` and `OCV_CONTROLLER_PORT_RANGE_END` in `.env`. Compose publishes the same TCP range on the `api` service automatically. Keep the range bounded to the capacity you actually need.

**Stop Services:**

```bash
docker-compose down
```

**View Logs:**

```bash
docker-compose logs -f
```

**Clean Data:**

```bash
docker-compose down
rm -rf ./data
```

</details>

### Method 3: Bare-metal Full Installer

<details>
<summary>View Full Installer</summary>

`scripts/install_full.sh` installs the database, reverse proxy, TLS configuration, frontend, backend, and system service in one flow. It supports MySQL-compatible local databases (MySQL or MariaDB) and Caddy, Nginx, or OpenResty.

The installer auto-detects common Linux and Unix-like targets, including Debian/Ubuntu, RHEL/CentOS/Rocky/Alma/Fedora/Amazon Linux, openSUSE/SLES, Arch/Manjaro, Alpine, and BSD package managers. It also detects systemd, OpenRC, rc.d/service, and no-init environments. On distributions where native MySQL packages are unavailable or unstable, the installer automatically falls back to MariaDB as the MySQL-compatible backend; use `--no-db-fallback` to disable this behavior. BSD installs require a matching release asset for the OS/architecture, otherwise use Docker/Linux or build the server from source.

The domain input auto-detects protocol prefixes: enter `https://panel.example.com` to auto-enable TLS, `http://panel.example.com` to auto-disable TLS, or a plain domain to be prompted interactively.

```bash
curl -fsSL https://raw.githubusercontent.com/oneclickvirt/oneclickvirt/main/scripts/install_full.sh -o install_full.sh
bash install_full.sh
```

For non-interactive deployment:

```bash
# HTTPS with auto TLS
bash install_full.sh \
  --non-interactive \
  --domain https://panel.example.com \
  --email admin@example.com \
  --db-type mariadb \
  --proxy caddy

# HTTP only, no TLS
bash install_full.sh \
  --non-interactive \
  --domain http://192.168.1.100 \
  --proxy caddy
```

Useful automation flags:

```bash
bash install_full.sh --db-wait-timeout 300
bash install_full.sh --db-type mysql --no-db-fallback
```

`--version` is optional. When a fixed release is needed, use the OneClickVirt
timestamp tag format, for example `--version v20260925-052714`.

The installer requires at least 10 GB of free disk space and 2 GB of combined memory and swap by default. It writes the generated database password to the final installation summary; save it before closing the terminal.

After installation, download the standard installer to manage OneClickVirt deployments that use a systemd service:

```bash
curl -fsSL https://raw.githubusercontent.com/oneclickvirt/oneclickvirt/main/scripts/install.sh -o install.sh
chmod +x install.sh

./install.sh status
./install.sh logs --lines 200
./install.sh logs --follow
./install.sh upgrade
./install.sh uninstall
```

`uninstall` removes the service, program, and web files while retaining `config.yaml` and `storage`; `uninstall --purge` removes the entire application directory. Neither mode removes the database, reverse proxy, or TLS certificates because other applications may share them. Non-interactive uninstall also requires `--yes`.

</details>

### Controller Version Management

Super administrators can open **Manage updates** in the controller page footer to view the current version, Release candidates, remote rollback versions, local backups, and copyable manual commands.

- The panel can automatically update, roll back, or restart only a Linux systemd installation running as root whose controller binary and applicable Web directory are inside the controlled installation root and are not symlinks. It creates up to five local backups before switching files and attempts to restore controller/Web assets on failure. Database migrations are not rolled back automatically.
- A Release must provide a `SHA256SUMS` asset. The panel downloads that manifest first, verifies the selected Linux controller archive and, when the deployment manages its controlled static directory, `web-dist.zip`, and only then extracts or changes local files. Older Releases without the manifest are shown as unavailable for automatic application; the existing script remains available for manual recovery.
- Manual commands are generated for the detected deployment mode. Only a controlled systemd installation receives installer upgrade, rollback, and restart commands. Docker shows the current container information, an inspection/export command, and image-pull commands for the selected Release's full and `no-db` variants. Commands default to Docker Hub. For a container using GHCR, replace the image prefix with `ghcr.io/oneclickvirt/oneclickvirt`. Pulling does not replace the running container. The panel does not guess custom ports, environment variables, networks, or data volumes, and it does not remove the existing container first. Recreate it with its original arguments and persistent volumes. Agent tunnel host-port mappings must continue to match `OCV_CONTROLLER_PORT_RANGE_*` exactly.
- The Docker Compose command checks out the selected Release and rebuilds only `api` and `web`, retaining the `mysql_data` named volume. Source deployments receive build commands and still need their artifacts deployed and process restarted using their existing process manager. Container, embedded, and unrecognized modes do not receive host installer commands.
- A reverse proxy is reloaded after a controlled systemd restart only when it is explicitly listed in `ONECLICKVIRT_PROXY_SERVICES`. Release metadata and assets try GitHub, `ONECLICKVIRT_UPDATE_API_ENDPOINTS`, and the configured CDN/API proxy endpoints in order; panel download URLs must use HTTPS.

Common overrides (prefer a controlled service environment file, then restart the service):

| Variable | Purpose |
| --- | --- |
| `ONECLICKVIRT_UPDATE_ENABLED=false` | Disables panel update, rollback, and restart actions. |
| `ONECLICKVIRT_UPDATE_MODE` | Forces `systemd`, `docker`, `compose`, `source`, `embedded`, `unknown`, or `disabled`. Set `compose` explicitly when a Compose container cannot expose a reliable marker. |
| `ONECLICKVIRT_UPDATE_PROXY` | Comma-separated HTTPS Release-asset/CDN proxy prefixes. |
| `ONECLICKVIRT_UPDATE_API_ENDPOINTS` | Comma-separated HTTPS GitHub API or API-proxy roots. |
| `ONECLICKVIRT_UPDATE_REPO` | Release repository; defaults to `oneclickvirt/oneclickvirt`. |
| `ONECLICKVIRT_UPDATE_FLAVOR` | `standalone` or `allinone`; normally inferred from the installer's `SERVER_ASSET` marker. |
| `ONECLICKVIRT_UPDATE_WEB` | Explicitly enables or disables replacement of the controlled static Web directory. `install_full.sh` sets this to `true` because it serves `web-dist.zip` through its reverse proxy. |
| `ONECLICKVIRT_INSTALL_ROOT`, `ONECLICKVIRT_SERVER_BIN`, `ONECLICKVIRT_WEB_DIR` | Controlled install root, controller binary, and managed static Web directory. Automatic mode requires each applicable update target to remain below the install root. |
| `ONECLICKVIRT_SERVICE_NAME`, `ONECLICKVIRT_SERVICE_FILE` | Controlled systemd service and unit file. |
| `ONECLICKVIRT_PROXY_SERVICES` | Comma-separated systemd service names such as Nginx, OpenResty, or Caddy to reload after an update/restart. |
| `ONECLICKVIRT_UPDATE_SCRIPT` | Existing installer path shown in the footer commands tab; when absent, the panel shows a download-and-run command. |
| `ONECLICKVIRT_UPDATE_HEALTH_PORT` | Local `/api/v1/health` port after restart; defaults to the controller config or `8888`. |
| `ONECLICKVIRT_UPDATE_ALLOW_UNVERIFIED=true` | Recovery-only opt-out for old Releases without `SHA256SUMS`; do not set it in production. |

### DeepSeek Harness Plugin

```bash
dsh plugin --profile web add dsh-plugin-oneclickvirt
```

<details>
<summary>Install and use the OneClickVirt page</summary>

Requires DSH `>=0.2.2-rc.1` and Node.js 22.6 or newer. In Desktop, open **Plugins → Add Plugin**, enter `dsh-plugin-oneclickvirt`, and click **Install**. You can also select `dsh-plugin-oneclickvirt.tgz` from [DSH releases](https://github.com/oneclickvirt/oneclickvirt/releases/latest).

The command above installs into the Web profile. To install from the public repository, run `dsh plugin --profile web add github:oneclickvirt/oneclickvirt`.

Before signing in, use **Sign in** to connect to the controller, **Plugin settings** to toggle the sidebar entry and check the plugin version, or **About this project** to find installation guides and repository links.

Open **OneClickVirt** in the sidebar and sign in to your deployment. With remembered password sign-in, the plugin creates a device token and revokes it when you sign out. If you supply an existing API token, signing out only clears the local record. The plugin never saves your controller password.

- **Overview** shows the resources and quotas your account can see. **Nodes** lists supported instance types. Administrators can check health and monitoring.
- **Create instance** loads compatible images and specifications. Apply image minimums when needed, review the configuration and check **Tasks** for the final result.
- **Instances** provides power controls, aliases, ports, snapshots, metrics, diagnostics and an embedded viewer when available. Chat tools can also query and manage resources. Expand the tool result to open the corresponding page.

**Remote workspaces** require SSH access to a running instance. Enable **Execution Host** in a compatible DSH profile, then open **Instances → Details → Create native DSH workspace**. Use a key or SSH agent and an existing absolute directory. Check the SSH fingerprint against the guest console before trusting the host. DSH may install a runtime on the guest. Open the registered workspace and start a new chat. Check the reported isolation support and the session access mode before running commands.

After confirmation, `oneclickvirt_prepare_remote_workspace` prepares a workspace without switching the current chat. The optional `dsh-remote` extension creates a local mirror and manages an entry in `~/.ssh/config`. Keep passwords, API tokens and console tickets out of chat.

The same native tools work in CLI/CI with `ONE_CLICK_VIRT_API_URL` and `ONE_CLICK_VIRT_API_TOKEN`; no Web UI or MCP binary is required. macOS, Windows and Linux use the same plugin. Installation does not change the running controller, database or hypervisor. See the [full guide](https://www.spiritlhl.net/en/guide/oneclickvirt/oneclickvirt_advanced_install.html#deepseek-harness-plugin) for installation, updates and credential storage.

This project authorizes [DSH Plugin](https://dsh-plugin.org/) to list this repository and display its plugin information.

</details>

### Method 4: Build from Source

<details>
<summary>View Build Instructions</summary>

If you need to modify the source code or build custom images:

**All-in-One Version (Built-in Database):**

```bash
git clone https://github.com/oneclickvirt/oneclickvirt.git
cd oneclickvirt
docker build -t oneclickvirt .
docker run -d \
  --name oneclickvirt \
  -p 80:80 \
  -p 10000-10099:10000-10099 \
  -e OCV_CONTROLLER_PORT_RANGE_START=10000 \
  -e OCV_CONTROLLER_PORT_RANGE_END=10099 \
  -v oneclickvirt-data:/var/lib/mysql \
  -v oneclickvirt-storage:/app/storage \
  --restart unless-stopped \
  oneclickvirt
```

Docker builds embed `scripts/install_agent.sh` automatically. If you also want the controller image to serve local agent release archives instead of redirecting to GitHub Releases, place these files in `server/assets/agent/` before `docker build`:

```text
install_agent.sh
oneclickvirt-agent-linux-amd64.tar.gz
oneclickvirt-agent-linux-arm64.tar.gz
```

**Standalone Database Version:**

```bash
git clone https://github.com/oneclickvirt/oneclickvirt.git
cd oneclickvirt
docker build -f Dockerfile.no-db -t oneclickvirt:no-db .
docker run -d \
  --name oneclickvirt \
  -p 80:80 \
  -p 10000-10099:10000-10099 \
  -e OCV_CONTROLLER_PORT_RANGE_START=10000 \
  -e OCV_CONTROLLER_PORT_RANGE_END=10099 \
  -e FRONTEND_URL="https://your-domain.com" \
  -e DB_HOST="your-mysql-host" \
  -e DB_PORT="3306" \
  -e DB_NAME="oneclickvirt" \
  -e DB_USER="root" \
  -e DB_PASSWORD="your-password" \
  -v oneclickvirt-storage:/app/storage \
  --restart unless-stopped \
  oneclickvirt:no-db
```

When updating or recreating a `no-db` container, reuse the same `oneclickvirt-storage` volume. The runtime configuration remains at `/app/storage/config.yaml`, so the database does not need to be initialized again.

Direct source builds of the Go controller behave the same way: local agent assets in `server/assets/agent/` are optional, and missing files fall back to the official GitHub installer/releases instead of breaking the build.

</details>

## Development and Testing

### Proxmox VE integration checks

The `proxmoxve` integration job uses the installer from [`oneclickvirt/pve`](https://github.com/oneclickvirt/pve). It provisions a disposable worker, runs the installer in detached phases, waits through both the kernel reboot and any scheduled `ifupdown2` bootstrap reboot, then validates the PVE runtime, bridge, NAT state, and controller-facing provider path. A lost worker connection is reported as an infrastructure skip only when the detached job cannot be observed; it is not treated as a passing module assertion. The PVE repository also runs syntax, network regression, and ShellCheck tests for its installer scripts.

<details>
<summary>View Development Setup</summary>

### Environment Requirements

* Go 1.25.0
* Node.js 22+
* MySQL 5.7+
* npm or yarn

### Environment Deployment

1. Build frontend
```bash
cd web
npm i
npm run serve
```

2. Build backend
```bash
cd server
go mod tidy
go run main.go
```

3. In development mode, there's no need to proxy the backend, as Vite already includes backend proxy requests.

4. Create an empty database named `oneclickvirt` in MySQL, and record the corresponding account and password.

5. Access the frontend address, which will automatically redirect to the initialization interface. Fill in the database information and related details, then click initialize.

6. After completing initialization, it will automatically redirect to the homepage, and you can start development and testing.

### Local Development

* Frontend: [http://localhost:8080](http://localhost:8080)
* Backend API: [http://localhost:8888](http://localhost:8888)
* API Documentation: [http://localhost:8888/swagger/index.html](http://localhost:8888/swagger/index.html)

</details>

## Initial Account

The administrator account is created from the setup form during first initialization. The quick-fill action generates a random strong password each time; save the generated value before submitting the form.

## Configuration File

The main configuration file is located at `server/config.yaml`

## Sponsors

Thanks to the following groups and individuals for sponsoring OneClickVirt:

[![Docker Sponsored OSS](https://img.shields.io/badge/Docker-Sponsored%20OSS-2496ED?logo=docker&logoColor=white)](https://hub.docker.com/r/oneclickvirt/oneclickvirt)

<p>
  <a href="https://dartnode.com?aff=bonus">
    <img src="./web/src/assets/images/dartnode.png" alt="DartNode" height="44">
  </a>
  &nbsp;&nbsp;
  <a href="https://community.ibm.com/zsystems/form/l1cc-oss-vm-request/">
    <img src="./web/src/assets/images/ibm-linuxone.png" alt="IBM LinuxONE OSS Community Cloud" height="44">
  </a>
  &nbsp;&nbsp;
  <a href="https://fossvps.org/">
    <img src="https://lowendspirit.com/uploads/userpics/793/nHSR7IOVIBO84.png" alt="fossvps" height="44">
  </a>
  &nbsp;&nbsp;
  <a href="https://sponsorship.forztn.com/github.com/oneclickvirt/oneclickvirt">
    <img src="./web/src/assets/images/forztn.png" alt="ForZTN" height="44">
  </a>
</p>

## LICENSE

[![FOSSA Status](https://app.fossa.com/api/projects/git%2Bgithub.com%2Foneclickvirt%2Foneclickvirt.svg?type=large&issueType=license)](https://app.fossa.com/projects/git%2Bgithub.com%2Foneclickvirt%2Foneclickvirt?ref=badge_large&issueType=license)

## Demo Screenshots

<details>
<summary>Expand the platform screenshots</summary>

| Page | Screenshot |
| --- | --- |
| Public homepage | ![Public homepage](./.back/1.png) |
| Sponsors | ![Sponsor section](./.back/2.png) |
| Mobile homepage | ![Mobile homepage](./.back/3.png) |
| Admin dashboard | ![Admin dashboard](./.back/4.png) |
| Provider management | ![Provider management](./.back/5.png) |
| User dashboard | ![User dashboard](./.back/6.png) |
| User instances | ![User instances](./.back/7.png) |

</details>

<details>
<summary>Expand the guest-system examples and test scope</summary>

These browser-visible screenshots document specific test stages. An installer or recovery screen does not mean that installation completed.

Open an instance from the dashboard and use the console exposed for its guest and provider. Graphical guests use VNC/noVNC or SPICE where available. Android and iDroid use their embedded Web Consoles. Supported command-line Linux guests can be reached with WebSSH.

<details>
<summary>Linux · Debian 12 WebSSH</summary>

Open **WebSSH** in the instance details to run commands in the browser. This session shows the Debian release, CPU architecture, disk usage and uptime.

![Debian 12 WebSSH session](./.back/system-demos/debian-webssh.webp)

</details>

<details>
<summary>Windows</summary>

Follow Setup in **Web Console**. The first image shows file copying. The second shows the Windows 10 Enterprise LTSC evaluation desktop after a reboot and local sign-in. The guest received a NAT address and gateway and reached Microsoft over HTTPS with an HTTP 200 response.

![Windows Setup copying files](./.back/system-demos/windows-installer.webp)

![Windows 10 LTSC evaluation desktop in Web Console](./.back/system-demos/windows-desktop.webp)

</details>

<details>
<summary>macOS</summary>

Sonoma reached Recovery and the installer disk-selection screen. Installation and a normal desktop were not verified.

![macOS Sonoma Recovery](./.back/system-demos/macos-sonoma-recovery.webp)

![macOS Sonoma installer disk selection](./.back/system-demos/macos-target-volume.webp)

</details>

<details>
<summary>Android</summary>

Open **Web Console** to control ReDroid. On an AMD64 host with ashmem compatibility, ReDroid 16.0.0 opened the app list and Settings and returned Home through the browser. On Ubuntu 22.04 with binderfs and ashmem, the controller started the built-in viewer for `16.0.0_64only-latest` without a manual connection. In Firefox, we opened Settings and returned Home. The display and launcher checks passed again after a container restart. If the launcher or System UI stalls during startup, wait for the readiness checks to finish.

![ReDroid guest home screen](./.back/system-demos/redroid-home.webp)

![ReDroid embedded Web Console](./.back/system-demos/redroid-web-console.png)

The screenshot below shows the Android-x86 ISO menu. On nested Proxmox VE, Android-x86 9.0-r2 reached the setup wizard after a confirmed disk installation. With managed IPv4 NAT, the VESA installer applied the reserved address without DHCP. After both CDs were removed, a cold boot preserved the address and DNS worked. Some system services stalled on first boot. This check stopped at the wizard.

For BlissOS 16.9.7 FOSS, the recovery entry on the prepared DVD started an installed system with a missing EFI loader. After handling a System UI stall and selecting Launcher3 manually, we opened Calendar and returned Home. A separate installation test verified disk boot without the DVD for both standard and A/B installations.

![Android-x86 9.0-r2 ISO boot menu](./.back/system-demos/android-x86-install-menu.webp)

Android Emulator reached the app list and Settings in a Play Store 12 test. A person selected “Wait” on a system-not-responding prompt during cold boot, so this is not evidence of unattended cold-start success.

![Android Emulator app list](./.back/system-demos/android-emulator-app-list.webp)

![Android Emulator Settings](./.back/system-demos/android-emulator-settings.webp)

</details>

<details>
<summary>iOS / iDroid</summary>

This ARM64 instance runs iDroid v0.13.0. Open **Web Console**, select **Settings**, then use **Home Swipe** to return to the home screen. The latest recorded ARM64 check used iDroid v0.14.1 and confirmed the browser viewer after restart.

![iDroid home screen in the panel](./.back/system-demos/idroid-panel.webp)

![iDroid Settings in the panel](./.back/system-demos/idroid-settings.webp)

The images below show the viewer in detail.

![iDroid home screen in the browser viewer](./.back/system-demos/idroid-home.webp)

![iDroid Web Console](./.back/system-demos/idroid-web-console.jpg)

![iDroid v0.14.1 Web Console after restart](./.back/system-demos/idroid-web-console-v0.14.1.webp)

</details>

</details>
