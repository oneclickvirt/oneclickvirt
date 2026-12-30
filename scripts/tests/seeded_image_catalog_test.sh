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

# Keep the API contract's minimums in step with every URL compiled into the
# default catalogue. Otherwise a few missing versions can silently pass the
# runtime check even though the controller still advertises those versions.
python3 - "$root/server/source/default.go" "$root/action_tests/modules/08_system_images.sh" <<'PY'
import re
import sys
from pathlib import Path

defaults_path, action_path = map(Path, sys.argv[1:])
defaults = {
    line.strip()
    for line in defaults_path.read_text().splitlines()
    if line.strip().startswith(("https://", "docker://"))
}
action = action_path.read_text()
match = re.search(
    r"<<'MOBILE_IMAGE_EXPECTATIONS'\n(.*?)\nMOBILE_IMAGE_EXPECTATIONS\n",
    action,
    re.DOTALL,
)
if not match:
    raise SystemExit("image catalog expectation heredoc is missing")
rows = [line.split("|") for line in match.group(1).splitlines() if line.strip()]
if not rows:
    raise SystemExit("image catalog contract has no expectations")

for row in rows:
    if len(row) != 6:
        raise SystemExit(f"malformed image catalog expectation: {row!r}")
    family, _os, _kind, prefix, minimum, _pairs = row
    try:
        minimum = int(minimum)
    except ValueError:
        raise SystemExit(f"{family}: invalid URL minimum {minimum!r}")
    count = sum(url.startswith(prefix) for url in defaults)
    if count == 0:
        raise SystemExit(f"{family}: no default catalogue URLs match {prefix!r}")
    if minimum != count:
        raise SystemExit(
            f"{family}: action minimum is {minimum}, but the default catalogue has {count} URLs"
        )
print(f"{len(rows)} seeded image family minima match the compiled URL catalogue")
PY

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
