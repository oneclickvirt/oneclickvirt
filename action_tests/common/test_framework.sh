#!/bin/bash
# Test Framework Core - logging, assertions, reporting, wait functions, state management
set -uo pipefail
export noninteractive=true

# Action tests frequently start the API locally.  A developer/CI environment
# may export HTTP(S)_PROXY, which must not turn requests to the local test
# server into remote proxy traffic (and false 503/connection failures).  Keep
# proxy handling for remote endpoints unchanged by extending the standard
# curl bypass lists only with loopback hosts.
_append_loopback_no_proxy() {
    local current="${1:-}"
    case ",${current}," in
        *,localhost,*) ;;
        *) current="${current:+${current},}localhost" ;;
    esac
    case ",${current}," in
        *,127.0.0.1,*) ;;
        *) current="${current},127.0.0.1" ;;
    esac
    case ",${current}," in
        *,::1,*) ;;
        *) current="${current},::1" ;;
    esac
    printf '%s' "$current"
}

NO_PROXY="$(_append_loopback_no_proxy "${NO_PROXY:-}")"
no_proxy="$(_append_loopback_no_proxy "${no_proxy:-}")"
export NO_PROXY no_proxy

ACTION_TEST_CONTAINER_CPU="${ACTION_TEST_CONTAINER_CPU:-2}"
ACTION_TEST_CONTAINER_MEMORY="${ACTION_TEST_CONTAINER_MEMORY:-2048}"
# Native container runners retain a shared guest plus an imported dirty-node
# guest while module 26 creates a second guest. 20 GiB per guest exhausted a
# 50 GiB worker; use a small real disk allocation, not disabled quota checks.
# LXD/Incus and VM-based runtimes have their own sizes below.
ACTION_TEST_CONTAINER_DISK="${ACTION_TEST_CONTAINER_DISK:-5}"
ACTION_TEST_VM_CPU="${ACTION_TEST_VM_CPU:-2}"
ACTION_TEST_VM_MEMORY="${ACTION_TEST_VM_MEMORY:-4096}"
ACTION_TEST_VM_DISK="${ACTION_TEST_VM_DISK:-20}"
ACTION_TEST_ALLOW_WORKER_DOWNSIZE="${ACTION_TEST_ALLOW_WORKER_DOWNSIZE:-true}"
ACTION_TEST_WORKER_RESOURCE_PROFILE="${ACTION_TEST_WORKER_RESOURCE_PROFILE:-standard}"

# Preserve generic sizes when switching from a nested runtime back to a
# native container runtime in the same shell or an inherited module process.
for _resource_name in ACTION_TEST_CONTAINER_CPU ACTION_TEST_CONTAINER_MEMORY ACTION_TEST_CONTAINER_DISK ACTION_TEST_VM_CPU ACTION_TEST_VM_MEMORY ACTION_TEST_VM_DISK; do
    _resource_generic="${_resource_name}_GENERIC"
    printf -v "$_resource_generic" '%s' "${!_resource_generic:-${!_resource_name}}"
    export "$_resource_generic"
done
unset _resource_name _resource_generic

apply_worker_resource_profile() {
    local profile="${1:-standard}" name value limit baseline
    case "$profile" in standard|compact) ;; *) log_error "Unknown worker resource profile: ${profile}"; return 1 ;; esac
    # Keep the configured sizes across subshell/process boundaries. Switching
    # back to standard must not retain a previous worker's compact sizes.
    for name in ACTION_TEST_CONTAINER_CPU ACTION_TEST_VM_CPU ACTION_TEST_CONTAINER_MEMORY ACTION_TEST_VM_MEMORY ACTION_TEST_CONTAINER_DISK ACTION_TEST_VM_DISK; do
        baseline="${name}_STANDARD"
        value="${!name}"
        [[ "${ACTION_TEST_WORKER_RESOURCE_PROFILE:-standard}" != compact ]] || value="${!baseline:-$value}"
        [[ "$value" =~ ^[1-9][0-9]*$ && ${#value} -le 6 ]] || return 1
    done
    for name in ACTION_TEST_CONTAINER_CPU ACTION_TEST_VM_CPU ACTION_TEST_CONTAINER_MEMORY ACTION_TEST_VM_MEMORY ACTION_TEST_CONTAINER_DISK ACTION_TEST_VM_DISK; do
        baseline="${name}_STANDARD"
        value="${!name}"
        [[ "${ACTION_TEST_WORKER_RESOURCE_PROFILE:-standard}" != compact ]] || value="${!baseline:-$value}"
        printf -v "$baseline" '%s' "$value"
        export "$baseline"
        if [[ "$profile" == compact ]]; then
            limit=1
            case "$name" in
                *MEMORY) limit=512 ;;
                *CONTAINER_DISK) limit=5 ;;
                *VM_DISK) limit=8 ;;
            esac
            (( value > limit )) && value="$limit"
        fi
        printf -v "$name" '%s' "$value"
        export "$name"
    done
    ACTION_TEST_WORKER_RESOURCE_PROFILE="$profile"
    export ACTION_TEST_WORKER_RESOURCE_PROFILE
}

configure_action_test_resources_for_env() {
    local env_type="$1" resource_name
    apply_worker_resource_profile standard || return 1
    case "$env_type" in
        docker|podman|containerd)
            case "${ACTION_TEST_CONFIGURED_ENV:-}" in
                lxd|incus|proxmoxve|qemu|kubevirt)
                    for resource_name in ACTION_TEST_CONTAINER_CPU ACTION_TEST_CONTAINER_MEMORY ACTION_TEST_CONTAINER_DISK ACTION_TEST_VM_CPU ACTION_TEST_VM_MEMORY ACTION_TEST_VM_DISK; do
                        local generic_name="${resource_name}_GENERIC"
                        printf -v "$resource_name" '%s' "${!generic_name}"
                    done
                    ;;
            esac
            ;;
        kubevirt)
            WORKER_SWAP_MB="${KUBEVIRT_WORKER_SWAP_MB:-4096}"
            ACTION_TEST_CONTAINER_CPU="${ACTION_TEST_KUBEVIRT_CONTAINER_CPU:-1}"
            ACTION_TEST_CONTAINER_MEMORY="${ACTION_TEST_KUBEVIRT_CONTAINER_MEMORY:-1024}"
            ACTION_TEST_CONTAINER_DISK="${ACTION_TEST_KUBEVIRT_CONTAINER_DISK:-4}"
            ACTION_TEST_VM_CPU="${ACTION_TEST_KUBEVIRT_VM_CPU:-1}"
            ACTION_TEST_VM_MEMORY="${ACTION_TEST_KUBEVIRT_VM_MEMORY:-512}"
            ACTION_TEST_VM_DISK="${ACTION_TEST_KUBEVIRT_VM_DISK:-4}"
            export WORKER_SWAP_MB
            ;;
        lxd)
            ACTION_TEST_CONTAINER_CPU="${ACTION_TEST_LXD_CONTAINER_CPU:-1}"
            ACTION_TEST_CONTAINER_MEMORY="${ACTION_TEST_LXD_CONTAINER_MEMORY:-1024}"
            ACTION_TEST_CONTAINER_DISK="${ACTION_TEST_LXD_CONTAINER_DISK:-20}"
            ACTION_TEST_VM_CPU="${ACTION_TEST_LXD_VM_CPU:-1}"
            ACTION_TEST_VM_MEMORY="${ACTION_TEST_LXD_VM_MEMORY:-1024}"
            ACTION_TEST_VM_DISK="${ACTION_TEST_LXD_VM_DISK:-20}"
            ;;
        incus)
            ACTION_TEST_CONTAINER_CPU="${ACTION_TEST_INCUS_CONTAINER_CPU:-1}"
            ACTION_TEST_CONTAINER_MEMORY="${ACTION_TEST_INCUS_CONTAINER_MEMORY:-1024}"
            ACTION_TEST_CONTAINER_DISK="${ACTION_TEST_INCUS_CONTAINER_DISK:-20}"
            ACTION_TEST_VM_CPU="${ACTION_TEST_INCUS_VM_CPU:-1}"
            ACTION_TEST_VM_MEMORY="${ACTION_TEST_INCUS_VM_MEMORY:-1024}"
            ACTION_TEST_VM_DISK="${ACTION_TEST_INCUS_VM_DISK:-20}"
            ;;
        proxmoxve)
            ACTION_TEST_CONTAINER_CPU="${ACTION_TEST_PROXMOXVE_CONTAINER_CPU:-1}"
            ACTION_TEST_CONTAINER_MEMORY="${ACTION_TEST_PROXMOXVE_CONTAINER_MEMORY:-1024}"
            ACTION_TEST_CONTAINER_DISK="${ACTION_TEST_PROXMOXVE_CONTAINER_DISK:-8}"
            ACTION_TEST_VM_CPU="${ACTION_TEST_PROXMOXVE_VM_CPU:-1}"
            ACTION_TEST_VM_MEMORY="${ACTION_TEST_PROXMOXVE_VM_MEMORY:-1024}"
            ACTION_TEST_VM_DISK="${ACTION_TEST_PROXMOXVE_VM_DISK:-8}"
            ;;
        qemu)
            ACTION_TEST_CONTAINER_CPU="${ACTION_TEST_QEMU_CONTAINER_CPU:-1}"
            ACTION_TEST_CONTAINER_MEMORY="${ACTION_TEST_QEMU_CONTAINER_MEMORY:-1024}"
            ACTION_TEST_CONTAINER_DISK="${ACTION_TEST_QEMU_CONTAINER_DISK:-8}"
            ACTION_TEST_VM_CPU="${ACTION_TEST_QEMU_VM_CPU:-1}"
            ACTION_TEST_VM_MEMORY="${ACTION_TEST_QEMU_VM_MEMORY:-1024}"
            ACTION_TEST_VM_DISK="${ACTION_TEST_QEMU_VM_DISK:-8}"
            ;;
    esac
    ACTION_TEST_CONFIGURED_ENV="$env_type"
    export ACTION_TEST_CONFIGURED_ENV
    export ACTION_TEST_CONTAINER_CPU ACTION_TEST_CONTAINER_MEMORY ACTION_TEST_CONTAINER_DISK
    export ACTION_TEST_VM_CPU ACTION_TEST_VM_MEMORY ACTION_TEST_VM_DISK
    for resource_name in ACTION_TEST_CONTAINER_CPU ACTION_TEST_VM_CPU ACTION_TEST_CONTAINER_MEMORY ACTION_TEST_VM_MEMORY ACTION_TEST_CONTAINER_DISK ACTION_TEST_VM_DISK; do
        printf -v "${resource_name}_STANDARD" '%s' "${!resource_name}"
        export "${resource_name}_STANDARD"
    done
}

DB_NAME="${DB_NAME:-oneclickvirt}"
SERVER_TMP_PREFIX="${SERVER_TMP_PREFIX:-/tmp/oneclickvirt-server}"
SERVER_BINARY="${SERVER_BINARY:-${SERVER_TMP_PREFIX}}"
SERVER_PID_FILE="${SERVER_PID_FILE:-${SERVER_TMP_PREFIX}.pid}"
SERVER_LOG_FILE="${SERVER_LOG_FILE:-${SERVER_TMP_PREFIX}.log}"
SERVER_BUILD_LOG="${SERVER_BUILD_LOG:-${SERVER_TMP_PREFIX}-build.log}"

RED='\033[0;31m'; GREEN='\033[0;32m'; YELLOW='\033[1;33m'
BLUE='\033[0;34m'; CYAN='\033[0;36m'; NC='\033[0m'

_ts() { date '+%Y-%m-%dT%H:%M:%S'; }
log_info()    { echo -e "${BLUE}[INFO]${NC} $(date '+%H:%M:%S') $*" >&2; }
log_success() { echo -e "${GREEN}[PASS]${NC} $(date '+%H:%M:%S') $*" >&2; }
log_error()   { echo -e "${RED}[FAIL]${NC} $(date '+%H:%M:%S') $*" >&2; }
log_warning() { echo -e "${YELLOW}[WARN]${NC} $(date '+%H:%M:%S') $*" >&2; }
log_section() { echo -e "\n${CYAN}========== $* ==========${NC}\n" >&2; }
log_skip()    { echo -e "${YELLOW}[SKIP]${NC} $(date '+%H:%M:%S') $*" >&2; }
log_debug()   {
    if [[ "${DEBUG:-0}" == "1" ]]; then
        # Redact sensitive patterns from debug output
        local msg="$*"
        msg=$(echo "$msg" | sed -E 's/"token":"[^"]*"/"token":"[REDACTED]"/g; s/"password":"[^"]*"/"password":"[REDACTED]"/g; s/"ssh_password":"[^"]*"/"ssh_password":"[REDACTED]"/g; s/Bearer [A-Za-z0-9._-]+/Bearer [REDACTED]/g')
        echo -e "[DEBUG] $(date '+%H:%M:%S') ${msg}" >&2
    fi
    return 0
}

sed_inplace() {
    local expr="$1" file="$2"
    if sed --version >/dev/null 2>&1; then
        sed -i "$expr" "$file"
    else
        sed -i '' "$expr" "$file"
    fi
}

normalize_test_arch() {
    case "${1:-}" in
        x86_64|amd64) echo "amd64" ;;
        aarch64|arm64) echo "arm64" ;;
        *) echo "" ;;
    esac
}

