#!/usr/bin/env bash
# Downloads the newest encrypted result of every hunted target, and the newest
# log of a broken run (into <target>-broken), and decrypts them.
# Needs gh (signed in), openssl, and the private key for
# .github/findings-cert.pem (default ~/.stutter/findings-key.pem).
# usage: scripts/fetch-findings.sh [out-dir]    (default: hunt-results)
set -euo pipefail
cd "$(dirname "$0")/.."
OUT=${1:-hunt-results}
KEY=${STUTTER_FINDINGS_KEY:-$HOME/.stutter/findings-key.pem}
# gh fills {owner}/{repo} in from this clone's remote, so a rename does not break it.
REPO=${STUTTER_REPO:-'{owner}/{repo}'}
[ -f "$KEY" ] || { echo "no private key at $KEY" >&2; exit 1; }
umask 077
mkdir -p "$OUT"

# Newest unexpired artifact per name, ignoring runs from forks.
gh api --paginate "repos/$REPO/actions/artifacts?per_page=100" --jq \
  '.artifacts[] | select((.expired | not) and (.name | test("^(findings|broken-log)-"))
     and .workflow_run.head_repository_id == .workflow_run.repository_id)
   | [.name, .created_at, .id, .workflow_run.id] | @tsv' |
  sort -t$'\t' -k1,1 -k2,2r | awk -F'\t' '!seen[$1]++' |
  while IFS=$'\t' read -r name created id run; do
    case $name in
    findings-*) target=${name#findings-} ;;
    *) target=${name#broken-log-}-broken ;;
    esac
    tmp=$(mktemp -d)
    gh api "repos/$REPO/actions/artifacts/$id/zip" >"$tmp/a.zip"
    unzip -q -j "$tmp/a.zip" findings.tgz.enc -d "$tmp"
    openssl smime -decrypt -binary -inform DER -inkey "$KEY" -recip .github/findings-cert.pem \
      -in "$tmp/findings.tgz.enc" -out "$tmp/findings.tgz"
    rm -rf "${OUT:?}/$target"
    mkdir -p "$OUT/$target"
    tar -xzf "$tmp/findings.tgz" -C "$OUT/$target"
    rm -rf "$tmp"
    echo "$target  $created  run $run  $OUT/$target"
  done
