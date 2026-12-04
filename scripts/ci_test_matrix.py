"""Select Redis CI coverage: pull requests run arm64; other events run both architectures.

Nightly, release and manual runs keep amd64, so an amd64-only failure appears
at the latest in the next nightly run.
"""

import argparse
import json


ARCHITECTURES = (("amd64", "ubuntu-24.04"), ("arm64", "ubuntu-24.04-arm"))


def select_matrix(event):
    environments = ["software-cluster"]
    integrations = "software-cluster"
    return {"include": [
        {"arch": arch, "runner": runner, "environment": environment,
         "integrations": environment == integrations}
        for arch, runner in ARCHITECTURES
        if event != "pull_request" or arch == "arm64"
        for environment in environments
    ]}


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--event", required=True)
    args = parser.parse_args()
    print(json.dumps(select_matrix(args.event), separators=(",", ":")))


if __name__ == "__main__":
    main()