current_test_arch() {
    local fallback="${1:-amd64}"
    local arch=""

    if [[ -n "${WORKER_ARCH:-}" ]]; then
        arch=$(normalize_test_arch "$WORKER_ARCH")
        [[ -n "$arch" ]] && { echo "$arch"; return 0; }
    fi
    if [[ -n "${PROVIDER_ID:-}" && -n "${ADMIN_TOKEN:-}" && -n "${SERVER_URL:-}" ]]; then
        local provider_resp
        provider_resp=$(curl -s --max-time 15 \
            -H "Authorization: Bearer ${ADMIN_TOKEN}" \
            "${SERVER_URL}/api/v1/admin/providers/${PROVIDER_ID}/status" 2>/dev/null || true)
        arch=$(printf '%s' "$provider_resp" | jq -r '.data.architecture // empty' 2>/dev/null || true)
        arch=$(normalize_test_arch "$arch")
        [[ -n "$arch" ]] && { echo "$arch"; return 0; }
    fi

    if [[ -n "${WORKER_IP:-}" ]]; then
        if ! declare -f platform_ssh_exec >/dev/null 2>&1; then
            local _common_dir
            _common_dir="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
            # shellcheck source=action_tests/common/platform_interface.sh
            source "${_common_dir}/platform_interface.sh" 2>/dev/null || true
        fi
        if declare -f platform_init >/dev/null 2>&1 && [[ -n "${WORKER_PLATFORM:-}" ]]; then
            platform_init "${WORKER_PLATFORM}" >/dev/null 2>&1 || true
            ACTIVE_INSTANCE_IP="${WORKER_IP}"
        fi
        if declare -f platform_ssh_exec >/dev/null 2>&1; then
            local raw
            raw=$(platform_ssh_exec "$WORKER_IP" "uname -m 2>/dev/null || echo unknown" 30 2>/dev/null | tr -d '\r' | tail -1 || true)
            arch=$(normalize_test_arch "$raw")
            [[ -n "$arch" ]] && { echo "$arch"; return 0; }
        fi
    fi

    if [[ -n "${TARGET_ARCH:-}" ]]; then
        arch=$(normalize_test_arch "$TARGET_ARCH")
        [[ -n "$arch" ]] && { echo "$arch"; return 0; }
    fi

    arch=$(normalize_test_arch "$(uname -m 2>/dev/null || true)")
    [[ -n "$arch" ]] && { echo "$arch"; return 0; }
    echo "$fallback"
}

# -- Safe jq wrapper: validates JSON before parsing to prevent "parse error" crashes --
# Usage: safe_jq "$body" ".data.token // empty" [default_value]
# Legacy callers may pass "-r .field"; leading jq flags are stripped for compatibility.
# Returns the jq result on success, or default_value (or empty string) on parse failure.
safe_jq() {
    local input="$1" expr="$2" default="${3:-}"
    local jq_filter="$expr"
    # Empty input: return default immediately
    if [[ -z "$input" ]]; then
        echo "$default"
        return 1
    fi
    # Normalize old call sites that included jq output flags in the expression.
    while [[ "$jq_filter" =~ ^-[A-Za-z]+[[:space:]]+(.+)$ ]]; do
        jq_filter="${BASH_REMATCH[1]}"
    done
    # Validate that input is parseable JSON before passing to jq
    if ! printf '%s' "$input" | jq empty 2>/dev/null; then
        # Input is not valid JSON - could be HTML error page, binary, etc.
        log_debug "safe_jq: input is not valid JSON (first 100 chars): ${input:0:100}"
        echo "$default"
        return 1
    fi
    # Safe to parse now
    local result
    result=$(printf '%s' "$input" | jq -r "$jq_filter" 2>/dev/null) || { echo "$default"; return 1; }
    echo "$result"
    return 0
}

# Resolve the preferred Debian VM image from a system-images API response.
# Invalid or incomplete responses return non-zero so callers can keep their fallback image.
resolve_vm_system_image() {
    local input="$1" provider_type="$2" architecture="$3"
    # shellcheck disable=SC2016 # jq variables are supplied with --arg below.
    local filter='[.data.list[]? | select(.osType=="debian" and .providerType==$pt and .instanceType=="vm" and .status=="active" and (.architecture==$arch or $arch==""))]
        | sort_by(
            if (.name | test("^ci-debian-12-" + $pt + "-vm$")) then 0
            elif ((.osVersion // .version // "") == "12") then 1
            elif (.name | test("debian-12|debian12|bookworm")) then 2
            elif ((.osVersion // .version // "") == "13") then 3
            else 9 end,
            (.id // 999999)
          )
        | .[0].name // empty'
    local result

    [[ -n "$input" ]] || return 1
    printf '%s' "$input" | jq empty 2>/dev/null || return 1
    result=$(printf '%s' "$input" | jq -r --arg pt "$provider_type" --arg arch "$architecture" "$filter" 2>/dev/null) || return 1
    [[ -n "$result" && "$result" != "null" ]] || return 1
    printf '%s\n' "$result"
}

# -- Sanitize response body for jq: strip non-JSON prefix (e.g., HTTP headers, warnings) --
# Some APIs may prepend warnings or have mixed output; this extracts the JSON portion
sanitize_json_body() {
    local body="$1"
    if printf '%s' "$body" | jq empty 2>/dev/null; then
        printf '%s\n' "$body"
        return 0
    fi
    # Try to find the first '{' or '[' and extract from there
    local json_start
    json_start=$(printf '%s' "$body" | grep -abo -m1 '[{\[]' | cut -d: -f1)
    if [[ -n "$json_start" ]]; then
        printf '%s' "$body" | tail -c +$((json_start + 1))
    else
        echo "$body"
    fi
}

normalize_json_body() {
    local body="$1" sanitized candidate
    if [[ -z "$body" ]]; then
        return 1
    fi
    if printf '%s' "$body" | jq -c . 2>/dev/null; then
        return 0
    fi
    sanitized=$(sanitize_json_body "$body")
    if printf '%s' "$sanitized" | jq -c . 2>/dev/null; then
        return 0
    fi
    candidate=$(printf '%s\n' "$body" | awk '/^[[:space:]]*[{[]/ {line=$0} END {print line}')
    if [[ -n "$candidate" ]] && printf '%s' "$candidate" | jq -c . 2>/dev/null; then
        return 0
    fi
    return 1
}

log_failure_response() {
    local name="$1" body="$2" error_logs="${3:-}"
    body=$(redact_sensitive_text "$body")
    error_logs=$(redact_sensitive_text "$error_logs")
    log_error "${name} - actual response body follows:"
    printf '%s\n' "$body" >&2
    if [[ -n "$error_logs" ]]; then
        log_error "${name} - service logs captured for this failure:"
        printf '%s\n' "$error_logs" >&2
    fi
}

ensure_worker_ssh_reachable() {
    local max="${1:-120}" label="${2:-worker}"
    [[ -z "${WORKER_IP:-}" ]] && {
        log_debug "Worker SSH precheck skipped: WORKER_IP is empty"
        return 0
    }

    if ! declare -f platform_init >/dev/null 2>&1; then
        local _common_dir
        _common_dir="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
        # shellcheck source=action_tests/common/platform_interface.sh
        source "${_common_dir}/platform_interface.sh"
    fi

    if [[ -n "${WORKER_PLATFORM:-}" ]]; then
        platform_init "${WORKER_PLATFORM}" >/dev/null 2>&1 || {
            log_warning "Worker SSH precheck could not initialize platform '${WORKER_PLATFORM}'"
        }
        ACTIVE_INSTANCE_IP="${WORKER_IP}"
    fi
    # run_module.sh is a new process. The parent's platform password is not
    # inherited as a shell variable, while the worker result is exported.
    # Restore it before the provider-specific wait_for_ssh implementation.
    if [[ -n "${WORKER_PASSWORD:-${NODE_PASSWORD:-}}" ]]; then
        PLATFORM_SSH_PASSWORD="${WORKER_PASSWORD:-${NODE_PASSWORD:-}}"
    fi

    log_info "Checking real SSH reachability for ${label} before provider operation..."
    if wait_for_ssh "${WORKER_IP}" "${max}" >/dev/null 2>&1; then
        log_success "Worker SSH reachable for ${label}"
        return 0
    fi

    log_error "Worker SSH unreachable for ${label}; treating as transient infrastructure failure"
    return 75
}

is_infrastructure_failure_detail() {
    local detail="$1"
    if is_vm_runtime_infrastructure_failure_detail "$detail"; then
        return 0
    fi
    # Provider capacity conflicts are infrastructure skips only when the
    # response explicitly identifies exhausted disk/resources.  Keep generic
    # 409 validation and duplicate conflicts as product failures.
    if printf '%s' "$detail" | grep -Eiq \
        'Provider[^[:space:]]{0,40}资源[^[:space:]]{0,20}不足|磁盘资源不足|磁盘[^[:space:]]{0,20}(不足|不够).*(需要|可用)|provider.{0,40}(resource|capacity|disk|quota).{0,40}(insufficient|exhausted|unavailable|not[[:space:]]+enough|shortage)|insufficient[[:space:]_-]*(disk[[:space:]_-]*)?(resource|space)|not[[:space:]]+enough[[:space:]]+(disk[[:space:]]*)?(resource|space)'; then
        return 0
    fi
    printf '%s' "$detail" | grep -Eiq \
        'dial tcp [^ ]+:22: i/o timeout|dial tcp [^ ]+:22: connect: connection refused|failed to connect to SSH server|no route to host|network is unreachable|connection reset by peer|temporary failure in name resolution|temporary failure resolving|could not resolve host|curl: \(6\)|(can.t|cannot) lock file .*((pve-config-[0-9]+\.lock)|(qemu-server/lock-[0-9]+\.conf)).*(timeout|timed out)|远程下载.*(status [0-9]+|lookup|temporary failure|resolving|temp script execution failed|all download methods failed)|remote download.*(status [0-9]+|lookup|temporary failure|resolving|temp script execution failed|all download methods failed)|下载.*镜像失败: 远程下载|download failed - all mirrors unreachable|all mirrors unreachable|lookup .* on \[::1\]:53|lookup (images\.lxd\.canonical\.com|images\.linuxcontainers\.org|github\.com|raw\.githubusercontent\.com)|read udp .*:53: read: connection refused|no matches for kind "DataVolume".*ensure CRDs are installed first|datavolumes\.cdi\.kubevirt\.io.*not found|SSH.*(连接|connect).*(失败|failed|超时|timeout|拒绝|refused)|(远程|Provider|provider|节点|Worker|worker).*连接.*(失败|failed|超时|timeout|拒绝|refused)|agent.*(offline|unreachable|未连接)|provider.*(unreachable|offline)'
}

is_http_infrastructure_response() {
    local http_code="$1" body="$2" api_code json_body
    [[ "$http_code" =~ ^[45][0-9][0-9]$ ]] || return 1
    case "$http_code" in 401|403|404) return 1 ;; esac
    if json_body=$(printf '%s' "$body" | jq -e -s \
        'select(length == 1 and (.[0] | type) == "object")' 2>/dev/null); then
        api_code=$(jq -r '.[0].code // empty' <<< "$json_body" 2>/dev/null) || return 1
        [[ "$api_code" =~ ^[45][0-9][0-9]$ ]] || return 1
        case "$api_code" in 401|403|404) return 1 ;; esac
    else
        # Plain text is accepted only when it is an unambiguous remote
        # infrastructure diagnostic. A response containing JSON delimiters but
        # failing to parse is a malformed API response and must fail closed.
        case "$body" in *'{'*|*'}'*) return 1 ;; esac
    fi
    is_infrastructure_failure_detail "$body"
}

is_vm_runtime_infrastructure_failure_detail() {
    local detail="$1" environment="${2:-${ENV_TYPE:-}}"
    case "$environment" in
        lxd|incus) ;;
        *) return 1 ;;
    esac
    [[ "$detail" == *"虚拟机Agent启动超时，无法继续配置:"* &&
       "$detail" == *"等待实例可执行命令超时 (1800秒)"* ]]
}

mark_vm_runtime_infrastructure_unavailable() {
    VM_RUNTIME_INFRA_UNAVAILABLE_REASON="${1:-VM runtime prerequisite unavailable}"
    export VM_RUNTIME_INFRA_UNAVAILABLE_REASON
    log_warning "Disabling remaining VM tests for ${ENV_TYPE:-unknown}: ${VM_RUNTIME_INFRA_UNAVAILABLE_REASON}"
}

