"""Isolate public-image CI jobs from ambient Docker credentials and helpers."""
import json
import os
from pathlib import Path
import tempfile


def configure(environ):
    directory = Path(tempfile.mkdtemp(prefix="redis-adbc-public-docker-", dir=environ["RUNNER_TEMP"]))
    # A nonempty auths map prevents Docker from autodetecting a native
    # credential helper. This Hub entry contains no username/password/token.
    config = directory / "config.json"
    config.write_text(json.dumps({"auths": {"https://index.docker.io/v1/": {}}}) + "\n")
    config.chmod(0o600)
    # Recent Docker CLIs also read DOCKER_AUTH_CONFIG independently of the file.
    # Empty that overlay so its stale credentials cannot override this config.
    with Path(environ["GITHUB_ENV"]).open("a") as output:
        output.write(f"DOCKER_CONFIG={directory}\n")
        output.write('DOCKER_AUTH_CONFIG={"auths":{}}\n')
    return directory


if __name__ == "__main__":
    configure(os.environ)
    print("Configured isolated credentials for public Docker image pulls.")
