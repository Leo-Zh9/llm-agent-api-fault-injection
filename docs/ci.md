# Running stutter in CI

You record a trace of your service once, on your machine. CI replays it under every single fault and fails the job if one changes the final database state. CI needs no Stripe account, network access to your providers or secrets.

Your service must keep its state in PostgreSQL, read the database address from the environment or its command line, start from a command, listen on the address it is given, and answer a health path with a status below 500.

## 1. Record once, locally

```bash
git clone https://github.com/Leo-Zh9/llm-agent-api-fault-injection stutter && cd stutter
make pg build      # local PostgreSQL 16 and the stutter binary; needs Go 1.25+ and uv
```

`make pg` prints an `export STUTTER_DATABASE_URL=...` line. Write a `stutter.json` in your repository ([fields](usage.md#config)), then in your repository run that line and record your workload through stutter's proxy:

```bash
export STUTTER_DATABASE_URL='...'    # the line make pg printed
/path/to/stutter/bin/stutter record -config stutter.json -- ./your-workload --base-url {proxy}
```

The workload can be your API tests, a seed script or a curl loop. For a Stripe webhook handler, stutter includes one: 16 subscription events for five customers, signed with your own Stripe SDK.

```bash
/path/to/stutter/bin/stutter record -config stutter.json -- \
  node /path/to/stutter/targets/stripe/lifecycles.mjs \
    --sdk "$PWD/node_modules/stripe" --url {proxy}/api/stripe/webhook \
    --secret whsec_test_only --api basil
```

Use `--api basil` if your code reads `current_period_*` from subscription items, and `acacia` if from the subscription. Your database needs the rows the events refer to, such as a team with `stripe_customer_id` `cus_team1` to `cus_team5`. Add them with `prepare.seed_file` ([example](../targets/saas-starter/fixtures.sql)).

Check the hunt locally:

```bash
/path/to/stutter/bin/stutter hunt -config stutter.json
```

## 2. Commit

`stutter.json`, the trace and the seed file. Read the trace first: it holds request headers.

## 3. Add the workflow

```yaml
# .github/workflows/stutter.yml
name: stutter
on: [push, pull_request]
jobs:
  hunt:
    runs-on: ubuntu-latest
    steps:
      - uses: actions/checkout@v4
      # Install and build your service here, as your other jobs do,
      # so that the start command in stutter.json works.
      - uses: Leo-Zh9/llm-agent-api-fault-injection@<commit sha>   # pin a commit from main
        with:
          config: stutter.json
```

Use the repository's current name. GitHub Actions does not follow a renamed repository, so `Leo-Zh9/stutter@...` fails.

The action sets up Go and uv, starts a temporary PostgreSQL 16, builds stutter and runs `stutter hunt`.

| Input | Default | |
|---|---|---|
| `config` | required | Your `stutter.json` |
| `working-directory` | `.` | Where stutter runs |
| `out` | `stutter-hunt` | Report folder |
| `args` | | Extra flags, such as `-no-crash`, `-lanes 4` or `-env KEY=value` |
| `upload` | `true` | Upload the report as an artifact, without `*.credentials` files |
| `artifact-name` | `stutter-hunt` | Use a different name for each job if several jobs hunt |

The output `exit-code` is `0` if no fault changed the final state, `1` if a failure was found, and `2` if there is no result, for example because the service did not start.

## 4. Read a failure

The report is in the job summary. The artifact has `REPORT.md` and one folder per finding with `repro.sh` and the request bodies. Run `repro.sh` with `BASE_URL` set to a running copy of your service; `./repro.sh clean` sends the same requests in the original order. Crash findings cannot be replayed with curl.

Recorded credentials are not in the artifact. The script names each `*.credentials` file it is missing and what to put in it. Request bodies and database rows are uploaded as they are, so record with test data, or set `upload: false`.

## How long it takes

Measured on this repository's CI ([run](https://github.com/Leo-Zh9/llm-agent-api-fault-injection/actions/runs/49663882653), `ubuntu-latest`, 2026-12-15), on minipay with a 74-request trace:

| Variant | Single faults | Failing | stutter step | Whole job |
|---|---|---|---|---|
| correct | 242 | 0 | 32 s | 61 s |
| `BUG=webhook-stale-overwrite` | 242 | 5, each shrunk and verified | 65 s | 90 s |

Your time depends on the length of the trace and how fast your service starts, because every run uses a new database and a new process. Hunts of the real web apps here, with 16 to 19 webhooks and Node or Bun servers, took from 16 seconds to 22 minutes on a 10-core laptop.

The action is tested on `ubuntu-latest` only, by the `action` job in [ci.yml](../.github/workflows/ci.yml).
