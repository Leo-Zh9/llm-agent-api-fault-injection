# Running stutter on your own service

stutter needs four things from a service:

- it reads its database address from the environment or its command line;
- it listens on an address it is given;
- it answers a health path with a status below 500;
- it keeps its state in PostgreSQL.

## Install and point it at PostgreSQL

```bash
go install github.com/Leo-Zh9/stutter/cmd/stutter@latest
export STUTTER_DATABASE_URL='postgres://postgres:postgres@127.0.0.1:5432/postgres'
```

The URL names a PostgreSQL 15 or newer server without TLS, with a role that may create and drop databases (and whatever your migrations need). A container works, extensions included: `docker run -d -p 5432:5432 -e POSTGRES_PASSWORD=postgres postgres:16 -c max_connections=300`. Use a server you can throw away: stutter creates `tpl_*` and `r<pid>_<random>_*` databases, drops only those, leaves the templates behind (and the `r*` ones of a run you kill), and your service connects with the same role. stutter does not pass the variable itself to your service; the placeholders below carry the address and password.

Without the variable, stutter looks for the cluster `make pg` starts, in the current directory, so that works only from a stutter checkout. To use that cluster from your own project, export the value `make pg` prints.

Describe the service in a `stutter.json`.

```json
{
  "name": "myapp",
  "start": ["node", "server.js", "--port", "{PORT}"],
  "env": ["DATABASE_URL={DATABASE_URL}"],
  "health": "/healthz",
  "start_timeout": "10s",
  "prepare": {"migrate_cmd": ["npx", "prisma", "migrate", "deploy"], "migrate_env": ["DATABASE_URL={DATABASE_URL}"], "seed_file": "fixtures.sql"},
  "schemas": ["public"],
  "idempotency_header": "Idempotency-Key",
  "webhooks": {"prefix": "/api/webhooks/stripe", "signing": "stripe", "secret": "whsec_test_only", "retry": "non-2xx", "max_attempts": 5},
  "ignore": ["sessions.token"],
  "trace": "trace.jsonl"
}
```