redact_sensitive_text() {
    local input="$1"
    if [[ -z "$input" ]]; then
        return 0
    fi

    if printf '%s' "$input" | jq empty 2>/dev/null; then
        local json_redacted
        if json_redacted=$(printf '%s' "$input" | jq -c 2>/dev/null '
            walk(
                if type == "object" then
                    with_entries(
                        if (.key | test("(^|[_-])(password|passwd|token|secret|private[_-]?key|signing[_-]?key)($|[_-])|^(sshKey|agentSecret|accessToken|refreshToken|clientSecret|initialPassword|rootPassword|defaultPassword|newPassword|currentPassword)$"; "i"))
                        then .value = "[REDACTED]"
                        else .
                        end
                    )
                else .
                end
            )'); then
            printf '%s' "$json_redacted"
            return 0
        fi
    fi

    printf '%s' "$input" | sed -E \
        -e 's/"([A-Za-z0-9_-]*(password|passwd|token|secret|private[_-]?key|signing[_-]?key)[A-Za-z0-9_-]*)"[[:space:]]*:[[:space:]]*"[^"]*"/"\1":"[REDACTED]"/g' \
        -e 's/Bearer [A-Za-z0-9._~+\/-]+/Bearer [REDACTED]/g'
}

redact_request_payload() {
    redact_sensitive_text "$1"
}

# Successful response bodies are returned unchanged to command substitutions,
# while direct test calls stay quiet unless verbose output is explicitly enabled.
# This keeps response parsing intact without exposing session tokens in CI logs.
emit_test_response() {
    local body="$1"
    if (( BASH_SUBSHELL > 0 )); then
        printf '%s\n' "$body"
    elif [[ "${ACTION_TEST_VERBOSE_RESPONSES:-0}" == "1" ]]; then
        redact_sensitive_text "$body"
        printf '\n'
    fi
}

json_string() {
    jq -cn --arg value "$1" '$value'
}

preflight_require_commands() {
    local missing=()
    local cmd
    for cmd in "$@"; do
        if ! command -v "$cmd" >/dev/null 2>&1; then
            missing+=("$cmd")
        fi
    done
    if [[ ${#missing[@]} -gt 0 ]]; then
        log_error "Missing required command(s): ${missing[*]}"
        return 1
    fi
    log_success "Required commands available: $*"
    return 0
}

preflight_check_runner_resources() {
    # Allow skipping resource checks in constrained environments (e.g., Docker CI runners)
    if [[ "${SKIP_RESOURCE_CHECK:-false}" == "true" ]]; then
        log_info "Resource check skipped (SKIP_RESOURCE_CHECK=true)"
        return 0
    fi

    local min_disk_gb="${1:-20}" min_memory_mb="${2:-4096}" path="${3:-.}"
    local disk_gb="0" memory_mb="0"

    disk_gb=$(df -Pk "$path" 2>/dev/null | awk 'NR==2 {print int($4/1024/1024)}')
    if [[ -z "$disk_gb" || "$disk_gb" -lt "$min_disk_gb" ]]; then
        log_error "Insufficient disk space: available=${disk_gb:-unknown}GB required>=${min_disk_gb}GB path=${path}"
        return 1
    fi

    if [[ -r /proc/meminfo ]]; then
        memory_mb=$(awk '/MemTotal:/ {print int($2/1024)}' /proc/meminfo)
    elif command -v sysctl >/dev/null 2>&1; then
        memory_mb=$(sysctl -n hw.memsize 2>/dev/null | awk '{print int($1/1024/1024)}')
    fi
    if [[ -z "$memory_mb" || "$memory_mb" -lt "$min_memory_mb" ]]; then
        log_error "Insufficient memory: total=${memory_mb:-unknown}MB required>=${min_memory_mb}MB"
        return 1
    fi

    log_success "Runner resources OK: disk=${disk_gb}GB memory=${memory_mb}MB"
    return 0
}

preflight_check_port_available() {
    local port="$1"
    if command -v lsof >/dev/null 2>&1; then
        if lsof -nP -iTCP:"$port" -sTCP:LISTEN -t >/dev/null 2>&1; then
            log_error "Port ${port} is already in use"
            return 1
        fi
    elif command -v ss >/dev/null 2>&1; then
        if ss -ltn "( sport = :${port} )" 2>/dev/null | awk 'NR>1 {found=1} END {exit found ? 0 : 1}'; then
            log_error "Port ${port} is already in use"
            return 1
        fi
    fi
    log_success "Port ${port} is available"
    return 0
}

wait_for_mysql_ready() {
    local timeout="${1:-60}" interval="${2:-5}" elapsed=0
    local db_password="${DB_PASSWORD:-${MYSQL_ROOT_PASSWORD:-}}"
    local client=""
    if command -v mysql >/dev/null 2>&1; then
        client="mysql"
    elif command -v mariadb >/dev/null 2>&1; then
        client="mariadb"
    fi
    if [[ -z "$client" ]]; then
        log_error "Neither mysql nor mariadb client is installed"
        return 1
    fi
    log_info "Waiting for authenticated MySQL/MariaDB TCP readiness..."
    while [[ $elapsed -lt $timeout ]]; do
        # mysqladmin ping may return success for a live server even when the
        # supplied password is wrong.  The harness must prove the same
        # authenticated query path the application uses; MYSQL_PWD keeps
        # credentials out of the process argument list and supports all
        # punctuation in test passwords.
        if MYSQL_PWD="$db_password" "$client" --protocol=tcp -h 127.0.0.1 \
            --connect-timeout=5 -u root -e "SELECT 1;" >/dev/null 2>&1; then
            log_success "MySQL/MariaDB ready after ${elapsed}s"
            return 0
        fi
        sleep "$interval"
        elapsed=$((elapsed + interval))
    done
    log_error "MySQL not ready after ${timeout}s"
    return 1
}

# -- Counters --
TOTAL_TESTS=0; PASSED_TESTS=0; FAILED_TESTS=0; SKIPPED_TESTS=0
declare -A CHAIN_BROKEN
REPORT_FILE=""
RESULTS_FILE="${RESULTS_FILE:-}"
TEST_START_TS=""
REPORT_FINALIZED=false
MASTER_NODE_ID=""
MASTER_NODE_IP=""

# -- Global variables (shared across modules) --
SERVER_URL=""
ADMIN_TOKEN=""
ADMIN_USER="${ADMIN_USER:-admin}"
ADMIN_PASS="${ADMIN_PASS:-Admin123!@#}"
NORMAL_ADMIN_TOKEN=""
NORMAL_ADMIN_USER="test_admin"
NORMAL_ADMIN_PASS="TestAdmin123!@#"
USER_TOKEN=""
TEST_USER="test_user_ci"
TEST_USER_PASS="${CI_TEST_USER_PASSWORD:-TestUser123!@#}"
TEST_USER2="test_user_ci_2"
TEST_USER2_PASS="TestUser2_123!@#"
USER_TOKEN2=""
PROVIDER_ID=""
ENV_TYPE="${ENV_TYPE:-docker}"
INSTANCE_TYPES="${INSTANCE_TYPES:-both}"
NODE_IP="${NODE_IP:-}"
NODE_PASSWORD="${NODE_PASSWORD:-}"
WORKER_IP="${WORKER_IP:-}"
WORKER_PASSWORD="${WORKER_PASSWORD:-}"
WORKER_ID="${WORKER_ID:-}"
TEST_INSTANCE_ID="${TEST_INSTANCE_ID:-}"
EXECUTION_RULE="${EXECUTION_RULE:-auto}"
# Image filter: comma-separated OS names to test (default: alpine,debian; "all" = test everything)
TEST_IMAGES="${TEST_IMAGES:-alpine,debian}"
# Module 29 samples the newest stable image from each requested OS/type pair by
# default. Set this to 0 for an exhaustive image matrix.
PROVIDER_IMAGE_MAX_PER_FAMILY_TYPE="${PROVIDER_IMAGE_MAX_PER_FAMILY_TYPE:-1}"
PROVIDER_IMAGE_TASK_MAX_WAIT="${PROVIDER_IMAGE_TASK_MAX_WAIT:-2400}"
PROVIDER_IMAGE_STATUS_MAX_WAIT="${PROVIDER_IMAGE_STATUS_MAX_WAIT:-600}"
# Path to the server directory; set by deploy_master_local() in node_manager.sh
MASTER_SERVER_DIR="${MASTER_SERVER_DIR:-}"
# Instance and provider configuration tasks can legitimately wait in queue or
# run for a long time on freshly prepared virtualization nodes.
INSTANCE_TASK_MAX_WAIT="${INSTANCE_TASK_MAX_WAIT:-7200}"
INSTANCE_STATUS_MAX_WAIT="${INSTANCE_STATUS_MAX_WAIT:-1800}"
CONFIG_TASK_MAX_WAIT="${CONFIG_TASK_MAX_WAIT:-3600}"
INSTANCE_HEALTH_SETTLE_SECONDS="${INSTANCE_HEALTH_SETTLE_SECONDS:-30}"
INSTANCE_OPERATION_SETTLE_SECONDS="${INSTANCE_OPERATION_SETTLE_SECONDS:-3}"
ACTION_TEST_API_TIMEOUT="${ACTION_TEST_API_TIMEOUT:-180}"
VM_RUNTIME_INFRA_UNAVAILABLE_REASON="${VM_RUNTIME_INFRA_UNAVAILABLE_REASON:-}"

# Controller mappings require the reverse WebSocket, not merely a running
# standalone HTTP monitoring daemon. Always probe the current connection.
ACTION_TEST_AGENT_READY_REASON="${ACTION_TEST_AGENT_READY_REASON:-}"

# -- JSON result collector for HTML report --
declare -a TEST_RESULTS_JSON=()

# -- API test function --
# Args: test_name method url expected_code [data] [group] [token_override]
test_api() {
    local name="$1" method="$2" url="$3" expected="$4"
    local data="${5:-}" group="${6:-default}" token="${7-$ADMIN_TOKEN}"
    local test_start; test_start=$(_ts)
    TOTAL_TESTS=$((TOTAL_TESTS + 1))
    if [[ -n "${CHAIN_BROKEN[$group]:-}" ]]; then
        SKIPPED_TESTS=$((SKIPPED_TESTS + 1))
        log_skip "${name} (chain broken: ${CHAIN_BROKEN[$group]})"
        report_add_skip "$name" "$method" "$url" "${CHAIN_BROKEN[$group]}"
        _record_result "$name" "$method" "$url" "SKIP" "" "" "${CHAIN_BROKEN[$group]}" "$group"
        return 1
    fi
    local request_timeout="${ACTION_TEST_API_TIMEOUT:-180}"
    if [[ ! "$request_timeout" =~ ^[0-9]+$ || "$request_timeout" -lt 1 || "$request_timeout" -gt 3600 ]]; then
        request_timeout=180
    fi
    local args=(-s -w "\n%{http_code}" --max-time "$request_timeout"
        -H "Content-Type: application/json" -X "${method}")
    [[ -n "$token" ]] && args+=(-H "Authorization: Bearer ${token}")
    [[ -n "$data" ]] && args+=(-d "$data")
    local resp transport_status=0
    resp=$(curl "${args[@]}" "${SERVER_URL}${url}" 2>&1) || transport_status=$?
    local code; code=$(echo "$resp" | tail -1)
    local body; body=$(echo "$resp" | sed '$d')
    sleep 0.3
    # Support pipe-separated expected codes (e.g. "200|201").  The special
    # `infra` token is deliberately narrower than accepting arbitrary 4xx/5xx:
    # it only permits a non-2xx response when the response body matches a
    # known remote/infrastructure failure.  Such a result is recorded as SKIP,
    # never PASS, so a validation or product error cannot hide in a tolerant
    # integration matrix.
    local match=false
    local infra_match=false
    IFS='|' read -ra exp_codes <<< "$expected"
    for ec in "${exp_codes[@]}"; do
        if [[ "$transport_status" == 0 && "$code" == "$ec" ]]; then
            match=true
            break
        fi
        if [[ "$transport_status" == 0 && "$ec" == "infra" ]] && is_http_infrastructure_response "$code" "$body"; then
            match=true
            infra_match=true
            break
        fi
    done
    if [[ "$match" == "false" ]]; then
        [[ "$transport_status" == 0 ]] || code="transport-${transport_status} (HTTP ${code})"
        FAILED_TESTS=$((FAILED_TESTS + 1))
        log_error "${name} - expected HTTP ${expected}, got HTTP ${code}"
        # Capture service logs on failure (timestamp-based)
        local error_logs=""
        error_logs=$(capture_service_logs "$test_start" 2>/dev/null) || true
        log_failure_response "$name" "$body" "$error_logs"
        report_add_fail "$name" "$method" "$url" "$data" "$expected" "$code" "$body"
        _record_result "$name" "$method" "$url" "FAIL" "$expected" "$code" "$body" "$group" "$error_logs" "$data"
        return 1
    fi
    if [[ "$infra_match" == "true" ]]; then
        SKIPPED_TESTS=$((SKIPPED_TESTS + 1))
        log_skip "${name} (infrastructure: HTTP ${code})"
        report_add_skip "$name" "$method" "$url" "remote/infrastructure failure: HTTP ${code}"
        _record_result "$name" "$method" "$url" "SKIP" "$expected" "$code" "remote/infrastructure failure" "$group"
        emit_test_response "$body"
        return 0
    fi
    PASSED_TESTS=$((PASSED_TESTS + 1))
    log_success "${name}"
    report_add_pass "$name" "$method" "$url"
    _record_result "$name" "$method" "$url" "PASS" "$expected" "$code" "" "$group"
    emit_test_response "$body"
    return 0
}

# Retry wrapper
test_api_retry() {
    local name="$1" method="$2" url="$3" expected="$4" data="${5:-}" retries="${6:-3}" interval="${7:-5}" group="${8:-default}" token="${9-$ADMIN_TOKEN}"
    # A timed-out mutation may already have reached the server. Submit it
    # once; its task/status endpoint owns subsequent progress checks.
    case "$method" in
        GET|HEAD) ;;
        *) test_api "$name" "$method" "$url" "$expected" "$data" "$group" "$token"; return $? ;;
    esac
    if [[ ! "$retries" =~ ^[1-9][0-9]?$ || ! "$interval" =~ ^[0-9]{1,3}$ ]]; then
        record_fail_result "$name retry settings" "HARNESS" "$url" "positive retry count and bounded interval" "invalid" "Invalid retries/interval" "$group"
        return 1
    fi
    (( retries > 3 )) && retries=3
    (( interval > 120 )) && interval=120
    local i=0
    while [[ $i -lt $retries ]]; do
        i=$((i + 1))
        [[ $i -gt 1 ]] && { log_info "Retry ${name} (${i}/${retries})..."; sleep "$interval"; }
        local st=$TOTAL_TESTS sp=$PASSED_TESTS sf=$FAILED_TESTS ss=$SKIPPED_TESTS
        # Save RESULTS_FILE byte offset so we can undo the intermediate FAIL record on non-final retries
        local _results_before=0
        local _results_len=${#TEST_RESULTS_JSON[@]}
        if [[ -n "${RESULTS_FILE:-}" && -f "$RESULTS_FILE" ]]; then
            _results_before=$(wc -c < "$RESULTS_FILE" 2>/dev/null | tr -d '[:space:]') || return 1
        fi
        local _body_file
        _body_file=$(mktemp)
        if test_api "$name" "$method" "$url" "$expected" "$data" "$group" "$token" > "$_body_file"; then
            cat "$_body_file"
            rm -f "$_body_file"
            return 0
        fi
        rm -f "$_body_file"
        if [[ $i -lt $retries ]]; then
            # Undo the FAIL record written to RESULTS_FILE so it is not counted as a permanent failure
            if [[ -n "${RESULTS_FILE:-}" && -f "$RESULTS_FILE" && $_results_before -ge 0 ]]; then
                if (( _results_before == 0 )); then
                    : > "$RESULTS_FILE"
                else
                    local retry_file
                    retry_file=$(mktemp "${RESULTS_FILE}.retry.XXXXXX") || return 1
                    if ! head -c "$_results_before" "$RESULTS_FILE" > "$retry_file" || ! mv "$retry_file" "$RESULTS_FILE"; then
                        rm -f "$retry_file"
                        log_error "Cannot restore result history before retrying ${name}"
                        return 1
                    fi
                fi
            fi
            while [[ ${#TEST_RESULTS_JSON[@]} -gt $_results_len ]]; do
                local _last_idx=$((${#TEST_RESULTS_JSON[@]} - 1))
                unset "TEST_RESULTS_JSON[$_last_idx]"
            done
            TOTAL_TESTS=$st; PASSED_TESTS=$sp; FAILED_TESTS=$sf; SKIPPED_TESTS=$ss
        fi
    done
    return 1
}

# Without auth token
test_api_noauth() {
    local name="$1" method="$2" url="$3" expected="$4" data="${5:-}" group="${6:-default}"
    test_api "$name" "$method" "$url" "$expected" "$data" "$group" ""
}

test_api_json_value() {
    local name="$1" method="$2" url="$3" expected_http="$4" jq_expr="$5" expected_value="$6"
    local data="${7:-}" group="${8:-default}" token="${9-$ADMIN_TOKEN}"
    local test_start; test_start=$(_ts)
    TOTAL_TESTS=$((TOTAL_TESTS + 1))

    if [[ -n "${CHAIN_BROKEN[$group]:-}" ]]; then
        SKIPPED_TESTS=$((SKIPPED_TESTS + 1))
        log_skip "${name} (chain broken: ${CHAIN_BROKEN[$group]})"
        report_add_skip "$name" "$method" "$url" "${CHAIN_BROKEN[$group]}"
        _record_result "$name" "$method" "$url" "SKIP" "" "" "${CHAIN_BROKEN[$group]}" "$group"
        return 1
    fi

    local request_timeout="${ACTION_TEST_API_TIMEOUT:-120}"
    if [[ ! "$request_timeout" =~ ^[0-9]+$ || "$request_timeout" -lt 1 || "$request_timeout" -gt 3600 ]]; then
        request_timeout=120
    fi
    local args=(-s -w "\n%{http_code}" --max-time "$request_timeout" -H "Content-Type: application/json" -X "${method}")
    [[ -n "$token" ]] && args+=(-H "Authorization: Bearer ${token}")
    [[ -n "$data" ]] && args+=(-d "$data")

    local resp transport_status=0
    resp=$(curl "${args[@]}" "${SERVER_URL}${url}" 2>&1) || transport_status=$?
    local code; code=$(echo "$resp" | tail -1)
    local body; body=$(echo "$resp" | sed '$d')
    sleep 0.3

    local http_match=false
    IFS='|' read -ra exp_codes <<< "$expected_http"
    for ec in "${exp_codes[@]}"; do
        [[ "$transport_status" == 0 && "$code" == "$ec" ]] && { http_match=true; break; }
    done

    if [[ "$http_match" == "false" ]]; then
        [[ "$transport_status" == 0 ]] || code="transport-${transport_status} (HTTP ${code})"
        FAILED_TESTS=$((FAILED_TESTS + 1))
        log_error "${name} - expected HTTP ${expected_http}, got HTTP ${code}"
        local error_logs=""
        error_logs=$(capture_service_logs "$test_start" 2>/dev/null) || true
        log_failure_response "$name" "$body" "$error_logs"
        report_add_fail "$name" "$method" "$url" "$data" "$expected_http" "$code" "$body"
        _record_result "$name" "$method" "$url" "FAIL" "$expected_http" "$code" "$body" "$group" "$error_logs" "$data"
        return 1
    fi

    local actual_value="__JQ_EVAL_ERROR__"
    local sanitized; sanitized=$(sanitize_json_body "$body")
    if actual_value=$(safe_jq "$sanitized" "$jq_expr" "__JQ_PARSE_ERROR__"); then
        :
    elif [[ "$actual_value" == "__JQ_PARSE_ERROR__" ]]; then
        log_warning "${name} - response body is not valid JSON, jq evaluation skipped"
    fi

    if [[ "$actual_value" != "$expected_value" ]]; then
        FAILED_TESTS=$((FAILED_TESTS + 1))
        log_error "${name} - expected jq(${jq_expr})=${expected_value}, got ${actual_value}"
        local error_logs=""
        local expected_detail="HTTP ${expected_http}, jq(${jq_expr})=${expected_value}"
        local actual_detail="HTTP ${code}, jq(${jq_expr})=${actual_value}"
        error_logs=$(capture_service_logs "$test_start" 2>/dev/null) || true
        log_failure_response "$name" "$body" "$error_logs"
        report_add_fail "$name" "$method" "$url" "$data" "$expected_detail" "$actual_detail" "$body"
        _record_result "$name" "$method" "$url" "FAIL" "$expected_detail" "$actual_detail" "$body" "$group" "$error_logs" "$data"
        return 1
    fi

    PASSED_TESTS=$((PASSED_TESTS + 1))
    log_success "${name}"
    report_add_pass "$name" "$method" "$url"
    _record_result "$name" "$method" "$url" "PASS" "HTTP ${expected_http}, jq(${jq_expr})=${expected_value}" "HTTP ${code}, jq(${jq_expr})=${actual_value}" "" "$group"
    emit_test_response "$body"
    return 0
}

test_api_json_value_noauth() {
    local name="$1" method="$2" url="$3" expected_http="$4" jq_expr="$5" expected_value="$6"
    local data="${7:-}" group="${8:-default}"
    test_api_json_value "$name" "$method" "$url" "$expected_http" "$jq_expr" "$expected_value" "$data" "$group" ""
}

run_captcha_disabled_contract_checks() {
    local section_title="${1:-Global Guard: Captcha Disabled Contract}"
    local group="${2:-captcha-contract}"
    local failed=0

    report_add_section "$section_title"

    test_api_json_value_noauth \
        "Public register-config exposes captchaEnabled=false" \
        "GET" "/api/v1/public/register-config" "200" '.data.captchaEnabled' "false" "" "$group" >/dev/null || failed=1

    if [[ -n "${ADMIN_TOKEN:-}" ]]; then
        test_api_json_value \
            "Admin config keeps captcha.enabled=false" \
            "GET" "/api/v1/admin/config" "200" '.data.captcha.enabled' "false" "" "$group" "$ADMIN_TOKEN" >/dev/null || failed=1
    fi

    test_api_noauth \
        "Admin login works without captcha by default" \
        "POST" "/api/v1/auth/login" "200" \
        "{\"username\":\"${ADMIN_USER}\",\"password\":\"${ADMIN_PASS}\"}" "$group" >/dev/null || failed=1

    test_api_noauth \
        "Forgot password does not require captcha by default" \
        "POST" "/api/v1/auth/forgot-password" "200" \
        '{"email":"nonexistent-captcha-guard@ci.local"}' "$group" >/dev/null || failed=1

    return $failed
}

chain_break() { CHAIN_BROKEN[$1]="$2"; log_warning "Chain broken [${1}]: ${2}"; }

# -- Utility: should we test this instance type? --
should_test_type() {
    local itype="$1"
    case "$INSTANCE_TYPES" in
        both) return 0 ;;
        container) [[ "$itype" == "container" ]] && return 0 || return 1 ;;
        vm) [[ "$itype" == "vm" ]] && return 0 || return 1 ;;
    esac
    return 0
}

# -- Utility: should we test this image? --
# Returns 0 if the image name matches TEST_IMAGES filter, 1 otherwise
should_test_image() {
    local image_name="$1"
    [[ "$TEST_IMAGES" == "all" ]] && return 0
    local lower_name; lower_name=$(echo "$image_name" | tr '[:upper:]' '[:lower:]')
    IFS=',' read -ra allowed <<< "$TEST_IMAGES"
    for pattern in "${allowed[@]}"; do
        pattern=$(echo "$pattern" | tr '[:upper:]' '[:lower:]' | xargs)
        [[ "$lower_name" == *"$pattern"* ]] && return 0
    done
    return 1
}

# -- Platform capabilities map (hardcoded per spec) --
# Type ID   Platform              Instance Types
# docker    Docker                container
# lxd       LXD                   container, vm
# incus     Incus                 container, vm
# podman    Podman                container
# containerd Containerd (nerdctl)  container
# proxmoxve Proxmox VE            container, vm
# kubevirt  KubeVirt              container, vm
# qemu      QEMU                  container, vm
declare -A PLATFORM_SUPPORTS_VM=(
    [docker]=0 [lxd]=1 [incus]=1 [podman]=0 [containerd]=0 [proxmoxve]=1 [kubevirt]=1 [qemu]=1
)

env_supports_container() {
    case "$ENV_TYPE" in
        docker|lxd|incus|podman|containerd|proxmoxve|kubevirt|qemu) return 0 ;;
        *) return 1 ;;
    esac
}

env_supports_vm() {
    [[ -z "${VM_RUNTIME_INFRA_UNAVAILABLE_REASON:-}" ]] || return 1
    [[ "${PLATFORM_SUPPORTS_VM[${ENV_TYPE}]:-0}" -eq 1 ]]
}

# Validate and auto-correct instance types based on platform capabilities
validate_instance_types() {
    local platform="$1"
    local types="$2"
    local supports_vm="${PLATFORM_SUPPORTS_VM[$platform]:-0}"
    # Determine container support: platforms not in VM-only list support containers
    local supports_container=1
    case "$platform" in
        vmware|virtualbox|multipass|vagrant) supports_container=0 ;;
    esac
    case "$types" in
        both)
            if [[ "$supports_vm" -eq 0 ]]; then
                log_warning "Platform '${platform}' does not support VM; auto-correcting to 'container'"
                echo "container"
                return 0
            fi
            if [[ "$supports_container" -eq 0 ]]; then
                log_warning "Platform '${platform}' does not support containers; auto-correcting to 'vm'"
                echo "vm"
                return 0
            fi
            echo "both"
            ;;
        vm)
            if [[ "$supports_vm" -eq 0 ]]; then
                log_error "Platform '${platform}' does not support VM instance type"
                log_warning "Auto-correcting to 'container'"
                echo "container"
                return 0
            fi
            echo "vm"
            ;;
        container)
            if [[ "$supports_container" -eq 0 ]]; then
                log_error "Platform '${platform}' does not support container instance type"
                log_warning "Auto-correcting to 'vm'"
                echo "vm"
                return 0
            fi
            echo "container"
            ;;
        *)
            log_error "Unknown instance type: ${types}; defaulting to 'container'"
            echo "container"
            ;;
    esac
    return 0
}

