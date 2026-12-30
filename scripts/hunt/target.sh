#!/usr/bin/env bash
# Builds one target at a given upstream commit, records a fresh trace, checks
# that the handler changed the database, then hunts it. Everything it prints goes
# to <out>/run.log; <out>/status.json is the only thing made public.
#
# This runs third-party code. Run it only through scripts/hunt/isolate.sh on a
# GitHub-hosted runner.
# usage: scripts/hunt/target.sh <target> <commit> <out-dir>
set -euo pipefail
TARGET=$1 SHA=$2 OUT=$3
cd "$(dirname "$0")/../.."
ROOT=$PWD
mkdir -p "$OUT"
exec >"$OUT/run.log" 2>&1

status() { # state schedules passed failed unstable
  printf '{"state":"%s","stage":"%s","schedules":%d,"passed":%d,"failed":%d,"unstable":%d}\n' "$1" "$STAGE" "$2" "$3" "$4" "$5" >"$OUT/status.json"
}
# A run counts as broken until the last line says otherwise.
stage() { STAGE=$1; status broken 0 0 0 0; echo "== $STAGE $(date -u +%T)"; }

export NEXT_TELEMETRY_DISABLED=1 CHECKPOINT_DISABLE=1 PRISMA_HIDE_UPDATE_MESSAGE=1 WASP_TELEMETRY_DISABLE=1 WRANGLER_SEND_METRICS=false
export NPM_CONFIG_PREFIX="$HOME/.npm-global"
export PATH="$HOME/.npm-global/bin:$PATH"

clone() { # dir url
  git init -q "$1"
  git -C "$1" fetch -q --depth 1 "$2" "$SHA"
  git -C "$1" checkout -q FETCH_HEAD
}
# The package manager version the project's package.json asks for.
pm_version() { # default
  node -p "((require('./package.json').packageManager||'').split('@')[1]||'$1').split('+')[0]"
}
pnpm_() { npx -y "pnpm@$(pm_version 10)" "$@"; }

SDK=""                          # node_modules/stripe that signs the workload
API=basil                       # Stripe API version family of the workload
CUSTOM_WORKLOAD=""
finish_config() { :; } # targets whose config depends on what was built
extra() { :; }         # anything a target runs besides stutter

stage clone
case $TARGET in
saas-starter)
  DIR=saas-starter REPO=nextjs/saas-starter
  clone .targets/saas-starter https://github.com/$REPO
  stage build
  (cd .targets/saas-starter && pnpm_ install --frozen-lockfile &&
    POSTGRES_URL=postgres://unused BASE_URL=http://unused AUTH_SECRET=unused \
    STRIPE_SECRET_KEY=sk_test_offline_never_used STRIPE_WEBHOOK_SECRET=whsec_stutter_local \
    node_modules/.bin/next build --experimental-build-mode=compile)
  CFG=stutter.json HOOK=/api/stripe/webhook
  SDK=.targets/saas-starter/node_modules/stripe
  CANARY=("SELECT (count(*) > 0)::int FROM teams WHERE subscription_status IS NOT NULL")
  ;;
boxyhq)
  DIR=boxyhq REPO=boxyhq/saas-starter-kit
  clone .targets/saas-starter-kit https://github.com/$REPO
  stage build
  (cd .targets/saas-starter-kit && npm ci --no-audit --no-fund &&
    DATABASE_URL=postgres://unused node_modules/.bin/prisma generate &&
    DATABASE_URL=postgres://unused NEXTAUTH_URL=http://unused NEXTAUTH_SECRET=unused APP_URL=http://unused FEATURE_TEAM_PAYMENTS=true \
    STRIPE_SECRET_KEY=sk_test_offline_never_used STRIPE_WEBHOOK_SECRET=whsec_stutter_local \
    node_modules/.bin/next build --experimental-build-mode=compile)
  CFG=stutter.json HOOK=/api/webhooks/stripe API=acacia
  SDK=.targets/saas-starter-kit/node_modules/stripe
  CANARY=('SELECT (count(*) > 0)::int FROM "Subscription"')
  ;;
paykit)
  DIR=paykit REPO=getpaykit/paykit
  clone .targets/paykit https://github.com/$REPO
  stage build
  (cd .targets/paykit && pnpm_ install --frozen-lockfile &&
    cd apps/demo && SKIP_ENV_VALIDATION=1 STRIPE_SECRET_KEY=sk_test_offline_never_used \
    STRIPE_WEBHOOK_SECRET=whsec_stutter_local PAYKIT_DATABASE_URL=postgres://unused \
    AUTH_DATABASE_URL=postgres://unused APP_URL=http://unused BETTER_AUTH_SECRET=unused \
    node_modules/.bin/next build --experimental-build-mode=compile)
  CFG=stutter.json HOOK=/paykit/webhook
  SDK=.targets/paykit/packages/paykit/node_modules/stripe
  CANARY=("SELECT (count(*) > 0)::int FROM paykit_subscription WHERE status <> 'incomplete'")
  ;;
