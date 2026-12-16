"""Public CI pulls never consult or overwrite ambient registry credentials."""
import importlib.util
import json
import os
from pathlib import Path
import re
import shutil
import stat
import subprocess
import tempfile
import unittest

ROOT = Path(__file__).resolve().parents[1]
SPEC = importlib.util.spec_from_file_location("public_docker", ROOT / ".github/actions/public-docker/configure.py")
PUBLIC_DOCKER = importlib.util.module_from_spec(SPEC)
SPEC.loader.exec_module(PUBLIC_DOCKER)


class PublicDockerTests(unittest.TestCase):
    def test_stale_credentials_and_helpers_are_not_reused_or_modified(self):
        with tempfile.TemporaryDirectory() as temporary:
            root = Path(temporary)
            original = root / "original"
            original.mkdir()
            secret = "synthetic-stale-token"
            payload = json.dumps({"credsStore": "synthetic", "auths": {"https://index.docker.io/v1/": {"auth": secret}}})
            (original / "config.json").write_text(payload)
            exported = root / "github.env"
            ambient = {"RUNNER_TEMP": temporary, "GITHUB_ENV": str(exported),
                       "DOCKER_CONFIG": str(original), "DOCKER_AUTH_CONFIG": secret}
            directory = PUBLIC_DOCKER.configure(ambient)
            settings = dict(line.split("=", 1) for line in exported.read_text().splitlines())
            self.assertEqual(Path(settings["DOCKER_CONFIG"]), directory)
            self.assertNotEqual(directory, original)
            self.assertEqual((original / "config.json").read_text(), payload)
            self.assertEqual(ambient["DOCKER_AUTH_CONFIG"], secret)
            self.assertNotIn(secret, exported.read_text())
            self.assertEqual(json.loads(settings["DOCKER_AUTH_CONFIG"]), {"auths": {}})
            # The explicit empty Hub entry blocks Docker's default-helper autodetection.
            self.assertEqual(json.loads((directory / "config.json").read_text()),
                             {"auths": {"https://index.docker.io/v1/": {}}})
            self.assertEqual(stat.S_IMODE(directory.stat().st_mode), 0o700)
            self.assertEqual(stat.S_IMODE((directory / "config.json").stat().st_mode), 0o600)
            self.assertNotEqual(PUBLIC_DOCKER.configure(ambient), directory)

    @unittest.skipUnless(shutil.which("docker"), "Docker CLI required")
    def test_docker_does_not_invoke_ambient_credential_helpers(self):
        # logout is local-only: no daemon, registry, network or real credential store.
        with tempfile.TemporaryDirectory() as temporary:
            root = Path(temporary)
            exported = root / "github.env"
            PUBLIC_DOCKER.configure({"RUNNER_TEMP": temporary, "GITHUB_ENV": str(exported)})
            trap = root / "helper-called"
            for helper in ("pass", "secretservice", "osxkeychain", "desktop"):
                path = root / ("docker-credential-" + helper)
                path.write_text('#!/bin/sh\ntouch "$HELPER_TRAP"\nexit 57\n')
                path.chmod(0o700)
            env = {**os.environ, **dict(line.split("=", 1) for line in exported.read_text().splitlines()),
                   "PATH": temporary + os.pathsep + os.environ.get("PATH", ""), "HELPER_TRAP": str(trap)}
            result = subprocess.run([shutil.which("docker"), "logout", "docker.io"],
                                    env=env, capture_output=True, text=True, timeout=15)
            self.assertEqual(result.returncode, 0, result.stderr)
            self.assertFalse(trap.exists(), "Docker used an ambient credential helper")

    def test_docker_jobs_configure_credentials_before_pulling_images(self):
        jobs = {
            "test.yml": {name: "run: make redis-up" for name in
                         ("driver", "go_tests", "snapshots", "integrations", "cluster_api_go_tests", "cluster_api_snapshots")},
            "release.yml": {"linux": "docker/setup-buildx-action", "platforms": "docker pull"},
            "olap-harness.yml": {"worker-memory-cgroup": "docker run"},
            "flex-uri-suite.yml": {"flex-uri-suite": "bash flex-uri-suite.sh"},
            "wheel-client.yml": {"validate": "run: bash scripts/start_partition_tls.sh"},
        }
        for workflow, selected in jobs.items():
            source = (ROOT / ".github/workflows" / workflow).read_text()
            if workflow != "wheel-client.yml":
                self.assertIn(".github/actions/public-docker/**", source)
            for name, first_pull in selected.items():
                with self.subTest(workflow=workflow, job=name):
                    match = re.search(r"^  " + re.escape(name) + r":\n.*?(?=^  [\w-]+:|\Z)", source, re.M | re.S)
                    self.assertIsNotNone(match)
                    job = match.group()
                    self.assertLess(job.index("/public-docker"), job.index(first_pull))
                    if workflow in ("release.yml", "flex-uri-suite.yml", "wheel-client.yml"):
                        self.assertIn("ref: ${{ github.workflow_sha }}", job)
                        self.assertIn("uses: ./.workflow/.github/actions/public-docker", job)


if __name__ == "__main__":
    unittest.main()
