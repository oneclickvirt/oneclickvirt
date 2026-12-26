#!/bin/bash
# LightNode Platform API Provider
# https://www.lightnode.com/?inviteCode=QOIU9D&promoteWay=LINK
# API Docs: https://apidoc.lightnode.com/cn/327190862e0

LIGHTNODE_API_BASE="${LIGHTNODE_API_BASE:-https://openapi.lightnode.com}"
LIGHTNODE_TOKEN="${LIGHTNODE_TOKEN:-}"
LIGHTNODE_REGION="${LIGHTNODE_REGION:-}"
LIGHTNODE_ZONE="${LIGHTNODE_ZONE:-}"
# Password rules: 8-30 chars, upper+lower+digit + one of: ()`~!@#$*-+={}[]:;,.?/
LIGHTNODE_PASSWORD="${LIGHTNODE_PASSWORD:-}"
LIGHTNODE_TASK_MAX_WAIT="${LIGHTNODE_TASK_MAX_WAIT:-3600}"
LIGHTNODE_STOP_TASK_MAX_WAIT="${LIGHTNODE_STOP_TASK_MAX_WAIT:-900}"
LIGHTNODE_RESTART_TASK_MAX_WAIT="${LIGHTNODE_RESTART_TASK_MAX_WAIT:-900}"
LIGHTNODE_CREATE_TASK_MAX_WAIT="${LIGHTNODE_CREATE_TASK_MAX_WAIT:-1800}"
LIGHTNODE_REINSTALL_TASK_MAX_WAIT="${LIGHTNODE_REINSTALL_TASK_MAX_WAIT:-3600}"
LIGHTNODE_PACKAGE_CODE="${LIGHTNODE_PACKAGE_CODE:-}"
LIGHTNODE_PACKAGE_TIER="${LIGHTNODE_PACKAGE_TIER:-3}"
LIGHTNODE_TARGET_CPU="${LIGHTNODE_TARGET_CPU:-2}"
LIGHTNODE_TARGET_MEMORY_MB="${LIGHTNODE_TARGET_MEMORY_MB:-4096}"
LIGHTNODE_STRICT_RECOMMENDED_SPEC="${LIGHTNODE_STRICT_RECOMMENDED_SPEC:-true}"
LIGHTNODE_LIST_PARALLELISM="${LIGHTNODE_LIST_PARALLELISM:-6}"
LIGHTNODE_LIST_PAGE_SIZE="${LIGHTNODE_LIST_PAGE_SIZE:-50}"

# ============================================================================
# Low-level API helpers
# ============================================================================
lightnode_request() {
    local method="$1" endpoint="$2" data="${3:-}"
    if [[ -z "${LIGHTNODE_TOKEN:-}" ]]; then
        log_error "[lightnode] LIGHTNODE_TOKEN is required"
        return 2
    fi
    local args=(-s -w "\n%{http_code}" --max-time 120
        -H "x-open-token: ${LIGHTNODE_TOKEN}"
        -H "Content-Type: application/json"
        -X "${method}")
    [[ -n "$data" ]] && args+=(-d "$data")
    curl "${args[@]}" "${LIGHTNODE_API_BASE}${endpoint}"
}

lightnode_parse_body() { echo "$1" | sed '$d'; }
lightnode_parse_code() { echo "$1" | tail -1; }

_lightnode_generate_password() {
    python3 - <<'PY'
import secrets
import string

rng = secrets.SystemRandom()
chars = [rng.choice(string.ascii_lowercase), rng.choice(string.ascii_uppercase), rng.choice(string.digits), rng.choice("()`~!@#$*-+={}[]:;,.?/")]
alphabet = string.ascii_letters + string.digits + "()`~!@#$*-+={}[]:;,.?/"
chars.extend(rng.choice(alphabet) for _ in range(20))
rng.shuffle(chars)
print("".join(chars))
PY
}

lightnode_get_regions() { lightnode_request "GET" "/region/list"; }
lightnode_get_packages() {
    local region="${1:-${LIGHTNODE_REGION}}" zone="${2:-${LIGHTNODE_ZONE}}"
    local qs=""
    [[ -n "$region" ]] && qs="regionCode=${region}"
    [[ -n "$zone" ]] && qs="${qs:+${qs}&}zoneCode=${zone}"
    [[ -n "$qs" ]] && qs="?${qs}"
    lightnode_request "GET" "/package/list${qs}"
}
lightnode_get_images() {
    local region="${1:-${LIGHTNODE_REGION}}"
    local qs="pageSize=50"
    [[ -n "$region" ]] && qs="${qs}&regionCode=${region}&imageType=System"
    lightnode_request "GET" "/image/list?${qs}"
}
lightnode_get_ssh_keys() { lightnode_request "GET" "/sshKey/list"; }

lightnode_get_instance_detail() {
    lightnode_request "GET" "/instance/detail?ecsResourceUUID=$1"
}

