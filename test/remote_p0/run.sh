#!/bin/sh
# Run from any directory. Keep Cargo, Rust artifacts and Go builds local.
set -eu
cd "$(dirname "$0")/../.."
export CARGO_HOME="$PWD/.cache/remote-p0/cargo"
export CARGO_TARGET_DIR="$PWD/.cache/remote-p0/target"
export GOCACHE="$PWD/.cache/remote-p0/go"
case "$(uname -s)" in
  Darwin) ext=dylib ;;
  Linux) ext=so ;;
  *) echo "The isolated IronRDP probe requires Darwin or Linux" >&2; exit 1 ;;
esac
cargo build --locked --no-default-features --features probe --manifest-path native/rdp/Cargo.toml
export BURROW_P0_LIB="$CARGO_TARGET_DIR/debug/libburrow_rdp.$ext"
(cd core && GOWORK=off go test -tags remote_p0 -mod=readonly -race -timeout 120s -count="${P0_COUNT:-1}" "$@" ./test/remote_p0)
