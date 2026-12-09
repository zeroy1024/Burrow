#!/usr/bin/env bash
set -euo pipefail

config_path=""
while [ "$#" -gt 0 ]; do
  case "$1" in
    --config)
      if [ "$#" -lt 2 ]; then
        echo "usage: $0 [--config PATH]" >&2
        exit 2
      fi
      config_path="$2"
      shift 2
      ;;
    *)
      echo "unknown argument: $1" >&2
      exit 2
      ;;
  esac
done

config_args=()
if [ -n "$config_path" ]; then
  config_args=(--config "$config_path")
elif [ -f ".gitleaks.toml" ]; then
  config_args=(--config ".gitleaks.toml")
fi

work_dir="$(mktemp -d "${RUNNER_TEMP:-${TMPDIR:-/tmp}}/burrow-gitleaks.XXXXXX")"
trap 'rm -rf "$work_dir"' EXIT

os_name="$(uname -s)"
arch_name="$(uname -m)"
if [ "$os_name" = "Linux" ] && [ "$arch_name" = "x86_64" ]; then
  archive="$work_dir/gitleaks.tar.gz"
  curl --fail --location --output "$archive" https://github.com/gitleaks/gitleaks/releases/download/v8.30.1/gitleaks_8.30.1_linux_x64.tar.gz
  printf '%s  %s\n' 551f6fc83ea457d62a0d98237cbad105af8d557003051f41f3e7ca7b3f2470eb "$archive" | sha256sum --check --strict
  tar -xzf "$archive" -C "$work_dir" gitleaks
  gitleaks_bin="$work_dir/gitleaks"
elif command -v gitleaks >/dev/null 2>&1; then
  gitleaks_bin="$(command -v gitleaks)"
else
  echo "gitleaks not found in PATH on ${os_name}/${arch_name}; install gitleaks (e.g. brew install gitleaks)" >&2
  exit 1
fi

"$gitleaks_bin" git "${config_args[@]}" --log-opts='--all --full-history' --redact=100 --no-banner .
"$gitleaks_bin" dir "${config_args[@]}" --redact=100 --no-banner .
