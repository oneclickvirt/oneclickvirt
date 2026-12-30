"""Add a first-boot Ethernet seed to the pinned Android-x86 9.0-r2 initrd."""

import gzip
import sys


# Executed inside the guest only. Never source a file from the network CD.
# Android's init creates /data/misc later. Already initialized guests keep
# their settings, including any subsequent change back to DHCP.
seed = b"""
if [ "$OCV_NET" = 1 ]; then
    echo ro.adb.secure=1 >> default.prop
    if [ ! -e data/misc ] && [ ! -L data/misc ]; then
        for cd in /dev/sr0 /dev/sr1; do
            [ -b "$cd" ] || continue
            blkid "$cd" | grep -q 'LABEL="OCV_NET"' || continue
            mount -t iso9660 -o ro,nodev,nosuid,noexec "$cd" /iso || continue
            # This image's BusyBox stat supports -t but has no -c.
            if [ -f /iso/ocvnet.bin ] && [ ! -L /iso/ocvnet.bin ] &&
               stat -t /iso/ocvnet.bin | awk '$2 >= 120 && $2 <= 256 {ok=1} END {exit !ok}'; then
                dir=data/misc/ethernet
                mkdir -p "$dir" && cp /iso/ocvnet.bin "$dir/ipconfig.txt" &&
                chown 1000:1000 "$dir" "$dir/ipconfig.txt" && chmod 600 "$dir/ipconfig.txt"
            fi
            umount /iso
            break
        done
    fi
fi
"""


def patch(data):
    # The pinned newc entry has a 110-byte header, "init\0" and one
    # alignment byte. Resize this entry without extracting any guest files.
    name = b"init\0\0#!/bin/busybox sh\n"
    header = data.find(name) - 110
    start = header + 116
    if header < 0 or header % 4 or data.count(name) != 1 or data[header:header+6] != b"070701":
        raise ValueError("unexpected Android-x86 init entry")
    size = header + 54
    end = start + int(data[size:size+8], 16)
    init = data[start:end]
    anchor = b"\npost_detect\n"
    if end > len(data) or init.count(anchor) != 1:
        raise ValueError("unexpected Android-x86 init layout")
    init = init.replace(anchor, anchor + seed)
    updated = (data[:size] + b"%08x" % len(init) + data[size+8:start] +
               init + bytes(-len(init) % 4) + data[(end+3) & ~3:])
    return updated + bytes(-len(updated) % 512)


if __name__ == "__main__":
    with gzip.open(sys.argv[1], "rb") as src:
        patched = patch(src.read())
    with gzip.GzipFile(sys.argv[2], "wb", mtime=0) as dst:
        dst.write(patched)
