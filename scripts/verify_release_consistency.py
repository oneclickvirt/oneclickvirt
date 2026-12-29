#!/usr/bin/env python3
"""Verify that a release's controller and frontend are one coherent build.

The check is intentionally usable both before packaging a release and against
an already deployed HTTP endpoint.  It catches the failure mode where the
controller binary was upgraded while nginx continued serving an older
``web-dist.zip``.
"""

from __future__ import annotations

import argparse
from concurrent.futures import ThreadPoolExecutor
import hashlib
import json
from pathlib import Path
import re
import stat
import sys
import tempfile
import time
from typing import Iterable
from urllib.error import HTTPError, URLError
from urllib.parse import urljoin, urlparse
from urllib.request import Request, urlopen
import zipfile


EXPECTED_SPONSORS = ("DartNode", "IBM LinuxONE", "fossvps", "ForZTN")
FORBIDDEN_SPONSORS = re.compile(r"zmto|linux\s*do", re.IGNORECASE)
ASSET_REF = re.compile(r"(?:src|href)=[\"']([^\"']+)[\"']", re.IGNORECASE)


def sha256(data: bytes) -> str:
    return hashlib.sha256(data).hexdigest()


def relative_asset_path(value: str) -> str | None:
    parsed = urlparse(value)
    if parsed.scheme or parsed.netloc or value.startswith("//"):
        return None
    path = parsed.path.lstrip("/")
    if not path or path.startswith("#"):
        return None
    return path


def text_files(root: Path) -> Iterable[Path]:
    for path in root.rglob("*"):
        if path.is_file() and path.name != "release-manifest.json" and path.suffix.lower() in {".html", ".js", ".css", ".json", ".svg", ".txt"}:
            yield path


def verify_sponsors(text: str, where: str, *, check_forbidden: bool = True) -> None:
    if check_forbidden:
        match = FORBIDDEN_SPONSORS.search(text)
        if match:
            raise ValueError(f"forbidden sponsor marker {match.group(0)!r} found in {where}")
    missing = [name for name in EXPECTED_SPONSORS if name not in text]
    if missing:
        raise ValueError(f"missing sponsors in {where}: {', '.join(missing)}")


def verify_dist(root: Path, source_home: Path | None = None) -> dict[str, object]:
    index = root / "index.html"
    if not index.is_file():
        raise ValueError(f"frontend entrypoint is missing: {index}")
    index_text = index.read_text(encoding="utf-8")
    refs = sorted({ref for ref in ASSET_REF.findall(index_text) if relative_asset_path(ref)})
    assets: dict[str, str] = {"index.html": sha256(index.read_bytes())}
    for ref in refs:
        relative = relative_asset_path(ref)
        assert relative is not None
        asset = root / relative
        if not asset.is_file():
            raise ValueError(f"index.html references missing asset: {relative}")
        assets[relative] = sha256(asset.read_bytes())

    # LinuxDO remains a valid OAuth2 field name in the administration code. It
    # is forbidden only in the homepage sponsor section, so inspect the home
    # chunk and keep the rest of the application text as a separate check.
    home_text = index_text + "\n" + "\n".join(
        path.read_text(encoding="utf-8", errors="replace")
        for path in text_files(root)
        if "home" in path.name.lower()
    )
    verify_sponsors(home_text, str(root / "homepage"))
    if source_home is not None:
        verify_sponsors(source_home.read_text(encoding="utf-8"), str(source_home))
    for path in text_files(root):
        relative = path.relative_to(root).as_posix()
        assets.setdefault(relative, sha256(path.read_bytes()))
    for path in root.rglob("*"):
        if path.is_file() and path.name != "release-manifest.json":
            assets.setdefault(path.relative_to(root).as_posix(), sha256(path.read_bytes()))
    result = {"indexSha256": assets["index.html"], "assets": assets, "sponsors": list(EXPECTED_SPONSORS)}
    manifest_path = root / "release-manifest.json"
    if manifest_path.is_file():
        manifest = json.loads(manifest_path.read_text(encoding="utf-8"))
        if manifest.get("indexSha256") != result["indexSha256"]:
            raise ValueError("release manifest index hash does not match the frontend")
        if manifest.get("assets") != result["assets"]:
            raise ValueError("release manifest asset hashes do not match the frontend")
        if manifest.get("sponsors") != list(EXPECTED_SPONSORS):
            raise ValueError("release manifest sponsor list is unexpected")
    return result


