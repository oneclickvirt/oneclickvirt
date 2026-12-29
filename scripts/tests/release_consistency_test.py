import json
import os
import subprocess
import sys
import tempfile
import textwrap
import unittest
from pathlib import Path
from unittest.mock import patch
from zipfile import ZipFile

sys.path.insert(0, str(Path(__file__).resolve().parents[1]))
from verify_trigger_release import resolve
from verify_release_consistency import (
    EXPECTED_SPONSORS,
    main,
    sha256,
    verify_archive,
    verify_dist,
    verify_online,
    wait_for_rollout,
    write_manifest,
)


class ReleaseConsistencyTests(unittest.TestCase):
    def test_successful_release_workflow_verifies_the_published_beta(self):
        root = Path(__file__).resolve().parents[2]
        workflow = (root / '.github/workflows/release-consistency.yml').read_text()
        self.assertIn("workflow_run:\n    workflows: ['Build and Release oneclickvirt']\n    types: [completed]", workflow)
        self.assertIn("github.repository == 'oneclickvirt/oneclickvirt'", workflow)
        self.assertIn("github.event.workflow_run.conclusion == 'success'", workflow)
        self.assertIn("github.event.workflow_run.head_repository.full_name == github.repository", workflow)
        self.assertIn("github.event.workflow_run.event == 'workflow_dispatch'", workflow)
        self.assertIn('permissions:\n      actions: read\n      contents: read', workflow)
        self.assertIn('name: release-source', workflow)
        self.assertIn('run-id: ${{ github.event.workflow_run.id }}', workflow)
        self.assertIn('python3 scripts/verify_trigger_release.py', workflow)
        self.assertIn('RELEASE_TAG: ${{ steps.trigger.outputs.tag }}', workflow)
        self.assertIn('RELEASE_COMMIT: ${{ steps.trigger.outputs.commit }}', workflow)
        self.assertIn('gh release download "$RELEASE_TAG"', workflow)
        self.assertIn('--online-url "$BASE_URL"', workflow)
        self.assertIn('--archive "$RUNNER_TEMP/release/web-dist.zip"', workflow)
        self.assertEqual(workflow.count("--wait-for-rollout"), 1)
        automatic = workflow.split("  verify-post-release-beta:")[1].split("  verify-deployment:")[0]
        self.assertIn("--wait-for-rollout 1800", automatic)

    def test_rollout_waits_for_both_versions_and_recovers_from_restart(self):
        tag = 'v20261229-172324'
        old = b'{"serverVersion":"old"}'
        new = json.dumps({"serverVersion": tag}).encode()
        server = json.dumps({"data": {"server_version": tag + ' (official)'}}).encode()
        replies = [b'{"data":{"server_version":"old"}}', old, ValueError("HTTP 503"), server, old, server, new]
        with patch('verify_release_consistency.fetch', side_effect=replies) as fetch, \
             patch('verify_release_consistency.time.sleep') as sleep:
            wait_for_rollout('https://example.invalid/panel', tag, 90)
        self.assertEqual(sleep.call_count, 3)
        self.assertEqual(fetch.call_count, len(replies))
        self.assertEqual({c.args[0] for c in fetch.call_args_list}, {
            'https://example.invalid/panel/api/v1/public/version',
            'https://example.invalid/panel/release-manifest.json',
        })

    def test_old_deployment_fails_after_bounded_wait(self):
        with patch('verify_release_consistency.fetch', return_value=b'{}'), \
             patch('verify_release_consistency.time.monotonic', side_effect=[10, 20, 25]), \
             patch('verify_release_consistency.time.sleep') as sleep:
            with self.assertRaisesRegex(ValueError, 'rollout .* timed out'):
                wait_for_rollout('https://example.invalid', 'v20261229-172324', 15)
        sleep.assert_called_once_with(5)

    def test_rollout_never_retries_or_masks_a_wrong_commit(self):
        tag = 'v20261229-172324'
        server = json.dumps({"data": {"server_version": tag}}).encode()
        manifest = json.dumps({"serverVersion": tag, "commit": "wrong"}).encode()
        with patch('verify_release_consistency.fetch', side_effect=[server, manifest, b'index', manifest]), \
             patch('verify_release_consistency.time.sleep') as sleep, patch('sys.stderr') as stderr:
            self.assertEqual(main(['--online-url', 'https://example.invalid', '--version', tag,
                                   '--commit', 'expected', '--wait-for-rollout', '60']), 1)
        self.assertIn('deployed commit', str(stderr.write.call_args_list))
        sleep.assert_not_called()

    def test_agent_release_and_minimum_compatibility_are_distinct(self):
        root = Path(__file__).resolve().parents[2]
        lifecycle = (root / 'scripts/tests/docker_arm_lifecycle_test.sh').read_text()
        self.assertIn(".data.current_agent_version", lifecycle)
        self.assertIn(".data.compatible_agent_version", lifecycle)
        self.assertIn('EXPECTED_CURRENT_AGENT_VERSION', lifecycle)
        self.assertIn('EXPECTED_COMPATIBLE_AGENT_VERSION', lifecycle)
        version = (root / 'server/constant/version.go').read_text()
        self.assertIn('const CurrentAgentVersion = "0.4.9"', version)
        self.assertIn('const CompatibleAgentVersion = "0.4.0"', version)
        framework = (root / 'action_tests/common/test_framework.sh').read_text()
        self.assertIn('.data.current_agent_version', framework)
        self.assertIn('.data.compatible_agent_version', framework)
        report = (root / 'action_tests/report/generate_report.sh').read_text()
        self.assertIn('Agent minimum compatible ${MIN_COMPATIBLE_AGENT_VERSION}', report)

    def test_cnb_follows_successful_release_on_public_main(self):
        root = Path(__file__).resolve().parents[2] / '.github/workflows'
        name = (root / 'build.yml').read_text().splitlines()[0].removeprefix('name: ')
        workflow = (root / 'sync-cnb.yml').read_text()
        self.assertIn(f"workflow_run:\n    workflows: ['{name}']\n    types: [completed]", workflow)
        self.assertIn("github.repository == 'oneclickvirt/oneclickvirt'", workflow)
        self.assertIn("github.ref == 'refs/heads/main'", workflow)
        self.assertIn("github.event.workflow_run.conclusion == 'success'", workflow)
        self.assertIn("github.event.workflow_run.head_repository.full_name == github.repository", workflow)
        self.assertIn("ref: refs/heads/main", workflow)
        self.assertIn("schedule:", workflow)
        self.assertIn("workflow_dispatch:", workflow)

    def test_automatic_publication_is_bound_to_the_successful_release(self):
        root = Path(__file__).resolve().parents[2] / '.github/workflows'
        build = (root / 'build.yml').read_text()
        self.assertIn('uses: ./.github/workflows/dsh-plugin.yml', build)
        self.assertIn('commit: ${{ needs.prepare-release.outputs.commit }}', build)
        self.assertIn('- check-dsh', build.split('  build-and-release:')[1].split('    steps:')[0])
        self.assertIn('${{ runner.temp }}/release-tag', build)
        dsh = (root / 'dsh-plugin.yml').read_text()
        self.assertIn('workflow_call:', dsh)
        self.assertIn('os: [ubuntu-24.04, ubuntu-24.04-arm, macos-26-intel, windows-latest]', dsh)
        self.assertEqual(dsh.count('ref: ${{ inputs.commit || github.sha }}'), 2)
        for filename in ['publish-dsh-plugin.yml', 'publish-openclaw-skill.yml']:
            workflow = (root / filename).read_text()
            self.assertIn('run-id: ${{ github.event.workflow_run.id }}', workflow)
            self.assertIn('python3 scripts/verify_trigger_release.py', workflow)
            self.assertIn('steps.trigger.outputs.tag', workflow)

    def test_trigger_metadata_requires_exact_tag_and_ancestry(self):
        with tempfile.TemporaryDirectory() as tmp:
            folder = Path(tmp)
            tag, sha, parent = 'v20261228-123456', 'a'*40, 'b'*40
            (folder / 'release-commit').write_text(sha + '\n')
            (folder / 'release-tag').write_text(tag + '\n')
            ref = {'type': 'commit', 'sha': sha}
            responses = {'git/ref/tags/' + tag: {'object': ref},
                         'commits/' + sha: {'parents': [{'sha': parent}]}}
            for trigger in (sha, parent):
                self.assertEqual(resolve(folder, trigger, responses.__getitem__), (tag, sha))
            with self.assertRaisesRegex(ValueError, 'triggering'):
                resolve(folder, 'c'*40, responses.__getitem__)
            ref['sha'] = parent
            with self.assertRaisesRegex(ValueError, 'tag'):
                resolve(folder, parent, responses.__getitem__)
            (folder / 'release-tag').write_text('latest')
            with self.assertRaisesRegex(ValueError, 'Invalid'):
                resolve(folder, parent, responses.__getitem__)

    def test_docker_images_use_patched_go_and_embed_the_source_commit(self):
        root = Path(__file__).resolve().parents[2]
        go_mod = (root / "server/go.mod").read_text(encoding="utf-8")
        go_version = next(
            line.split()[1] for line in go_mod.splitlines() if line.startswith("go ")
        )
        for relative in ("Dockerfile", "Dockerfile.no-db", "server/Dockerfile"):
            dockerfile = (root / relative).read_text(encoding="utf-8")
            self.assertIn(f"ARG GO_VERSION={go_version}", dockerfile)
            self.assertIn("ARG BUILD_COMMIT=docker", dockerfile)
            self.assertIn("BuildCommit=${BUILD_COMMIT}", dockerfile)

        arm = (root / ".github/workflows/arm-controller-tests.yml").read_text()
        self.assertIn("BUILD_COMMIT=${{ github.sha }}", arm)
        workflow = (root / ".github/workflows/build_docker.yml").read_text()
        self.assertEqual(workflow.count("BUILD_COMMIT=${{ needs.check-workflow-success.outputs.commit }}"), 2)
        self.assertEqual(workflow.count("SERVER_VERSION=${{ needs.check-workflow-success.outputs.tag }}"), 2)
        self.assertEqual(workflow.count("FRONTEND_SOURCE=release"), 2)
        self.assertEqual(workflow.count('run: &stage_release_assets |'), 1)
        self.assertEqual(workflow.count('run: *stage_release_assets'), 1)
        self.assertIn('unzip -q "$RUNNER_TEMP/release/web-dist.zip" -d .release-web', workflow)
        for relative in ("Dockerfile", "Dockerfile.no-db"):
            dockerfile = (root / relative).read_text()
            self.assertIn("ARG FRONTEND_SOURCE=build", dockerfile)
            self.assertIn("FROM frontend-${FRONTEND_SOURCE} AS frontend-builder", dockerfile)
            self.assertIn("COPY .release-web/ /app/web/dist/", dockerfile)
            self.assertIn("COPY --from=frontend-builder /app/web/dist /var/www/html", dockerfile)
        self.assertNotIn("/releases/latest", workflow)
        self.assertIn("git ls-remote origin", workflow)
        release = (root / ".github/workflows/build.yml").read_text()
        self.assertEqual(release.count("ref: ${{ needs.prepare-release.outputs.commit }}"), 3)
        for data in (release, workflow):
            self.assertIn("name: release-source", data)

    def test_docker_asset_window_and_checksum_gate(self):
        root = Path(__file__).resolve().parents[2]
        workflow = (root / ".github/workflows/build_docker.yml").read_text()
        stage = workflow.split("run: &stage_release_assets |\n", 1)[1]
        stage = textwrap.dedent(stage.split("        python3 scripts/verify_release_consistency.py", 1)[0])
        # gh can exit zero with an incomplete set when one asset is being replaced.
        fixture = r"""
        sleep() { :; }
        gh() {
          echo call >> attempts
          while [[ "$1" != --dir ]]; do shift; done
          local target="$2"
          (
            cd "$target"
            echo web > web-dist.zip
            echo one > oneclickvirt-agent-linux-amd64.tar.gz
            echo two > oneclickvirt-agent-linux-arm64.tar.gz
            if [[ "$MODE" == absent || ( "$MODE" == window && "$attempt" == 1 ) ]]; then
              exit 0
            fi
            sha256sum web-dist.zip oneclickvirt-agent-linux-amd64.tar.gz > SHA256SUMS
            if [[ "$MODE" != omitted ]]; then
              sha256sum oneclickvirt-agent-linux-arm64.tar.gz >> SHA256SUMS
            fi
            if [[ "$MODE" == corrupt ]]; then echo different > web-dist.zip; fi
          )
        }
        """
        for mode, ok, attempts in (("window", True, 2), ("absent", False, 3),
                                   ("omitted", False, 1), ("corrupt", False, 1)):
            with self.subTest(mode=mode), tempfile.TemporaryDirectory() as temp:
                env = dict(os.environ, MODE=mode, RUNNER_TEMP=temp, TAG="v1", GITHUB_REPOSITORY="fixture")
                result = subprocess.run(["bash", "-c", fixture + stage], cwd=temp, env=env,
                                        text=True, capture_output=True)
                self.assertEqual(result.returncode == 0, ok, result.stderr)
                self.assertEqual(len((Path(temp) / "attempts").read_text().splitlines()), attempts)

    def create_dist(self, root: Path, sponsor_text: str = "") -> None:
        (root / "js").mkdir(parents=True)
        (root / "index.html").write_text(
            '<script src="/js/app.js"></script><script src="/js/home.js"></script>\n',
            encoding="utf-8",
        )
        (root / "js/app.js").write_text("application chunk", encoding="utf-8")
        (root / "js/home.js").write_text(
            sponsor_text or "DartNode IBM LinuxONE fossvps ForZTN", encoding="utf-8"
        )

    def test_dist_references_and_sponsors_are_verified(self):
        with tempfile.TemporaryDirectory() as directory:
            root = Path(directory)
            self.create_dist(root)
            result = verify_dist(root)
            self.assertIn("js/app.js", result["assets"])
            manifest = write_manifest(root, "abc123", "v20261226-010000", result)
            self.assertEqual(json.loads(manifest.read_text())["commit"], "abc123")

    def test_forbidden_sponsor_is_rejected(self):
        with tempfile.TemporaryDirectory() as directory:
            root = Path(directory)
            self.create_dist(root, "Linux DO")
            with self.assertRaisesRegex(ValueError, "forbidden sponsor"):
                verify_dist(root)

    def test_missing_asset_is_rejected(self):
        with tempfile.TemporaryDirectory() as directory:
            root = Path(directory)
            root.mkdir(exist_ok=True)
            (root / "index.html").write_text('<script src="/js/missing.js"></script>', encoding="utf-8")
            with self.assertRaisesRegex(ValueError, "missing asset"):
                verify_dist(root)

    def test_archive_manifest_hashes_and_version_are_verified(self):
        with tempfile.TemporaryDirectory() as directory:
            root = Path(directory)
            dist = root / "dist"
            dist.mkdir()
            self.create_dist(dist)
            result = verify_dist(dist)
            write_manifest(dist, "abc123", "v20261226-010000", result)
            archive = root / "web-dist.zip"
            with ZipFile(archive, "w") as package:
                for path in dist.rglob("*"):
                    if path.is_file():
                        package.write(path, path.relative_to(dist).as_posix())
            verify_archive(archive, "abc123", "v20261226-010000", None)
            with self.assertRaisesRegex(ValueError, "manifest version"):
                verify_archive(archive, "abc123", "v20261226-010001", None)

    def test_online_check_allows_edge_injected_assets_but_checks_release_assets(self):
        home = b"DartNode IBM LinuxONE fossvps ForZTN"
        index = (
            b'<script src="/js/home.js"></script>'
            b'<script src="/cdn-cgi/scripts/7d0fa10a/cloudflare-static/rocket-loader.min.js"></script>'
        )
        manifest = {
            "serverVersion": "v20261226-010000",
            "assets": {"index.html": sha256(index), "js/home.js": sha256(home)},
            "sponsors": list(EXPECTED_SPONSORS),
        }
        responses = {
            "index.html": index,
            "release-manifest.json": json.dumps(manifest).encode(),
            "js/home.js": home,
            "api/v1/public/version": json.dumps({"data": {"server_version": "v20261226-010000 (official)"}}).encode(),
        }

        def fake_fetch(url):
            for path, data in responses.items():
                if url.endswith(path):
                    return data
            raise AssertionError(f"unexpected request: {url}")

        with patch("verify_release_consistency.fetch", side_effect=fake_fetch):
            verify_online("https://example.invalid", "v20261226-010000")
            with self.assertRaisesRegex(ValueError, "deployed commit"):
                verify_online("https://example.invalid", None, "wrong-commit")
            with self.assertRaisesRegex(ValueError, "published archive"):
                verify_online("https://example.invalid", None, expected_manifest={})
            responses["js/home.js"] = home + b"unexpected"
            with self.assertRaisesRegex(ValueError, "asset hash mismatch"):
                verify_online("https://example.invalid", None)


if __name__ == "__main__":
    unittest.main()