lightnode_get_async_task() {
    lightnode_request "GET" "/asynctask/getResult?asyncTaskUUID=$1"
}

lightnode_list_instances_raw() {
    local region="${1:-${LIGHTNODE_REGION}}" zone="${2:-${LIGHTNODE_ZONE}}"
    local page="${3:-1}" page_size="${4:-50}"
    lightnode_request "GET" "/instance/list?page=${page}&pageSize=${page_size}&regionCode=${region}&zoneCode=${zone}"
}

# ============================================================================
# Internal helpers
# ============================================================================
_lightnode_auto_detect_region() {
    if [[ -n "${LIGHTNODE_REGION}" && -n "${LIGHTNODE_ZONE}" ]]; then
        return 0
    fi
    log_info "[lightnode] Auto-detecting available region..."
    local resp; resp=$(lightnode_get_regions)
    local body; body=$(lightnode_parse_body "$resp")
    local code; code=$(lightnode_parse_code "$resp")
    if [[ "$code" != "200" && "$code" != "202" ]]; then
        log_error "[lightnode] Failed to get regions (HTTP ${code})"
        return 1
    fi
    LIGHTNODE_REGION=$(echo "$body" | jq -r '.regions[0].regionCode // empty' 2>/dev/null)
    LIGHTNODE_ZONE=$(echo "$body" | jq -r '.regions[0].zones[0].zoneCode // empty' 2>/dev/null)
    if [[ -z "$LIGHTNODE_REGION" || -z "$LIGHTNODE_ZONE" ]]; then
        log_error "[lightnode] No regions available"
        return 1
    fi
    log_info "[lightnode] Using region=${LIGHTNODE_REGION} zone=${LIGHTNODE_ZONE}"
}

