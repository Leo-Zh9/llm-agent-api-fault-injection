# Agent mode

Agent mode points stutter at an LLM agent app: a service whose requests run a LangGraph graph that calls a model, executes tools, pauses for human approval with `interrupt()`, and checkpoints to PostgreSQL. It asks the same question stutter asks of a billing webhook: **does a retried, duplicated or crashed request leave the app's tables exactly as a fault-free run does?** For agents, the side effects that matter are the ones tools write: a refund issued twice, an approval acted on twice, a note added twice, an action approved but never carried out.

## Why agents need this

LangGraph re-runs a node from its start when a run resumes, after an approval or after a crash ([durable execution](https://docs.langchain.com/oss/python/durable-execution)). Its default durability, `"async"`, writes a step's checkpoint in the background while the next step already runs. So a tool can commit its side effect before the checkpoint that records it is durable. Whether that is safe is entirely up to the app's own code: how it claims an approval, how it dedupes a retried message, whether its side effect and its claim share a transaction. The framework's behaviour is documented and filed upstream ([#8039](https://github.com/langchain-ai/langgraph/issues/8039), [#9185](https://github.com/langchain-ai/langgraph/issues/9185)); what nobody tests is the app built on top.

## The scripted model

A real model makes runs nondeterministic and costs money. Recording its answers cannot cover a fault that changes the prompt. By default stutter therefore serves a **scripted model**: an OpenAI-compatible server ([internal/agentstub](../internal/agentstub/agentstub.go)) started for every replay, which the app reaches through the `{MODEL_URL}` placeholder.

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

- **It is a pure function of the conversation.** It finds the last user message, picks the turn whose `user` text that message contains, and answers with step *k*, where *k* is the number of assistant messages since. A node LangGraph re-runs sends the same conversation and gets the same tool call.
- **Ids behave like a real model's.** A tool-call id is fresh every time the model is called, even with the same prompt, so an app that dedupes on `tool_call_id` is tested against what a real model would do when its node re-runs. Only the n-th answer to a given prompt is stable across replays, which keeps fault-free runs identical. Because they differ between equivalent runs, the oracle treats every id the stub minted like a database-generated value: an app that stores one in its tables compares as `<model-tool-call-id>` or `<model-message-id>`, not as the raw string.
- **It never manufactures a duplicate.** If the conversation already holds a completed run of the same request, the model answers the final reply with no tool calls, as a model that can see the action already happened would.
- **`$ref`** reads an earlier tool result in the same turn (`tool:0:total_cents`, or `tool:last:...`).
- **`side` rules** answer calls that are not steps of the conversation: a router's structured output, a title generator (`{"when": {"no_tools": true, "system_contains": "title"}, "content": "..."}`).
- **Embeddings** are deterministic unit vectors per input string.
- **A script miss** (no matching turn, a step past the end, a tool the request does not offer) is answered with a 500 and counted. In a fault-free run it is an error: fix the script. In a faulted run the schedule is **diverged**, which, like a fault that did not fire, is never a pass and never a failure.

The model's choices are fixed by the script, not sampled. That is the point: the script is the workload, and the app's code is what is tested.

## Recorded Claude replies

The script is enough to test the app's code, but it cannot show what the app does with what Claude actually says. The second model is a proxy for the Anthropic Messages API ([internal/modelproxy](../internal/modelproxy/proxy.go)) with two modes:

- **record** answers a request from the cassette if it holds a matching reply, and otherwise forwards it to the API, under a spend cap, and saves the request, reply, tool calls, token usage, latency and cost. A command pays for each distinct request once, later commands find it in the cassette, and the two fault-free replays get the same answers.
- **replay** answers only from the cassette. It needs no key and no network.

**When a fault changes the prompt,** the recording has no answer, and the proxy does not work around that: a request with no matching recording is a miss, and the run is **diverged**, never a pass or a failure. Recording is still useful, because a re-run node, a retried request the app dedupes and many crash points send exactly the input that was recorded. A fault that produces new input (a second approval answered "already handled", a message appended twice) has no verdict offline. Running the hunt in record mode asks Claude for those requests once; after that the same runs replay offline.

**Matching.** Everything the model is asked must be equal: model, system prompt, tools, messages, `max_tokens` and the other parameters. `stream`, `metadata`, `service_tier`, `cache_control` and the request headers are not compared. Before comparing, these values are replaced with numbered placeholders, so which of them are equal to each other still counts:

| Value | Replaced |
|---|---|
| Tool call ids | always |
| UUIDs | always |
| Date-times | only within 48 hours of the request, so made by the run; older and later ones are data and must be equal |
| Integers | only inside a sequence band (`prepare.band_sequences`) |
| `model.normalize` | what each regular expression matches, or its first group |

A recorded reply is served with the current run's values in place of the recorded ones, and with a new message id and new tool call ids every time, so an app that dedupes on `tool_call_id` is still caught.

**Spend cap.** Record mode needs a budget. Before a request is sent, its worst case is reserved in a ledger file: every byte of the body as an input token at the cache-write price, an allowance for images and for what the API adds to a prompt, `max_tokens` of output, and 10% for US-only inference. A request that would take the ledger's total over the cap is refused. A complete reply replaces the reservation with its real cost; a failed or cut-off one stays counted at the worst case. The ledger is shared by all processes that use it (default `~/.stutter/spend.jsonl`), so reruns do not start from zero. Only models with a known price are accepted (`claude-sonnet-5-6` and `claude-haiku-5-5`, prices in [price.go](../internal/modelproxy/price.go)), and requests with server tools, beta headers, fallback models, fast mode, a data residency setting, tool references or files fetched by the API are refused. A run with a refusal or an API error has no verdict, and the command stops with exit code 2; `hunt` first tries a single-fault schedule once more.

**The key** is read by stutter, from the file named by `STUTTER_ANTHROPIC_KEY_FILE`, else from `ANTHROPIC_API_KEY`. The service gets a placeholder key and the proxy's URL, and neither variable is passed to it. Request headers are not recorded. The upstream address can be changed only with `STUTTER_ANTHROPIC_UPSTREAM`, not by a target's config.

**Limits.**

- A replayed reply is one sample. A real model might answer the same request differently the next time; stutter does not explore that, and a pass says nothing about other answers.
- When a hunt in record mode asks for a new request, the reply's free text is new too. An app that stores that text will differ from the baseline for that reason alone; put such columns in `ignore` (the miniagent config ignores `chat_requests.response.reply`).
- Matching can miss a volatile value it does not know (a Unix time, a date without a time, a random token): the run is diverged until `model.normalize` names it. In the other direction, two fresh date-times or a number inside a sequence band that should have counted as different data will match.
- A run that was answered from the cassette is forwarded without its earlier thinking blocks, which would no longer match its history. Claude answers such a request without them.
- Only `POST /v1/messages` from the Anthropic Messages API is served: no token counting, batches, or cloud provider endpoints.
- The cap trusts the prices in the source and is checked against one ledger. It is not a substitute for a spend limit on the API account, and two ledgers are two caps.
- The cassette holds full prompts and replies. Treat it like the data in them.
- Code under test runs as your user and could read the key file or stutter's environment.

[targets/miniagent/stutter.claude.json](../targets/miniagent/stutter.claude.json) runs miniagent this way; [usage.md](usage.md#claude-recorded-and-replayed) has the commands.

## State checks

The oracle compares a faulted run with the fault-free run, so it cannot see a defect that every run has, and it does not say what a correct state is. A config can declare that under `checks` ([internal/check](../internal/check/check.go)):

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

Each query returns one integer. They run on the database after the fault-free run and after every faulted run. No model judges the result.

| Violation | When |
|---|---|
| missing action | an `action` count is below `want` |
| duplicate action | an `action` or `record` count is above a `want` over 0 |
| lost approval or receipt | a `record` count is below `want` |
| wrong state | a `state` value differs, or something with `want` 0 happened |

`calls` lists the tool calls a correct model makes; only the arguments named are compared, lists in any order, and `read_tools` are ignored. Each assertion's `decided_by` names the declared tools or arguments (`issue_refund.amount_cents`) that can make it fail; `[]` means none can.

- A violation is a **model failure** only if a call differs from that list in something that decides the assertion.
- Otherwise one in the fault-free run is an **application failure**, and one that only a faulted run has is the **fault's**.
- In a faulted run a repeated correct call is not the model's error, because the app has to withstand it. A call left out after the model was asked something new is reported as **model or fault**.
- Without `decided_by`, a violation next to any deviation is reported as **model or application** or **model or fault**.
- If the model and the application both err on the same assertion, it is reported as the model's.
- If a fault changes the value of an assertion the model had already broken, the changed violation is reported as the fault's.

Errors from stutter, the service or the database are tool errors, not violations.

`hunt` and `check` report violations and exit 1 on any. They do not change what the oracle counts as a finding, and `explore` does not report them.

### Environments

Three configs in `targets/miniagent` use checks. Each has a correct app and seeded bugs (`BUG=`):

| Config | Scenario | duplicate | missing | wrong state | lost approval or receipt |
|---|---|---|---|---|---|
| `refund.stutter.json` | a partial refund, approved | `approval-no-claim` | `claim-before-refund` | `refund-order-total` | `receipt-after-refund` |
| `support.stutter.json` | a note, then a refund that is rejected | `chat-no-dedupe` | `done-before-run` | `reject-ignored` | `reject-not-recorded` |
| `inventory.stutter.json` | a three-item shipment, approved | `ship-no-claim` | `claim-before-ship` | `stock-before-claim` | `receipt-after-ship` |

`refund-order-total`, `reject-ignored` and `reject-not-recorded` already fail in the fault-free run. The others need a double submit or a crash. An advertising-budget environment is not included: it would depend on a third-party app, and none was fetched or run.

`make test` runs all twelve seeded bugs ten times each ([env_test.go](../internal/explore/env_test.go)). **CI does not.** It sets `STUTTER_ENV_FAST=1` to keep its run time down, which:

- runs seven of the twelve bugs, once each;
- does not run `claim-before-refund`, `receipt-after-refund`, `done-before-run`, `claim-before-ship` or `receipt-after-ship`;
- crashes the correct apps only on their last request.

The fault-free against faulted study over these environments is in [scripts/study](../scripts/study/PROTOCOL.md).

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
  "headers": {"Authorization": "Bearer ${TEST_TOKEN}"},
  "model": {"script": "model.json"}
}
```

| Field | Meaning |
|---|---|
| `model.script` | The scripted model. `{MODEL_URL}` is filled per run. |
| `model.mode`, `model.cassette`, `model.budget_usd`, `model.normalize` | Recorded Claude replies instead of a script (above). `{MODEL_URL}` is then the base URL without `/v1`. `STUTTER_MODEL_MODE` overrides the mode. |
| `ignore_tables` | Left out of the oracle and of the lock barrier: the checkpointer's own tables. |
| `retry_rules` | Which API calls a well-behaved client may retry, beyond the `Idempotency-Key` header. |
| `retry_rules[].body_key` | A per-action id in the body (a client message id). Its presence makes the request retryable. A thread id is not one: two messages to a thread are two messages. |
| `retry_rules[].resume` | A request that answers a pending `interrupt()`, keyed only by thread (`path:N` or `body:dotted.path`). |
| `headers` | Static headers sent on every replayed request, `${ENV}` expanded, never recorded. |
| `model.interrupt_sql` | Overrides how the pending interrupt on a thread is named (default: LangGraph's Postgres checkpointer: its latest checkpoint id, if that checkpoint has an `__interrupt__` write). |

## Faults

| Fault | Agent meaning |
|---|---|
| `lost(#n)` | The chat or approve response is lost and the client resends it. |
| `concurrent(#n)` | A double-clicked approval, or a chat message sent twice at once. The lock barrier holds both attempts at their first write to an app table; the checkpointer's tables stay unlocked so its writes cannot release them early. |
| `concurrent(#n@commitK)` | The same duplicate, sent while the first attempt is parked right after its K-th commit (opt-in, `"holds": true`). This is the only window an async app offers, since it switches requests only at awaits. A sync database call inside an `async def` route freezes the whole worker, so neither concurrency fault can place a duplicate there. See [faults.md](faults.md#holding-at-a-commit). |
| `crash(#n@commitK)` | The service is killed right after the K-th commit of a request, a checkpoint write or an app write, then restarted, and the client retries. |

**Resumes are retried only when it is safe to.** An approval carries no per-action id, but an interrupt can be answered only once, so a second copy is a duplicate by definition. Two rules keep stutter from blaming the app for a client's mistake:

- **When faults are listed,** two fault-free observation runs record whether an interrupt was pending before and after each resume. A resume admits `concurrent` only if one was pending before it, and `lost` or `crash` only if, in addition, no new one is pending after it.
- **While a run is in flight,** stutter names the interrupt pending before the first attempt, and checks again before every retry. A retry is sent only if no interrupt is pending (the first attempt finished the run) or the same one still is (it did not take effect). If a different one is pending, the retry would approve something the user never saw, so it is refused and the fault counts as not fired. This also holds for reduced schedules during shrinking, where the observation runs no longer apply.

The interrupt is named by the thread's latest checkpoint id, if that checkpoint holds an `__interrupt__` write. The check fails safe: an unreadable answer refuses the retry.

**Crash-twice.** Under async durability, other connections keep committing while stutter holds the crashed request's commit acknowledgement, so the next node can race the kill. Every crash fault is therefore run twice. If the two runs disagree, the fault is reported as **nondetermined** and is never a finding.

## Results on miniagent

See [targets/miniagent](../targets/miniagent/README.md).

## Reproducing a finding by hand

Each finding's `repro.sh` sends the faulted order with curl. An agent app needs its model while it runs, so start the scripted model first and point the app at it:

```bash
./bin/stutter model -config targets/miniagent/stutter.json    # prints http://127.0.0.1:PORT/v1
```

Then start the app with `OPENAI_BASE_URL` (or, for recorded Claude replies, `ANTHROPIC_BASE_URL`) set to that URL on a fresh database, and run `BASE_URL=http://127.0.0.1:APP_PORT ./repro.sh`. `stutter hunt` does exactly this for every scriptable finding (crash findings are not scriptable: curl cannot stop a process at a commit). Races are hit only some of the time without stutter's lock barrier.

## Limits

- **LangGraph's Postgres checkpointer; OpenAI-compatible scripts or the Anthropic Messages API.** The interrupt query and `ignore_tables` assume the Python or JS `PostgresSaver` schema; `interrupt_sql` overrides the former. Static breakpoints (`interrupt_before`) leave no `__interrupt__` write and are not faulted as resumes.
- **The async-durability race is reported, not controlled.** Whether a tool's commit lands before the agent's checkpoint write is decided inside the app. stutter's crash points are numbered by arrival, so a defect that needs one particular order is hit only sometimes; it shows as fewer than 10 of 10 reproductions, and crash-twice can miss it.
- **Scripts are written by hand,** from the tool schemas the app sends to the model. A conversation the script does not cover is a miss, never a guess.
