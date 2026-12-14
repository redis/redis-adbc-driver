"""Offline checks for integration installation coverage and the publication gate."""
import argparse
import hashlib
import json
from pathlib import Path
import re
import struct
import tempfile
import unittest
import zipfile

import release_latest
import verify_release_wheels

ROOT = Path(__file__).resolve().parents[1]


class PublicationTests(unittest.TestCase):
    def setUp(self):
        self.temporary = tempfile.TemporaryDirectory()
        self.addCleanup(self.temporary.cleanup)
        self.root = Path(self.temporary.name)
        self.args = argparse.Namespace(tag='v1.2.3', release=self.root / 'release.json',
                                       downloads=self.root / 'downloads', dist=self.root / 'dist')
        self.args.downloads.mkdir()
        assets = []
        for target in ('manylinux_2_28_x86_64', 'manylinux_2_28_aarch64', 'macosx_15_0_arm64'):
            name = f'adbc_driver_redis-1.2.3-py3-none-{target}.whl'
            native = bytearray(64)
            if target.startswith('manylinux'):
                native[:6] = b'\x7fELF\x02\x01'
                struct.pack_into('<H', native, 18, 183 if 'aarch64' in target else 62)
            else:
                native[:4] = b'\xcf\xfa\xed\xfe'
                struct.pack_into('<I', native, 4, 0x0100000C)
            with zipfile.ZipFile(self.args.downloads / name, 'w') as wheel:
                wheel.writestr('adbc_driver_redis/libadbc_driver_redis.so', native)
                wheel.writestr('adbc_driver_redis/sqlalchemy.py', '')
                wheel.writestr('adbc_driver_redis-1.2.3.dist-info/METADATA',
                               'Name: adbc-driver-redis\nVersion: 1.2.3\nProvides-Extra: dbapi\n'
                               'Provides-Extra: sqlalchemy\n')
            digest = self.checksum(name)
            assets.append({'name': name, 'digest': 'sha256:' + digest})
        self.release = {'tagName': 'v1.2.3', 'isDraft': False, 'isPrerelease': False, 'assets': assets}
        self.write_release()

    def checksum(self, name):
        digest = hashlib.sha256((self.args.downloads / name).read_bytes()).hexdigest()
        (self.args.downloads / (name + '.sha256')).write_text(digest + '  ' + name)
        return digest

    def write_release(self):
        self.args.release.write_text(json.dumps(self.release))

    def test_complete_release(self):
        verify_release_wheels.verify(self.args)
        self.assertEqual(len(list(self.args.dist.glob('*.whl'))), 3)

    def test_wheel_data_purelib_layout(self):
        # setuptools may place packages in .data/purelib for this py3-none wheel.
        name = next(p.name for p in self.args.downloads.glob('*arm64.whl'))
        path = self.args.downloads / name
        with zipfile.ZipFile(path) as wheel:
            files = {entry: wheel.read(entry) for entry in wheel.namelist()}
        with zipfile.ZipFile(path, 'w') as wheel:
            for entry, data in files.items():
                if not '.dist-info/' in entry:
                    entry = 'adbc_driver_redis-1.2.3.data/purelib/' + entry
                wheel.writestr(entry, data)
        digest = self.checksum(name)
        for asset in self.release['assets']:
            if asset['name'] == name:
                asset['digest'] = 'sha256:' + digest
        self.write_release()
        verify_release_wheels.verify(self.args)
        self.assertTrue((self.args.dist / name).is_file())

    def test_reject_missing_platform(self):
        next(self.args.downloads.glob('*.whl')).unlink()
        with self.assertRaisesRegex(AssertionError, 'Missing or unexpected'):
            verify_release_wheels.verify(self.args)
        self.assertFalse(self.args.dist.exists())

    def test_reject_corrupt_wheel(self):
        next(self.args.downloads.glob('*.whl')).write_bytes(b'corrupted')
        with self.assertRaisesRegex(AssertionError, 'Checksum mismatch'):
            verify_release_wheels.verify(self.args)
        self.assertFalse(self.args.dist.exists())

    def test_reject_draft_or_prerelease(self):
        for flag in ('isDraft', 'isPrerelease'):
            self.release[flag] = True
            self.write_release()
            with self.assertRaises(AssertionError):
                verify_release_wheels.verify(self.args)
            self.release[flag] = False

    def test_reject_architecture_even_with_valid_checksums(self):
        name = next(p.name for p in self.args.downloads.glob('*x86_64.whl'))
        path = self.args.downloads / name
        with zipfile.ZipFile(path) as wheel:
            files = {entry: wheel.read(entry) for entry in wheel.namelist()}
        header = bytearray(files['adbc_driver_redis/libadbc_driver_redis.so'])
        struct.pack_into('<H', header, 18, 183)
        files['adbc_driver_redis/libadbc_driver_redis.so'] = header
        with zipfile.ZipFile(path, 'w') as wheel:
            for entry, data in files.items():
                wheel.writestr(entry, data)
        digest = self.checksum(name)
        for asset in self.release['assets']:
            if asset['name'] == name:
                asset['digest'] = 'sha256:' + digest
        self.write_release()
        with self.assertRaises(ValueError):
            verify_release_wheels.verify(self.args)
        self.assertFalse(self.args.dist.exists())


