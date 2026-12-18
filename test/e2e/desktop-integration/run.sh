#!/bin/sh
# Keep the test binaries separate from the application and its credentials.
set -eu
cd "$(dirname "$0")/../../.."
case "$(uname -s)" in
  Darwin) ext=dylib ;;
  Linux) ext=so ;;
  *) echo "The isolated native desktop tests require macOS or Linux" >&2;exit 1 ;;
esac
root="$PWD/.cache/remote-rollout"
export BUILDX_CONFIG="$root/buildx"
export TMPDIR="$root/tmp"
export CARGO_HOME="$PWD/.cache/rdp/cargo"
export CARGO_TARGET_DIR="$PWD/.cache/rdp/target"
export GOCACHE="$PWD/.cache/remote-p0/go"
mkdir -p "$TMPDIR" "$BUILDX_CONFIG"
target=$(mktemp -d "$root/panes.XXXXXX")
echo "Desktop integration logs: $target"
# A misspelled build tag or stale test filter can otherwise silently pass.
run_cases() {
    log="$target/$1.log"
    expected=$2
    shift 2
    echo "Running $expected (log: $log)"
    if ! "$@" >"$log" 2>&1; then
        cat "$log" >&2
        exit 1
    fi
    cat "$log"
    if grep -q -- '--- SKIP:' "$log"; then
        echo "A desktop integration case was skipped" >&2
        exit 1
    fi
    for name in $expected; do
        if ! grep -q "^--- PASS: $name (" "$log"; then
            echo "Missing desktop integration case: $name" >&2
            exit 1
        fi
    done
}
manifest=native/rdp/Cargo.toml
cargo test --locked --manifest-path "$manifest"
case "${BURROW_DESKTOP_RELEASE:-0}" in
    0) cargo build --locked --manifest-path "$manifest"
       library="$CARGO_TARGET_DIR/debug/libburrow_rdp.$ext" ;;
    1) python3 -B tools/build/native.py --rdp-only
       library="$PWD/resources/$(go env GOHOSTOS)-$(go env GOHOSTARCH)/burrow_rdp.$ext" ;;
    *) echo "BURROW_DESKTOP_RELEASE must be 0 or 1" >&2; exit 1 ;;
esac
export BURROW_RDP_LIB="$target/burrow_rdp.$ext"
docker build -t burrow/integration-desktop:local test/e2e/desktop-integration
docker build -t burrow/integration-sshd:local test/e2e/ssh-integration
tags=desktopintegration,ts_omit_logtail,burrow_dev_plugins
unset BURROW_DEV_PLUGIN_DIR BURROW_DEV_PLUGIN_CATALOG_ONLY
go test -mod=readonly -tags "$tags" -race -c -o "$target/gateway.test" ./internal/app
run_cases absent TestDesktopMissingComponent "$target/gateway.test" -test.v -test.timeout 1m -test.run '^TestDesktopMissingComponent$'
cp "$library" "$BURROW_RDP_LIB"
export BURROW_DEV_PLUGIN_DIR="$target/plugins"
python3 -B tools/build/plugins.py --dev --only rdp vnc --out "$BURROW_DEV_PLUGIN_DIR"
run_cases protocols "TestDockerVNC TestDockerVNCVeNCrypt TestDockerVNCClipboard TestOpenSSLTransport TestDockerXRDP TestGuacdProxy" \
    go test -mod=readonly -tags "$tags" -race -count=1 -timeout 5m -v -run 'DockerVNC|DockerXRDP|OpenSSLTransport|GuacdProxy' ./internal/infra/vnc ./internal/infra/rdp ./internal/infra/lion
run_cases direct "TestVNCPluginDirect TestVNCPluginPersistentTLS TestDeleteSiteCancelsVNCNegotiation" "$target/gateway.test" -test.v -test.timeout 2m -test.run '^Test(VNCPluginDirect|VNCPluginPersistentTLS|DeleteSiteCancelsVNCNegotiation)$'
run_cases gateway TestDesktopSSHGateway "$target/gateway.test" -test.v -test.timeout 2m -test.run '^TestDesktopSSHGateway$'
go test -mod=readonly -tags "$tags" -race -c -o "$target/panes.test" ./internal/desktop/views/ssh
run_cases panes "TestMixedRemoteWorkspace TestFourDesktopPanes TestDesktopReconnects TestDesktopRemoteLogout" \
    "$target/panes.test" -test.v -test.timeout 10h -test.run '^Test(MixedRemoteWorkspace|FourDesktopPanes|DesktopReconnects|DesktopRemoteLogout)$'
