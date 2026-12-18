"""Verify staged development packages in a temporary registry, optionally with Docker."""
import argparse
import os
from pathlib import Path
import subprocess
import sys
import tempfile

ROOT = Path(__file__).resolve().parents[3]


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--wireguard", action="store_true", help="also test SSH and SFTP over a disposable Docker gateway")
    parser.add_argument("--without-native-mesh", action="store_true",
                        help="test the five packages that can be built with only the RDP native toolchain")
    args = parser.parse_args()
    cache = ROOT / ".cache" / "plugins"
    cache.mkdir(exist_ok=True, parents=True)
    env = {k: v for k, v in os.environ.items() if k != "MYGO_UPDATER_PRIVATE_KEY"}
    with tempfile.TemporaryDirectory(dir=cache, prefix="packages-") as tmp:
        env["BURROW_DEV_PLUGIN_DIR"] = tmp
        run = lambda cmd: subprocess.run(cmd, env=env, cwd=ROOT, check=True)
        env.pop("BURROW_DEV_PLUGIN_CATALOG_ONLY", None)
        env.pop("BURROW_TEST_WITHOUT_NATIVE_MESH", None)
        only = []
        if args.without_native_mesh:
            env["BURROW_TEST_WITHOUT_NATIVE_MESH"] = "1"
            only = ["--only", "wireguard", "tailscale", "jumpserver", "rdp", "vnc"]
        run([sys.executable, "-B", "tools/build/plugins.py", "--dev", "--offline", "--out", tmp, *only])
        flags = ["go", "test", "-mod=readonly", "-tags=pluginintegration,ts_omit_logtail,burrow_dev_plugins",
                 "-count=1", "-timeout=2m", "-v"]
        if sys.platform != "win32" and env.get("CGO_ENABLED") != "0":
            flags.append("-race")
        run([*flags, "-run", "^Test(Signed(WorkerLifecycle|PluginSettings|RDPTransport)|DevelopmentRebuildSameVersion)$",
             "./internal/service/plugins", "./internal/infra/pluginrpc", "./internal/desktop/shell"])
        subset = Path(tmp) / "subset"
        run([sys.executable, "-B", "tools/build/plugins.py", "--dev", "--only", "jumpserver", "--out", str(subset)])
        env["BURROW_TEST_SUBSET_DIR"] = str(subset)
        run([*flags, "-run", "^TestSignedSubsetRebuild$", "./internal/service/plugins"])
        if args.wireguard:
            run([sys.executable, "-B", "test/fixtures/docker_fixtures.py", "run", "--with", "gateways",
                 "--", *flags, "-run", "^TestWireGuardPluginUpgrade$", "./internal/app"])


if __name__ == "__main__":
    main()
