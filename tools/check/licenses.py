"""Collect the pinned license texts shipped in Burrow's native packages."""

import argparse
from pathlib import Path
import re


project_root = Path(__file__).resolve().parents[2]
output = project_root / "THIRD_PARTY_NOTICES.md"
licenses_dir = project_root / "desktop/licenses"
sources = [
    *sorted(licenses_dir.glob("*.txt")),
    project_root / "core/design/termtheme/LICENSES.md",
    project_root / "desktop/internal/uikit/icons/lucide/LICENSE",
]

# Every runtime Go module in go.mod must map to a pinned license text file.
MODULE_LICENSES = {
    "filippo.io/edwards25519": "tailscale.txt",
    "github.com/akutz/memconn": "tailscale.txt",
    "github.com/alexbrainman/sspi": "tailscale.txt",
    "github.com/coder/websocket": "tailscale.txt",
    "github.com/creachadair/msync": "tailscale.txt",
    "github.com/dblohm7/wingoes": "tailscale.txt",
    "github.com/fxamacker/cbor/v2": "tailscale.txt",
    "github.com/gaissmai/bart": "tailscale.txt",
    "github.com/go-json-experiment/json": "tailscale.txt",
    "github.com/godbus/dbus/v5": "tailscale.txt",
    "github.com/golang/groupcache": "tailscale.txt",
    "github.com/google/go-cmp": "tailscale.txt",
    "github.com/hdevalence/ed25519consensus": "tailscale.txt",
    "github.com/huin/goupnp": "tailscale.txt",
    "github.com/jsimonetti/rtnetlink": "tailscale.txt",
    "github.com/mdlayher/netlink": "tailscale.txt",
    "github.com/mdlayher/socket": "tailscale.txt",
    "github.com/mitchellh/go-ps": "tailscale.txt",
    "github.com/pires/go-proxyproto": "tailscale.txt",
    "github.com/safchain/ethtool": "tailscale.txt",
    "github.com/tailscale/certstore": "tailscale.txt",
    "github.com/tailscale/go-winio": "tailscale.txt",
    "github.com/tailscale/hujson": "tailscale.txt",
    "github.com/tailscale/peercred": "tailscale.txt",
    "github.com/tailscale/web-client-prebuilt": "tailscale.txt",
    "github.com/tailscale/wireguard-go": "tailscale.txt",
    "github.com/x448/float16": "tailscale.txt",
    "go4.org/mem": "tailscale.txt",
    "go4.org/netipx": "tailscale.txt",
    "golang.org/x/exp": "tailscale.txt",
    "golang.org/x/term": "tailscale.txt",
    "golang.zx2c4.com/wireguard/windows": "tailscale.txt",
    "tailscale.com": "tailscale.txt",
    "filippo.io/age": "age.txt",
    "filippo.io/hpke": "x-crypto.txt",
    "github.com/Microsoft/go-winio": "go-winio.txt",
    "github.com/dustin/go-humanize": "sqlite.txt",
    "github.com/ebitengine/purego": "purego.txt",
    "github.com/egoist/mygo": "mygo.txt",
    "github.com/go-text/typesetting": "go-text.txt",
    "github.com/google/btree": "wireguard.txt",
    "github.com/google/jsonschema-go": "mcp.txt",
    "github.com/google/uuid": "sqlite.txt",
    "github.com/kr/fs": "sftp.txt",
    "github.com/mattn/go-isatty": "sqlite.txt",
    "github.com/modelcontextprotocol/go-sdk": "mcp.txt",
    "github.com/ncruces/go-strftime": "sqlite.txt",
    "github.com/pkg/sftp": "sftp.txt",
    "github.com/remyoudompheng/bigfft": "sqlite.txt",
    "github.com/segmentio/asm": "mcp.txt",
    "github.com/segmentio/encoding": "mcp.txt",
    "github.com/yosida95/uritemplate/v3": "mcp.txt",
    "golang.org/x/crypto": "x-crypto.txt",
    "golang.org/x/image": "x-image.txt",
    "golang.org/x/mod": "x-crypto.txt",
    "golang.org/x/net": "x-net.txt",
    "golang.org/x/oauth2": "mcp.txt",
    "golang.org/x/sync": "mcp.txt",
    "golang.org/x/sys": "go.txt",
    "golang.org/x/text": "x-text.txt",
    "golang.org/x/time": "mcp.txt",
    "golang.zx2c4.com/wintun": "wireguard.txt",
    "golang.zx2c4.com/wireguard": "wireguard.txt",
    "gvisor.dev/gvisor": "wireguard.txt",
    "modernc.org/libc": "sqlite.txt",
    "modernc.org/mathutil": "sqlite.txt",
    "modernc.org/memory": "sqlite.txt",
    "modernc.org/sqlite": "sqlite.txt",
    "mvdan.cc/sh/v3": "mvdan-sh.txt",
}

