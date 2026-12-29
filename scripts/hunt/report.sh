#!/usr/bin/env bash
# Encrypts the full result and publishes only the counts.
# usage: scripts/hunt/report.sh <target> <repo> <commit> <result-dir>
set -euo pipefail
export PATH=/usr/bin:/bin
cd "$(dirname "$0")/../.."
TARGET=$1 REPO=$2 SHA=$3 RESULT=$4

openssl smime -encrypt -binary -aes-256-cbc -outform DER \
  -in "$RESULT/findings.tgz" -out "$RESULT/findings.tgz.enc" .github/findings-cert.pem
rm "$RESULT/findings.tgz"

# status.json was written next to third-party code: accept only these shapes.
if ! line=$(jq -er 'select((.state == "ok" or .state == "broken") and (.stage | test("^[a-z]{1,12}$"))
    and ([.schedules, .passed, .failed] | all(type == "number" and . >= 0 and . == floor)))
    | "\(.state) \(.stage) \(.schedules) \(.passed) \(.failed)"' "$RESULT/status.json" 2>/dev/null); then
  line="broken unknown 0 0 0"
fi
read -r state stage schedules passed failed <<<"$line"

if [ "$state" = ok ]; then
  result=pass
  [ "$failed" = 0 ] || result=fail
else
  result="BROKEN (at $stage)"
  passed=- failed=-
fi
{
  echo "| target | upstream commit | schedules run | passed | failed | result |"
  echo "|---|---|---|---|---|---|"
  echo "| $TARGET | $REPO@${SHA:0:12} | $schedules | $passed | $failed | $result |"
} >>"$GITHUB_STEP_SUMMARY"
echo "$TARGET $REPO@${SHA:0:12} schedules=$schedules passed=$passed failed=$failed $result"
echo "$TARGET $SHA schedules=$schedules passed=$passed failed=$failed $result" >"$RESULT/marker.txt"
echo "state=$state" >>"$GITHUB_OUTPUT"
