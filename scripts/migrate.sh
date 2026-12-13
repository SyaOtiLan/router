#!/usr/bin/env bash
set -euo pipefail

root_dir="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
bin_path="$root_dir/build/router"
config_path="${ROUTER_CONFIG:-$root_dir/config.yaml}"
log_dir="${ROUTER_LOG_DIR:-$root_dir/logs}"

if [[ ! -x "$bin_path" ]]; then
  echo "Binary not found or not executable: $bin_path" >&2
  exit 1
fi
if [[ ! -f "$config_path" ]]; then
  echo "Config file not found: $config_path" >&2
  exit 1
fi

mkdir -p "$log_dir"
cd "$root_dir"
exec "$bin_path" --mode migrate --config "$config_path" --log-dir "$log_dir"
