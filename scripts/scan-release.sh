#!/usr/bin/env bash
# The release runner supplies a Docker archive. No registry credentials are needed.
set -euo pipefail
archive=${1:?Supply the tested image archive}
test -s "$archive"
tools=$(mktemp -d)
trap 'rm -f "$tools/trivy.tgz" "$tools/trivy"; rmdir "$tools"' EXIT
curl --fail --silent --show-error --location --retry 2 --max-time 120 \
  https://github.com/aquasecurity/trivy/releases/download/v0.77.0/trivy_0.77.0_Linux-64bit.tar.gz \
  --output "$tools/trivy.tgz"
echo "c9504e6ff8184b91e8e7266c84ad8538f76347f1e5488e07cb083855883cd9a6  $tools/trivy.tgz" | sha256sum -c -
tar -xzf "$tools/trivy.tgz" -C "$tools" trivy
export TRIVY_DISABLE_TELEMETRY=true
"$tools/trivy" image --input "$archive" --scanners vuln --severity HIGH,CRITICAL --exit-code 1 --no-progress
"$tools/trivy" --version
