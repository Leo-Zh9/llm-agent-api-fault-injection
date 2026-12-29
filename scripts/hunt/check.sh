#!/usr/bin/env bash
# Decides whether a target needs a run: not if this upstream commit and this
# stutter code were checked before. Markers are empty-ish artifacts, so nothing
# needs write access to the repo.
# Reads TARGET, REPO, REF, PR, FORCE and GH_TOKEN. Writes step outputs.
# REF=latest-release means the tag of the newest release.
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
# The run that left an unexpired artifact of that name in this repository, not
# in a fork. Only a number counts: on an error gh prints the reply instead.
seen() {
  local id
  id=$(gh api "repos/$GITHUB_REPOSITORY/actions/artifacts?name=$1&per_page=100" --jq \
    '[.artifacts[] | select((.expired | not) and .workflow_run.head_repository_id == .workflow_run.repository_id)][0].workflow_run.id // empty') ||
    echo "::warning::could not list artifacts, running anyway" >&2
  [[ ! $id =~ ^[0-9]+$ ]] || echo "$id"
}

# A branch named hunt/<target> works on that target only.
branch=${GITHUB_REF_NAME:-}
if [[ $branch == hunt/* && -d targets/${branch#hunt/} && ${TARGET%-pr*} != "${branch#hunt/}" ]]; then
  row "$REPO" - - - "not this branch's target, not run"
  out action skip
  exit 0
fi

if [ -n "${PR:-}" ]; then
  # A PR is tested as GitHub's merge of it into the current base branch.
  # Asking makes GitHub redo that merge; mergeable is null until it is done.
  for _ in 1 2 3 4 5 6; do
    pr=$(gh api "repos/$REPO/pulls/$PR" --jq '"\(.state) \(.mergeable)"') || pr="unknown null"
    [[ $pr == "open null" || $pr == unknown* ]] || break
    sleep 10
  done
  read -r state mergeable <<<"$pr"
  if [[ $pr == "open null" || $state == unknown ]]; then
    row "$REPO#$PR" 0 - - "BROKEN (could not read the PR)"
    out action broken
    exit 0
  fi
  [ "$mergeable" != false ] || state="$state but conflicts with its base"
  if [ "$state" != open ]; then
    row "$REPO#$PR" - - - "PR $state, not run"
    out action skip
    exit 0
  fi
fi

if [ "${REF:-}" = latest-release ]; then
  # On an error gh prints the reply, so drop it: no tag is reported as BROKEN.
  tag=$(gh api "repos/$REPO/releases/latest" --jq .tag_name) || tag=
  REF=refs/tags/$tag
fi

sha=$(git ls-remote "https://github.com/$REPO" "${REF:-HEAD}" | cut -f1)
if ! [[ $sha =~ ^[0-9a-f]{40}$ ]]; then
  row "$REPO" 0 - - "BROKEN (upstream commit not found)"
  out action broken
  exit 0
fi

dir=${TARGET%-pr*}
code=$(git rev-parse HEAD:cmd HEAD:internal HEAD:go.mod HEAD:go.sum HEAD:scripts/hunt HEAD:scripts/bootstrap.sh \
  HEAD:scripts/pgcrypto-shim "HEAD:targets/$dir" HEAD:targets/stripe HEAD:.github/workflows/hunt.yml HEAD:.github/findings-cert.pem | sha1sum | cut -c1-12)
checked=checked-$TARGET-${sha:0:12}-$code
broken=broken-$TARGET-${sha:0:12}-$code-$(date -u +%Y%m%d)

out sha "$sha"
out checked "$checked"
out broken "$broken"

if [ "${FORCE:-}" != true ]; then
  for result in fail pass; do
    run=$(seen "$checked-$result")
    if [ -n "$run" ]; then
      row "$REPO@${sha:0:12}" - - - "unchanged, $result in run $run"
      out action skip
      exit 0
    fi
  done
  # A broken harness is retried once a day, and stays red until it works.
  run=$(seen "$broken")
  if [ -n "$run" ]; then
    row "$REPO@${sha:0:12}" 0 - - "BROKEN (see run $run)"
    out action broken
    exit 0
  fi
fi
out action run