# -- Wait functions --
wait_server_ready() {
    local url="$1" max="${2:-300}" interval="${3:-10}" elapsed=0
    log_info "Waiting for server: ${url}"
    while [[ $elapsed -lt $max ]]; do
        local r; r=$(curl -s -o /dev/null -w "%{http_code}" --max-time 10 "${url}/health" 2>/dev/null) || true
        # Accept both 200 (healthy) and 503 (service up but DB not initialized yet)
        if [[ "$r" == "200" || "$r" == "503" ]]; then
            log_success "Server is ready (HTTP ${r})"
            return 0
        fi
        [[ $((elapsed % 30)) -eq 0 ]] && log_debug "Server not ready yet (${elapsed}/${max}s, HTTP ${r:-no response})..."
        sleep "$interval"; elapsed=$((elapsed + interval))
    done
    log_error "Server readiness timeout (${max}s)"; return 1
}

wait_db_ready() {
    local url="$1" max="${2:-120}" interval="${3:-5}" elapsed=0
    log_info "Waiting for system initialization to complete..."
    while [[ $elapsed -lt $max ]]; do
        local r; r=$(curl -s --max-time 10 "${url}/api/v1/public/init/check" 2>/dev/null) || true
        local need_init; need_init=$(safe_jq "$r" '-r .data.needInit' 'unknown')
        local ready; ready=$(safe_jq "$r" '-r .data.ready' 'false')
        if [[ "$need_init" == "false" && "$ready" == "true" ]]; then
            log_success "System initialization and runtime services complete"
            return 0
        fi
        log_debug "Init not complete yet (needInit=${need_init}, ready=${ready}), waiting..."
        sleep "$interval"; elapsed=$((elapsed + interval))
    done
    log_error "System init wait timeout after ${max}s"
    return 1
}

wait_task_complete() {
    local url="$1" task_id="$2" token="$3" max="${4:-600}" interval="${5:-10}" elapsed=0
    log_info "Waiting for task ${task_id} (max ${max}s)..."
    local empty_count=0
    local last_known_status=""
    local last_response=""
    
    while [[ $elapsed -lt $max ]]; do
        local r; r=$(curl -s --max-time 10 -H "Authorization: Bearer ${token}" \
            "${url}/api/v1/admin/tasks/${task_id}" 2>/dev/null) || true
        [[ -n "$r" ]] && last_response="$r"
        local st; st=$(safe_jq "$r" '-r .data.status // empty' '')
        
        case "$st" in
            completed) 
                log_success "Task ${task_id} completed"
                echo "$r"
                return 0
                ;;
            failed|cancelled|timeout) 
                log_error "Task ${task_id}: ${st}"
                echo "$r"
                return 1
                ;;
            pending|running|processing|queued)
                # Task is still in progress
                log_debug "Task ${task_id} status: ${st}"
                last_known_status="$st"
                empty_count=0
                ;;
            "") 
                # Empty response - could be network error, API issue, or task cleaned up
                empty_count=$((empty_count + 1))
                
                # If we previously saw the task running and now it's gone, likely completed
                if [[ -n "$last_known_status" && $empty_count -ge 2 ]]; then
                    log_warning "Task ${task_id} disappeared after status=${last_known_status}; returning last known task response"
                    if [[ -n "$last_response" ]]; then
                        echo "$last_response"
                    else
                        jq -cn --arg id "$task_id" --arg status "unknown" --arg message "task disappeared after running" \
                            '{code:504,data:{id:$id,status:$status,errorMessage:$message},message:$message,msg:$message}'
                    fi
                    return 1
                fi
                
                # If we never saw the task and got multiple empty responses, it might not exist
                if [[ -z "$last_known_status" && $empty_count -ge 3 ]]; then
                    log_warning "Task ${task_id} never found after 3 attempts"
                    jq -cn --arg id "$task_id" --arg status "unknown" --arg message "task never found" \
                        '{code:404,data:{id:$id,status:$status,errorMessage:$message},message:$message,msg:$message}'
                    return 1
                fi
                
                log_debug "Task ${task_id} status empty (attempt ${empty_count})"
                ;;
            *)
                # Unknown status - log and continue
                log_debug "Task ${task_id} unknown status: ${st}"
                last_known_status="$st"
                empty_count=0
                ;;
        esac
        sleep "$interval"
        elapsed=$((elapsed + interval))
    done
    log_error "Task ${task_id} timeout after ${max}s"
    if [[ -n "$last_response" ]]; then
        echo "$last_response"
    else
        jq -cn --arg id "$task_id" --arg status "timeout" --arg message "task wait timed out with no task detail response" \
            '{code:504,data:{id:$id,status:$status,errorMessage:$message},message:$message,msg:$message}'
    fi
    return 1
}