def write_manifest(root: Path, commit: str, version: str, result: dict[str, object]) -> Path:
    manifest = {
        "schemaVersion": 1,
        "commit": commit,
        "serverVersion": version,
        **result,
    }
    target = root / "release-manifest.json"
    target.write_text(json.dumps(manifest, ensure_ascii=False, sort_keys=True, indent=2) + "\n", encoding="utf-8")
    return target


def verify_archive(archive: Path, expected_commit: str | None, expected_version: str | None, source_home: Path | None) -> None:
    with tempfile.TemporaryDirectory(prefix="oneclickvirt-release-") as temporary:
        root = Path(temporary)
        try:
            with zipfile.ZipFile(archive) as package:
                for member in package.infolist():
                    path = Path(member.filename)
                    if path.is_absolute() or ".." in path.parts or not path.parts:
                        raise ValueError(f"unsafe path in frontend archive: {member.filename}")
                    if stat.S_ISLNK(member.external_attr >> 16):
                        raise ValueError(f"symlink in frontend archive: {member.filename}")
                    target = root.joinpath(*path.parts)
                    if member.is_dir():
                        target.mkdir(parents=True, exist_ok=True)
                    else:
                        target.parent.mkdir(parents=True, exist_ok=True)
                        target.write_bytes(package.read(member))
        except (zipfile.BadZipFile, OSError) as error:
            raise ValueError(f"invalid frontend archive: {error}") from None

        verify_dist(root, source_home)
        manifest = json.loads((root / "release-manifest.json").read_text(encoding="utf-8"))
        if expected_commit and manifest.get("commit") != expected_commit:
            raise ValueError(f"manifest commit {manifest.get('commit')!r} != {expected_commit!r}")
        if expected_version and manifest.get("serverVersion") != expected_version:
            raise ValueError(f"manifest version {manifest.get('serverVersion')!r} != {expected_version!r}")


def fetch(url: str) -> bytes:
    request = Request(url, headers={"Cache-Control": "no-cache", "Pragma": "no-cache", "User-Agent": "oneclickvirt-release-check"})
    for attempt in range(3):
        try:
            with urlopen(request, timeout=30) as response:
                if response.status < 200 or response.status >= 300:
                    raise ValueError(f"HTTP {response.status} for {url}")
                return response.read()
        except HTTPError as error:
            if error.code not in (408, 429, 500, 502, 503, 504) or attempt == 2:
                raise ValueError(f"HTTP {error.code} for {url}") from None
        except (URLError, TimeoutError, OSError) as error:
            if attempt == 2:
                raise ValueError(f"request failed for {url}: {error}") from None
        time.sleep(2**attempt)
    raise ValueError(f"request retry budget exhausted for {url}")


def controller_version(base: str) -> str:
    response = json.loads(fetch(urljoin(base, "api/v1/public/version")))
    return str(response.get("data", {}).get("server_version", "")).split(" ", 1)[0]


def wait_for_rollout(base_url: str, version: str, timeout: int) -> None:
    """Poll only version markers while Docker builds and the controller restarts."""
    base = base_url.rstrip("/") + "/"
    deadline = time.monotonic() + timeout
    while True:
        try:
            server = controller_version(base)
            frontend = json.loads(fetch(urljoin(base, "release-manifest.json"))).get("serverVersion")
            if server == frontend == version:
                return
            status = f"controller={server!r}, frontend={frontend!r}"
        except (OSError, ValueError) as error:
            status = str(error)
        remaining = deadline - time.monotonic()
        if remaining <= 0:
            raise ValueError(f"rollout of {version} timed out ({status})")
        print(f"Waiting for {version} ({status})", flush=True)
        time.sleep(min(30, remaining))