# Build-time dependencies pulled only by `tool github.com/egoist/mygo/cmd/mygo`
# and internal workspace modules never shipped as separate third-party libraries.
TOOL_ONLY_MODULES = {
    "github.com/ProtonMail/go-crypto",
    "github.com/cloudflare/circl",
    "github.com/klauspost/compress",
    "github.com/ulikunitz/xz",
    "go.digitalxero.dev/rpm",
    "github.com/zeroy1024/Burrow/core",
}

REQUIRE_LINE = re.compile(r"^\s*(?:require\s+)?([^\s/]+(?:/[^\s]+)+)\s+v\S+")


def parse_go_mod_modules(go_mod_path):
    modules = set()
    in_require = False
    for raw in go_mod_path.read_text(encoding="utf-8").splitlines():
        line = raw.split("//", 1)[0].strip()
        if not line:
            continue
        if line == "require (":
            in_require = True
            continue
        if in_require and line == ")":
            in_require = False
            continue
        if in_require or line.startswith("require "):
            match = REQUIRE_LINE.match(line)
            if match:
                modules.add(match.group(1))
    return modules


def verify_go_mod_coverage():
    modules = parse_go_mod_modules(project_root / "core/go.mod") | parse_go_mod_modules(project_root / "desktop/go.mod")
    missing = sorted(m for m in modules if m not in MODULE_LICENSES and m not in TOOL_ONLY_MODULES)
    if missing:
        raise SystemExit(
            "go.mod modules missing from tools/check/licenses.py MODULE_LICENSES: " + ", ".join(missing)
        )
    missing_files = sorted({
        filename
        for filename in MODULE_LICENSES.values()
        if not (licenses_dir / filename).is_file()
    })
    if missing_files:
        raise SystemExit(
            "MODULE_LICENSES references missing license files: " + ", ".join(missing_files)
        )


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--check", action="store_true", help="check the committed notice without rewriting it")
    args = parser.parse_args()
    verify_go_mod_coverage()
    sections = [
        "# Third-party notices\n\n"
        "Burrow's own code is licensed under the [MIT License](LICENSE). "
        "Third-party code and assets retain their respective licenses below.\n\n"
        "Generated by `python3 tools/check/licenses.py` from the pinned license texts. "
        "The complete notice and Burrow's LICENSE ship as native application resources; "
        "the About page also exposes the dependency licenses.\n"
    ]
    for source in sources:
        relative = source.relative_to(project_root).as_posix()
        sections.append(f"\n## {relative}\n\n~~~~text\n{source.read_text(encoding='utf-8').rstrip()}\n~~~~\n")
    notice = "".join(sections)
    if args.check:
        if output.read_text(encoding="utf-8") != notice:
            raise SystemExit("THIRD_PARTY_NOTICES.md is stale; run python3 tools/check/licenses.py")
    else:
        output.write_text(notice, encoding="utf-8")


if __name__ == "__main__":
    main()