# Ensure the reverse Agent is connected before opening a controller tunnel.
# For SSH providers monitoring/status.is_running only checks systemd. Deploying
# that standalone HTTP daemon cannot establish the reverse WebSocket needed by
# controller mappings. Only the Agent-mode response carries a live hub status.
ensure_action_test_agent_ready() {
    local provider_id="${1:-${PROVIDER_ID:-}}"
    local group="${2:-default}"
    local token="${3:-${ADMIN_TOKEN:-}}"
    local max_wait="${4:-${ACTION_TEST_AGENT_STATUS_MAX_WAIT:-240}}"
    local interval="${5:-5}"
    [[ "$max_wait" =~ ^[0-9]+$ && "$max_wait" -ge 5 ]] || max_wait=240
    [[ "$interval" =~ ^[0-9]+$ && "$interval" -ge 1 ]] || interval=5
    ACTION_TEST_AGENT_READY_REASON=""
    if [[ -z "$provider_id" ]]; then
        ACTION_TEST_AGENT_READY_REASON="provider id is empty"
        return 1
    fi
    local deadline=$((SECONDS + max_wait)) remaining pause request_timeout
    local status_resp status_code http_code status_shape is_running agent_status
    local status_url="/api/v1/admin/providers/${provider_id}/monitoring/status"
    while (( SECONDS < deadline )); do
        remaining=$((deadline - SECONDS))
        request_timeout=$remaining
        (( request_timeout > 20 )) && request_timeout=20
        status_resp=$(curl -s -w '\n%{http_code}' --max-time "$request_timeout" \
            -H "Authorization: Bearer ${token}" "${SERVER_URL}${status_url}" 2>/dev/null) || true
        http_code=$(printf '%s\n' "$status_resp" | tail -1)
        status_resp=$(printf '%s\n' "$status_resp" | sed '$d')
        status_code=$(safe_jq "$status_resp" '-r .code // empty' '')
        if [[ "$http_code" != "200" || "$status_code" != "200" ]]; then
            ACTION_TEST_AGENT_READY_REASON="Agent control status unavailable (HTTP ${http_code:-unknown})"
            if [[ "$http_code" == "000" ]] || is_infrastructure_failure_detail "$status_resp"; then
                return 1
            fi
            record_fail_result "Agent control status prerequisite" "GET" "$status_url" \
                "HTTP 200 with valid status" "${http_code:-unknown}" "$status_resp" "$group"
            return 1
        fi
        status_shape=$(safe_jq "$status_resp" '.data | type == "object" and (.is_running | type == "boolean") and ((has("status") | not) or .status == "online" or .status == "offline")' 'false') || true
        if [[ "$status_shape" != "true" ]]; then
            ACTION_TEST_AGENT_READY_REASON="Invalid Agent control status response"
            record_fail_result "Agent control status prerequisite" "GET" "$status_url" \
                "boolean is_running and optional online/offline status" "invalid response" "$status_resp" "$group"
            return 1
        fi
        is_running=$(safe_jq "$status_resp" '-r .data.is_running' 'false')
        agent_status=$(safe_jq "$status_resp" '-r .data.status // empty' '')
        if [[ "$is_running" == "true" && "$agent_status" == "online" ]]; then
            return 0
        fi
        if [[ -z "$agent_status" ]]; then
            ACTION_TEST_AGENT_READY_REASON="当前为SSH监控Agent，未建立控制端转发所需的反向WebSocket；systemd运行状态不代表控制连接在线"
            return 1
        fi
        # An Agent-mode provider can reconnect in the background. Keep polling
        # an offline status until the deadline instead of skipping immediately.
        remaining=$((deadline - SECONDS))
        (( remaining > 0 )) || break
        pause=$interval
        (( pause > remaining )) && pause=$remaining
        sleep "$pause"
    done
    ACTION_TEST_AGENT_READY_REASON="Agent反向WebSocket在${max_wait}s内未上线，跳过控制端转发测试"
    return 1
}



# Non-fatal task waiter for optional/high-variance integration checks.
# It mirrors wait_task_complete but reports terminal failures as WARN so provider
# or image-specific flakiness can be recorded as SKIP by the caller instead of
# polluting CI output with false FAIL lines.
wait_task_complete_nonfatal() {
    local url="$1" task_id="$2" token="$3" max="${4:-600}" interval="${5:-10}" elapsed=0
    log_info "Waiting for optional task ${task_id} (max ${max}s)..."
    local empty_count=0
    local last_known_status=""
    local last_response=""

    while [[ $elapsed -lt $max ]]; do
        local r; r=$(curl -s --max-time 10 -H "Authorization: Bearer ${token}" \
            "${url}/api/v1/admin/tasks/${task_id}" 2>/dev/null) || true
        [[ -n "$r" ]] && last_response="$r"
        local st; st=$(safe_jq "$r" '-r .data.status // empty' '')

        case "$st" in
            completed)
                log_success "Optional task ${task_id} completed"
                echo "$r"
                return 0
                ;;
            failed|cancelled|timeout)
                log_warning "Optional task ${task_id}: ${st}"
                echo "$r"
                return 1
                ;;
            pending|running|processing|queued)
                log_debug "Optional task ${task_id} status: ${st}"
                last_known_status="$st"
                empty_count=0
                ;;
            "")
                empty_count=$((empty_count + 1))
                if [[ -n "$last_known_status" && $empty_count -ge 2 ]]; then
                    log_warning "Optional task ${task_id} disappeared after status=${last_known_status}; returning last known task response"
                    if [[ -n "$last_response" ]]; then
                        echo "$last_response"
                    else
                        jq -cn --arg id "$task_id" --arg status "unknown" --arg message "optional task disappeared after running" \
                            '{code:504,data:{id:$id,status:$status,errorMessage:$message},message:$message,msg:$message}'
                    fi
                    return 1
                fi
                if [[ -z "$last_known_status" && $empty_count -ge 3 ]]; then
                    log_warning "Optional task ${task_id} never found after 3 attempts"
                    jq -cn --arg id "$task_id" --arg status "unknown" --arg message "optional task never found" \
                        '{code:404,data:{id:$id,status:$status,errorMessage:$message},message:$message,msg:$message}'
                    return 1
                fi
                log_debug "Optional task ${task_id} status empty (attempt ${empty_count})"
                ;;
            *)
                log_debug "Optional task ${task_id} unknown status: ${st}"
                last_known_status="$st"
                empty_count=0
                ;;
        esac
        sleep "$interval"
        elapsed=$((elapsed + interval))
    done
    log_warning "Optional task ${task_id} timeout after ${max}s"
    if [[ -n "$last_response" ]]; then
        echo "$last_response"
    else
        jq -cn --arg id "$task_id" --arg status "timeout" --arg message "optional task wait timed out with no task detail response" \
            '{code:504,data:{id:$id,status:$status,errorMessage:$message},message:$message,msg:$message}'
    fi
    return 1
}

wait_configuration_task_complete_nonfatal() {
    local task_id="$1" token="${2:-$ADMIN_TOKEN}" max="${3:-$CONFIG_TASK_MAX_WAIT}" interval="${4:-10}" elapsed=0
    log_info "Waiting for configuration task ${task_id} (max ${max}s)..."
    local empty_count=0
    local last_known_status=""
    local last_response=""

    while [[ $elapsed -lt $max ]]; do
        local r; r=$(curl -s --max-time 10 -H "Authorization: Bearer ${token}" \
            "${SERVER_URL}/api/v1/admin/configuration-tasks/${task_id}" 2>/dev/null) || true
        [[ -n "$r" ]] && last_response="$r"
        local st; st=$(safe_jq "$r" '.data.status // empty' '')

        case "$st" in
            completed)
                log_success "Configuration task ${task_id} completed"
                echo "$r"
                return 0
                ;;
            failed|cancelled|timeout)
                log_warning "Configuration task ${task_id}: ${st}"
                echo "$r"
                return 1
                ;;
            pending|running|processing|queued|cancelling)
                log_debug "Configuration task ${task_id} status: ${st}"
                last_known_status="$st"
                empty_count=0
                ;;
            "")
                empty_count=$((empty_count + 1))
                if [[ -n "$last_known_status" && $empty_count -ge 2 ]]; then
                    log_warning "Configuration task ${task_id} disappeared after status=${last_known_status}; returning last known response"
                    if [[ -n "$last_response" ]]; then
                        echo "$last_response"
                    else
                        jq -cn --arg id "$task_id" --arg status "unknown" --arg message "configuration task disappeared after running" \
                            '{code:504,data:{id:$id,status:$status,errorMessage:$message},message:$message,msg:$message}'
                    fi
                    return 1
                fi
                if [[ -z "$last_known_status" && $empty_count -ge 3 ]]; then
                    log_warning "Configuration task ${task_id} never found after 3 attempts"
                    jq -cn --arg id "$task_id" --arg status "unknown" --arg message "configuration task never found" \
                        '{code:404,data:{id:$id,status:$status,errorMessage:$message},message:$message,msg:$message}'
                    return 1
                fi
                log_debug "Configuration task ${task_id} status empty (attempt ${empty_count})"
                ;;
            *)
                log_debug "Configuration task ${task_id} unknown status: ${st}"
                last_known_status="$st"
                empty_count=0
                ;;
        esac
        sleep "$interval"
        elapsed=$((elapsed + interval))
    done

    log_warning "Configuration task ${task_id} still not terminal after ${max}s; leaving it running"
    if [[ -n "$last_response" ]]; then
        echo "$last_response"
    else
        jq -cn --arg id "$task_id" --arg status "timeout" --arg message "configuration task wait timed out with no detail response" \
            '{code:504,data:{id:$id,status:$status,errorMessage:$message},message:$message,msg:$message}'
    fi
    return 1
}

ensure_provider_health_ready() {
    local provider_id="$1" token="${2:-$ADMIN_TOKEN}" settle_seconds="${3:-$INSTANCE_HEALTH_SETTLE_SECONDS}"

    if [[ -z "$provider_id" ]]; then
        log_warning "Provider health precheck skipped: provider id is empty"
        return 1
    fi

    log_info "Queueing provider ${provider_id} health check before instance operation..."
    local resp; resp=$(curl -s -w "\n%{http_code}" --max-time 30 \
        -H "Authorization: Bearer ${token}" \
        -H "Content-Type: application/json" \
        -X POST -d '{}' \
        "${SERVER_URL}/api/v1/admin/providers/${provider_id}/health-check-task" 2>/dev/null) || true
    local http_code; http_code=$(echo "$resp" | tail -1)
    local body; body=$(echo "$resp" | sed '$d')
    local api_code; api_code=$(safe_jq "$body" '-r .code // empty' '')

    if [[ "$http_code" != "200" || "$api_code" != "200" ]]; then
        log_warning "Provider ${provider_id} health precheck returned HTTP=${http_code:-unknown} code=${api_code:-unknown}"
        echo "$body" | jq '.' 2>/dev/null || echo "$body"
        return 1
    fi

    local task_id; task_id=$(safe_jq "$body" '-r .data.id // empty' '')
    if [[ -z "$task_id" ]]; then
        log_warning "Provider ${provider_id} health check did not return a task ID"
        echo "$body" | jq '.' 2>/dev/null || echo "$body"
        return 1
    fi

    local task_result
    if ! task_result=$(wait_task_complete "$SERVER_URL" "$task_id" "$token" 900 5); then
        log_warning "Provider ${provider_id} health task ${task_id} failed"
        echo "$task_result" | jq '.' 2>/dev/null || echo "$task_result"
        return 1
    fi

    log_info "Provider health task completed; waiting ${settle_seconds}s before creating/operating instances..."
    sleep "$settle_seconds"
    return 0
}

# Provider deletion is a persistent administrator task. Queue it and wait for
# terminal completion so later modules do not race stale names/endpoints left by
# a still-running cleanup task.
delete_provider_and_wait() {
    local provider_id="$1"
    local label="$2"
    local group="$3"
    local token="${4:-$ADMIN_TOKEN}"
    local force="${5:-true}"
    local suffix=""
    [[ "$force" == "true" ]] && suffix="?force=true"

    local response
    response=$(ACTION_TEST_API_TIMEOUT=30 test_api "Queue ${label} delete" "DELETE" \
        "/api/v1/admin/providers/${provider_id}${suffix}" "200" "" "$group" "$token") || return 1
    local task_id
    task_id=$(safe_jq "$response" '-r .data.id // empty' '')
    if [[ -z "$task_id" ]]; then
        record_fail_result "Queue ${label} delete" "DELETE" "/api/v1/admin/providers/${provider_id}${suffix}" \
            "task ID" "missing" "Provider delete response did not include an admin task ID" "$group"
        return 1
    fi
    local task_result
    if ! task_result=$(wait_task_complete "$SERVER_URL" "$task_id" "$token" 7200 5); then
        record_fail_result "${label} delete task" "GET" "/api/v1/admin/tasks/${task_id}" \
            "completed task" "failed" "Provider delete task did not complete: ${task_result}" "$group"
        return 1
    fi
    return 0
}

wait_instance_status() {
    local instance_id="$1" expected="$2" max="${3:-$INSTANCE_STATUS_MAX_WAIT}" interval="${4:-10}" token="${5:-$ADMIN_TOKEN}"
    local label="${6:-instance ${instance_id}}"
    local elapsed=0 last_status="" first_dumped=false

    log_info "Waiting for ${label} status '${expected}' (max ${max}s)..."
    while [[ $elapsed -lt $max ]]; do
        local resp; resp=$(curl -s --max-time 10 -H "Authorization: Bearer ${token}" \
            "${SERVER_URL}/api/v1/admin/instances/${instance_id}" 2>/dev/null) || true
        local code; code=$(safe_jq "$resp" '-r .code // empty' '')
        local status; status=$(safe_jq "$resp" '-r .data.status // empty' '')

        if [[ "$expected" == *"deleted"* && "$code" != "200" && -n "$code" ]]; then
            log_success "${label} deleted/gone (code=${code}, waited ${elapsed}s)"
            echo "$resp"
            return 0
        fi

        local ok=false
        IFS='|' read -ra expected_statuses <<< "$expected"
        local exp
        for exp in "${expected_statuses[@]}"; do
            if [[ "$status" == "$exp" ]]; then
                ok=true
                break
            fi
        done
        if [[ "$ok" == "true" ]]; then
            log_success "${label} status=${status} (waited ${elapsed}s)"
            echo "$resp"
            return 0
        fi

        if [[ "$first_dumped" == "false" ]]; then
            first_dumped=true
            log_debug "${label} initial detail: $(echo "$resp" | jq -c '.' 2>/dev/null | head -c 2000)"
        fi

        case "$status" in
            failed|error|cancelled|timeout)
                log_error "${label} reached terminal status=${status} before expected '${expected}'"
                echo "$resp"
                return 1
                ;;
        esac

        if [[ "$status" != "$last_status" || $((elapsed % 30)) -eq 0 ]]; then
            log_info "${label} status: ${status:-unknown}, waiting... (${elapsed}s/${max}s)"
            last_status="$status"
        fi
        sleep "$interval"
        elapsed=$((elapsed + interval))
    done

    local final_resp; final_resp=$(curl -s --max-time 10 -H "Authorization: Bearer ${token}" \
        "${SERVER_URL}/api/v1/admin/instances/${instance_id}" 2>/dev/null) || true
    log_warning "${label} did not reach '${expected}' after ${max}s. Full detail:"
    echo "$final_resp" | jq '.' 2>/dev/null || echo "$final_resp"
    return 1
}



