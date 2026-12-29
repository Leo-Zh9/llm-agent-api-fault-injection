#!/usr/bin/env bash
# Decides whether a target needs a run: not if this upstream commit and this
# stutter code were checked before. Markers are empty-ish artifacts, so nothing
# needs write access to the repo.
# Reads TARGET, REPO, REF, PR, FORCE and GH_TOKEN. Writes step outputs.
set -euo pipefail
cd "$(dirname "$0")/../.."

out() { echo "$1=$2" >>"$GITHUB_OUTPUT"; }
row() { # upstream schedules passed failed result
  {
    echo "| target | upstream commit | schedules run | passed | failed | result |"
    echo "|---|---|---|---|---|---|"
    echo "| $TARGET | $1 | $2 | $3 | $4 | $5 |"
  } >>"$GITHUB_STEP_SUMMARY"
  echo "$TARGET $1 schedules=$2 passed=$3 failed=$4 $5"
}
# Unexpired artifacts of that name made by this repository, not by a fork.
seen() {
  gh api "repos/$GITHUB_REPOSITORY/actions/artifacts?name=$1&per_page=100" --jq \
    '[.artifacts[] | select((.expired | not) and .workflow_run.head_repository_id == .workflow_run.repository_id)][0].workflow_run.id // empty' ||
    echo "::warning::could not list artifacts, running anyway" >&2
}

if [ -n "${PR:-}" ]; then
  # A PR is tested as GitHub's merge of it into the current base branch.
  read -r state mergeable <<<"$(gh api "repos/$REPO/pulls/$PR" --jq '"\(.state) \(.mergeable)"')"
  [ "$mergeable" != false ] || state="$state but conflicts with its base"
  if [ "$state" != open ]; then
    row "$REPO#$PR" - - - "PR $state, not run"
    out action skip
    exit 0
  fi
fi

sha=$(git ls-remote "https://github.com/$REPO" "${REF:-HEAD}" | cut -f1)
if ! [[ $sha =~ ^[0-9a-f]{40}$ ]]; then
  row "$REPO" 0 - - "BROKEN (upstream commit not found)"
  out action broken
  exit 0
fi

dir=${TARGET%-pr*}
code=$(git rev-parse HEAD:cmd HEAD:internal HEAD:go.mod HEAD:go.sum HEAD:scripts/hunt/target.sh HEAD:scripts/bootstrap.sh \
  HEAD:scripts/pgcrypto-shim "HEAD:targets/$dir" HEAD:targets/stripe HEAD:.github/workflows/hunt.yml | sha1sum | cut -c1-12)
checked=checked-$TARGET-${sha:0:12}-$code
broken=broken-$TARGET-${sha:0:12}-$code-$(date -u +%Y%m%d)

out sha "$sha"
out checked "$checked"
out broken "$broken"

if [ "${FORCE:-}" != true ]; then
  run=$(seen "$checked")
  if [ -n "$run" ]; then
    row "$REPO@${sha:0:12}" - - - "unchanged, checked in run $run"
    out action skip
    exit 0
  fi
  # A broken harness is retried once a day, and stays red until it works.
  run=$(seen "$broken")
  if [ -n "$run" ]; then
    row "$REPO@${sha:0:12}" 0 - - "BROKEN (see run $run)"
    out action broken
    exit 0
  fi
fi
out action run
