# stutter: LLM Agent & API Fault-Injection Engine

stutter finds retry bugs in HTTP services that use PostgreSQL: double charges, webhooks applied twice or out of order, and work lost when a process dies halfway. It records real requests, sends them again with faults, and reports every fault that leaves the database different from a run without faults. You write no assertions.

It also tests LLM agent apps, for example for a refund issued twice because an approval was double-clicked ([agent mode](docs/agents.md)).

## What it has found

Reports sent to other projects. As of 2026-12-29, a maintainer is working on one of them and none is fixed. A script updates this table from GitHub every day ([what the status words mean](docs/upstream.md#status-words-in-the-readme-table)).

<!-- bugs:start -->
| Project | Bug | Link | Filed | Status | Last activity |
|---|---|---|---|---|---|
| [@better-auth/stripe](docs/targets/better-auth.md) | An early subscription event rewrites the customer's other subscription, and a deleted that arrives before created leaves a canceled subscription active | [#12642](https://github.com/better-auth/better-auth/issues/12642) | 2026-11-15 | Fix in progress | 2026-12-11 (2 comments) |
| [@better-auth/stripe](docs/targets/better-auth.md) | Fix: a subscription created outside checkout stays canceled when deleted arrives before created | [PR #13458](https://github.com/better-auth/better-auth/pull/13458) | 2026-12-16 | Draft | none yet |
| [getpaykit/paykit](docs/targets/paykit.md) | A delayed or retried subscription event overwrites newer state, and a stale event about an old subscription ends the current one | [#222](https://github.com/getpaykit/paykit/issues/222) | 2026-12-16 | Awaiting response | none yet |
| [getpaykit/paykit](docs/targets/paykit.md) | If the app dies after claiming a webhook, an automatic retry within 5 minutes is answered 200 as a duplicate and the event is never applied | [#223](https://github.com/getpaykit/paykit/issues/223) | 2026-12-16 | Awaiting response | none yet |
| [boxyhq/saas-starter-kit](docs/targets/boxyhq.md) | Out-of-order Stripe webhooks bring back deleted subscriptions, and the billing page shows the plan as current | [#2590](https://github.com/boxyhq/saas-starter-kit/issues/2590) | 2026-12-16 | Community comment | 2026-12-19 (1 comment) |
| [wasp-lang/open-saas](docs/targets/open-saas.md) | Paid credits are never granted if the server dies (a deploy, for example) between recording the webhook event and granting the credits | [#796](https://github.com/wasp-lang/open-saas/issues/796) | 2026-12-16 | Maintainer replied | 2026-12-29 (5 comments) |
<!-- bugs:end -->

On 2026-12-29 a wasp maintainer [took over the fix](https://github.com/wasp-lang/open-saas/issues/796#issuecomment-8180466548) for open-saas #796.

Found and not reported:

- [nextjs/saas-starter](docs/targets/saas-starter.md): out-of-order webhooks cancel paying teams or bring back canceled ones. Another contributor's open [PR #300](https://github.com/nextjs/saas-starter/pull/300) already covers it.
- Two agent apps, [Forge](docs/targets/forge.md) and [paid-media-agent](docs/targets/paid-media-agent.md): after a crash, an approved action never runs, a run is duplicated or a receipt is lost.

**Blind tests.** A fixed search and fixed rules picked the apps, and results were committed before their code was read to explain them. On three web apps, stutter found 7 root causes in two of them (4 of the 7 are in a library, `@better-auth/stripe`) and none in the third. On three agent apps, it found 4 root causes in two of them (2 under a stricter reading) and could not run the third. [All results](docs/results.md).

To replay recorded runs in a browser, open [Break the webhook](https://leo-zh9.github.io/llm-agent-api-fault-injection/).

## Quick start

You need macOS or Linux, Go 1.25+, [uv](https://docs.astral.sh/uv/), make and git. No Docker: PostgreSQL 16 is installed inside the project folder.

```bash
git clone https://github.com/Leo-Zh9/llm-agent-api-fault-injection stutter
cd stutter
make demo
```

This runs stutter on minipay, a small simulated payments API with one planted bug per variant. It takes about 3 minutes, prints the report and writes it to `.demo-results/`.

To see one bug as a minimal reproduction:

```bash
make explore BUG=key-after-commit    # make reports an error: stutter exits 1 when it finds a bug
make stop                            # stops PostgreSQL
```

## Use it on your own service

Your service must keep its state in PostgreSQL, read the database address from the environment or its command line, listen on the address it is given, and answer a health path with a status below 500.

**1. Get a database.** In the stutter folder, run `make pg build`. It prints an `export STUTTER_DATABASE_URL=...` line. You can also point that variable at any PostgreSQL 15+ server without TLS that you can safely throw away.

**2. Describe your service** in a `stutter.json` in your project:

```json
{
  "name": "myapp",
  "start": ["node", "server.js", "--port", "{PORT}"],
  "env": ["DATABASE_URL={DATABASE_URL}"],
  "health": "/healthz",
  "prepare": {"migrate_cmd": ["npm", "run", "migrate"], "migrate_env": ["DATABASE_URL={DATABASE_URL}"]},
  "webhooks": {"prefix": "/api/webhooks/stripe", "signing": "stripe", "secret": "whsec_test_only", "retry": "non-2xx"},
  "trace": "trace.jsonl"
}
```

**3. Record, then hunt.** Run these in your project. The workload is any command that sends requests to your service, such as your API tests. stutter replaces `{proxy}` with the address to send them to.

```bash
export STUTTER_DATABASE_URL='...'    # from step 1
/path/to/stutter/bin/stutter record -config stutter.json -- ./your-workload --base-url {proxy}
/path/to/stutter/bin/stutter hunt -config stutter.json
```

The report goes to `hunt/REPORT.md` next to `stutter.json`. Each finding gets a folder with a `repro.sh`. It reproduces the bug with curl, except for bugs that need a crash, which only stutter can replay.

stutter only retries webhooks and requests that carry an `Idempotency-Key` header. Record with test credentials, because the trace keeps request headers. Your service runs as your user.

All settings: [docs/usage.md](docs/usage.md). To run it on every push, use the [GitHub Action](docs/ci.md).

## How it works

1. **Record.** A proxy writes every request and response to a trace file.
2. **Replay.** Each run gets a fresh copy of the database and a fresh service process.
3. **Inject one fault.**

   | Fault | What happens |
   |---|---|
   | lost | The service handles the request, the response is lost, and the sender retries |
   | concurrent | A duplicate arrives while the first request is still in progress |
   | reorder | Two webhooks about the same object arrive in the other order |
   | crash | The service is killed right after a database commit, restarted, and the request is retried |

4. **Compare.** The final database is compared with the run without faults. Ids and timestamps that differ from run to run are ignored.
5. **Shrink.** Requests are removed until removing any other one would make the failure go away.

Details: [faults](docs/faults.md), [database comparison](docs/oracle.md), [shrinking](docs/shrinking.md).

## Limits

- PostgreSQL and HTTP only.
- A bug that shows up with no fault at all is invisible, because both runs have it. Agent mode can also check [expected state](docs/agents.md#state-checks).
- Crashes happen only right after commits.
- A service that rejects duplicates from memory or Redis, before it reaches PostgreSQL, cannot be forced into a race.
- Timestamps are not compared.

## More

- [Results in detail](docs/results.md), including the simulated benchmarks
- [Reports filed and their next steps](docs/upstream.md)
- [Every other app read or hunted](docs/findings-log.md)
- [Unattended hunting on GitHub Actions](docs/unattended.md)
- [Tests behind each guarantee](docs/guarantees.md) and [related work](docs/prior-art.md)

The code is in `cmd/stutter` (command line) and `internal/` (engine). Test services and hunted apps are set up in `targets/`.

## License

[Apache-2.0](LICENSE).