# Non-fatal instance status waiter for optional checks. Terminal statuses are
# logged as WARN and left to the caller to record as SKIP/FAIL according to the
# module semantics.
wait_instance_status_nonfatal() {
    local instance_id="$1" expected="$2" max="${3:-$INSTANCE_STATUS_MAX_WAIT}" interval="${4:-10}" token="${5:-$ADMIN_TOKEN}"
    local label="${6:-instance ${instance_id}}"
    local elapsed=0 last_status="" first_dumped=false

    log_info "Waiting for optional ${label} status '${expected}' (max ${max}s)..."
    while [[ $elapsed -lt $max ]]; do
        local resp; resp=$(curl -s --max-time 10 -H "Authorization: Bearer ${token}" \
            "${SERVER_URL}/api/v1/admin/instances/${instance_id}" 2>/dev/null) || true
        local code; code=$(safe_jq "$resp" '-r .code // empty' '')
        local status; status=$(safe_jq "$resp" '-r .data.status // empty' '')

        if [[ "$expected" == *"deleted"* && "$code" != "200" && -n "$code" ]]; then
            log_success "${label} deleted/gone (code=${code}, waited ${elapsed}s)"
            echo "$resp"
            return 0
        fi

        local ok=false
        IFS='|' read -ra expected_statuses <<< "$expected"
        local exp
        for exp in "${expected_statuses[@]}"; do
            if [[ "$status" == "$exp" ]]; then
                ok=true
                break
            fi
        done
        if [[ "$ok" == "true" ]]; then
            log_success "${label} status=${status} (waited ${elapsed}s)"
            echo "$resp"
            return 0
        fi

        if [[ "$first_dumped" == "false" ]]; then
            first_dumped=true
            log_debug "${label} initial detail: $(echo "$resp" | jq -c '.' 2>/dev/null | head -c 2000)"
        fi

        case "$status" in
            failed|error|cancelled|timeout)
                log_warning "${label} reached terminal status=${status} before expected '${expected}'"
                echo "$resp"
                return 1
                ;;
        esac

        if [[ "$status" != "$last_status" || $((elapsed % 30)) -eq 0 ]]; then
            log_info "${label} status: ${status:-unknown}, waiting... (${elapsed}s/${max}s)"
            last_status="$status"
        fi
        sleep "$interval"
        elapsed=$((elapsed + interval))
    done

    local final_resp; final_resp=$(curl -s --max-time 10 -H "Authorization: Bearer ${token}" \
        "${SERVER_URL}/api/v1/admin/instances/${instance_id}" 2>/dev/null) || true
    log_warning "${label} did not reach '${expected}' after ${max}s. Full detail:"
    echo "$final_resp" | jq '.' 2>/dev/null || echo "$final_resp"
    return 1
}

wait_instance_active_tasks_idle() {
    local instance_id="$1" token="${3:-$ADMIN_TOKEN}" max="${4:-$INSTANCE_TASK_MAX_WAIT}" interval="${5:-10}"
    local label="${2:-instance ${instance_id}}"
    local elapsed=0 last_summary=""

    [[ -z "$instance_id" ]] && return 0

    log_info "Waiting for ${label} active task queue to settle (max ${max}s)..."
    while [[ $elapsed -lt $max ]]; do
        local resp; resp=$(curl -s --max-time 10 -H "Authorization: Bearer ${token}" \
            "${SERVER_URL}/api/v1/admin/tasks?page=1&pageSize=50" 2>/dev/null) || true
        local active_count
        active_count=$(printf '%s' "$resp" | jq -r --arg id "$instance_id" \
            '[.data.list[]? | select(((.instanceId // .instance_id // 0) | tostring) == $id and ((.status // "") | test("^(pending|running|processing|queued)$")))] | length' 2>/dev/null) || active_count=""
        [[ "$active_count" =~ ^[0-9]+$ ]] || active_count=0

        if [[ "$active_count" -eq 0 ]]; then
            log_success "${label} has no active instance tasks (waited ${elapsed}s)"
            return 0
        fi

        local summary
        summary=$(printf '%s' "$resp" | jq -r --arg id "$instance_id" \
            '[.data.list[]? | select(((.instanceId // .instance_id // 0) | tostring) == $id and ((.status // "") | test("^(pending|running|processing|queued)$"))) | "\(.id):\(.taskType // .task_type // "task"):\(.status)"] | join(",")' 2>/dev/null) || summary=""
        if [[ "$summary" != "$last_summary" || $((elapsed % 30)) -eq 0 ]]; then
            log_info "${label} active task(s): ${summary:-${active_count}} (${elapsed}s/${max}s)"
            last_summary="$summary"
        fi

        sleep "$interval"
        elapsed=$((elapsed + interval))
    done

    log_warning "${label} still has active instance tasks after ${max}s"
    return 1
}

get_latest_instance_task_response() {
    local instance_id="$1" task_type="$2" token="${3:-$ADMIN_TOKEN}" page_size="${4:-100}"
    [[ -z "$instance_id" || -z "$task_type" ]] && return 1

    local resp
    if ! resp=$(curl -s --max-time 20 -H "Authorization: Bearer ${token}" \
        "${SERVER_URL}/api/v1/admin/tasks?page=1&pageSize=${page_size}" 2>/dev/null); then
        return 1
    fi
    if ! printf '%s' "$resp" | jq -e '.code == 200 and (.data.list | type == "array")' >/dev/null 2>/dev/null; then
        return 1
    fi

    local task_filter='def reset_origin:
            (.taskData // .task_data // {})
            | (if type == "string" then try fromjson catch {} else . end)
            | if type == "object" then .resetOldInstanceId // .reset_old_instance_id // 0 else 0 end;
         [.data.list[]? | select(
            ((.taskType // .task_type // "") == $type) and
            ((((.instanceId // .instance_id // 0) | tostring) == $id) or
             (($type == "reset" or $type == "rebuild") and ((reset_origin | tostring) == $id))))]
         | sort_by(.id // .ID // 0) | last // empty'
    local task_json
    task_json=$(printf '%s' "$resp" | jq -c --arg id "$instance_id" --arg type "$task_type" \
        "$task_filter" 2>/dev/null) || return 1
    [[ -n "$task_json" && "$task_json" != "null" ]] || return 1

    jq -cn --argjson task "$task_json" '{code:200,data:$task,message:"success",msg:"success"}'
}

record_task_terminal_result() {
    local name="$1" method="$2" url="$3" task_resp="$4" group="${5:-default}"
    local task_status task_error
    task_status=$(safe_jq "$task_resp" '-r .data.status // .status // empty' '')
    task_error=$(safe_jq "$task_resp" '-r .data.errorMessage // .data.error_message // .data.message // .message // .msg // empty' '')

    case "$task_status" in
        completed)
            return 0
            ;;
        "")
            record_fail_result "$name" "$method" "$url" "completed" "missing task status" "$task_resp" "$group"
            return 1
            ;;
    esac

    if is_infrastructure_failure_detail "$task_resp"; then
        [[ -n "$task_error" ]] || task_error="$task_status"
        record_skip_result "${name} (infrastructure)" "$method" "$url" "$task_error" "$group"
    else
        [[ -n "$task_error" ]] || task_error="$task_status"
        record_fail_result "$name" "$method" "$url" "completed" "$task_error" "$task_resp" "$group"
    fi
    return 1
}

resolve_instance_id_by_name() {
    local instance_name="$1" provider_id="${2:-${PROVIDER_ID:-}}" token="${3:-$ADMIN_TOKEN}"
    [[ -z "$instance_name" ]] && return 1

    local resp
    resp=$(curl -s --max-time 20 -H "Authorization: Bearer ${token}" \
        "${SERVER_URL}/api/v1/admin/instances?page=1&pageSize=1000" 2>/dev/null) || true
    if ! printf '%s' "$resp" | jq empty 2>/dev/null; then
        return 1
    fi
    local rows resolved_id="" row_id row_provider row_name
    rows=$(safe_jq "$resp" '.data.list[]? | [(.id // .ID // ""), ((.providerId // .provider_id // "") | tostring), (.name // "")] | @tsv' '') || true
    while IFS=$'\t' read -r row_id row_provider row_name; do
        [[ -z "$row_id" ]] && continue
        [[ "$row_name" == "$instance_name" ]] || continue
        [[ -z "$provider_id" || "$row_provider" == "$provider_id" ]] || continue
        resolved_id="$row_id"
    done <<< "$rows"
    [[ -n "$resolved_id" ]] || return 1
    printf '%s\n' "$resolved_id"
}

wait_provider_active_tasks_idle() {
    local provider_id="$1" token="${3:-$ADMIN_TOKEN}" max="${4:-$INSTANCE_TASK_MAX_WAIT}" interval="${5:-10}"
    local label="${2:-provider ${provider_id}}"
    local elapsed=0 last_summary=""

    [[ -z "$provider_id" ]] && return 0

    log_info "Waiting for ${label} provider task queue to settle (max ${max}s)..."
    while [[ $elapsed -lt $max ]]; do
        local resp; resp=$(curl -s --max-time 10 -H "Authorization: Bearer ${token}" \
            "${SERVER_URL}/api/v1/admin/tasks?page=1&pageSize=100" 2>/dev/null) || true
        local active_count
        active_count=$(printf '%s' "$resp" | jq -r --arg id "$provider_id" \
            '[.data.list[]? | select(((.providerId // .provider_id // 0) | tostring) == $id and ((.status // "") | test("^(pending|running|processing|queued|cancelling)$")))] | length' 2>/dev/null) || active_count=""
        [[ "$active_count" =~ ^[0-9]+$ ]] || active_count=0

        if [[ "$active_count" -eq 0 ]]; then
            log_success "${label} has no active provider tasks (waited ${elapsed}s)"
            return 0
        fi

        local summary
        summary=$(printf '%s' "$resp" | jq -r --arg id "$provider_id" \
            '[.data.list[]? | select(((.providerId // .provider_id // 0) | tostring) == $id and ((.status // "") | test("^(pending|running|processing|queued|cancelling)$"))) | "\(.id):\(.taskType // .task_type // "task"):\(.status)"] | join(",")' 2>/dev/null) || summary=""
        if [[ "$summary" != "$last_summary" || $((elapsed % 30)) -eq 0 ]]; then
            log_info "${label} active provider task(s): ${summary:-${active_count}} (${elapsed}s/${max}s)"
            last_summary="$summary"
        fi

        sleep "$interval"
        elapsed=$((elapsed + interval))
    done

    log_warning "${label} still has active provider tasks after ${max}s"
    return 1
}

is_active_task_status() {
    local status="$1"
    [[ "$status" =~ ^(pending|running|processing|queued|cancelling)$ ]]
}

wait_instance_operation_settled() {
    local instance_id="$1" response="$2" expected_status="${3:-}" label="${4:-instance operation}" token="${5:-$ADMIN_TOKEN}" max="${6:-$INSTANCE_TASK_MAX_WAIT}" interval="${7:-10}"
    local group="${8:-instance_operation}"
    local task_id; task_id=$(safe_jq "$response" '-r .data.task_id // .data.taskId // .task_id // .taskId // empty' '')
    local inferred_task_type=""
    case "$label" in
        start\ *) inferred_task_type="start" ;;
        stop\ *) inferred_task_type="stop" ;;
        restart\ *) inferred_task_type="restart" ;;
        delete\ *) inferred_task_type="delete" ;;
        rebuild\ *) inferred_task_type="rebuild" ;;
    esac

    if [[ -n "$task_id" ]]; then
        log_info "Waiting for ${label} task ${task_id}..."
        local task_resp=""
        if ! task_resp=$(wait_task_complete "$SERVER_URL" "$task_id" "$token" "$max" "$interval"); then
            record_task_terminal_result "${label} task" "GET" "/api/v1/admin/tasks/${task_id}" "$task_resp" "$group" || true
            return 1
        fi
        record_task_terminal_result "${label} task" "GET" "/api/v1/admin/tasks/${task_id}" "$task_resp" "$group" || return 1
    else
        wait_instance_active_tasks_idle "$instance_id" "$label" "$token" "$max" "$interval" || return 1
        if [[ -n "$inferred_task_type" ]]; then
            local latest_task_resp=""
            if latest_task_resp=$(get_latest_instance_task_response "$instance_id" "$inferred_task_type" "$token"); then
                record_task_terminal_result "${label} task" "GET" "/api/v1/admin/tasks?instance=${instance_id}&type=${inferred_task_type}" "$latest_task_resp" "$group" || return 1
            fi
        fi
    fi

    if [[ "${INSTANCE_OPERATION_SETTLE_SECONDS:-0}" -gt 0 ]]; then
        sleep "$INSTANCE_OPERATION_SETTLE_SECONDS"
    fi

    if [[ -n "$expected_status" ]]; then
        local status_resp=""
        if ! status_resp=$(wait_instance_status "$instance_id" "$expected_status" "$INSTANCE_STATUS_MAX_WAIT" "$interval" "$token" "$label"); then
            record_fail_result "${label} status" "GET" "/api/v1/admin/instances/${instance_id}" "$expected_status" "not reached" "$status_resp" "$group"
            return 1
        fi
    fi
}

