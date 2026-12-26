#!/usr/bin/env bash
set -euo pipefail

repo_root="$(cd "$(dirname "${BASH_SOURCE[0]}")/../.." && pwd)"
# shellcheck source=action_tests/common/platforms/lightnode_api.sh
source "${repo_root}/action_tests/common/platforms/lightnode_api.sh"

log_info() { :; }
log_success() { :; }
log_warning() { :; }
log_error() { :; }
log_debug() { :; }

if LIGHTNODE_TOKEN="" lightnode_request GET /region/list >/dev/null 2>&1; then
    echo "request unexpectedly accepted an empty API token" >&2
    exit 1
fi

valid_response=$(_lightnode_response_body $'{"success":true,"httpStatus":202,"asyncTaskInfo":{"asyncTaskUUID":"task_123"}}\n202')
[[ "$(_lightnode_task_uuid "$valid_response")" == "task_123" ]]
if _lightnode_response_body $'{"success":false,"httpStatus":202}\n202' >/dev/null 2>&1; then
    echo "request unexpectedly accepted an explicit API failure" >&2
    exit 1
fi

for invalid in $'<html>bad gateway</html>\n200' $'{"success":true}{"success":true}\n202' $'null\n200'; do
    if _lightnode_response_body "$invalid" >/dev/null; then exit 1; fi
done

generated_password=$(_lightnode_generate_password)
[[ ${#generated_password} -ge 20 && ${#generated_password} -le 30 ]]
[[ "$generated_password" =~ [a-z] && "$generated_password" =~ [A-Z] && "$generated_password" =~ [0-9] && "$generated_password" =~ [^a-zA-Z0-9] ]]

LIGHTNODE_PASSWORD='Test-only-aA3!password'
LIGHTNODE_REGION='jp-test-1'
LIGHTNODE_STRICT_RECOMMENDED_SPEC=false
LIGHTNODE_REINSTALL_TASK_MAX_WAIT=1
LIGHTNODE_REQUEST_CAPTURE="$(mktemp)"
trap 'rm -f "$LIGHTNODE_REQUEST_CAPTURE"' EXIT

lightnode_get_instance_detail() {
    printf '%s\n202' '{"success":true,"httpStatus":202,"instance":{"ecsResourceUUID":"test-instance","ecsStatus":"STOPPED"}}'
}
_lightnode_get_image_uuid() { printf 'img-test-ubuntu'; }
_lightnode_wait_async_task() { [[ "$1" == task_123 ]]; }
_lightnode_connection_info() { printf '{"instance_id":"%s","ipv4":"192.0.2.1","ssh_user":"root"}\n' "$1"; }
lightnode_request() {
    [[ "$1" == POST && "$2" == /instance/reinstallSystem ]]
    printf '%s' "$3" >"$LIGHTNODE_REQUEST_CAPTURE"
    printf '%s\n202' '{"success":true,"httpStatus":202,"asyncTaskInfo":{"asyncTaskUUID":"task_123"}}'
}

unset LIGHTNODE_SSH_KEY_UUID
result=$(lightnode_platform_reinstall_instance test-instance ubuntu)
[[ "$result" == *'"instance_id":"test-instance"'* ]]
jq -e 'has("sshKeyResourceUUID") and .sshKeyResourceUUID == null and .imageResourceUUID == "img-test-ubuntu"' \
    "$LIGHTNODE_REQUEST_CAPTURE" >/dev/null

LIGHTNODE_SSH_KEY_UUID='ssh-test-key'
result=$(lightnode_platform_reinstall_instance test-instance ubuntu)
jq -e '.sshKeyResourceUUID == "ssh-test-key"' "$LIGHTNODE_REQUEST_CAPTURE" >/dev/null

# The API can omit packageCode. Disk size, region and billing must still
# separate same-CPU packages, and an ambiguous match must never authorize reuse.
detail='{"instance":{"regionCode":"region","zoneCode":"zone","cpu":8,"memory":16,"systemDiskSize":50,"dataDiskSize":300,"internetChargeType":"PAY_BY_TRAFFIC","freeFlow":5000}}'
fixture_packages='{"success":true,"packages":[
{"packageCode":"bandwidth","regionCode":"region","zoneCode":"zone","cpu":8,"memory":16,"systemDiskSize":50,"dataDiskSize":300,"publicIpChargeMode":"PayByBandwidth","bandwidth":10},
{"packageCode":"traffic","regionCode":"region","zoneCode":"zone","cpu":8,"memory":16,"systemDiskSize":50,"dataDiskSize":300,"publicIpChargeMode":"PayByTraffic","freeFlow":5000}]}'
lightnode_get_packages() {
    [[ "$1" == region && "$2" == zone ]] || return 1
    printf '%s\n202' "$fixture_packages"
}
[[ "$(_lightnode_instance_package_code "$detail")" == traffic ]]
[[ "$(_lightnode_instance_package_code '{"instance":{"packageCode":"explicit"}}')" == explicit ]]
if _lightnode_instance_package_code "${detail/300/500}" >/dev/null; then exit 1; fi
if _lightnode_instance_package_code "${detail/5000/3000}" >/dev/null; then exit 1; fi
fixture_packages=$(jq '.packages += [(.packages[1] | .packageCode="other")]' <<<"$fixture_packages")
if _lightnode_instance_package_code "$detail" >/dev/null; then exit 1; fi
echo "LightNode API helper tests passed"
