# Results

Report status is in the [README table](../README.md#what-it-has-found). Each app links to its own write-up.

## Web apps, blind

The apps were picked by a fixed GitHub search and pass/fail criteria, both committed before any app was chosen ([protocol](evidence/blind-protocol.md), commit `c7ee40d`). 29 repositories were judged and 3 passed. Each one was set up from its docs and database schema, given the same fixed set of Stripe webhooks, and its results were pushed before anyone read its handler code.

| App | Result |
|---|---|
| [talivia-group/talivia](targets/talivia.md) | No finding in 109 single faults. |
| [getpaykit/paykit](targets/paykit.md) | 3 root causes: late events overwrite newer state, an event about an old subscription ends the new one, and a crash loses the event while retries get 200. |
| [kriasoft/react-starter-kit](targets/react-starter-kit.md) | 4 root causes, all in the library `@better-auth/stripe` 1.7.4. A later run on 1.7.25 found the same 15 failing reorders. |

Full results and deviations from the protocol: [blind-results.md](evidence/blind-results.md).

## Web apps, not blind

For these, the code or a past fix was read first.

| App | Result |
|---|---|
| [wasp-lang/open-saas](targets/open-saas.md), released 0.26 template | 24 findings. The most serious: a crash loses paid credits. The 10 reorder findings are already fixed on `main`. |
| [nextjs/saas-starter](targets/saas-starter.md) | 7 failing reorders, 3 effects, each reproduced with curl 10 of 10 times. |
| [boxyhq/saas-starter-kit](targets/boxyhq.md) | 11 failing reorders, 3 effects, each reproduced with curl 10 of 10 times. |
| [stripe/sync-engine](targets/sync-engine.md), before and after its PR #177 | Before the fix, 13 of 23 reorders fail. After it, no failure in 87 single faults. |
| [Formance Ledger v2.4.18](targets/formance.md) | No finding in 129 single faults or in 286 further fault schedules. With one of its protections removed, stutter catches the change, except where a second protection still covers it. |

## Agent apps, blind

The same kind of protocol, for LangGraph apps that store checkpoints in PostgreSQL ([protocol](evidence/agent-protocol.md), commit `2bb512e`). 41 repositories were judged and 3 passed. A scripted model was used, not a real LLM.

| App | Result |
|---|---|
| [nihalashetty/Forge](targets/forge.md) | 2 root causes: an approval retried after a crash is refused, and a retried request starts a second run. |
| [langchain-ai/paid-media-agent](targets/paid-media-agent.md) | 2 root causes: a retried approval returns 200 but never runs, and a crash loses a receipt. |
| [bytedance/deer-flow](../targets/agents/deer-flow/README.md) | Not run. Its table-writing tool is only offered to browser logins. |

The count is 4 root causes under the protocol's rule, and 2 if only a tool acting twice or never counts. Full results: [agent-results.md](evidence/agent-results.md).

## Simulated payments API (minipay)

[minipay](../targets/minipay) is a payments API written for this repo, with one planted bug per variant. The trace has 74 requests. Each variant gets the same 242 single faults.

| Variant | Bug | lost | concurrent | reorder | crash |
|---|---|---|---|---|---|
| correct | none | 0 / 74 | 0 / 74 | 0 / 5 | 0 / 89 |
| key-ignored | idempotency key never checked | 41 / 74 | 41 / 74 | 0 / 5 | 40 / 89 |
| key-after-commit | key saved in a second transaction | 0 / 74 | 40 / 73 | 0 / 5 | 40 / 89 |
| webhook-no-dedupe | no event log | 5 / 74 | 5 / 74 | 0 / 5 | 5 / 89 |
| webhook-stale-overwrite | status event ignores event time | 0 / 74 | 0 / 74 | 5 / 5 | 0 / 89 |
| webhook-check-then-insert | dedupe is SELECT then INSERT | 0 / 74 | 20 / 74 | 0 / 5 | 0 / 89 |
| outbox-after-commit | receipt queued after the charge commits | 0 / 74 | 0 / 74 | 0 / 5 | 40 / 89 |
| phases-no-recovery | multi-step payout retried from the start | 0 / 74 | 2 / 74 | 0 / 5 | 8 / 89 |
| key-unscoped | key not tied to the request body | 0 / 74 | 0 / 74 | 0 / 5 | 0 / 89 |

Each cell is the number of runs that changed the final state, out of the runs where the fault happened.

- The 7 bugs that faults can expose are all found. The correct variant has no false alarm in 442 runs, including 200 with several faults at once.
- `key-unscoped` is a control. Reusing a key with a different body is wrong with or without faults, so comparing two runs cannot see it.
- `outbox-after-commit` passes every lost and concurrent fault. Only a crash shows the lost receipt.
- The two race bugs trigger 100 of 100 times with the [lock barrier](faults.md#the-lock-barrier). Sending both requests at once without it triggered them 1 to 24 times in 100 across runs ([results/runs](../results/runs)).

The numbers come from [results/results.json](../results/results.json), written by `make bench` on a 10-core Apple Silicon Mac. The full report is [results/RESULTS.md](../results/RESULTS.md).

## Agent benchmark (miniagent)

[miniagent](../targets/miniagent/README.md) is a small LangGraph app written for this repo, with one planted bug per variant. The correct variant has no failure in 73 single faults, and each bug is found. Two findings depend on timing and reproduce 4 and 7 times out of 10. Results: [results/agents.md](../results/agents.md).