# Delete instance with proper async wait and polling
delete_instance_safe() {
    local instance_id="$1"
    local token="${2:-$ADMIN_TOKEN}"
    local max_wait="${3:-120}"
    
    log_debug "Deleting instance ${instance_id}..."
    local del_resp; del_resp=$(curl -s --max-time 60 -X DELETE -H "Authorization: Bearer ${token}" \
        "${SERVER_URL}/api/v1/admin/instances/${instance_id}" 2>/dev/null) || true
    
    local del_code; del_code=$(safe_jq "$del_resp" '-r .code // empty' '')
    
    # Already gone
    if [[ "$del_code" == "404" ]]; then
        log_debug "Instance ${instance_id} already deleted (404)"
        return 0
    fi
    
    # Check if deletion request itself failed
    if [[ -n "$del_code" && "$del_code" != "200" ]]; then
        local del_msg; del_msg=$(safe_jq "$del_resp" '-r .msg // .message // "unknown error"' 'unknown error')
        log_warning "Instance ${instance_id} deletion request returned: ${del_msg} (code: ${del_code})"
    fi
    
    # Check if deletion returns a task ID (async operation)
    local del_task; del_task=$(safe_jq "$del_resp" '-r .data.task_id // empty' '')
    if [[ -n "$del_task" ]]; then
        log_debug "Waiting for deletion task ${del_task}..."
        wait_task_complete "$SERVER_URL" "$del_task" "$token" "$max_wait" 5 > /dev/null 2>&1 || {
            log_warning "Deletion task ${del_task} did not complete within timeout"
        }
    fi
    
    # Poll until instance is gone or status is 'deleted'/'failed'
    local elapsed=0 poll_interval=5
    while [[ $elapsed -lt $max_wait ]]; do
        local verify; verify=$(curl -s --max-time 10 -H "Authorization: Bearer ${token}" \
            "${SERVER_URL}/api/v1/admin/instances/${instance_id}" 2>/dev/null) || true
        local verify_code; verify_code=$(safe_jq "$verify" '-r .code // empty' '')
        
        # Instance not found (404 or other non-200) means deleted
        if [[ "$verify_code" != "200" ]]; then
            log_debug "Instance ${instance_id} deleted successfully (code=${verify_code})"
            return 0
        fi
        
        local inst_status; inst_status=$(safe_jq "$verify" '-r .data.status // empty' '')
        if [[ "$inst_status" == "deleted" || "$inst_status" == "failed" ]]; then
            log_debug "Instance ${instance_id} in terminal state: ${inst_status}"
            return 0
        fi
        
        log_debug "Instance ${instance_id} still exists (status=${inst_status}, ${elapsed}/${max_wait}s)"
        sleep "$poll_interval"
        elapsed=$((elapsed + poll_interval))
    done
    
    log_warning "Instance ${instance_id} still exists after ${max_wait}s"
    return 1
}

# -- Auth helpers --
# wait_init_ready: waits until /api/v1/public/init/check responds with code=200 (server+DB both up)
wait_init_ready() {
    local url="$1" max="${2:-180}" interval="${3:-5}" elapsed=0
    log_info "Waiting for init endpoint to respond..."
    while [[ $elapsed -lt $max ]]; do
        local r; r=$(curl -s --max-time 10 "${url}/api/v1/public/init/check" 2>/dev/null) || true
        local code; code=$(safe_jq "$r" '-r .code // empty' '')
        if [[ "$code" == "200" ]]; then
            local need_init; need_init=$(safe_jq "$r" '-r .data.needInit // true' 'true')
            log_success "Init endpoint ready (needInit=${need_init})"
            return 0
        fi
        log_debug "Init endpoint not ready yet (code=${code:-<no response>}), waiting..."
        sleep "$interval"; elapsed=$((elapsed + interval))
    done
    log_error "Init endpoint timeout after ${max}s"
    return 1
}

init_system() {
    # All-in-one container / CI: MySQL on 127.0.0.1:3306, root password from DB_PASSWORD when set.
    local url="$1" user="$2" pass="$3"
    local db_password="${DB_PASSWORD:-${MYSQL_ROOT_PASSWORD:-}}"
    local user_json pass_json admin_email_json test_user_json test_user_pass_json test_user_email_json db_password_json
    user_json=$(json_string "$user")
    pass_json=$(json_string "$pass")
    admin_email_json=$(json_string "${user}@test.local")
    test_user_json=$(json_string "$TEST_USER")
    test_user_pass_json=$(json_string "$TEST_USER_PASS")
    test_user_email_json=$(json_string "${TEST_USER}@test.local")
    db_password_json=$(json_string "$db_password")
    local data
    printf -v data \
        '{"admin":{"username":%s,"password":%s,"email":%s},"user":{"username":%s,"password":%s,"email":%s,"enabled":true},"database":{"type":"mysql","host":"127.0.0.1","port":"3306","database":%s,"username":"root","password":%s}}' \
        "$user_json" "$pass_json" "$admin_email_json" "$test_user_json" "$test_user_pass_json" "$test_user_email_json" "$(json_string "$DB_NAME")" "$db_password_json"
    local resp; resp=$(curl -s --max-time 60 -H "Content-Type: application/json" -X POST -d "$data" "${url}/api/v1/public/init" 2>/dev/null)
    local init_code; init_code=$(safe_jq "$resp" '-r .code // empty' '')
    log_info "Init response code: ${init_code}"
    echo "$resp"
}

do_login() {
    local url="$1" user="$2" pass="$3"
    local user_json pass_json data
    user_json=$(json_string "$user")
    pass_json=$(json_string "$pass")
    printf -v data '{"username":%s,"password":%s}' "$user_json" "$pass_json"
    local r; r=$(curl -s --max-time 30 -H "Content-Type: application/json" -X POST \
        -d "$data" "${url}/api/v1/auth/login" 2>/dev/null)
    safe_jq "$r" '-r .data.token // empty' ''
}

admin_login() {
    local url="$1" user="${2:-admin}" pass="${3:-Admin123!@#}"
    local user_json pass_json data
    user_json=$(json_string "$user")
    pass_json=$(json_string "$pass")
    printf -v data '{"username":%s,"password":%s}' "$user_json" "$pass_json"
    local raw; raw=$(curl -s --max-time 30 -H "Content-Type: application/json" -X POST \
        -d "$data" "${url}/api/v1/auth/login" 2>/dev/null)
    log_debug "Login response for ${user}: ${raw}"
    local token; token=$(safe_jq "$raw" '-r .data.token // empty' '')
    [[ -n "$token" ]] && { log_success "Login success: ${user}"; echo "$token"; return 0; }
    local login_err; login_err=$(safe_jq "$raw" '-r .msg // .message // .data // "no response"' 'no response')
    log_error "Login failed: ${user} - ${login_err}"
    return 1
}

add_provider() {
    local url="$1" token="$2" name="$3" ptype="$4" ip="$5" port="${6:-22}" user="${7:-root}" pass="$8"
    curl -s --max-time 60 -H "Authorization: Bearer ${token}" -H "Content-Type: application/json" \
        -X POST -d "{\"name\":\"${name}\",\"type\":\"${ptype}\",\"ssh_host\":\"${ip}\",\"ssh_port\":${port},\"ssh_user\":\"${user}\",\"ssh_password\":\"${pass}\"}" \
        "${url}/api/v1/admin/providers" 2>/dev/null
}

# -- Results file (JSON Lines) init --
init_results_file() {
    RESULTS_FILE="$1"
    : > "$RESULTS_FILE"
    TEST_START_TS=$(_ts)
    REPORT_FINALIZED=false
}

# -- Record test result to JSON Lines file --
_record_result() {
    local name="$1" method="$2" url="$3" status="$4" expected="$5" actual="$6" detail="$7" group="$8" error_logs="${9:-}" request_payload="${10:-}"
    local ts; ts=$(_ts)
    request_payload=$(redact_request_payload "$request_payload")
    detail=$(redact_sensitive_text "$detail")
    error_logs=$(redact_sensitive_text "$error_logs")
    local json
    json=$(jq -cn \
        --arg name "$name" \
        --arg method "$method" \
        --arg url "$url" \
        --arg status "$status" \
        --arg expected "$expected" \
        --arg actual "$actual" \
        --arg detail "$detail" \
        --arg group "$group" \
        --arg timestamp "$ts" \
        --arg error_logs "$error_logs" \
        --arg request_payload "$request_payload" \
        '{name:$name,method:$method,url:$url,status:$status,expected:$expected,actual:$actual,detail:$detail,group:$group,timestamp:$timestamp,error_logs:$error_logs,request_payload:$request_payload}')
    [[ -n "$RESULTS_FILE" ]] && echo "$json" >> "$RESULTS_FILE"
    TEST_RESULTS_JSON+=("$json")
}

# -- JSON result helper (backward compat) --
_add_result_json() {
    local name="$1" method="$2" url="$3" status="$4" expected="$5" actual="$6" detail="$7" group="$8"
    _record_result "$name" "$method" "$url" "$status" "$expected" "$actual" "$detail" "$group" ""
}

record_pass_result() {
    local name="$1" method="$2" url="$3" expected="${4:-}" actual="${5:-}" detail="${6:-}" group="${7:-default}"
    TOTAL_TESTS=$((TOTAL_TESTS + 1))
    PASSED_TESTS=$((PASSED_TESTS + 1))
    log_success "${name}"
    report_add_pass "$name" "$method" "$url"
    _record_result "$name" "$method" "$url" "PASS" "$expected" "$actual" "$detail" "$group"
}

record_skip_result() {
    local name="$1" method="$2" url="$3" reason="$4" group="${5:-default}"
    TOTAL_TESTS=$((TOTAL_TESTS + 1))
    SKIPPED_TESTS=$((SKIPPED_TESTS + 1))
    log_skip "${name}: ${reason}"
    report_add_skip "$name" "$method" "$url" "$reason"
    _record_result "$name" "$method" "$url" "SKIP" "" "" "$reason" "$group"
}

record_fail_result() {
    local name="$1" method="$2" url="$3" expected="$4" actual="$5" detail="$6" group="${7:-default}" data="${8:-}"
    TOTAL_TESTS=$((TOTAL_TESTS + 1))
    FAILED_TESTS=$((FAILED_TESTS + 1))
    log_error "${name} - expected ${expected}, got ${actual}"
    log_failure_response "$name" "$detail"
    report_add_fail "$name" "$method" "$url" "$data" "$expected" "$actual" "$detail"
    _record_result "$name" "$method" "$url" "FAIL" "$expected" "$actual" "$detail" "$group" "" "$data"
}

ensure_test_instance_available() {
    local token="${1:-$ADMIN_TOKEN}" instance_id="${2:-${TEST_INSTANCE_ID:-}}" label="${3:-TEST_INSTANCE_ID}"
    if [[ -z "$instance_id" ]]; then
        return 1
    fi

    local resp; resp=$(curl -s --max-time 30 -H "Authorization: Bearer ${token}" \
        "${SERVER_URL}/api/v1/admin/instances/${instance_id}" 2>/dev/null) || true
    local code; code=$(safe_jq "$resp" '-r .code // empty' '')
    local detail_id; detail_id=$(safe_jq "$resp" '-r .data.id // .data.ID // empty' '')
    local status; status=$(safe_jq "$resp" '-r .data.status // empty' '')

    if [[ "$code" == "200" && -n "$detail_id" ]]; then
        case "$status" in
            deleted|deleting|failed|error|cancelled|timeout)
                log_warning "${label}=${instance_id} is terminal (status=${status}); clearing stale TEST_INSTANCE_ID"
                ;;
            *)
                return 0
                ;;
        esac
    else
        log_warning "${label}=${instance_id} is unavailable (code=${code:-unknown}, status=${status:-unknown}); clearing stale TEST_INSTANCE_ID"
    fi

    if [[ "${TEST_INSTANCE_ID:-}" == "$instance_id" ]]; then
        TEST_INSTANCE_ID=""
        export TEST_INSTANCE_ID
    fi
    return 1
}

require_test_instance() {
    local group="$1" label="${2:-instance-dependent test}" token="${3:-$ADMIN_TOKEN}"
    local instance_id="${TEST_INSTANCE_ID:-}"
    if [[ -z "$instance_id" ]]; then
        chain_break "$group" "${label} requires an instance created by module 10"
        record_skip_result "$label" "HARNESS" "TEST_INSTANCE_ID" \
            "module 10 did not create a usable instance; dependent checks are skipped" "$group"
        return 1
    fi
    if ensure_test_instance_available "$token" "$instance_id" "$label"; then
        return 0
    fi
    chain_break "$group" "${label} requires a currently available instance"
    record_skip_result "$label" "HARNESS" "/api/v1/admin/instances/${instance_id}" \
        "the instance created by module 10 is no longer available; dependent checks are skipped" "$group"
    return 1
}

# -- Markdown report --
report_init() {
    REPORT_FILE="$1"
    REPORT_FINALIZED=false
    local env="$2" ts; ts=$(date -u '+%Y-%m-%d %H:%M:%S UTC')
    cat > "$REPORT_FILE" << EOF
# ${env} Integration Test Report

Test Time: ${ts}
Environment: ${env}
Instance Types: ${INSTANCE_TYPES}

## Summary

| Metric | Value |
|--------|-------|
| Total | _PENDING_ |
| Passed | _PENDING_ |
| Failed | _PENDING_ |
| Skipped | _PENDING_ |
| Pass Rate | _PENDING_ |

## Test Details

EOF
}

report_add_section() {
    [[ -z "$REPORT_FILE" ]] && return
    echo -e "\n### $1\n\n| Status | Test | Method | Route | Note |\n|--------|------|--------|-------|------|" >> "$REPORT_FILE"
}

report_add_pass() {
    [[ -z "$REPORT_FILE" ]] && return
    echo "| PASS | $1 | $2 | \`$3\` | - |" >> "$REPORT_FILE"
}