def verify_online(base_url: str, expected_version: str | None, expected_commit: str | None = None,
                  expected_manifest: dict | None = None) -> None:
    base = base_url.rstrip("/") + "/"
    index = fetch(urljoin(base, "index.html"))
    manifest_data = json.loads(fetch(urljoin(base, "release-manifest.json")))
    if expected_commit and manifest_data.get("commit") != expected_commit:
        raise ValueError("deployed commit differs from the release commit")
    if expected_manifest is not None and manifest_data != expected_manifest:
        raise ValueError("deployed manifest differs from the published archive")
    if manifest_data.get("sponsors") != list(EXPECTED_SPONSORS):
        raise ValueError("deployed manifest sponsor list is unexpected")
    if expected_version and manifest_data.get("serverVersion") != expected_version:
        raise ValueError(f"manifest version {manifest_data.get('serverVersion')!r} != {expected_version!r}")
    # Proxies such as Cloudflare may inject their own script into HTML. Compare
    # the immutable, content-hashed bundles below and check controller version
    # instead of requiring the edge-rewritten HTML bytes to match exactly.
    index_text = index.decode("utf-8", errors="replace")
    refs = sorted({ref for ref in ASSET_REF.findall(index_text) if relative_asset_path(ref)})
    assets = manifest_data.get("assets", {})
    manifest_paths = set(assets)
    missing_refs = [
        relative_asset_path(ref)
        for ref in refs
        if relative_asset_path(ref) not in manifest_paths
        and not (relative_asset_path(ref) or "").startswith("cdn-cgi/")
    ]
    if missing_refs:
        raise ValueError(f"deployed index references assets outside its release manifest: {missing_refs}")
    if not refs or not any(ref.endswith(".js") and relative_asset_path(ref) in assets for ref in refs):
        raise ValueError("deployed index has no application script")

    def check_asset(relative: str) -> str:
        expected_hash = assets[relative]
        if relative_asset_path(relative) != relative or ".." in Path(relative).parts or "\\" in relative:
            raise ValueError(f"invalid manifest asset path: {relative}")
        if relative == "index.html":
            return ""
        # Cloudflare Polish can return byte-different but visually equivalent
        # raster files while keeping the original content-hashed URL. Hash
        # executable, style and textual resources strictly, and leave raster
        # image identity to the immutable release manifest and web-dist zip.
        if Path(relative).suffix.lower() in {".png", ".jpg", ".jpeg", ".gif", ".webp", ".ico"}:
            return ""
        data = fetch(urljoin(base, relative))
        if expected_hash != sha256(data):
            raise ValueError(f"deployed asset hash mismatch: {relative}")
        if relative.endswith((".js", ".css", ".html", ".json", ".svg", ".txt")):
            decoded = data.decode("utf-8", errors="replace")
            if "home" in Path(relative).name.lower():
                return decoded
        return ""

    with ThreadPoolExecutor(max_workers=6) as workers:
        homepage_text = index_text + "\n" + "\n".join(workers.map(check_asset, assets))
    verify_sponsors(homepage_text, "deployed homepage")
    server_version = controller_version(base)
    if server_version != manifest_data.get("serverVersion"):
        raise ValueError(f"controller version {server_version!r} != frontend version {manifest_data.get('serverVersion')!r}")


def main(argv: list[str] | None = None) -> int:
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--web-dist", type=Path)
    parser.add_argument("--source-home", type=Path)
    parser.add_argument("--commit", default="")
    parser.add_argument("--version", default="")
    parser.add_argument("--write-manifest", action="store_true")
    parser.add_argument("--archive", type=Path, help="verify a packaged web-dist.zip")
    parser.add_argument("--online-url")
    parser.add_argument("--wait-for-rollout", type=int, default=0, metavar="SECONDS",
                        help="wait for controller and frontend versions before strict online checks")
    args = parser.parse_args(argv)
    if args.wait_for_rollout < 0 or (args.wait_for_rollout and not (args.online_url and args.version)):
        parser.error("--wait-for-rollout requires --online-url, --version and a non-negative timeout")
    try:
        if args.online_url:
            expected = None
            if args.archive:
                verify_archive(args.archive, args.commit or None, args.version or None, args.source_home)
                with zipfile.ZipFile(args.archive) as package:
                    expected = json.loads(package.read("release-manifest.json"))
            if args.wait_for_rollout:
                wait_for_rollout(args.online_url, args.version, args.wait_for_rollout)
            verify_online(args.online_url, args.version or None, args.commit or None, expected)
            print(f"release consistency verified at {args.online_url}")
            return 0
        if args.archive is not None:
            verify_archive(args.archive, args.commit or None, args.version or None, args.source_home)
            print(f"release consistency verified for {args.archive}")
            return 0
        if args.web_dist is None:
            parser.error("--web-dist or --archive is required unless --online-url is used")
        result = verify_dist(args.web_dist, args.source_home)
        if args.write_manifest:
            write_manifest(args.web_dist, args.commit, args.version, result)
        print(f"release consistency verified for {args.web_dist}")
        return 0
    except (OSError, ValueError, json.JSONDecodeError) as error:
        print(f"release consistency check failed: {error}", file=sys.stderr)
        return 1


if __name__ == "__main__":
    raise SystemExit(main())
