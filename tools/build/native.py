"""Stage architecture-specific libraries for official plugin packages."""
import argparse
import json
import subprocess

from mesh import build_mesh
from rdp import build_rdp


def build_native(system, arch):
    build_mesh(system, arch)
    build_rdp(system, arch)


if __name__ == "__main__":
    host = json.loads(subprocess.check_output(["go", "env", "-json", "GOHOSTOS", "GOHOSTARCH"]))
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--platform", choices=("darwin", "windows", "linux"), default=host["GOHOSTOS"])
    parser.add_argument("--arch", choices=("amd64", "arm64"), default=host["GOHOSTARCH"])
    parser.add_argument("--rdp-only", action="store_true", help="build just the RDP runtime for standalone checks")
    args = parser.parse_args()
    (build_rdp if args.rdp_only else build_native)(args.platform, args.arch)