report_add_fail() {
    local name="$1" method="$2" url="$3" data="$4" expect="$5" actual="$6" body="$7"
    [[ -z "$REPORT_FILE" ]] && return
    data=$(redact_request_payload "$data")
    body=$(redact_sensitive_text "$body")
    echo "| FAIL | ${name} | ${method} | \`${url}\` | expected ${expect}, got ${actual} |" >> "$REPORT_FILE"
    {
        echo ""; echo "<details>"; echo "<summary>${name} - Details</summary>"; echo ""
        echo "**Request**: \`${method} ${url}\`"
        [[ -n "$data" ]] && { echo ""; echo '```json'; echo "$data" | jq '.' 2>/dev/null || echo "$data"; echo '```'; }
        echo ""; echo "**Expected**: ${expect} / **Actual**: ${actual}"; echo ""
        echo '```json'; echo "$body" | jq '.' 2>/dev/null || echo "$body"; echo '```'
        echo ""; echo "</details>"; echo ""
    } >> "$REPORT_FILE"
}

report_add_skip() {
    [[ -z "$REPORT_FILE" ]] && return
    echo "| SKIP | $1 | $2 | \`$3\` | $4 |" >> "$REPORT_FILE"
}

report_finalize() {
    [[ -z "$REPORT_FILE" ]] && return
    [[ "$REPORT_FINALIZED" == "true" ]] && return

    if [[ -n "${RESULTS_FILE:-}" && -f "$RESULTS_FILE" ]]; then
        local _jsonl_total=0 _jsonl_pass=0 _jsonl_fail=0 _jsonl_skip=0
        while IFS= read -r line; do
            [[ -z "$line" ]] && continue
            local _st; _st=$(echo "$line" | jq -r '.status // empty' 2>/dev/null)
            case "$_st" in
                PASS) _jsonl_pass=$((_jsonl_pass + 1)); _jsonl_total=$((_jsonl_total + 1)) ;;
                FAIL) _jsonl_fail=$((_jsonl_fail + 1)); _jsonl_total=$((_jsonl_total + 1)) ;;
                SKIP) _jsonl_skip=$((_jsonl_skip + 1)); _jsonl_total=$((_jsonl_total + 1)) ;;
            esac
        done < "$RESULTS_FILE"
        TOTAL_TESTS=$_jsonl_total
        PASSED_TESTS=$_jsonl_pass
        FAILED_TESTS=$_jsonl_fail
        SKIPPED_TESTS=$_jsonl_skip
    fi

    local rate=0
    [[ $TOTAL_TESTS -gt 0 ]] && rate=$(( PASSED_TESTS * 100 / TOTAL_TESTS ))
    sed -i.bak "s/| Total | _PENDING_ |/| Total | ${TOTAL_TESTS} |/" "$REPORT_FILE"
    sed -i.bak "s/| Passed | _PENDING_ |/| Passed | ${PASSED_TESTS} |/" "$REPORT_FILE"
    sed -i.bak "s/| Failed | _PENDING_ |/| Failed | ${FAILED_TESTS} |/" "$REPORT_FILE"
    sed -i.bak "s/| Skipped | _PENDING_ |/| Skipped | ${SKIPPED_TESTS} |/" "$REPORT_FILE"
    sed -i.bak "s/| Pass Rate | _PENDING_ |/| Pass Rate | ${rate}% |/" "$REPORT_FILE"
    rm -f "${REPORT_FILE}.bak"
    echo -e "\n---\n\nCompleted: Total=${TOTAL_TESTS} Passed=${PASSED_TESTS} Failed=${FAILED_TESTS} Skipped=${SKIPPED_TESTS} Rate=${rate}%" >> "$REPORT_FILE"
    log_section "Results: Total=${TOTAL_TESTS} Passed=${PASSED_TESTS} Failed=${FAILED_TESTS} Skipped=${SKIPPED_TESTS} Rate=${rate}%"
    REPORT_FINALIZED=true
}

# -- HTML report generation (delegates to report/generate_report.sh) --
generate_html_report() {
    local output_file="$1" env_name="$2"
    local script_dir; script_dir="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
    local report_script="${script_dir}/../report/generate_report.sh"
    local service_log_file="${REPORT_DIR:-/tmp}/${env_name}-service-errors.log"

    # Fetch version info from the running server
    local ver_resp; ver_resp=$(curl -s --max-time 10 "${SERVER_URL}/api/v1/public/version" 2>/dev/null) || true
    local server_ver; server_ver=$(safe_jq "$ver_resp" '-r .data.server_version // "unknown"' 'unknown')
    local agent_ver; agent_ver=$(safe_jq "$ver_resp" '-r .data.current_agent_version // "unknown"' 'unknown')
    local compatible_agent_ver; compatible_agent_ver=$(safe_jq "$ver_resp" '-r .data.compatible_agent_version // "unknown"' 'unknown')

    # Fetch service error logs for inclusion in report
    fetch_full_service_logs "$service_log_file" || true

    if [[ -f "$report_script" && -n "$RESULTS_FILE" ]]; then
        "${BASH:-bash}" "$report_script" "$RESULTS_FILE" "$output_file" "$env_name" "$service_log_file" "$server_ver" "$agent_ver" "$compatible_agent_ver" || {
            log_warning "Report generator failed, creating fallback report"
            local fallback_results
            fallback_results=$(cat "$RESULTS_FILE" 2>/dev/null || true)
            echo "<html><body><h1>Report generation failed</h1><p>Results file: ${RESULTS_FILE}</p><pre>${fallback_results}</pre></body></html>" > "$output_file"
        }
    else
        log_warning "Report script or results file not found (script=${report_script}, results=${RESULTS_FILE})"
        echo "<html><body><h1>No results available</h1></body></html>" > "$output_file"
    fi
}

# -- State management: save/restore between modules --
SAVED_CONFIG=""
SAVED_INSTANCE_IDS=""
SAVED_PROVIDER_IDS=""
SAVED_USER_IDS=""

save_base_state() {
    log_info "Saving base state before module..."
    
    # Save config
    SAVED_CONFIG=$(curl -s --max-time 30 -H "Authorization: Bearer ${ADMIN_TOKEN}" \
        "${SERVER_URL}/api/v1/admin/config" 2>/dev/null) || true
    
    # Save instances
    local inst_resp; inst_resp=$(curl -s --max-time 30 -H "Authorization: Bearer ${ADMIN_TOKEN}" \
        "${SERVER_URL}/api/v1/admin/instances?page=1&pageSize=1000" 2>/dev/null) || true
    SAVED_INSTANCE_IDS=$(safe_jq "$inst_resp" '-r .data.list[]?.id // empty' '' | tr '\n' ',' | sed 's/,$//')
    log_debug "Saved instance IDs: ${SAVED_INSTANCE_IDS:-none}"
    
    # DO NOT save PROVIDER_ID here - it should persist across modules
    # We'll preserve whatever value exists when restoring
    
    # Save provider list (to avoid deleting base provider)
    local prov_resp; prov_resp=$(curl -s --max-time 30 -H "Authorization: Bearer ${ADMIN_TOKEN}" \
        "${SERVER_URL}/api/v1/admin/providers?page=1&pageSize=100" 2>/dev/null) || true
    SAVED_PROVIDER_IDS=$(safe_jq "$prov_resp" '-r .data.list[]?.id // .data.items[]?.id // empty' '' | tr '\n' ',' | sed 's/,$//')
    log_debug "Saved provider IDs: ${SAVED_PROVIDER_IDS:-none}"
    
    # Save user list (to avoid deleting base test users)
    local user_resp; user_resp=$(curl -s --max-time 30 -H "Authorization: Bearer ${ADMIN_TOKEN}" \
        "${SERVER_URL}/api/v1/admin/users?page=1&pageSize=100" 2>/dev/null) || true
    SAVED_USER_IDS=$(safe_jq "$user_resp" '-r .data.list[]?.id // .data.items[]?.id // empty' '' | tr '\n' ',' | sed 's/,$//')
    log_debug "Saved user IDs: ${SAVED_USER_IDS:-none}"
}

restore_base_state() {
    log_info "Restoring base state after module..."
    
    # Delete any instances created during the module (exclude dirty node instances)
    local curr_resp; curr_resp=$(curl -s --max-time 30 -H "Authorization: Bearer ${ADMIN_TOKEN}" \
        "${SERVER_URL}/api/v1/admin/instances?page=1&pageSize=1000" 2>/dev/null) || true
    local curr_ids; curr_ids=$(safe_jq "$curr_resp" '-r .data.list[]?.id // empty' '')
    
    for id in $curr_ids; do
        if [[ -n "$id" ]] && ! echo ",$SAVED_INSTANCE_IDS," | grep -q ",${id},"; then
            # Get instance details to check if it's a pre-existing instance (dirty node)
            local inst_detail; inst_detail=$(curl -s --max-time 30 -H "Authorization: Bearer ${ADMIN_TOKEN}" \
                "${SERVER_URL}/api/v1/admin/instances/${id}" 2>/dev/null) || true
            local inst_name; inst_name=$(safe_jq "$inst_detail" '-r .data.name // empty' '')
            
            # Skip deletion if it's a pre-existing instance (for discovery tests)
            if [[ "$inst_name" =~ pre.?existing|pre_existing|pre-existing ]]; then
                log_debug "Skipping deletion of pre-existing instance: ${inst_name} (ID: ${id})"
                continue
            fi
            
            # Skip deletion if this is the TEST_INSTANCE_ID (needed by downstream modules)
            if [[ -n "${TEST_INSTANCE_ID:-}" && "$id" == "$TEST_INSTANCE_ID" ]]; then
                log_debug "Preserving TEST_INSTANCE_ID=${id} for downstream modules"
                continue
            fi

            if [[ "${ACTION_TEST_PRESERVE_INSTANCES:-true}" == "true" ]]; then
                log_info "Preserving instance created during module: ${id} (ACTION_TEST_PRESERVE_INSTANCES=true)"
                continue
            fi

            log_info "Cleaning up instance created during module: ${id}"
            delete_instance_safe "$id" "$ADMIN_TOKEN" 30 || log_warning "Failed to delete instance ${id}"
        fi
    done
    
    # PROVIDER_ID and TEST_INSTANCE_ID persist naturally across modules
    # No need to restore as they should keep their values from successful module runs
    log_debug "Current PROVIDER_ID: ${PROVIDER_ID:-<not set>}"
    log_debug "Current TEST_INSTANCE_ID: ${TEST_INSTANCE_ID:-<not set>}"
    
    # Re-login to refresh tokens with graceful error handling
    local new_admin_token; new_admin_token=$(admin_login "$SERVER_URL" "$ADMIN_USER" "$ADMIN_PASS" 2>/dev/null) || true
    if [[ -n "$new_admin_token" ]]; then
        ADMIN_TOKEN="$new_admin_token"
    else
        log_warning "Failed to refresh ADMIN_TOKEN, keeping existing token"
    fi
    
    local new_user_token; new_user_token=$(do_login "$SERVER_URL" "$TEST_USER" "$TEST_USER_PASS" 2>/dev/null) || true
    if [[ -n "$new_user_token" ]]; then
        USER_TOKEN="$new_user_token"
    else
        log_debug "Failed to refresh USER_TOKEN"
    fi
    
    local new_user_token2; new_user_token2=$(do_login "$SERVER_URL" "$TEST_USER2" "$TEST_USER2_PASS" 2>/dev/null) || true
    if [[ -n "$new_user_token2" ]]; then
        USER_TOKEN2="$new_user_token2"
    else
        log_debug "Failed to refresh USER_TOKEN2"
    fi
    
    local new_normal_admin; new_normal_admin=$(do_login "$SERVER_URL" "$NORMAL_ADMIN_USER" "$NORMAL_ADMIN_PASS" 2>/dev/null) || true
    if [[ -n "$new_normal_admin" ]]; then
        NORMAL_ADMIN_TOKEN="$new_normal_admin"
    else
        log_debug "Failed to refresh NORMAL_ADMIN_TOKEN"
    fi
    
    log_info "Base state restored"
}

# Reset CHAIN_BROKEN for specific groups (call before each module to prevent cross-contamination)
reset_chain_broken() {
    local groups_to_reset=("$@")
    if [[ ${#groups_to_reset[@]} -eq 0 ]]; then
        # Reset all groups
        CHAIN_BROKEN=()
        log_debug "Reset all CHAIN_BROKEN groups"
    else
        # Reset specific groups
        for grp in "${groups_to_reset[@]}"; do
            unset 'CHAIN_BROKEN[$grp]'
            log_debug "Reset CHAIN_BROKEN for group: ${grp}"
        done
    fi
}

# -- Service log capture (master runs locally on runner via source build) --
capture_service_logs() {
    local _since="${1:-}" max_lines="${2:-50}"
    # Read from server stdout/stderr log file; filter for relevant lines
    tail -"${max_lines}" "$SERVER_LOG_FILE" 2>/dev/null \
        | grep -iE 'error|panic|fatal|warn' \
        || true
}

fetch_full_service_logs() {
    local output_file="$1"
    {
        echo "=== Server stdout/stderr (${SERVER_LOG_FILE}) ==="
        tail -500 "$SERVER_LOG_FILE" 2>/dev/null || echo "(not found)"
        local date_dir; date_dir=$(date +%Y-%m-%d)
        local log_dir="${MASTER_SERVER_DIR}/storage/logs/${date_dir}"
        echo "=== App error log ==="
        cat "${log_dir}/error.log" 2>/dev/null || echo "(not found)"
        echo "=== App warn log ==="
        cat "${log_dir}/warn.log" 2>/dev/null || echo "(not found)"
    } > "${output_file}" 2>/dev/null \
        || echo "No service logs available" > "${output_file}"
}

dump_master_logs() {
    local date_dir; date_dir=$(date +%Y-%m-%d)
    local log_dir="${MASTER_SERVER_DIR}/storage/logs/${date_dir}"
    log_info "=== Server stdout/stderr (last 100 lines) ==="
    tail -100 "$SERVER_LOG_FILE" 2>/dev/null || echo "(not found)"
    log_info "=== App error log (${log_dir}/error.log) ==="
    cat "${log_dir}/error.log" 2>/dev/null || echo "(not found)"
    log_info "=== App warn log (${log_dir}/warn.log) ==="
    cat "${log_dir}/warn.log" 2>/dev/null || echo "(not found)"
    log_info "=== MySQL error log (/var/log/mysql/error.log) ==="
    tail -100 /var/log/mysql/error.log 2>/dev/null || echo "(not found)"
}