_lightnode_get_default_package() {
    local resp; resp=$(lightnode_get_packages)
    local body; body=$(lightnode_parse_body "$resp")
    local code; code=$(lightnode_parse_code "$resp")
    if [[ "$code" != "200" && "$code" != "202" ]]; then
        log_error "[lightnode] Failed to get packages (HTTP ${code})"
        return 1
    fi
    local target_cpu="${LIGHTNODE_TARGET_CPU:-2}"
    local target_memory="${LIGHTNODE_TARGET_MEMORY_MB:-4096}"
    local tier="${LIGHTNODE_PACKAGE_TIER:-3}"
    local strict="${LIGHTNODE_STRICT_RECOMMENDED_SPEC:-true}"
    [[ "$target_cpu" =~ ^[0-9]+$ ]] || target_cpu=2
    [[ "$target_memory" =~ ^[0-9]+$ ]] || target_memory=4096
    [[ "$tier" =~ ^[0-9]+$ && "$tier" -gt 0 ]] || tier=3
    [[ "$strict" == "true" || "$strict" == "false" ]] || strict=true
    local compact_cpu=1 compact_memory=2048
    if declare -f worker_resource_requirements >/dev/null 2>&1; then
        local required_cpu required_memory _required_disk _require_kvm
        read -r required_cpu required_memory _required_disk _require_kvm < <(worker_resource_requirements "${ENV_TYPE:-docker}")
        read -r compact_cpu compact_memory _required_disk _require_kvm < <(worker_resource_requirements "${ENV_TYPE:-docker}" "${INSTANCE_TYPES:-both}" compact)
        if (( required_cpu > target_cpu || required_memory > target_memory )); then
            (( required_cpu > target_cpu )) && target_cpu="$required_cpu"
            (( required_memory > target_memory )) && target_memory="$required_memory"
            log_info "[lightnode] Raised package floor for ${ENV_TYPE:-docker}/${INSTANCE_TYPES:-both} to ${target_cpu}C/${target_memory}MB"
        fi
    fi

    local package_code
    package_code=$(printf '%s' "$body" | jq -r 2>/dev/null \
        --arg region "${LIGHTNODE_REGION}" \
        --arg zone "${LIGHTNODE_ZONE}" \
        --arg explicit "${LIGHTNODE_PACKAGE_CODE}" \
        --arg strict "$strict" \
        --arg downsize "${ACTION_TEST_ALLOW_WORKER_DOWNSIZE:-true}" \
        --argjson target_cpu "$target_cpu" \
        --argjson target_memory "$target_memory" \
        --argjson compact_cpu "$compact_cpu" \
        --argjson compact_memory "$compact_memory" \
        --argjson tier "$tier" '
def package_code: .packageCode // .code // .id // empty;
def package_list: ((.packages // .data.packages // .data.list // .data // []) | if type == "array" then . else [] end);
def number_from(v):
  if v == null then null
  elif (v | type) == "number" then v
  else (try ((v | tostring) | capture("(?<n>[0-9]+(\\.[0-9]+)?)").n | tonumber) catch null)
  end;
def cpu_cores:
  number_from(.cpu // .cpuCore // .cpuCores // .core // .cores // .vcpu // .vCPU // .cpuCount // .specCpu // .cpuNum);
def memory_mb:
  (.memoryMB // .memoryMb // .ramMB // .ramMb // .memorySizeMB // .memorySizeMb // .memoryInMb // .ramInMb) as $mb
  | if number_from($mb) != null then number_from($mb)
    else (.memoryGB // .memoryGb // .ramGB // .ramGb // .memorySizeGB // .memorySizeGb) as $gb
      | if number_from($gb) != null then (number_from($gb) * 1024)
        else (.memory // .mem // .ram // .memorySize // .specMemory) as $m
          | if ($m | type) == "number" then (if $m <= 128 then ($m * 1024) else $m end)
            else ($m | tostring | ascii_downcase) as $s
              | if ($s | test("[0-9]+(\\.[0-9]+)?\\s*(g|gb|gib)")) then (($s | capture("(?<n>[0-9]+(\\.[0-9]+)?)").n | tonumber) * 1024)
                elif ($s | test("[0-9]+(\\.[0-9]+)?\\s*(m|mb|mib)")) then ($s | capture("(?<n>[0-9]+(\\.[0-9]+)?)").n | tonumber)
                else null
                end
          end
      end
  end;
def region_match:
  ($region == "" or ((has("regionCode") or has("region")) | not) or ((.regionCode // .region // "") == $region));
def zone_match:
  ($zone == "" or ((has("zoneCode") or has("zone")) | not) or ((.zoneCode // .zone // "") == $zone));
(package_list | map(select(region_match and zone_match))) as $pkgs
| (if $explicit != "" then
    ($pkgs
      | map(select(package_code == $explicit))
      | map(select(((cpu_cores >= $target_cpu) and (memory_mb >= $target_memory)) or
                   ($downsize == "true" and (cpu_cores >= $compact_cpu) and (memory_mb >= $compact_memory))))
      | .[0]
      | package_code)
  else empty end) //
  (if $explicit == "" or $downsize == "true" then
    (($pkgs | map(select((cpu_cores == $target_cpu) and (memory_mb == $target_memory)))[0] | package_code) //
     (if $strict != "true" then ($pkgs | map(select((cpu_cores >= $target_cpu) and (memory_mb >= $target_memory))) | sort_by(cpu_cores, memory_mb) | ((.[($tier - 1)] // .[0]) | package_code)) else null end) //
     ($pkgs | map(select((cpu_cores >= $target_cpu) and (memory_mb >= $target_memory))) | sort_by(cpu_cores, memory_mb) | .[0] | package_code) //
     (if $downsize == "true" then ($pkgs | map(select((cpu_cores >= $compact_cpu) and (memory_mb >= $compact_memory))) | sort_by(memory_mb, cpu_cores) | last | package_code) else empty end) //
     empty)
  else empty end)
') || package_code=""

    if [[ -z "$package_code" ]]; then
        if [[ -n "${LIGHTNODE_PACKAGE_CODE}" ]]; then
            log_error "[lightnode] Configured LIGHTNODE_PACKAGE_CODE is unavailable or cannot run the enabled resource profiles in region=${LIGHTNODE_REGION} zone=${LIGHTNODE_ZONE}"
        else
            log_error "[lightnode] No usable package for the enabled resource profiles in region=${LIGHTNODE_REGION} zone=${LIGHTNODE_ZONE}"
        fi
        return 75
    fi
    log_info "[lightnode] Using package=${package_code} (preferred=${target_cpu}C/${target_memory}MB tier=${tier}, downsize=${ACTION_TEST_ALLOW_WORKER_DOWNSIZE:-true}); actual resources will be checked before installation"
    echo "$package_code"
}

_lightnode_get_cheapest_package() {
    _lightnode_get_default_package "$@"
}

_lightnode_get_image_uuid() {
    local name="${1:-debian}"
    local resp; resp=$(lightnode_get_images)
    local body; body=$(lightnode_parse_body "$resp")
    # Match against osDistroVersion (the canonical OS field, e.g. "Debian") OR imageName.
    # The API docs show imageName is a user-defined display name; osDistroVersion is the
    # actual OS distribution string reliably set by the platform.
    echo "$body" | jq -r "[.images[]? | select((.osDistroVersion // \"\" | test(\"${name}\";\"i\")) or (.imageName // \"\" | test(\"${name}\";\"i\")))][0].imageResourceUUID // empty" 2>/dev/null
}

# Some successful task responses omit "success". Explicit failures, HTML
# error pages and missing identifiers must never become successful actions.
_lightnode_response_body() {
    local response="$1" code
    code=$(lightnode_parse_code "$response")
    [[ "$code" == 200 || "$code" == 202 ]] || return 1
    lightnode_parse_body "$response" | jq -sce 2>/dev/null '
        select(length == 1) | .[0]
        | select(type == "object" and (has("success") == false or .success == true))
        | select((.httpStatus // 200 | tostring) as $s | $s == "200" or $s == "202" or $s == "OK" or $s == "ACCEPTED")
    ' || return 1
}

_lightnode_task_uuid() {
    jq -er '.asyncTaskInfo.asyncTaskUUID // .asyncTaskUUID | select(type=="string" and test("^[a-zA-Z0-9_-]+$"))' <<< "$1" 2>/dev/null
}

_lightnode_wait_async_task() {
    local task_uuid="$1" max="${2:-$LIGHTNODE_TASK_MAX_WAIT}" interval="${3:-15}" elapsed=0
    local resp body result start=$SECONDS
    [[ "$task_uuid" =~ ^[a-zA-Z0-9_-]+$ ]] || return 1
    log_info "[lightnode] Waiting for async task ${task_uuid} (max ${max}s)..."
    while (( elapsed < max )); do
        if resp=$(lightnode_get_async_task "$task_uuid") && body=$(_lightnode_response_body "$resp"); then
            result=$(jq -r '.asyncTaskInfo.processResult // empty' <<< "$body") || return 1
            case "$result" in
                SUCCESS) log_success "[lightnode] Task $task_uuid completed"; return 0 ;;
                FAIL|FAILED|CANCEL|CANCELED|CANCELLED) log_error "[lightnode] Task $task_uuid failed ($result)"; return 1 ;;
            esac
        else
            log_warning "[lightnode] Cannot verify task $task_uuid yet"
        fi
        sleep "$interval"
        elapsed=$((SECONDS - start))
    done
    log_error "[lightnode] Task $task_uuid timed out after ${max}s"
    return 1
}

_lightnode_action() {
    local action="$1" data="$2" max="$3" resp body task_uuid
    if ! resp=$(lightnode_request POST "/instance/$action" "$data") ||
       ! body=$(_lightnode_response_body "$resp") ||
       ! task_uuid=$(_lightnode_task_uuid "$body"); then
        log_error "[lightnode] $action failed or returned no task (HTTP $(lightnode_parse_code "${resp:-}"))"
        return 1
    fi
    _lightnode_wait_async_task "$task_uuid" "$max"
}

_lightnode_connection_info() {
    local id="$1" resp body attempt
    for attempt in 1 2 3 4 5; do
        if resp=$(lightnode_get_instance_detail "$id") && body=$(_lightnode_response_body "$resp") &&
           LN_PASSWORD="$LIGHTNODE_PASSWORD" jq -ce --arg id "$id" 2>/dev/null '
               .instance | select(.ecsResourceUUID == $id and (.publicIpAddress | type == "string" and length > 0))
               | {instance_id:$id, ipv4:.publicIpAddress, password:env.LN_PASSWORD, ssh_user:(.sysAccount // "root"), platform:"lightnode"}
           ' <<< "$body"; then
            return 0
        fi
        (( attempt == 5 )) || sleep 5
    done
    log_error "[lightnode] Cannot verify address for $id"
    return 1
}

_lightnode_cleanup_partial() {
    local id="$1"
    if should_skip_delete lightnode; then
        log_warning "[lightnode] Preserving incomplete instance $id for inspection"
    elif ! lightnode_platform_delete_instance "$id"; then
        log_error "[lightnode] Cleanup of $id unconfirmed. Check this resource before retrying."
        return 1
    fi
}

# ============================================================================
# Standard Platform Interface Implementation
# ============================================================================

lightnode_platform_init() {
    if [[ -z "${LIGHTNODE_TOKEN:-}" ]]; then
        log_error "[lightnode] LIGHTNODE_TOKEN is required"
        return 1
    fi
    if [[ -z "${LIGHTNODE_PASSWORD:-}" ]]; then
        LIGHTNODE_PASSWORD=$(_lightnode_generate_password) || {
            log_error "[lightnode] Could not generate a LightNode password"
            return 1
        }
        export LIGHTNODE_PASSWORD
        log_info "[lightnode] Generated a per-run password for test instances"
    fi
    _lightnode_auto_detect_region || return 1
    # Verify at least one usable OS image exists in the selected region
    local image_uuid; image_uuid=$(_lightnode_get_image_uuid "debian")
    if [[ -z "$image_uuid" ]]; then
        image_uuid=$(_lightnode_get_image_uuid "ubuntu")
        if [[ -z "$image_uuid" ]]; then
            log_error "[lightnode] No debian or ubuntu images available in region ${LIGHTNODE_REGION}"
            return 1
        fi
        log_info "[lightnode] No debian image found; ubuntu image available as fallback"
    fi
    # LightNode supports password auth - write password for SSH
    PLATFORM_SSH_PASSWORD="${LIGHTNODE_PASSWORD}"
    # Also support SSH key if LIGHTNODE_PRIVATE_KEY is set
    if [[ -n "${LIGHTNODE_PRIVATE_KEY:-}" ]]; then
        PLATFORM_SSH_KEY_FILE=$(mktemp /tmp/platform_ssh_key_XXXXXX.pem)
        chmod 600 "${PLATFORM_SSH_KEY_FILE}"
        printf '%s\n' "${LIGHTNODE_PRIVATE_KEY}" > "${PLATFORM_SSH_KEY_FILE}"
    fi
    log_info "[lightnode] Platform initialized"
    return 0
}

lightnode_platform_create_instance() {
    local env_type="$1"
    [[ -n "${LIGHTNODE_PASSWORD:-}" ]] || { log_error "[lightnode] LIGHTNODE_PASSWORD is required"; return 2; }
    log_info "[lightnode] Creating instance: env=${env_type}"
    local package_code package_rc=0
    package_code=$(_lightnode_get_default_package) || package_rc=$?
    if (( package_rc != 0 )) || [[ -z "$package_code" ]]; then
        PLATFORM_LAST_ERROR="resource_exhausted"
        log_error "[lightnode] No package satisfies the worker resource budget"
        (( package_rc == 0 )) && package_rc=75
        return "$package_rc"
    fi
    local os_name="debian"
    [[ "${env_type}" == "lxd" ]] && os_name="ubuntu"
    local image_uuid; image_uuid=$(_lightnode_get_image_uuid "${os_name}")
    [[ -z "$image_uuid" ]] && { log_error "[lightnode] No ${os_name} image found"; return 1; }
    local name_prefix="${PLATFORM_INSTANCE_NAME_PREFIX:-ci-test-${env_type}}"
    name_prefix=$(printf '%s' "$name_prefix" | tr -c 'A-Za-z0-9-' '-' | sed 's/--*/-/g; s/^-//; s/-$//')
    [[ -z "$name_prefix" ]] && name_prefix="ci-test"
    local instance_name
    instance_name="${name_prefix}-$(date +%Y%m%d%H%M%S)-$$"
    local data resp body task_uuid ecs_uuid
    data=$(LN_PASSWORD="$LIGHTNODE_PASSWORD" jq -cn --arg code "$package_code" --arg region "$LIGHTNODE_REGION" \
        --arg zone "$LIGHTNODE_ZONE" --arg name "$instance_name" --arg image "$image_uuid" --arg key "${LIGHTNODE_SSH_KEY_UUID:-}" '
        {packageConfig:({packageCode:$code, regionCode:$region, zoneCode:$zone, instanceName:$name,
        imageResourceUUID:$image, password:env.LN_PASSWORD} + (if $key=="" then {} else {sshKeyUUID:$key} end))}') || return 1
    if ! resp=$(lightnode_request POST /instance/create "$data") ||
       ! body=$(_lightnode_response_body "$resp") ||
       ! ecs_uuid=$(jq -er 2>/dev/null '.asyncTaskInfo.ecsResourceUUID | select(type=="string" and test("^[a-zA-Z0-9_-]+$"))' <<< "$body"); then
        log_error "[lightnode] Could not confirm creation of $instance_name (HTTP $(lightnode_parse_code "${resp:-}"))"
        return 1
    fi
    log_success "[lightnode] Instance creation requested: $ecs_uuid"
    if ! task_uuid=$(_lightnode_task_uuid "$body") || ! _lightnode_wait_async_task "$task_uuid" "$LIGHTNODE_CREATE_TASK_MAX_WAIT"; then
        _lightnode_cleanup_partial "$ecs_uuid" || return 1
        export PLATFORM_LAST_ERROR="resource_exhausted"
        return 1
    fi
    if ! _lightnode_connection_info "$ecs_uuid"; then
        _lightnode_cleanup_partial "$ecs_uuid" || return 1
        return 1
    fi
}

lightnode_platform_delete_instance() {
    local id="$1"
    if should_skip_delete lightnode; then
        log_info "[lightnode] Preserving instance $id under the configured deletion policy"
        return 0
    fi
    [[ "$id" =~ ^[a-zA-Z0-9_-]+$ ]] || return 1
    log_info "[lightnode] Releasing instance $id..."
    _lightnode_action release "{\"ecsResourceUUID\":\"$id\"}" "$LIGHTNODE_STOP_TASK_MAX_WAIT"
}

lightnode_platform_restart_instance() {
    local id="$1"
    [[ "$id" =~ ^[a-zA-Z0-9_-]+$ ]] || return 1
    log_info "[lightnode] Restarting instance $id for transport recovery..."
    _lightnode_action restart "{\"ecsResourceUUID\":\"$id\"}" "$LIGHTNODE_RESTART_TASK_MAX_WAIT"
}

# Some regions omit packageCode from both instance list and detail. Infer a
# package only if the complete resource and billing tuple has one exact match.
_lightnode_instance_package_code() {
    local detail="$1" code region zone resp packages
    code=$(jq -r '.instance.packageCode // .instance.packageConfig.packageCode // empty' <<<"$detail") || return 1
    if [[ -n "$code" ]]; then
        printf '%s\n' "$code"
        return 0
    fi
    region=$(jq -er '.instance.regionCode | strings | select(length > 0)' <<<"$detail") || return 1
    zone=$(jq -er '.instance.zoneCode | strings | select(length > 0)' <<<"$detail") || return 1
    resp=$(lightnode_get_packages "$region" "$zone") || return 1
    packages=$(_lightnode_response_body "$resp") || return 1
    jq -er --argjson detail "$detail" 2>/dev/null '
        def same($a;$b): ($a != null and $b != null and ($a|tonumber) == ($b|tonumber));
        $detail.instance as $vm
        | [.packages[] | select(.regionCode == $vm.regionCode and .zoneCode == $vm.zoneCode
            and same(.cpu;$vm.cpu) and same(.memory;$vm.memory)
            and same(.systemDiskSize;$vm.systemDiskSize) and same(.dataDiskSize;$vm.dataDiskSize)
            and ((.publicIpChargeMode == "PayByTraffic" and $vm.internetChargeType == "PAY_BY_TRAFFIC" and same(.freeFlow;$vm.freeFlow))
              or (.publicIpChargeMode == "PayByBandwidth" and $vm.internetChargeType == "PAY_BY_BANDWIDTH" and same(.bandwidth;$vm.bandwidth))))
            | .packageCode] | unique | select(length == 1) | .[0] | strings | select(length > 0)
    ' <<<"$packages" || return 1
}

lightnode_platform_reinstall_instance() {
    local id="$1" os_name="${2:-debian}" chk_resp chk_body
    [[ "$id" =~ ^[a-zA-Z0-9_-]+$ ]] || return 1
    [[ -n "${LIGHTNODE_PASSWORD:-}" ]] || { log_error "[lightnode] LIGHTNODE_PASSWORD is required"; return 2; }
    log_info "[lightnode] Reinstalling instance $id with $os_name..."
    if ! chk_resp=$(lightnode_get_instance_detail "$id") ||
       ! chk_body=$(_lightnode_response_body "$chk_resp") ||
       ! jq -e --arg id "$id" '.instance.ecsResourceUUID == $id' <<< "$chk_body" >/dev/null 2>/dev/null; then
        log_error "[lightnode] Cannot verify existing instance $id before reinstall"
        return 1
    fi

    if [[ "${LIGHTNODE_STRICT_RECOMMENDED_SPEC:-true}" == "true" ]]; then
        local required_package current_package
        required_package=$(_lightnode_get_default_package) || return 1
        current_package=$(_lightnode_instance_package_code "$chk_body") || current_package=""
        if [[ -z "$current_package" || "$current_package" != "$required_package" ]]; then
            log_warning "[lightnode] Existing instance ${id} package '${current_package:-unknown}' does not match required package '${required_package}'; refusing to reuse it"
            return 1
        fi
    fi

    # Resolve the replacement before stopping a running worker.
    local image_uuid data cur_status
    image_uuid=$(_lightnode_get_image_uuid "$os_name") || return 1
    [[ -n "$image_uuid" ]] || { log_error "[lightnode] No $os_name image found"; return 1; }
    data=$(LN_PASSWORD="$LIGHTNODE_PASSWORD" jq -cn --arg id "$id" --arg image "$image_uuid" --arg region "$LIGHTNODE_REGION" \
        --arg key "${LIGHTNODE_SSH_KEY_UUID:-}" '{ecsResourceUUID:$id, password:env.LN_PASSWORD, imageResourceUUID:$image,
        sshKeyResourceUUID:(if $key=="" then null else $key end), regionCode:$region}') || return 1
    cur_status=$(jq -er '.instance.ecsStatus | ascii_upcase' <<< "$chk_body") || return 1
    if [[ "$cur_status" != STOPPED ]]; then
        _lightnode_action stop "{\"ecsResourceUUID\":\"$id\",\"forceStop\":true}" "$LIGHTNODE_STOP_TASK_MAX_WAIT" || return 1
    fi
    _lightnode_action reinstallSystem "$data" "$LIGHTNODE_REINSTALL_TASK_MAX_WAIT" || return 1
    _lightnode_connection_info "$id"
}

lightnode_platform_list_instances() {
    local regions_resp regions_body regions_code
    regions_resp=$(lightnode_get_regions)
    regions_body=$(lightnode_parse_body "$regions_resp")
    regions_code=$(lightnode_parse_code "$regions_resp")
    if [[ "$regions_code" != "200" && "$regions_code" != "202" ]]; then
        log_error "[lightnode] Failed to enumerate regions while listing account instances (HTTP ${regions_code})"
        return 1
    fi

    local tmp_dir pair_file
    tmp_dir=$(mktemp -d /tmp/lightnode_instances_XXXXXX)
    pair_file="${tmp_dir}/regions.tsv"
    printf '%s' "$regions_body" | jq -r '.regions[]? | [.regionCode, (.zones[]?.zoneCode // "")] | @tsv' 2>/dev/null > "$pair_file"

    local parallelism="${LIGHTNODE_LIST_PARALLELISM:-6}"
    [[ "$parallelism" =~ ^[0-9]+$ && "$parallelism" -gt 0 ]] || parallelism=6
    local page_size="${LIGHTNODE_LIST_PAGE_SIZE:-50}"
    [[ "$page_size" =~ ^[0-9]+$ && "$page_size" -gt 0 && "$page_size" -le 50 ]] || page_size=50
    local index=0 batch_count=0 failed=0 region zone pid
    local pids=()
    while IFS=$'\t' read -r region zone; do
        [[ -n "$region" && -n "$zone" ]] || continue
        index=$((index + 1))
        (
            zone_dir="${tmp_dir}/zone-${index}"
            mkdir -p "$zone_dir"
            local_resp=$(lightnode_list_instances_raw "$region" "$zone" 1 "$page_size")
            local_code=$(lightnode_parse_code "$local_resp")
            if [[ "$local_code" != "200" && "$local_code" != "202" ]]; then
                exit 1
            fi
            local_body=$(lightnode_parse_body "$local_resp")
            printf '%s' "$local_body" > "${zone_dir}/1.json"
            row_count=$(printf '%s' "$local_body" | jq -r '(.rowCount // (.instances | length) // 0) | tonumber? // 0' 2>/dev/null)
            [[ "$row_count" =~ ^[0-9]+$ ]] || exit 1
            page_count=$(((row_count + page_size - 1) / page_size))
            [[ "$page_count" -gt 0 ]] || page_count=1
            for ((page = 2; page <= page_count; page++)); do
                local_resp=$(lightnode_list_instances_raw "$region" "$zone" "$page" "$page_size")
                local_code=$(lightnode_parse_code "$local_resp")
                if [[ "$local_code" != "200" && "$local_code" != "202" ]]; then
                    exit 1
                fi
                lightnode_parse_body "$local_resp" > "${zone_dir}/${page}.json"
            done
            if ! jq -cs '{instances: [.[] | .instances[]?]}' "${zone_dir}"/*.json > "${tmp_dir}/page-${index}.json" 2>/dev/null; then
                exit 1
            fi
            rm -rf "$zone_dir"
        ) &
        pids+=("$!")
        batch_count=$((batch_count + 1))
        if [[ "$batch_count" -ge "$parallelism" ]]; then
            for pid in "${pids[@]}"; do
                wait "$pid" || failed=1
            done
            pids=()
            batch_count=0
        fi
    done < "$pair_file"
    for pid in "${pids[@]}"; do
        wait "$pid" || failed=1
    done

    if [[ "$failed" -ne 0 ]]; then
        rm -rf "$tmp_dir"
        log_error "[lightnode] Failed to list instances from one or more regions; refusing to use a partial account view"
        return 1
    fi

    local page_files=("${tmp_dir}"/page-*.json)
    if [[ ! -e "${page_files[0]}" ]]; then
        rm -rf "$tmp_dir"
        printf '[]\n'
        return 0
    fi

    jq -cs 2>/dev/null '[.[] | .instances[]? | {
        instance_id: .ecsResourceUUID,
        ipv4: .publicIpAddress,
        status: .ecsStatus,
        name: .instanceName,
        region: .regionCode,
        zone: .zoneCode,
        package_code: .packageCode,
        cpu: (.cpu // .cpuCore // .cpuCores),
        memory: (.memory // .memoryMB // .memoryMb)
    }]' "${page_files[@]}"
    local result=$?
    rm -rf "$tmp_dir"
    return "$result"
}

lightnode_platform_ssh_exec() {
    local ip="$1" cmd="$2" timeout="${3:-300}"
    local ssh_user; ssh_user=$(get_platform_ssh_user "lightnode")
    local local_timeout=$((timeout + 120))
    if [[ -n "${PLATFORM_SSH_KEY_FILE:-}" && -f "${PLATFORM_SSH_KEY_FILE}" ]]; then
        local ssh_cmd=(ssh -i "${PLATFORM_SSH_KEY_FILE}" \
            -o StrictHostKeyChecking=no \
            -o UserKnownHostsFile=/dev/null \
            -o IdentitiesOnly=yes \
            -o ConnectTimeout=30 -o ServerAliveInterval=30 -o ServerAliveCountMax=20 \
            -o BatchMode=yes \
            "${ssh_user}@${ip}" \
            "timeout ${timeout} bash -c $(printf '%q' "${cmd}")")
        if command -v timeout >/dev/null 2>&1; then
            timeout "${local_timeout}" "${ssh_cmd[@]}"
        else
            "${ssh_cmd[@]}"
        fi
    elif [[ -n "${PLATFORM_SSH_PASSWORD:-}" ]]; then
        local ssh_cmd=(sshpass -e ssh \
            -o StrictHostKeyChecking=no \
            -o UserKnownHostsFile=/dev/null \
            -o ConnectTimeout=30 -o ServerAliveInterval=30 -o ServerAliveCountMax=20 \
            -o PreferredAuthentications=password \
            -o PubkeyAuthentication=no \
            -o NumberOfPasswordPrompts=3 \
            "${ssh_user}@${ip}" \
            "timeout ${timeout} bash -c $(printf '%q' "${cmd}")")
        if command -v timeout >/dev/null 2>&1; then
            SSHPASS="${PLATFORM_SSH_PASSWORD}" timeout "${local_timeout}" "${ssh_cmd[@]}"
        else
            SSHPASS="${PLATFORM_SSH_PASSWORD}" "${ssh_cmd[@]}"
        fi
    else
        log_error "[lightnode] No SSH credentials available"
        return 1
    fi
}

lightnode_platform_wait_ssh() {
    local ip="$1" max="${2:-300}" interval="${3:-10}" elapsed=0
    local ssh_user; ssh_user=$(get_platform_ssh_user "lightnode")
    local start_ts; start_ts=$(date +%s)
    local last_error="" last_rc=0
    log_info "[lightnode] Waiting for SSH on ${ip} (max ${max}s)..."
    while [[ $elapsed -lt $max ]]; do
        local ssh_error="" ssh_rc=0 auth_mode="key"
        if [[ -n "${PLATFORM_SSH_KEY_FILE:-}" && -f "${PLATFORM_SSH_KEY_FILE}" ]]; then
            local ssh_cmd=(ssh -i "${PLATFORM_SSH_KEY_FILE}" \
                -o StrictHostKeyChecking=no -o UserKnownHostsFile=/dev/null \
                -o ConnectTimeout=8 -o ConnectionAttempts=1 \
                -o ServerAliveInterval=8 -o ServerAliveCountMax=1 -o BatchMode=yes -o IdentitiesOnly=yes \
                "${ssh_user}@${ip}" "echo ok")
            if command -v timeout >/dev/null 2>&1; then
                ssh_error=$(timeout 20 "${ssh_cmd[@]}" 2>&1) || ssh_rc=$?
            else
                ssh_error=$("${ssh_cmd[@]}" 2>&1) || ssh_rc=$?
            fi
        elif [[ -n "${PLATFORM_SSH_PASSWORD:-}" ]]; then
            auth_mode="password"
            if ! command -v sshpass >/dev/null 2>&1; then
                log_error "[lightnode] Password SSH requires sshpass; install it before retrying"
                return 1
            fi
            local ssh_cmd=(sshpass -e ssh \
                -o StrictHostKeyChecking=no -o UserKnownHostsFile=/dev/null \
                -o ConnectTimeout=8 -o ConnectionAttempts=1 \
                -o ServerAliveInterval=8 -o ServerAliveCountMax=1 \
                -o PreferredAuthentications=password \
                -o PubkeyAuthentication=no \
                -o NumberOfPasswordPrompts=1 \
                "${ssh_user}@${ip}" "echo ok")
            if command -v timeout >/dev/null 2>&1; then
                ssh_error=$(SSHPASS="${PLATFORM_SSH_PASSWORD}" timeout 20 "${ssh_cmd[@]}" 2>&1) || ssh_rc=$?
            else
                ssh_error=$(SSHPASS="${PLATFORM_SSH_PASSWORD}" "${ssh_cmd[@]}" 2>&1) || ssh_rc=$?
            fi
        else
            log_error "[lightnode] No SSH credentials available; cannot probe ${ip}"
            return 1
        fi
        if [[ $ssh_rc -eq 0 ]]; then
            log_success "[lightnode] SSH ready on ${ip}"
            return 0
        fi
        if [[ -n "${PLATFORM_SSH_PASSWORD:-}" ]]; then
            ssh_error=${ssh_error//"$PLATFORM_SSH_PASSWORD"/[REDACTED]}
        fi
        ssh_error="auth=${auth_mode}: ${ssh_error:-no SSH diagnostic output}"
        if [[ "$ssh_error" != "$last_error" || "$ssh_rc" != "$last_rc" ]]; then
            log_debug "[lightnode] SSH not ready on ${ip} (exit=${ssh_rc}, ${elapsed}/${max}s): ${ssh_error}"
        fi
        last_error="$ssh_error"
        last_rc="$ssh_rc"
        sleep "${interval}"
        elapsed=$(($(date +%s) - start_ts))
    done
    log_error "[lightnode] SSH timeout on ${ip} after ${max}s (last exit=${last_rc}): ${last_error}"
    return 1
}
