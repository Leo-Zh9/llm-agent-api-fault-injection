#!/usr/bin/env bash
# Runs target.sh as a throwaway user with no sudo and an empty environment, so
# third-party code cannot reach the runner's tokens or its workspace. Then stops
# everything that user started and copies back what it wrote.
# usage: scripts/hunt/isolate.sh <target> <commit> <stutter-binary> <result-dir>
set -euo pipefail
[ "${GITHUB_ACTIONS:-}" = true ] || { echo "this runs third-party code: GitHub-hosted runners only" >&2; exit 2; }
cd "$(dirname "$0")/../.."
TARGET=$1 SHA=$2 BIN=$3 RESULT=$4
H=/home/hunter

sudo useradd --create-home --shell /bin/bash hunter
sudo mkdir -p $H/stutter/bin $H/out
sudo cp -R scripts targets $H/stutter/
sudo cp "$BIN" $H/stutter/bin/stutter
sudo chown -R hunter:hunter $H

sudo -u hunter env -i HOME=$H USER=hunter LANG=C.UTF-8 CI=true PATH="$PATH" \
  timeout --kill-after=60 150m bash $H/stutter/scripts/hunt/target.sh "$TARGET" "$SHA" $H/out >/dev/null 2>&1 || true
sudo pkill -KILL -u hunter || true

mkdir -p "$RESULT"
# Regular files only: a link could point anywhere once unpacked.
sudo -u hunter bash -c "cd $H/out && find . -type f -print0 | tar --null -czf - -T -" >"$RESULT/findings.tgz"
sudo -u hunter cat $H/out/status.json >"$RESULT/status.json" 2>/dev/null || true
