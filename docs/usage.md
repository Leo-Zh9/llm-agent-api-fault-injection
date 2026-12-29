# Running stutter on your own service

Your service must:

- keep its state in PostgreSQL;
- read the database address from the environment or its command line;
- listen on an address it is given;
- answer a health path with a status below 500.

stutter runs on macOS and Linux.

## Install

```bash
go install github.com/Leo-Zh9/stutter/cmd/stutter@latest
```

The Go module path keeps the repository's old name, `stutter`. You can also build from a checkout with `make pg build`, which puts the binary in `bin/stutter`.

## Database

```bash
export STUTTER_DATABASE_URL='postgres://postgres:postgres@127.0.0.1:5432/postgres'
```

The URL must point to PostgreSQL 15 or newer without TLS, with a role that may create and drop databases and do whatever your migrations need. A container works: `docker run -d -p 5432:5432 -e POSTGRES_PASSWORD=postgres postgres:16 -c max_connections=300`.

Use a server you can throw away. stutter creates databases named `tpl_*` and `r<pid>_<random>_*` and drops only those. The templates stay behind. If you kill stutter, run databases and a service process can stay behind too. Your service connects with the same role.

`make pg` in a stutter checkout starts a local server instead and prints the value to export. Without the variable, stutter looks for that server in the current directory, so this only works inside the checkout.

## Config

Describe your service in a `stutter.json`:

```json
{
  "name": "myapp",
  "start": ["node", "server.js", "--port", "{PORT}"],
  "env": ["DATABASE_URL={DATABASE_URL}"],
  "health": "/healthz",
  "start_timeout": "10s",
  "prepare": {"migrate_cmd": ["npm", "run", "migrate"], "migrate_env": ["DATABASE_URL={DATABASE_URL}"], "seed_file": "fixtures.sql"},
  "schemas": ["public"],
  "idempotency_header": "Idempotency-Key",
  "webhooks": {"prefix": "/api/webhooks/stripe", "signing": "stripe", "secret": "whsec_test_only", "retry": "non-2xx", "max_attempts": 5},
  "ignore": ["sessions.token"],
  "trace": "trace.jsonl"
}
```

Relative paths are resolved from the config file's folder.

