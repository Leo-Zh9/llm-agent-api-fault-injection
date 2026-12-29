#!/bin/sh
# Prints the state of every report linked in docs/upstream.md. Needs gh.
cd "$(dirname "$0")/.." || exit 1
grep -oE 'https://github\.com/[^/]+/[^/]+/(issues|pull)/[0-9]+' docs/upstream.md | sort -u | while read -r url; do
  api=repos/$(echo "${url#https://github.com/}" | sed -E 's#/(pull|issues)/#/issues/#')
  gh api "$api" --jq '"'"$url"'\n  \(.state), \(.comments) comments, updated \(.updated_at[0:10])"'
  gh api "$api/comments?per_page=100" --jq '.[-1] // empty | "  last comment: \(.user.login) on \(.created_at[0:10])"'
done
