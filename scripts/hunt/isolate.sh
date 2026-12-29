#!/usr/bin/env bash
# Runs target.sh as a throwaway user in a systemd sandbox, so third-party code
# cannot reach the runner's tokens, its workspace or the programs later steps
# run. Then copies back what it wrote.
# usage: scripts/hunt/isolate.sh <target> <commit> <stutter-binary> <result-dir>
set -euo pipefail
[ "${GITHUB_ACTIONS:-}" = true ] || { echo "this runs third-party code: GitHub-hosted runners only" >&2; exit 2; }
cd "$(dirname "$0")/../.."
TARGET=$1 SHA=$2 BIN=$3 RESULT=$4
H=/home/hunter
TOOLS=$PATH # has node and uv; only the sandbox uses it
export PATH=/usr/bin:/bin

sudo useradd --create-home --shell /bin/bash hunter
sudo mkdir -p $H/stutter/bin $H/out
sudo cp -R scripts targets $H/stutter/
sudo cp "$BIN" $H/stutter/bin/stutter
sudo chown -R hunter:hunter $H

# A separate user is not enough: runner images leave /opt and /usr/share
# writable by everyone, and /opt holds programs on the PATH of later steps.
# When the command ends or time runs out, everything it started is killed.
sandbox() {
  sudo systemd-run --quiet --wait --collect --service-type=exec --expand-environment=no --uid=hunter --gid=hunter \
    --working-directory=$H --setenv=HOME=$H --setenv=LANG=C.UTF-8 --setenv=CI=true --setenv=PATH="$TOOLS" \
    -p NoNewPrivileges=yes -p ProtectSystem=strict -p ReadWritePaths=$H -p PrivateTmp=yes \
    -p InaccessiblePaths=/home/runner -p InaccessiblePaths=-/run/docker.sock -p ProtectProc=invisible \
    -p LimitNOFILE=65536 -p KillSignal=SIGKILL -p RuntimeMaxSec=150min \
    -p StandardOutput=null -p StandardError=null "$@"
}

# systemd can skip a restriction it cannot apply, so check before trusting it.
# shellcheck disable=SC2016
sandbox /usr/bin/bash -c '
  [ -w "$HOME" ] || exit 1
  for d in ${PATH//:/ } /opt /usr/share /etc; do [ ! -w "$d" ] || exit 1; done
  ! ls /home/runner && ! sudo -n true' ||
  { echo "the sandbox does not hold, not running $TARGET" >&2; exit 1; }

# How it ended is in status.json, which says broken until the last line.
sandbox /usr/bin/bash $H/stutter/scripts/hunt/target.sh "$TARGET" "$SHA" $H/out || true
if pgrep -u hunter >/dev/null; then
  echo "processes outlived the sandbox" >&2
  exit 1
fi

mkdir -p "$RESULT"
# Regular files only: a link could point anywhere once unpacked. File names can
# describe a finding, so errors that would print them are dropped.
sudo -u hunter bash -c "cd $H/out && find . -type f -print0 | tar --null -czf - -T -" >"$RESULT/findings.tgz" 2>/dev/null
sudo -u hunter timeout 10 head -c 1000 $H/out/status.json >"$RESULT/status.json" 2>/dev/null || true