talivia)
  DIR=talivia REPO=talivia-group/talivia
  clone .targets/talivia https://github.com/$REPO
  stage build
  (cd .targets/talivia && pnpm_ install --frozen-lockfile &&
    DATABASE_URL=postgres://unused node_modules/.bin/prisma generate &&
    node scripts/build-prisma-client.js &&
    DATABASE_URL=postgres://unused APP_SECRET=unused node_modules/.bin/next build --webpack --experimental-build-mode=compile)
  CFG=stutter.json HOOK=/api/payments/stripe/11111111-1111-4111-8111-111111111111/webhook
  SDK=.targets/talivia/node_modules/stripe
  CANARY=("SELECT (count(*) > 0)::int FROM subscription")
  ;;
react-starter-kit)
  DIR=react-starter-kit REPO=kriasoft/react-starter-kit
  clone .targets/react-starter-kit https://github.com/$REPO
  stage patch
  # The handler reads subscriptions back from Stripe: send those calls to a local stand-in.
  sed -i 's/new Stripe(config\.secretKey, {/&\n        host: "127.0.0.1", port: 12111, protocol: "http",/' .targets/react-starter-kit/apps/api/lib/stripe.ts
  grep -q 'port: 12111' .targets/react-starter-kit/apps/api/lib/stripe.ts
  stage build
  (cd .targets/react-starter-kit && npm i -g "bun@$(pm_version 1)" && bun install --frozen-lockfile)
  # Billing moved from users to organizations after the pinned commit, so this
  # has its own config and fixtures.
  cp targets/react-starter-kit/trace.jsonl .targets/react-starter-kit-events.jsonl
  node targets/stripe/fake-stripe.mjs .targets/react-starter-kit-events.jsonl 12111 >"$OUT/fake-stripe.log" 2>&1 &
  CFG=stutter-main.json HOOK=/api/auth/stripe/webhook
  SDK=.targets/react-starter-kit/apps/api/node_modules/stripe
  [ -d "$SDK" ] || SDK=.targets/react-starter-kit/node_modules/stripe
  CANARY=("SELECT (count(*) > 0)::int FROM subscription")
  ;;
open-saas | open-saas-pr802)
  DIR=open-saas REPO=wasp-lang/open-saas
  clone .targets/open-saas https://github.com/$REPO
  APP=.targets/open-saas/template/app
  stage wasp
  wasp=$(sed -n 's/.*wasp: *{ *version: *"\([^"]*\)".*/\1/p' $APP/main.wasp.ts)
  [ -n "$wasp" ]
  npm i -g "@wasp/cli@$wasp"
  stage patch
  # wasp build refuses the Dummy email sender in production.
  sed -i 's/provider: "Dummy"/provider: "SMTP"/' $APP/src/server/emailSender.wasp.ts
  grep -q 'provider: "SMTP"' $APP/src/server/emailSender.wasp.ts
  # The handler reads subscriptions back from Stripe: send those calls to a local stand-in.
  sed -i 's/apiVersion: STRIPE_API_VERSION,/&\n  host: "127.0.0.1", port: 12111, protocol: "http",/' $APP/src/payment/stripe/stripeApi.ts
  grep -q 'port: 12111' $APP/src/payment/stripe/stripeApi.ts
  stage build
  (cd $APP && wasp install && wasp build &&
    cd .wasp/out/server && npx prisma generate --schema=../db/schema.prisma && npm run bundle)
  cp targets/open-saas/trace.jsonl .targets/open-saas-events.jsonl
  node targets/stripe/fake-stripe.mjs .targets/open-saas-events.jsonl 12111 >"$OUT/fake-stripe.log" 2>&1 &
  CFG=stutter-main.json HOOK=/payments-webhook
  SDK=$APP/node_modules/stripe
  [ -d "$SDK" ] || SDK=$APP/.wasp/out/server/node_modules/stripe
  CUSTOM_WORKLOAD='node targets/stripe/lifecycles.mjs --sdk "$0" --url "$1" --secret whsec_stutter_local --api basil && node targets/open-saas/invoices.mjs --sdk "$0" --url "$1" --secret whsec_stutter_local'
  CANARY=('SELECT (count(*) > 0)::int FROM "User" WHERE credits > 3'
    'SELECT (count(*) > 0)::int FROM "User" WHERE "subscriptionStatus" IS NOT NULL')
  ;;