| Field | Meaning |
|---|---|
| `start`, `env` | Command and extra environment. Placeholders are filled for each run (see below). |
| `dir` | Working directory for the service and `prepare` commands. Default: the config file's folder. |
| `health` | Polled until it answers below 500. Default `/`. |
| `start_timeout` | How long to wait for `health`. Default `5s`. |
| `prepare` | Builds the template database that every run copies. Use exactly one of `schema_file`, `schema_cmd` (prints SQL), `migrate_cmd` (migrates `{DATABASE_URL}`) or `setup_requests` (starts the service and sends these requests). `seed_file` then adds rows. `band_sequences` is for [integer ids](oracle.md#integer-ids-minted-in-application-sql). |
| `schemas` | Schemas to compare and to lock for `concurrent`. Default `public`. |
| `idempotency_header` | API requests without this header are never retried. Default `Idempotency-Key`. |
| `retry_rules` | Other API requests that may be retried ([agent mode](agents.md#configuration)). |
| `headers` | Sent with every replayed request, replacing the recorded header. `${ENV}` is expanded. They are not written to the trace. |
| `webhooks.prefix` | Requests under this path are webhooks. A webhook may always be sent again. |
| `webhooks.object_path` | JSON path to what a webhook is about, such as `data.object.customer`. Webhooks with the same value are tried in the other order. Without it, stutter pairs webhooks that mention an id from an earlier response, and the report lists those it could not pair. |
| `webhooks.signing`, `secret`, `header` | `stripe` signs each webhook when it is sent, because recorded signatures expire. `header` defaults to `Stripe-Signature`. |
| `webhooks.retry` | Which answers are retried: `5xx` (default) or `non-2xx` (what Stripe does). |
| `webhooks.max_attempts` | Attempts for each webhook. Default 3. |
| `ignore` | `table.column` values left out of the comparison, or a path inside a JSON column (`table.column.key`, `[]` for array elements). stutter names unstable columns when it finds them ([oracle.md](oracle.md#guard-against-false-alarms)). |
| `generated` | `table.column` ids your code creates itself, such as a `uuid4()`. They are compared like ids the database generates. |
| `ignore_tables` | Tables left out completely. |
| `holds` | Also send duplicates while a commit is held ([faults.md](faults.md#holding-at-a-commit)). |
| `checks` | SQL queries with expected values ([agents.md](agents.md#state-checks)). |
| `model` | A model for agent apps ([agents.md](agents.md)). |
| `trace` | Where the recorded requests are. |

Placeholders work in `start`, `env` and `prepare.migrate_*`:

| Placeholder | Value |
|---|---|
| `{DATABASE_URL}` | `postgres://user:password@host:port/<db>?sslmode=disable` over TCP |
| `{DATABASE_URL_SOCKET}` | The same over the unix socket, if the server has one. Use it for large connection pools, because killed processes leave TCP connections that can use up local ports. |
| `{DATABASE_SOCKET_NOSCHEME}` | `{DATABASE_URL_SOCKET}` without `postgres://`, for example `postgresql+psycopg://{DATABASE_SOCKET_NOSCHEME}` |
| `{DSN}` | libpq keyword string |
| `{ADDR}` | `127.0.0.1:<port>`, where the service must listen |
| `{HOST}`, `{PORT}` | The two parts of `{ADDR}` |
| `{MODEL_URL}` | The model server, in `start` and `env` |

## Record

Send your workload, tests or a script through stutter's proxy:

```bash
stutter record -config stutter.json -- ./my-workload --base-url {proxy}
```

The trace keeps every request header, including `Authorization` and `Cookie`. Record with test credentials only. The file is readable by you only, but git does not keep that setting, so read it before you commit it. To keep a token out of the trace, name its header in `headers`.

## Hunt

```bash
stutter hunt -config stutter.json
```

`hunt` replays the trace once for every single fault, shrinks each failure and writes `hunt/` next to the config (`-out` changes it). `-no-crash` skips crash faults and `-lanes` sets how many replays run at once (default 6).

| Command | What it does |
|---|---|
| `hunt` | Every single fault, with a report. |
| `explore` | Single and random combined faults, without crashes. Stops at the first failure and shrinks it. |
| `check -fault 'crash(#3@commit2)'` | Runs one chosen fault and prints the difference. |
| `model` | Serves the config's model so you can run a `repro.sh` by hand. |
| `bench` | The [minipay benchmark](results.md#simulated-payments-api-minipay). |

Exit codes: `0` no fault changed the final state, `1` a failure was found, `2` no result (an error, or nothing could be tested).

### When stutter refuses to give a result

First the trace is replayed without faults. If a response status differs from the recorded one, stutter exits 2 and lists the differences, because a service that rejects the replay would pass every fault. To test a different build on purpose, pass `-allow-status-changes`.

It also exits 2 when:

- no request in the trace may be retried, or the service answered all of them with an error while recording;
- the replay changes nothing in the database, which usually means the service writes to another one;
- no fault happened in any run, or the model was asked something that was not recorded.

`hunt` also stops if a webhook got a status outside 2xx while recording.

## Findings

`hunt/REPORT.md` lists each finding: the smallest set of requests and faults that still fails, and the rows that differ. A new hunt into the same folder first removes the files stutter wrote in `finding-N/`.

Each `finding-N/` holds `repro.sh` and one body and header file per request. `repro.sh` needs `sh` and `curl`, plus `openssl` for signed webhooks. It reads ids and tokens from earlier responses when they are fields of a JSON object, and notes any value it has to send as recorded. For a duplicate it sends 31 copies at once, because curl cannot lock the database. `hunt` runs each script 10 times and reports how often the result differed. Crash findings need stutter, and their scripts say so.

Files ending in `.credentials` hold headers that may be secret, recorded tokens, URL parameters named like secrets, and the webhook secret. Leave them out when you share a finding. Request bodies are kept as recorded, so read them first. Reports and logs blank recorded credentials.

## How replayed requests are built

- In a JSON body, a path or a query, an id that the service created during recording is replaced with the id it created in this run. Other bodies are sent byte for byte.
- A token returned in a response body replaces the recorded one in later headers. A session that only arrives in `Set-Cookie` does not. Create a test session with `seed_file` and send that.
- Redirects are not followed. The trace already holds the next request.

## Environment and safety

The service, `prepare` commands, scripts and the workload inherit your environment, except variables that look like credentials (names ending in `_KEY`, `_TOKEN`, `_SECRET`, `_PASSWORD` and similar, or starting with `ANTHROPIC_` or `OPENAI_`). Set what the service needs in `env`, or list names to pass through in `STUTTER_PASS_ENV=NAME,NAME`.

This prevents accidents. It is not a sandbox. The code under test runs as your user, can read your files and may read stutter's environment. Run code you do not trust in a container or CI job with no secrets.

The service runs in its own process group, and the whole group is killed between runs.

## Claude, recorded and replayed

A service that calls the Anthropic Messages API can use stutter's proxy:

```json
"env": ["ANTHROPIC_BASE_URL={MODEL_URL}", "ANTHROPIC_API_KEY=sk-stutter-placeholder"],
"model": {"mode": "replay", "cassette": "cassette.jsonl", "budget_usd": 5}
```

Record mode costs money. Put your key in a file only you can read and set a limit. From a stutter checkout:

```bash
export STUTTER_ANTHROPIC_KEY_FILE=/path/to/your/key-file
export STUTTER_BUDGET_USD=1      # the smaller of this and model.budget_usd applies
make pg build miniagent
C=targets/miniagent/stutter.claude.json

# record the trace and the replies without faults
STUTTER_MODEL_MODE=record ./bin/stutter record -config $C -- targets/miniagent/.venv/bin/python targets/miniagent/workload.py {proxy}
# hunt, asking Claude only for requests that faults produce
STUTTER_MODEL_MODE=record ./bin/stutter hunt -config $C -out .targets/claude-hunt
# the same again, offline and free
./bin/stutter hunt -config $C -out .targets/claude-hunt-offline
```

Each command ends by printing what was sent and the total spent. The limit covers the total in the ledger (`~/.stutter/spend.jsonl`, or `STUTTER_SPEND_LEDGER`) over all runs. To record again, delete the cassette. See [recorded Claude replies](agents.md#recorded-claude-replies).