| Field | Meaning |
|---|---|
| `start`, `env` | Command and extra environment. Placeholders are filled per run (see below). |
| `health` | Polled until it answers below 500. Defaults to `/`. |
| `start_timeout` | How long to wait for health. Defaults to `5s`. |
| `prepare` | Builds the template database, using exactly one of `schema_file`, `schema_cmd` (prints SQL) or `migrate_cmd` (migrates `{DATABASE_URL}`). `seed_file` then adds fixture rows. |
| `schemas` | Schemas to snapshot and to lock for the barrier. Tables outside `public` appear as `schema.table`. |
| `idempotency_header` | API calls without this header are never retried or faulted. |
| `headers` | Sent on every replayed request, over the recorded header of the same name. `${ENV}` is expanded. `record` leaves these out of the trace. |
| `webhooks.prefix` | Requests under this path are provider deliveries, which may always be redelivered. |
| `webhooks.object_path` | Dotted JSON path naming what a delivery is about (`data.object.customer`). Two deliveries with the same value are tried in the other order. Without it, stutter can only pair deliveries that mention an id an earlier response returned, and the report says which it left out. |
| `webhooks.signing` | `stripe` signs each delivery at send time (`t=...,v1=HMAC-SHA256`), since recorded signatures expire after 300 s. |
| `webhooks.retry` | `5xx` (default) or `non-2xx`. Stripe retries any non-2xx. A diff only counts after the provider's retries are used up. |
| `ignore` | `table.column` values the oracle should skip, or a path inside a JSON column (`table.column.key.key`, `[]` for array elements) such as a nonce or a signature. stutter names any columns that are needed: see the false-alarm guard in [oracle.md](oracle.md). |
| `checks` | What a correct final state is, as SQL queries and expected values: see [agents.md](agents.md#state-checks). |
| `generated` | `table.column` ids the application mints itself (a `uuid4()` in app code, so no column default shows it). They are compared like database-generated ids: a copy of one elsewhere becomes a reference, and two runs that differ only in those ids compare equal. |

Placeholders, usable in `start`, `env` and `prepare.migrate_*`:

| Placeholder | Value |
|---|---|
| `{DSN}` | libpq keyword string |
| `{DATABASE_URL}` | `postgres://user:password@host:port/<db>?sslmode=disable` over TCP (`postgres://postgres@127.0.0.1:54329/...` for the `make pg` cluster) |
| `{DATABASE_URL_SOCKET}` | the same over the unix socket, when the server is reached by one; prefer it for services with large pools, since TCP connections closed by killed processes pile up in TIME_WAIT and can exhaust ephemeral ports |
| `{DATABASE_SOCKET_NOSCHEME}` | `{DATABASE_URL_SOCKET}` without `postgres://`, for drivers that need their own scheme, such as SQLAlchemy's `postgresql+psycopg://{DATABASE_SOCKET_NOSCHEME}` |
| `{ADDR}` | `127.0.0.1:<port>` the service must listen on |
| `{HOST}`, `{PORT}` | the two halves of `{ADDR}` |

The service runs in its own process group, and all of it is killed between runs.

Services, `prepare` commands, repro scripts and the `record` workload inherit your environment except variables whose names look like credentials (`*_KEY`, `*_TOKEN`, `*_SECRET`, `*_PASSWORD`, `ANTHROPIC_*`, `OPENAI_*` and similar). Declare what the service needs in `env`, or name inherited variables to let through in `STUTTER_PASS_ENV=NAME,NAME`. A repro script also gets the variables that the config's `headers` name. This guards against accidental leaks and is not a sandbox: the filter goes by name, so a secret under another name or inside a URL is still passed on, and code under test runs as your user, so it can read your files and, on Linux, may read the environment of the `stutter` process. Run code you do not trust in a container or CI job that holds no secrets.

Record a trace by pointing your workload, test suite or a script at the proxy:

```bash
./bin/stutter record -config stutter.json -- ./my-workload --base-url {proxy}
```

The trace keeps every request header your workload sends, `Authorization` and `Cookie` included (transport headers and `Stripe-Signature` are left out). Record with test credentials only. stutter writes the trace owner-only (0600), but git does not keep that mode: read the file before you commit it. To keep a token out of the trace, name its header in `headers`.

A body that is not JSON, such as a form post, is replayed byte for byte, and ids inside it are not rewritten. In a JSON body, ids are rewritten; a body without any is sent as the trace holds it. Ids are also rewritten in path segments and query parameters.

A token or session id that your service returns in a response body replaces the recorded one in later headers. A session that arrives only in `Set-Cookie` does not: seed a test session with `seed_file` and send that.

stutter reports a redirect as the service's answer and does not follow it; the trace already holds the request that did.

Then explore it:

```bash
./bin/stutter explore -config stutter.json
```

Before any fault, the trace is replayed as recorded. If a response status differs from the recorded one, the command exits 2 and lists the differences, because a service that refuses the replay would pass every fault. To replay a trace on purpose against a different build, pass `-allow-status-changes`.

A clean result has to be earned, so these also exit 2:

- nothing in the trace may be retried, or the service answered every retryable request with an error when it was recorded;
- the fault-free replay changes nothing in the database, which usually means that the service writes to another one;
- no fault could be judged: none fired, or the model was asked something not recorded.

A hunt into a directory that already has findings first removes the files stutter wrote into its `finding-N/` folders, and nothing else.

Each `finding-N/` holds `repro.sh` with one body and one header file per request, readable by their owner only. Headers that may be credentials (all but a short list such as `Content-Type`), recorded tokens, credential-named URL parameters and the webhook secret are in files ending in `.credentials`. Leave those out when you share a finding; the script then says which are missing. Bodies are kept as recorded, so read them first. Reports and logs blank recorded credentials and the values of fields named like one (`password`, `token`).

`repro.sh` needs only `sh` and `curl`, plus `openssl` for signed webhooks. When a request sends an id or token that an earlier response made up, the script reads the live value from that response, as `stutter check` does. It reads JSON object fields only, and names in a comment any value it has to send as recorded. A fault that needs two requests to overlap is a race under curl, so where stutter sent one duplicate the script sends 31 at once. A hunt runs each script 10 times, and both the report and the script say how often the two orders ended in different states. Crash findings need stutter's wire proxy, and their scripts say so.

Exit codes: `0` no fault changed the final state, `1` a failure was found and shrunk, `2` no verdict: stutter failed, or had nothing to judge.

## Claude, recorded and replayed

A service that calls the Anthropic Messages API can run against stutter's proxy. Point it there in `env` and give it a placeholder key:

```json
"env": ["ANTHROPIC_BASE_URL={MODEL_URL}", "ANTHROPIC_API_KEY=sk-stutter-placeholder"],
"model": {"mode": "replay", "cassette": "cassette.jsonl", "budget_usd": 5}
```

Record mode spends money. Put the real key in a file only you can read, and set a cap:

```bash
export STUTTER_ANTHROPIC_KEY_FILE=$HOME/.stutter/anthropic-key
export STUTTER_BUDGET_USD=1      # start small; the smaller of this and model.budget_usd applies
make pg build miniagent
C=targets/miniagent/stutter.claude.json

# record the trace and the fault-free replies
STUTTER_MODEL_MODE=record ./bin/stutter record -config $C -- targets/miniagent/.venv/bin/python targets/miniagent/workload.py {proxy}
# hunt, asking Claude for requests only the faults produce
STUTTER_MODEL_MODE=record ./bin/stutter hunt -config $C -out .targets/claude-hunt
# the same again, offline and free
./bin/stutter hunt -config $C -out .targets/claude-hunt-offline
```

Each command ends by printing what was forwarded and the ledger's total. The cap is the total of the ledger (`~/.stutter/spend.jsonl`, or `STUTTER_SPEND_LEDGER`) across all runs, not per command. To record again from scratch, delete the cassette. How requests are matched and what the limits are: [agents.md](agents.md#recorded-claude-replies).