medusa)
  # Not built from source: a minimal app on the published packages of the
  # release tag that SHA names.
  DIR=medusa REPO=medusajs/medusa
  APP=$ROOT/.targets/medusa
  version=$(git ls-remote --tags "https://github.com/$REPO" 'v*' |
    awk -v sha="$SHA" '$1 == sha { sub("^refs/tags/v", "", $2); sub("\\^\\{\\}$", "", $2); print $2; exit }')
  [ -n "$version" ]
  mkdir -p "$APP"
  jq --arg v "$version" '.dependencies |= with_entries(.value = $v)' targets/medusa/package.json >"$APP/package.json"
  cp targets/medusa/medusa-config.js targets/medusa/seed.js "$APP/"
  stage build
  (cd "$APP" && npm install --no-audit --no-fund)
  cp "$APP/package-lock.json" "$OUT/package-lock.json"
  # Migrate and seed one database, then use its dump as the schema, so that
  # recording and every replay start from the same ids.
  stage seed
  GO=/bin/true ./scripts/bootstrap.sh
  PGBIN=$(cat .pgbin)
  PG=(-h "$ROOT/.pgsock" -p "$(cat .pgport)" -U postgres)
  "$PGBIN/createdb" "${PG[@]}" medusa_seed
  (
    cd "$APP"
    while IFS= read -r kv; do export "${kv?}"; done < <(jq -r '.env[]' "$ROOT/targets/medusa/stutter.json" | grep -v '{')
    export DATABASE_URL="postgres://postgres@127.0.0.1:$(cat "$ROOT/.pgport")/medusa_seed?sslmode=disable"
    node node_modules/@medusajs/cli/cli.js db:migrate
    SEED_OUT="$APP/seed.json" node node_modules/@medusajs/cli/cli.js exec ./seed.js
  )
  "$PGBIN/pg_dump" "${PG[@]}" --inserts --no-owner --no-privileges medusa_seed >targets/medusa/schema.sql
  CFG=stutter.json HOOK=""
  CUSTOM_WORKLOAD='node targets/medusa/workload.mjs .targets/medusa/seed.json "$1"'
  CANARY=("SELECT (count(*) > 0)::int FROM capture" "SELECT (count(*) > 0)::int FROM refund")
  # Medusa mints ids in application code, so the catalog does not show them.
  finish_config() {
    local ids
    ids=$("$PGBIN/psql" "${PG[@]}" -d medusa_seed -Atc "SELECT table_name || '.id' FROM information_schema.columns
      WHERE table_schema = 'public' AND column_name = 'id' AND data_type IN ('text', 'character varying') ORDER BY 1" | jq -R . | jq -s .)
    jq --arg token "$(jq -r .token "$APP/seed.json")" --argjson ids "$ids" \
      '.headers = {Authorization: "Bearer \($token)"} | .generated = $ids' "$1" >"$1.tmp"
    mv "$1.tmp" "$1"
  }
  extra() {
    stage plain
    timeout 40m node targets/medusa/plain.mjs "$1" targets/medusa/schema.sql "$APP/seed.json" "$APP" \
      "$PGBIN" "$ROOT/.pgsock" "$(cat .pgport)" >"$OUT/plain.md" || echo "plain requests: exit $?"
  }
  ;;
*)
  echo "unknown target $TARGET"
  exit 1
  ;;
esac

stage postgres
GO=/bin/true ./scripts/bootstrap.sh

C=targets/$DIR/ci.json
jq --arg name "$REPO @ ${SHA:0:12}" '.name = $name | .start_timeout = "90s"' "targets/$DIR/$CFG" >"$C"
finish_config "$C"
cp "$C" "$OUT/stutter.json"

stage record # fails if the app does not boot or rejects any delivery
if [ -n "$CUSTOM_WORKLOAD" ]; then
  ./bin/stutter record -config "$C" -- sh -c "$CUSTOM_WORKLOAD" "$ROOT/$SDK" "{proxy}$HOOK"
else
  ./bin/stutter record -config "$C" -- node targets/stripe/lifecycles.mjs \
    --sdk "$ROOT/$SDK" --url "{proxy}$HOOK" --secret whsec_stutter_local --api "$API"
fi
cp "targets/$DIR/trace.jsonl" "$OUT/trace.jsonl"

# A handler that accepts every event and writes nothing would pass every fault.
stage canary
printf '%s\n' "${CANARY[@]}" | jq -R . | jq -s 'to_entries | map({name: "effect-\(.key)", kind: "state", sql: .value, want: 1})' >.targets/canary.json
jq --slurpfile state .targets/canary.json '.checks = {state: $state[0]}' "$C" >"targets/$DIR/ci-canary.json"
./bin/stutter check -config "targets/$DIR/ci-canary.json" -fault ''

extra "$C"

stage hunt
set +e
./bin/stutter hunt -config "$C" -out "$OUT/hunt" -lanes 4
code=$?
set -e
echo "stutter hunt exited $code"
[ "$code" = 0 ] || [ "$code" = 1 ]

stage results
# The app may swallow the error for a Stripe call the stand-in cannot answer, and
# then every run skips the same work: that is no result.
if grep -s unhandled "$OUT/fake-stripe.log"; then exit 1; fi
R=$OUT/hunt/results.json
schedules=$(jq '.single_fault_schedules' "$R")
fired=$(jq '[.by_fault_type[].n_fired] | add // 0' "$R")
failed=$(jq '[.by_fault_type[].failed] | add // 0' "$R")
# Ended differently on the second run, or asked something not recorded.
unstable=$(jq '[.by_fault_type[] | (.nondetermined // 0) + (.diverged // 0)] | add // 0' "$R")
[ "$fired" -gt 0 ]
# Exit 0 means no finding: a count that disagrees is a harness bug, not a pass.
[ $((failed > 0)) = "$code" ]
STAGE=done
status ok "$schedules" $((fired - failed)) "$failed" "$unstable"
