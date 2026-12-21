"""Stage architecture-specific native libraries bundled with Burrow."""
import argparse
import json
import subprocess

from mesh import build_mesh
from rdp import build_rdp


def build_native(system, arch):
    arches = ("arm64", "amd64") if system == "darwin" and arch == "universal" else (arch,)
    for target_arch in arches:
        build_mesh(system, target_arch)
        build_rdp(system, target_arch)


if __name__ == "__main__":
    host = json.loads(subprocess.check_output(["go", "env", "-json", "GOHOSTOS", "GOHOSTARCH"]))
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--platform", choices=("darwin", "windows", "linux"), default=host["GOHOSTOS"])
    parser.add_argument("--arch", choices=("amd64", "arm64", "universal"), default=host["GOHOSTARCH"])
    parser.add_argument("--rdp-only", action="store_true", help="build just the RDP runtime for standalone checks")
    args = parser.parse_args()
    if args.arch == "universal" and args.platform != "darwin":
        parser.error("--arch universal is only supported for --platform darwin")
    if args.rdp_only:
        arches = ("arm64", "amd64") if args.arch == "universal" else (args.arch,)
        for target_arch in arches:
            build_rdp(args.platform, target_arch)
    else:
        build_native(args.platform, args.arch)
