# Agent mode

Agent mode tests LLM agent apps: services whose requests run a LangGraph graph that calls a model, runs tools, pauses for human approval with `interrupt()` and saves checkpoints in PostgreSQL. It asks the same question as for any service: does a retried, duplicated or crashed request leave the tables as a run without faults does? Typical failures are a refund issued twice, a note added twice, or an approved action that never runs.

## Why agents need this

LangGraph runs a node again from its start when a run resumes after an approval or a crash ([interrupts](https://docs.langchain.com/oss/python/langgraph/interrupts), [persistence](https://docs.langchain.com/oss/python/langgraph/persistence)). By default (`"async"` durability) it writes a step's checkpoint in the background while the next step runs. So a tool can commit its change before the checkpoint that records it is saved. Whether that is safe depends on the app's code. LangGraph's behaviour is documented and reported upstream ([#8039](https://github.com/langchain-ai/langgraph/issues/8039), [#9185](https://github.com/langchain-ai/langgraph/issues/9185)). Agent mode tests the app built on it.

## The scripted model

A real model costs money and does not answer the same way twice. By default stutter serves a scripted model instead: an OpenAI-compatible server ([agentstub](../internal/agentstub/agentstub.go)), started for each run. The app reaches it through the `{MODEL_URL}` placeholder.

```json
{"turns": [
  {"user": "refund order 1001",
   "steps": [
     {"tool_calls": [{"name": "lookup_order", "args": {"order_id": 1001}}]},
     {"tool_calls": [{"name": "issue_refund", "args": {"order_id": 1001, "amount_cents": {"$ref": "tool:0:total_cents"}}}]},
     {"content": "I have handled the refund for order 1001."}
   ]}
]}
```

- **The answer depends only on the conversation.** The model finds the last user message, picks the turn whose `user` text it contains, and answers with step *k*, where *k* is the number of assistant messages since. A node that runs again gets the same tool call.
- **Tool call ids are new each time the model is called**, as with a real model, so an app that removes duplicates by `tool_call_id` is tested properly. The database comparison treats these ids like ids the database generates.
- **It never creates a duplicate by itself.** If the conversation already holds a completed run of the same request, it answers with the final reply and no tool call.
- `$ref` reads an earlier tool result in the same turn (`tool:0:total_cents`, or `tool:last:...`).
- `side` rules answer calls that are not conversation steps, such as a router or a title generator: `{"when": {"no_tools": true, "system_contains": "title"}, "content": "..."}`.
- Embeddings are fixed vectors for each input string.
- A request the script does not cover gets a 500 and is counted. Without faults this is an error in the script. With a fault, the run is marked **diverged**, which is neither a pass nor a failure.

## Recorded Claude replies

The script tests the app's code, but not what the app does with real model replies. For that, stutter has a proxy for the Anthropic Messages API ([modelproxy](../internal/modelproxy/proxy.go)) with two modes:

- **record** answers from the cassette (the file of saved replies) if it can. Otherwise it sends the request to the API, within a spend limit, and saves the request, reply, token use, time and cost.
- **replay** answers only from the cassette. It needs no key and no network.

Commands are in [usage.md](usage.md#claude-recorded-and-replayed). [targets/miniagent/stutter.claude.json](../targets/miniagent/stutter.claude.json) is a working config.

**When a fault changes the request,** there is no saved reply, and the run is diverged. Many faults do not change it: a node that runs again, or a retry the app ignores, sends exactly what was recorded. A hunt in record mode asks Claude for the new requests once; later runs replay them.

**Matching.** Model, system prompt, tools, messages, `max_tokens` and other parameters must be equal. `stream`, `metadata`, `service_tier`, `cache_control` and headers are ignored. These values are replaced by numbered placeholders before comparing:

| Value | Replaced |
|---|---|
| Tool call ids, UUIDs | Always |
| Date-times | Only within 48 hours of the request, so created by the run |
| Integers | Only inside a sequence band (`prepare.band_sequences`) |
| `model.normalize` | What each regular expression matches, or its first group |

A saved reply is served with this run's values in place of the recorded ones, and with new message and tool call ids.

**Spend limit.** Record mode needs a budget. Before sending a request, stutter reserves its highest possible cost in a ledger file, and refuses a request that would pass the limit. A full reply replaces the reservation with the real cost; a failed or cut-off one stays at the highest cost. The ledger (`~/.stutter/spend.jsonl`) is shared by all runs. Only models with a price in [price.go](../internal/modelproxy/price.go) are accepted (`claude-sonnet-5-6` and `claude-haiku-5-5`). Requests with server tools, beta headers, fallback models, fast mode, a data residency setting, tool references or files fetched by the API are refused. A run with a refusal or an API error has no result and the command exits 2; `hunt` first tries a single fault once more.

**The key** is read from the file in `STUTTER_ANTHROPIC_KEY_FILE`, or else from `ANTHROPIC_API_KEY`. The service gets a placeholder key and the proxy's URL. Request headers are not saved. Only `STUTTER_ANTHROPIC_UPSTREAM` can change the API address, not a config file.

**Limits.**

- A saved reply is one sample. A pass says nothing about other answers the model could give.
- New replies have new text. If the app stores it, add the column to `ignore`.
- A changing value that stutter does not know (a Unix time, a random token) makes the run diverge until `model.normalize` covers it. Two fresh date-times, or two numbers in a sequence band, can match although they should not.
- Earlier thinking blocks are removed from requests that follow a saved reply.
- Only `POST /v1/messages` is served.
- The limit uses the prices in the source and one ledger. Also set a spend limit on your API account.
- The cassette holds full prompts and replies.
- Code under test runs as your user and could read the key file.

## State checks

Comparing with a run without faults cannot find a bug that every run has. A config can also say what a correct final state is, under `checks` ([check](../internal/check/check.go)):

```json
"checks": {
  "read_tools": ["lookup_order"],
  "calls": [{"name": "issue_refund", "args": {"order_id": 1003, "amount_cents": 2000}}],
  "state": [
    {"name": "one refund for order 1003", "kind": "action", "sql": "SELECT count(*) FROM refunds WHERE order_number = 1003", "want": 1},
    {"name": "refund receipt queued", "kind": "record", "sql": "SELECT count(*) FROM outbox WHERE kind = 'refund_email'", "want": 1}
  ]
}
```

Each query returns one integer and runs after every run. No model judges the result.

| Violation | When |
|---|---|
| missing action | an `action` count is below `want` |
| duplicate action | an `action` or `record` count is above a `want` over 0 |
| lost approval or receipt | a `record` count is below `want` |
| wrong state | a `state` value differs, or something with `want` 0 happened |

`calls` lists the tool calls a correct model makes (only the named arguments are compared, and `read_tools` are ignored). `decided_by` on a check names the tools or arguments that can make it fail. stutter uses both to say whose failure a violation is:

- **model**: a tool call differs from `calls` in something that decides the check;
- **application**: otherwise, if the run without faults breaks it;
- **fault**: if only a faulted run breaks it.

Without `decided_by`, a violation next to any different call is reported as "model or application" or "model or fault". `hunt` and `check` report violations and exit 1; `explore` does not report them.

Three configs in `targets/miniagent` use checks, each with a correct app and planted bugs (set with `BUG=`):

| Config | Scenario | duplicate | missing | wrong state | lost approval or receipt |
|---|---|---|---|---|---|
| `refund.stutter.json` | a partial refund, approved | `approval-no-claim` | `claim-before-refund` | `refund-order-total` | `receipt-after-refund` |
| `support.stutter.json` | a note, then a refund that is rejected | `chat-no-dedupe` | `done-before-run` | `reject-ignored` | `reject-not-recorded` |
| `inventory.stutter.json` | a shipment of three items, approved | `ship-no-claim` | `claim-before-ship` | `stock-before-claim` | `receipt-after-ship` |

`refund-order-total`, `reject-ignored` and `reject-not-recorded` already fail without faults. The others need a double submit or a crash. `make test` runs all 12 bugs ten times each ([env_test.go](../internal/explore/env_test.go)). CI sets `STUTTER_ENV_FAST=1` to save time: it runs 7 of the 12 once, and crashes the correct apps only on their last request.

A [study](../scripts/study/PROTOCOL.md) ran the three correct apps with real model replies, 10 trials each. All 860 runs ended in the correct state with [claude-haiku-5-5](../scripts/study/results/claude-haiku-5-5/RESULTS.md), and all 860 with [claude-sonnet-5-6](../scripts/study/results/claude-sonnet-5-6/RESULTS.md). A repeated request is answered from the recording, so this does not show how a model behaves when asked twice.

## Configuration

```json
{
  "name": "miniagent",
  "start": [".venv/bin/python", "app.py", "--port", "{PORT}"],
  "env": ["DATABASE_URL={DATABASE_URL_SOCKET}", "OPENAI_BASE_URL={MODEL_URL}", "OPENAI_API_KEY=sk-stutter-scripted"],
  "ignore_tables": ["checkpoints", "checkpoint_blobs", "checkpoint_writes", "checkpoint_migrations"],
  "retry_rules": [
    {"method": "POST", "path": "/chat", "body_key": "message_id"},
    {"method": "POST", "path": "/threads/*/approve", "resume": {"thread": "path:2"}}
  ],
  "model": {"script": "model.json"}
}
```

These are the fields agent apps need; see [usage.md](usage.md#config) for the rest.

| Field | Meaning |
|---|---|
| `model.script` | The scripted model. |
| `model.mode`, `model.cassette`, `model.budget_usd`, `model.normalize` | Recorded Claude replies instead of a script. `{MODEL_URL}` is then the base URL without `/v1`. `STUTTER_MODEL_MODE` overrides the mode. |
| `ignore_tables` | Tables left out of the comparison and the lock barrier, such as the checkpoint tables. |
| `retry_rules[].body_key` | A per-action id in the body, such as a message id. A request that has it may be retried. A thread id is not one. |
| `retry_rules[].resume` | A request that answers a pending `interrupt()`, identified by its thread (`path:N` or `body:dotted.path`). |
| `model.interrupt_sql` | Query that names the pending interrupt on a thread. The default reads LangGraph's PostgreSQL checkpoints. |

## Faults

| Fault | For an agent |
|---|---|
| `lost(#n)` | The chat or approve response is lost and the client sends it again. |
| `concurrent(#n)` | A double-clicked approval, or a message sent twice at once. |
| `concurrent(#n@commitK)` | The same, sent while the first request waits right after its K-th commit (needs `"holds": true`). Needed for async apps ([why](faults.md#holding-at-a-commit)). |
| `crash(#n@commitK)` | The service is killed right after a commit (a checkpoint write or an app write), restarted, and the client retries. |

**Approvals are only retried when that is safe.** An interrupt can be answered once, so a second copy of an approval is a duplicate. But a late retry must not answer the *next* interrupt, which the user never saw. stutter first records whether an interrupt is pending before and after each resume, and checks again before every retry. If a different interrupt is pending, the retry is not sent and the fault does not count.

**Crash faults run twice.** With async durability, the next node can run before the kill. If the two runs differ, the fault is reported as nondetermined, never as a finding.

## Reproducing a finding by hand

A finding's `repro.sh` needs the app and its model running. Start the model:

```bash
./bin/stutter model -config targets/miniagent/stutter.json    # prints http://127.0.0.1:PORT/v1
```

Start the app on a fresh database with `OPENAI_BASE_URL` (for recorded Claude replies, `ANTHROPIC_BASE_URL`) set to that address, then run `BASE_URL=http://127.0.0.1:APP_PORT ./repro.sh`. Crash findings cannot be replayed this way, and races happen only some of the time without stutter's lock barrier.

Results for miniagent, the demo agent app: [targets/miniagent](../targets/miniagent/README.md).

## Limits

- LangGraph's PostgreSQL checkpointer only, with OpenAI-compatible scripts or the Anthropic Messages API. Static breakpoints (`interrupt_before`) are not treated as resumes.
- The async checkpoint race is not controlled. A bug that needs one order of those writes shows as fewer than 10 of 10 reproductions, and can be missed.
- Scripts are written by hand. A conversation the script does not cover gives no result.