def release_job(name):
    workflow = (ROOT / ".github/workflows/release.yml").read_text()
    match = re.search(rf"(?ms)^  {name}:\n(.*?)(?=^  [a-z][a-z0-9_-]*:\n|\Z)", workflow)
    if match is None:
        raise AssertionError(f"release.yml has no {name} job")
    return match.group(1)


class ReleaseWorkflowTests(unittest.TestCase):
    def test_distribution_installs_skip_pull_requests(self):
        platforms = release_job("platforms")
        self.assertIn("    if: github.event_name != 'pull_request'\n", platforms)
        arches = re.search(r"(?m)^        arch: \[(.*)\]$", platforms).group(1)
        images = re.search(r"(?m)^        image: \[(.*)\]$", platforms).group(1)
        self.assertEqual([a.strip() for a in arches.split(",")], ["amd64", "arm64"])
        self.assertEqual([i.strip().strip("'") for i in images.split(",")],
                         ["ubuntu:20.04", "ubuntu:22.04", "almalinux:8", "almalinux:9",
                          "amazonlinux:2023"])

    def test_nightly_run_installs_without_publishing_or_source_suite(self):
        workflow = (ROOT / ".github/workflows/release.yml").read_text()
        self.assertRegex(workflow, r"(?m)^  schedule:\n    - cron: ")
        published = "(github.event_name == 'release' || github.event_name == 'workflow_dispatch')"
        self.assertIn(published, " ".join(release_job("upload").split()))
        suite = re.search(r"- name: Test \(Redis Software\)\n        if: (.*)\n",
                          release_job("linux")).group(1)
        self.assertEqual(f"({suite})", published)


    def test_stable_release_is_latest_only_after_its_assets(self):
        # #868: a new stable release is a prerelease (skipped by releases/latest)
        # until upload has attached its assets.
        hold = release_job("hold")
        self.assertIn("    if: github.event_name == 'release'\n", hold)
        self.assertIn("      contents: write\n", hold)
        self.assertIn('[[ ! "$VERSION" =~ ^v[0-9]+\\.[0-9]+\\.[0-9]+$ ]]', hold)
        self.assertIn('gh release edit "$VERSION" --repo "$GITHUB_REPOSITORY" --prerelease\n', hold)

        upload = release_job("upload")
        needs = re.search(r"(?m)^    needs: \[(.*)\]$", upload).group(1)
        self.assertIn("hold", [n.strip() for n in needs.split(",")])
        # A failed hold must not stop the assets from being attached.
        self.assertNotIn("needs.hold.result", upload)
        attach = upload.index("- name: Attach to the release")
        promote = upload.index("- name: Make a held stable release a full release")
        record = upload.index("- name: Record completed release for automatic PyPI publication")
        self.assertLess(attach, promote)
        self.assertLess(promote, record)
        step = upload[promote:record]
        self.assertIn('[[ ! "$VERSION" =~ ^v[0-9]+\\.[0-9]+\\.[0-9]+$ ]]', step)
        self.assertIn("--exclude-drafts --exclude-pre-releases", step)
        self.assertIn('python3 scripts/release_latest.py "$VERSION"', step)
        self.assertIn('--prerelease=false --latest="$latest"', step)
        # bash -e without pipefail: no pipeline may hide a failed gh call.
        self.assertNotIn("| python3", step)


