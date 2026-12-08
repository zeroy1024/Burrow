#!/usr/bin/env bash
set -euo pipefail

work_dir="$(mktemp -d "${RUNNER_TEMP:-${TMPDIR:-/tmp}}/burrow-gitleaks.XXXXXX")"
trap 'rm -rf "$work_dir"' EXIT
archive="$work_dir/gitleaks.tar.gz"
curl --fail --location --output "$archive" https://github.com/gitleaks/gitleaks/releases/download/v8.30.1/gitleaks_8.30.1_linux_x64.tar.gz
printf '%s  %s\n' 551f6fc83ea457d62a0d98237cbad105af8d557003051f41f3e7ca7b3f2470eb "$archive" | sha256sum --check --strict
tar -xzf "$archive" -C "$work_dir" gitleaks
"$work_dir/gitleaks" git --log-opts='--all --full-history' --redact=100 --no-banner .
"$work_dir/gitleaks" dir --redact=100 --no-banner .
