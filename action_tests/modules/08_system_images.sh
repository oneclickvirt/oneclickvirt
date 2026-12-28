#!/bin/bash
# Module 08: System Image Management
# Dependencies: 01_init (ADMIN_TOKEN)

# The image API's free-text search does not cover URLs. For example, a
# ReDroid row is named "android-..." and has osType=android. Filter by
# structured fields, then verify every URL's provider/architecture pairs.
check_seeded_image_family() {
    local group="$1" family="$2" os="$3" kind="$4" prefix="$5" minimum="$6" pairs="$7"
    local title="Seeded image catalog ($family)"
    local endpoint="/api/v1/admin/system-images?osType=$os&instanceType=$kind"
    local page=1 response total rows='' chunk count=0 summary page_count
    while :; do
        response=$(test_api "$title page $page" GET "$endpoint&page=$page&pageSize=100" 200 "" "$group") || return 1
        if ! total=$(jq -ser 2>/dev/null 'select(length == 1) | .[0].data.total | numbers | select(. > 0 and . == floor)' <<<"$response") ||
            ! chunk=$(jq -ce 2>/dev/null '.data.list | arrays | select(length > 0)' <<<"$response") ||
            ! page_count=$(jq -er 2>/dev/null 'length' <<<"$chunk") ||
            [[ ! "$total" =~ ^[1-9][0-9]{0,9}$ || ! "$page_count" =~ ^[1-9][0-9]{0,2}$ ]] ||
            (( page_count > 100 || count + page_count > total )); then
            record_fail_result "$title" ASSERT "$endpoint" "nonempty catalog page $page" "invalid or empty page" "" "$group"
            return 1
        fi
        rows+="$chunk"$'\n'
        count=$((count + page_count))
        (( count < total )) || break
        page=$((page + 1))
    done
    summary=$(jq -cs 2>/dev/null --arg prefix "$prefix" --arg pairs "$pairs" '
        ($pairs | split(",") | sort) as $want
        | add | map(select(.createdBy == null and (.url | startswith($prefix))))
        | group_by(.url)
        | {urls:length, mismatches:[.[] | select((map(.providerType + "/" + .architecture) | sort) != $want) | .[0].url]}
    ' <<<"$rows") || summary=''
    if ! jq -e --argjson min "$minimum" '.urls >= $min and (.mismatches | length == 0)' <<<"$summary" >/dev/null || [[ -z "$summary" ]]; then
        record_fail_result "$title" ASSERT "$endpoint" "at least $minimum refs, each with $pairs" "${summary:-invalid data}" "" "$group"
        return 1
    fi
}

check_seeded_image_catalog() {
    local group="$1" family os kind prefix minimum pairs success=true
    while IFS='|' read -r family os kind prefix minimum pairs; do
        check_seeded_image_family "$group" "$family" "$os" "$kind" "$prefix" "$minimum" "$pairs" || success=false
    done <<'MOBILE_IMAGE_EXPECTATIONS'
BlissOS|android|vm|https://sourceforge.net/projects/blissos-x86/|64|proxmox/amd64
Android-x86|android|vm|https://sourceforge.net/projects/android-x86/|6|proxmox/amd64
Proxmox-macOS-installers|macos|vm|https://github.com/oneclickvirt/macos/releases/download/images/|8|proxmox/amd64
ReDroid|android|container|docker://redroid/redroid:|14|docker/amd64,docker/arm64,orbstack/amd64,orbstack/arm64
Android-emulator|android|container|docker://budtmo/docker-android:|10|docker/amd64,orbstack/amd64
macOS-runtime|macos|container|docker://dockurr/macos:|6|docker/amd64,orbstack/amd64
Windows-VirtIO|windows|vm|https://download.testip.xyz/windows-virtio/|14|proxmox/amd64
Windows-ISO|windows|vm|https://download.testip.xyz/windows/|28|proxmox/amd64,lxd/amd64,incus/amd64
Windows-runtime|windows|container|docker://dockurr/windows:|24|docker/amd64,orbstack/amd64
iDroid|ios|container|docker://ghcr.io/tiann/idroid:|10|docker/arm64,orbstack/arm64
MOBILE_IMAGE_EXPECTATIONS
    [[ "$success" == true ]] || return 1
    log_success "All seeded image families have the expected provider and architecture combinations"
}

run_module_08() {
    report_add_section "08 - System Images"
    local group="images"
    local test_arch; test_arch=$(current_test_arch "amd64")
    # incus_images repo uses x86_64 instead of amd64 in filenames
    local lxd_arch="x86_64"
    [[ "$test_arch" == "arm64" ]] && lxd_arch="arm64"

    # Map ENV_TYPE to the correct GitHub releases repo for real image URLs
    local img_repo="docker"
    case "${ENV_TYPE:-docker}" in
        docker)     img_repo="docker" ;;
        podman)     img_repo="podman" ;;
        containerd) img_repo="containerd" ;;
        lxd|incus)  img_repo="docker" ;;  # LXD/Incus containers also use docker-format tar.gz
        *)          img_repo="docker" ;;
    esac
    local base_url="https://github.com/oneclickvirt/${img_repo}/releases/download"
    local img_provider_type="${ENV_TYPE:-docker}"
    case "${img_provider_type}" in
        proxmoxve) img_provider_type="proxmox" ;;
    esac
    local debian_url="${base_url}/debian/spiritlhl_debian_${test_arch}.tar.gz"
    local ubuntu_url="${base_url}/ubuntu/spiritlhl_ubuntu_${test_arch}.tar.gz"
    local alpine_url="${base_url}/alpine/spiritlhl_alpine_${test_arch}.tar.gz"
    case "${img_provider_type}" in
        lxd)
            debian_url="https://github.com/oneclickvirt/lxd_images/releases/download/debian/debian_12_bookworm_${test_arch}_cloud.zip"
            ubuntu_url="https://github.com/oneclickvirt/lxd_images/releases/download/ubuntu/ubuntu_22.04_jammy_${test_arch}_cloud.zip"
            alpine_url="https://github.com/oneclickvirt/lxd_images/releases/download/alpine/alpine_3.19_3.19_${test_arch}_cloud.zip"
            ;;
        incus)
            debian_url="https://github.com/oneclickvirt/incus_images/releases/download/debian/debian_12_bookworm_${lxd_arch}_cloud.zip"
            ubuntu_url="https://github.com/oneclickvirt/incus_images/releases/download/ubuntu/ubuntu_22.04_jammy_${lxd_arch}_cloud.zip"
            alpine_url="https://github.com/oneclickvirt/incus_images/releases/download/alpine/alpine_3.19_3.19_${lxd_arch}_cloud.zip"
            ;;
        proxmox|qemu)
            local qemu_lxc_repo="lxc_amd64_images"
            [[ "$test_arch" == "arm64" ]] && qemu_lxc_repo="lxc_arm_images"
            debian_url="https://github.com/oneclickvirt/${qemu_lxc_repo}/releases/download/debian/debian_12_bookworm_${lxd_arch}_cloud.tar.xz"
            ubuntu_url="https://github.com/oneclickvirt/${qemu_lxc_repo}/releases/download/ubuntu/ubuntu_22.04_jammy_${lxd_arch}_cloud.tar.xz"
            alpine_url="https://github.com/oneclickvirt/${qemu_lxc_repo}/releases/download/alpine/alpine_3.19_3.19_${lxd_arch}_cloud.tar.xz"
            ;;
    esac
    # PVE's own templates are a useful live-test override when a mirrored LXC
    # archive was built without /etc/network.  PVE writes
    # /etc/network/interfaces during post_create_hook even for cloud-init
    # guests, so the test must use a template that satisfies that contract.
    if [[ "${img_provider_type}" == "proxmox" && -n "${ACTION_TEST_PROXMOXVE_CONTAINER_IMAGE_URL:-}" ]]; then
        debian_url="${ACTION_TEST_PROXMOXVE_CONTAINER_IMAGE_URL}"
    fi
    # Normalize: providerType must match the DB/provider contract used by image lookup.
    log_info "System image tests: arch=${test_arch} env=${ENV_TYPE:-docker} repo=${img_repo}"

    # -- List --
    test_api "Image list" "GET" "/api/v1/admin/system-images?page=1&pageSize=10" "200" "" "$group"

    # -- Create images with REAL GitHub release URLs --
    # A duplicate seeded image is idempotent (409); validation or download
    # failures must remain visible instead of becoming a silent skip.
    # The image IDs extracted below are used for downstream edit/batch/delete tests
    # which are already guarded with [[ -n "$iidN" ]].
    local i1; i1=$(test_api "Create image (debian)" "POST" "/api/v1/admin/system-images" "200|409|infra" \
        "{\"name\":\"ci-debian-12\",\"providerType\":\"${img_provider_type}\",\"instanceType\":\"container\",\"architecture\":\"${test_arch}\",\"url\":\"${debian_url}\",\"description\":\"CI test debian image\",\"osType\":\"debian\",\"osVersion\":\"12\",\"minMemoryMB\":128,\"minDiskMB\":512}" "$group")
    local iid1; iid1=$(echo "$i1" | jq -r '.data.id // .data.ID // empty' 2>/dev/null)

    local i2; i2=$(test_api "Create image (ubuntu)" "POST" "/api/v1/admin/system-images" "200|409|infra" \
        "{\"name\":\"ci-ubuntu-22.04\",\"providerType\":\"${img_provider_type}\",\"instanceType\":\"container\",\"architecture\":\"${test_arch}\",\"url\":\"${ubuntu_url}\",\"description\":\"CI test ubuntu image\",\"osType\":\"ubuntu\",\"osVersion\":\"22.04\",\"minMemoryMB\":128,\"minDiskMB\":512}" "$group")
    local iid2; iid2=$(echo "$i2" | jq -r '.data.id // .data.ID // empty' 2>/dev/null)

    # Alpine image: smallest (~5MB), preferred for instance creation tests
    test_api "Create image (alpine)" "POST" "/api/v1/admin/system-images" "200|409|infra" \
        "{\"name\":\"ci-alpine-3.19\",\"providerType\":\"${img_provider_type}\",\"instanceType\":\"container\",\"architecture\":\"${test_arch}\",\"url\":\"${alpine_url}\",\"description\":\"CI test alpine image (small, for creation tests)\",\"osType\":\"alpine\",\"osVersion\":\"3.19\",\"minMemoryMB\":64,\"minDiskMB\":256}" "$group" >/dev/null

    # -- Create VM image for the current provider type --
    # Direct instance creation resolves ImageURL by providerType+instanceType+arch.
    # Creating only an LXD VM image makes qemu/kubevirt select a name that cannot
    # resolve to a URL in the provider-specific lookup.
    local vm_img_provider_type="${img_provider_type}"
    local vm_img_url=""
    case "${vm_img_provider_type}" in
        lxd)
            vm_img_url="https://github.com/oneclickvirt/lxd_images/releases/download/kvm_images/debian_12_bookworm_${test_arch}_cloud_kvm.zip"
            ;;
        incus)
            vm_img_url="https://github.com/oneclickvirt/incus_images/releases/download/kvm_images/debian_12_bookworm_${lxd_arch}_cloud_kvm.zip"
            ;;
        proxmox|qemu|kubevirt)
            vm_img_url="https://github.com/oneclickvirt/pve_kvm_images/releases/download/debian/debian12.qcow2"
            ;;
    esac
    if [[ -n "$vm_img_url" ]] && should_test_type "vm"; then
        test_api "Create VM image (${vm_img_provider_type})" "POST" "/api/v1/admin/system-images" "200|409|infra" \
            "{\"name\":\"ci-debian-12-${vm_img_provider_type}-vm\",\"providerType\":\"${vm_img_provider_type}\",\"instanceType\":\"vm\",\"architecture\":\"${test_arch}\",\"url\":\"${vm_img_url}\",\"description\":\"CI test ${vm_img_provider_type} VM image\",\"osType\":\"debian\",\"osVersion\":\"12\",\"minMemoryMB\":256,\"minDiskMB\":2048}" "$group"
    else
        log_info "Skipping VM image creation for providerType=${vm_img_provider_type}"
    fi

    # -- Create with missing name --
    test_api "Create image (no name)" "POST" "/api/v1/admin/system-images" "400" \
        '{"image":"test:latest"}' "$group"

    # -- Edit --
    if [[ -n "$iid1" ]]; then
        test_api "Edit image" "PUT" "/api/v1/admin/system-images/${iid1}" "200" \
            '{"name":"Debian 12 Updated"}' "$group"
    fi

    # -- Batch status update --
    if [[ -n "$iid1" && -n "$iid2" ]]; then
        test_api "Batch deactivate images" "PUT" "/api/v1/admin/system-images/batch-status" "200" \
            "{\"ids\":[${iid1},${iid2}],\"status\":\"inactive\"}" "$group"
        test_api "Batch activate images" "PUT" "/api/v1/admin/system-images/batch-status" "200" \
            "{\"ids\":[${iid1},${iid2}],\"status\":\"active\"}" "$group"
    fi

    # -- Public available images --
    test_api_noauth "Public available images" "GET" "/api/v1/public/system-images/available" "200" "" "$group"

    check_seeded_image_catalog "$group"

    # -- User images --
    if [[ -n "$USER_TOKEN" ]]; then
        test_api "User image list" "GET" "/api/v1/user/images" "200" "" "$group" "$USER_TOKEN"
        test_api "User filtered images" "GET" "/api/v1/user/images/filtered?provider_type=${ENV_TYPE}" "200|400" "" "$group" "$USER_TOKEN"
    fi

    # -- Delete single image test (use a temporary image, keep alpine for downstream modules) --
    # Create a temp image just for the single-delete test
    local unique_suffix
    unique_suffix="${GITHUB_RUN_ID:-local}-$$-$(date +%s)"
    local tmp_url="${base_url}/alpine/ci_temp_${unique_suffix}_${test_arch}.tar.gz"
    case "${img_provider_type}" in
        lxd)
            tmp_url="https://github.com/oneclickvirt/lxd_images/releases/download/alpine/ci_temp_${unique_suffix}_${test_arch}_cloud.zip"
            ;;
        incus)
            tmp_url="https://github.com/oneclickvirt/incus_images/releases/download/alpine/ci_temp_${unique_suffix}_${lxd_arch}_cloud.zip"
            ;;
        proxmox|qemu)
            tmp_url="https://github.com/oneclickvirt/${qemu_lxc_repo:-lxc_amd64_images}/releases/download/alpine/ci_temp_${unique_suffix}_${lxd_arch}_cloud.tar.xz"
            ;;
    esac
    local tmp_img; tmp_img=$(test_api "Create temp image for delete test" "POST" "/api/v1/admin/system-images" "200|409|infra" \
        "{\"name\":\"ci-temp-for-delete-${unique_suffix}\",\"providerType\":\"${img_provider_type}\",\"instanceType\":\"container\",\"architecture\":\"${test_arch}\",\"url\":\"${tmp_url}\",\"description\":\"temp for delete test\",\"imageImportTimeoutSeconds\":5400,\"instanceInitTimeoutSeconds\":360,\"guestBootTimeoutSeconds\":180,\"osType\":\"temp\",\"osVersion\":\"1\",\"minMemoryMB\":64,\"minDiskMB\":64}" "$group")
    local tmp_iid; tmp_iid=$(echo "$tmp_img" | jq -r '.data.id // .data.ID // empty' 2>/dev/null)
    if [[ -n "$tmp_iid" ]]; then
        local updated_img
        updated_img=$(test_api "Clear only instance initialization timeout" "PUT" "/api/v1/admin/system-images/${tmp_iid}" "200" \
            '{"instanceInitTimeoutSeconds":0}' "$group")
        if ! jq -e '.data | .imageImportTimeoutSeconds == 5400 and .instanceInitTimeoutSeconds == 0 and .guestBootTimeoutSeconds == 180' <<<"$updated_img" >/dev/null; then
            record_fail_result "Image timeout round trip" ASSERT "/api/v1/admin/system-images/${tmp_iid}" "5400/0/180" "unexpected per-stage timeouts" "" "$group"
        fi
        test_api "Reject negative image wait" "PUT" "/api/v1/admin/system-images/${tmp_iid}" "400" \
            '{"imageImportTimeoutSeconds":-1}' "$group"
        test_api "Reject guest wait above 48 hours" "PUT" "/api/v1/admin/system-images/${tmp_iid}" "400" \
            '{"guestBootTimeoutSeconds":172801}' "$group"
        test_api "Delete image" "DELETE" "/api/v1/admin/system-images/${tmp_iid}" "200" "" "$group"
    else
        log_info "Temp image creation returned non-200, skipping single-delete test"
    fi

    # -- Delete nonexistent --
    test_api "Delete nonexistent image" "DELETE" "/api/v1/admin/system-images/99999" "404" "" "$group"

    # -- Batch delete --
    # NOTE: Keep iid1 (debian) and iid2 (ubuntu) for downstream module 10 which
    # creates instances with debian:12 and resolves them via ResolveCreateImage.
    # The batch-delete test is covered by the temp image above.
    # Only batch-delete if neither is needed; otherwise, test batch-status instead.
    if [[ -n "$iid1" && -n "$iid2" ]]; then
        log_info "Skipping batch-delete of debian/ubuntu images (needed by downstream modules)"
    fi

    # -- Negative: Edit nonexistent image --
    test_api "Edit nonexistent image" "PUT" "/api/v1/admin/system-images/99999" "400|404" \
        '{"name":"Ghost Image"}' "$group"

    # -- Negative: Create with negative resource values --
    local negative_url="${base_url}/alpine/neg_test_${unique_suffix}_${test_arch}.tar.gz"
    case "${img_provider_type}" in
        lxd)
            negative_url="https://github.com/oneclickvirt/lxd_images/releases/download/alpine/neg_test_${unique_suffix}_${test_arch}_cloud.zip"
            ;;
        incus)
            negative_url="https://github.com/oneclickvirt/incus_images/releases/download/alpine/neg_test_${unique_suffix}_${lxd_arch}_cloud.zip"
            ;;
        proxmox|qemu)
            negative_url="https://github.com/oneclickvirt/${qemu_lxc_repo:-lxc_amd64_images}/releases/download/alpine/neg_test_${unique_suffix}_${lxd_arch}_cloud.tar.xz"
            ;;
    esac
    test_api "Create image (negative memory)" "POST" "/api/v1/admin/system-images" "400" \
        "{\"name\":\"neg-test\",\"providerType\":\"${img_provider_type}\",\"instanceType\":\"container\",\"architecture\":\"${test_arch}\",\"url\":\"${negative_url}\",\"minMemoryMB\":-1,\"minDiskMB\":-1}" "$group"

    # -- Negative: Batch status with empty ids --
    test_api "Batch status (empty ids)" "PUT" "/api/v1/admin/system-images/batch-status" "400" \
        '{"ids":[],"status":"active"}' "$group"

    # -- Negative: Batch delete empty --
    test_api "Batch delete (empty)" "POST" "/api/v1/admin/system-images/batch-delete" "400" \
        '{"ids":[]}' "$group"

    # -- Negative: User cannot manage images --
    if [[ -n "$USER_TOKEN" ]]; then
        test_api "User -> create image (403)" "POST" "/api/v1/admin/system-images" "401|403" \
            '{"name":"hack"}' "$group" "$USER_TOKEN"
        test_api "User -> delete image (403)" "DELETE" "/api/v1/admin/system-images/1" "401|403" "" "$group" "$USER_TOKEN"
    fi
}