class ReleaseLatestTests(unittest.TestCase):
    def test_newest_stable_release_is_latest(self):
        self.assertTrue(release_latest.latest("v0.0.35", ["v0.0.34", "v0.0.9", "v0.0.33"]))
        self.assertTrue(release_latest.latest("v0.1.0", ["v0.0.99"]))
        self.assertTrue(release_latest.latest("v1.0.0", []))

    def test_rebuilt_older_release_is_not_latest(self):
        self.assertFalse(release_latest.latest("v0.0.33", ["v0.0.34", "v0.0.32"]))
        self.assertFalse(release_latest.latest("v0.0.9", ["v0.0.10"]))
        self.assertFalse(release_latest.latest("v0.9.0", ["v1.0.0"]))

    def test_own_tag_and_other_tags(self):
        self.assertTrue(release_latest.latest("v0.0.34", ["v0.0.34\n", "v0.0.33"]))
        self.assertTrue(release_latest.latest("v0.0.34", ["v0.0.40-rc.1", "nightly", "0.0.50"]))

    def test_tag_must_be_stable(self):
        for tag in ("v0.0.35-rc.1", "0.0.35", "v0.0", "nightly"):
            with self.subTest(tag=tag), self.assertRaises(ValueError):
                release_latest.latest(tag, [])

    def test_command_line(self):
        import contextlib
        import io
        import sys
        def run(argv, stdin):
            out, err = io.StringIO(), io.StringIO()
            old = sys.stdin
            sys.stdin = io.StringIO(stdin)
            try:
                with contextlib.redirect_stdout(out), contextlib.redirect_stderr(err):
                    code = release_latest.main(argv)
            finally:
                sys.stdin = old
            return code, out.getvalue()
        self.assertEqual(run(["release_latest.py", "v0.0.35"], "v0.0.34\nv0.0.33\n"), (0, "true\n"))
        self.assertEqual(run(["release_latest.py", "v0.0.33"], "v0.0.34\n\n"), (0, "false\n"))
        self.assertEqual(run(["release_latest.py", "v0.0.35"], ""), (0, "true\n"))
        self.assertEqual(run(["release_latest.py", "v0.0.35-rc.1"], "")[0], 2)
        self.assertEqual(run(["release_latest.py"], "")[0], 2)


class ReleasePythonTests(unittest.TestCase):
    def test_wheel_build_and_installer_smoke_use_supported_python(self):
        workflow = (ROOT / '.github/workflows/release.yml').read_text()
        self.assertEqual(workflow.count('uv run --no-project --python 3.14 --with build --with packaging'), 2)
        self.assertNotIn('python3 scripts/check_native_install.py', workflow)
        self.assertIn('/tmp/redis-wheel-smoke/bin/python scripts/check_native_install.py', workflow)


class InstallationCoverageTests(unittest.TestCase):
    def test_every_current_inventory_row_has_an_installation_route(self):
        def rows(file):
            result = {}
            for line in file.read_text().splitlines():
                cells = line.split('|')
                if len(cells) > 3 and cells[1].strip().isdigit():
                    result[int(cells[1].strip())] = cells[2].strip()
            return result
        inventory = rows(ROOT / 'docs/data-engineering-adbc-support.md')
        installation = rows(ROOT / 'docs/integration-installation.md')
        self.assertTrue(inventory)
        self.assertEqual(installation, inventory)


if __name__ == '__main__':
    unittest.main()
