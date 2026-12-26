#!/usr/bin/env bash
set -euo pipefail

root="$(cd "$(dirname "${BASH_SOURCE[0]}")/../.." && pwd)"
source "$root/action_tests/modules/08_system_images.sh"
failure=''
record_fail_result() { failure=$5; }
test_api() {
    [[ $2 == GET && $3 == '/api/v1/admin/system-images?osType=android&instanceType=container&page='* ]] || return 1
    case "$3" in
        *'&page=1&'*) echo '{"data":{"total":3,"list":[{"url":"docker://redroid/redroid:test","providerType":"docker","architecture":"amd64"},{"createdBy":42,"url":"docker://redroid/redroid:custom","providerType":"docker","architecture":"arm64"}]}}' ;;
        *'&page=2&'*) printf '%s\n' "$second" ;;
        *) return 1 ;;
    esac
}
check_redroid() {
    check_seeded_image_family images ReDroid android container docker://redroid/redroid: 1 docker/amd64,orbstack/amd64
}

second='{"data":{"total":3,"list":[{"url":"docker://redroid/redroid:test","providerType":"orbstack","architecture":"amd64"}]}}'
check_redroid
[[ -z $failure ]]
# The total number of rows stays correct, but one provider is duplicated.
second=${second/orbstack/docker}
if check_redroid || [[ "$failure" != *"redroid:test"* ]]; then exit 1; fi
second='{"data":{"total":3,"list":[]}}'
if check_redroid || [[ "$failure" != "invalid or empty page" ]]; then exit 1; fi
for second in '<html>gateway error</html>' '{"data":{"total":2,"list":[{}]}}' '{"data":{"total":3,"list":{}}}' '{"data":{"total":"3","list":[{}]}}'; do
    failure=''
    if check_redroid || [[ "$failure" != "invalid or empty page" ]]; then exit 1; fi
done
# A failing family also fails the combined contract, even if later families pass.
check_seeded_image_family() { [[ "$2" != ReDroid ]]; }
log_success() { :; }
if check_seeded_image_catalog images; then exit 1; fi
echo 'Seeded image catalog pagination and per-URL checks passed'
