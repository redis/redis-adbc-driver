"""Select Redis CI coverage: pull requests run arm64; other events run both architectures.

Nightly, release and manual runs keep amd64, so an amd64-only failure appears
at the latest in the next nightly run.
"""

import argparse
import json


ARCHITECTURES = (("amd64", "ubuntu-24.04"), ("arm64", "ubuntu-24.04-arm"))
# The Go suite on a Redis Software OSS Cluster API database (#675). It runs on
# nightly, release and manual runs on both architectures, not on pull requests.
CLUSTER_API_ENVIRONMENT = "software-oss-cluster"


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


def select_cluster_api_matrix(event):
    """The Cluster API suite's rows; empty for pull requests."""
    return {"include": [
        {"arch": arch, "runner": runner, "environment": CLUSTER_API_ENVIRONMENT, "integrations": False}
        for arch, runner in ARCHITECTURES
        if event != "pull_request"
    ]}


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--event", required=True)
    parser.add_argument("--cluster-api", action="store_true",
                        help="select the OSS Cluster API Go suite's rows instead")
    args = parser.parse_args()
    select = select_cluster_api_matrix if args.cluster_api else select_matrix
    print(json.dumps(select(args.event), separators=(",", ":")))


if __name__ == "__main__":
    main()
