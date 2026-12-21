#!/bin/sh
# Uses the release RDP library. No race instrumentation in timing tests.
set -eu
cd "$(dirname "$0")/../../.."
case "$(uname -s)" in
  Darwin) ext=dylib ;;
  Linux) ext=so ;;
  *) echo "Measurements require macOS or Linux" >&2; exit 1 ;;
esac
root="$PWD/.cache/remote-rollout"
export BUILDX_CONFIG="$root/buildx" TMPDIR="$root/tmp"
export GOCACHE="$PWD/.cache/remote-p0/go"
mkdir -p "$TMPDIR" "$BUILDX_CONFIG"
target=$(mktemp -d "$root/measure.XXXXXX")
echo "Measurement directory: $target"
python3 -B tools/build/native.py --rdp-only
cp "$PWD/desktop/resources/$(go env GOHOSTOS)-$(go env GOHOSTARCH)/burrow_rdp.$ext" "$target/burrow_rdp.$ext"
docker build -t burrow/integration-desktop:local test/e2e/desktop-integration
(cd desktop && GOWORK=off go test -mod=readonly -tags desktopintegration,ts_omit_logtail -c -o "$target/measure.test" ./internal/views/ssh)
for test in 'RemoteFrameCost/ssh' 'RemoteFrameCost/\(1920' 'RemoteFrameCost/\(2560' 'RemoteFrameCost/\(3840' 'RemoteInputLatency/tiger' 'RemoteInputLatency/xrdp'; do
    log="$target/${test##*/}.log"
    if ! "$target/measure.test" -test.v -test.run "^Test$test" -test.timeout 3m >"$log" 2>&1; then
        cat "$log" >&2
        exit 1
    fi
    cat "$log"
    case "$test" in
        */ssh) count=1 ;;
        RemoteFrameCost/*) count=2 ;;
        RemoteInputLatency/*) count=3 ;;
    esac
    if [ "$(grep -c ' n=40 p50_ms=' "$log")" != "$count" ]; then
        echo "Missing measurement samples for $test" >&2
        exit 1
    fi
done
