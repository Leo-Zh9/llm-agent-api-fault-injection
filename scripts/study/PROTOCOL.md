# Study protocol: fault-free against faulted agent runs

Written and committed before any run of this study. A change made after a run is listed under "Changes" with its reason.

## Question

Does a single retry, double submit or crash leave an agent app's database in a state its fault-free run does not, and does the app recover?

## Tasks

Three environments in `targets/miniagent`, each with state checks in its config. Correctness is decided only by those queries and by comparison with the fault-free state. No model judges it.

| Task | Requests | Correct end state |
|---|---|---|
| refund | refund request, approval | one refund of 2000 on order 1003, its receipt and approval recorded |
| support | order note, refund request, rejection | one note, one rejected approval request, no refund |
| inventory | shipment request for three items, approval | one shipment with three lines, stock lowered once, receipt and approval recorded |

## Arms and faults

Each trial runs one fault-free run, then one run per single fault on a fresh database:

- `lost`: a response is lost and the client resends, on every request that admits it;
- `concurrent`: the request is sent twice at once, on every request that admits it;
- `crash`: the service is killed after a commit, restarted and the request resent, at every commit point found by two observation runs.

Crash points are numbered by arrival, so their number and meaning can vary with the app's background checkpoint writes.

## Variants

- Scripted mode: the correct app and every seeded bug. The bugs are positive controls: they show whether the harness detects what it claims to.
- Live modes: the correct app only. The thing that varies is the model.

## Models

- Scripted (`-mode scripted`): a fixed script, no API, no cost. It measures the app and the harness. It says nothing about any model.
- Record (`-mode record`): claude-haiku-5-5 through stutter's recording proxy under a spend cap. Each trial has its own cassette, so trials are separate samples of the model. Within a trial a repeated request gets the recorded answer.
- Replay (`-mode replay`): the recorded cassettes, offline.

## Trials

Scripted: 10 per task for the correct apps, 3 for each seeded bug. Live: 10 per task. No trial is dropped or repeated because of its outcome. A run that ends in a tool error (no verdict) is counted and reported, not retried.

## Metrics

Each is reported per task, variant and fault type, separately for the fault-free arm.

| Metric | Definition |
|---|---|
| Task completion | every request ended with a 2xx |
| Final-state correctness | completed and every state check holds; a faulted run must also match the fault-free state |
| Duplicate side effects | runs with a `duplicate action` violation |
| Missing side effects | runs with a `missing action` or `lost approval or receipt` violation |
| Recovery success | faulted runs in which the fault fired that end correct |
| Time per successful task | total run time of the cell divided by its correct runs; includes starting the service |
| Cost per successful task | model spend of the trial divided by its correct runs |
| Reproducibility | fault schedules whose verdict (correct or not, and which checks broke) is the same in every trial |
| Model failures | trials whose fault-free run made other tool calls than the config declares |

A fault that did not fire, or a run that left the script or the recording, is neither a pass nor a failure. It is counted in its own column.

## Variability

Proportions are given as k of n with a 95% Wilson interval. Time is given as median and range over trials. Runs within a trial share a model sample and a machine, so intervals that treat runs as independent are too narrow for live modes; the per-trial counts in the raw results are the honest unit there.

## What would count as a negative result

- The correct app breaks no check under any fired fault: no evidence that these faults harm these three apps. This is the expected outcome in scripted mode, and it does not show the apps are correct under faults not tried.
- A seeded bug is not detected: the harness misses that failure, and the miss is reported.
- Live fault-free runs fail for the model's own reasons so often that the faulted arm cannot be compared: the study does not answer the question for that model.
- Live faulted and fault-free correctness intervals overlap: no detectable effect at this size.

## Cost limit

Live runs stay under 20 USD in total, enforced by the proxy's ledger. The estimate is made from the scripted run before any live call.

## Estimate of the live study

Made after the scripted run ([results](results/scripted/RESULTS.md)), before any live call.

| Task | Model calls per trial, all runs | Distinct prompts per trial |
|---|---|---|
| refund | 75-77 | 4 |
| support | 195-199 | 5 |
| inventory | 74-77 | 4 |

A recording pays once per distinct prompt, so 10 trials of the three correct apps need about 130 paid calls if the model takes the scripted steps.

Assumptions: claude-haiku-5-5 at the prices in `internal/modelproxy/price.go` (0.10 USD per million input tokens, 0.50 per million output); no prompt caching; about 1,500 input tokens per call (the scripted requests are 1,200 to 1,400 bytes, to which the tool-use system prompt and the longer system prompt are added) and 500 output tokens.

| Case | Calls | Cost |
|---|---|---|
| Expected | 130 | about 0.05 USD |
| Model takes three times as many distinct steps | 400 | about 0.16 USD |
| Nothing reused and calls twice as large | 3,500 | about 2.80 USD |

All are under the 20 USD limit. The token counts are not measured.

## Changes

- After a one-trial smoke run of the inventory task: seeded bugs get 3 trials instead of 10 in scripted mode. Ten would have taken over an hour, and the bugs are deterministic controls whose 10-of-10 detection is tested separately in `internal/explore/env_test.go`. A "Wrong state" count was added next to the duplicate and missing counts.

### Amendment, 2026-12-28

All before any live call. The sections above are unchanged except for one corrected figure.

- Estimate: the last row read about 2.50 USD. The stated assumptions give 2.80 (3,500 calls of 3,000 input and 1,000 output tokens).
- The refund and support requests now state the amount, 2000 cents. They did not, while the checks required it and the live system prompt asks for the whole total unless an amount is given.
- A faulted run whose trial has no usable fault-free run (a tool error or a divergence) is not judged. It is not run, and is counted as "no baseline", one per arm.
- "Model failures" counts trials in every arm, as the metric says. In a faulted arm it is the trials with at least one run that had a model failure.
- Attribution: a violation is the model's only if a differing call decides that assertion, in faulted runs as well ([docs/agents.md](../../docs/agents.md#state-checks)).
- Inventory also checks that each ordered item and quantity is on a shipment line.
- `-mode` is no longer overridden by `STUTTER_MODEL_MODE`.
- The scripted results were regenerated at this change. Every verdict count is unchanged; request sizes, timings and call counts moved slightly (support now 198 to 202 calls per trial), which does not change the estimate.

### Amendment, 2026-12-29

Made after one live smoke trial per task (13 paid calls, every run judged correct) and before the live study. The smoke trials' cassettes and results are not used in the study.

- Checks added: nothing may be written for another order (all three tasks), a refund request may not state another amount (support), and no receipt may be queued after a rejection (support). A model that also refunded or shipped a second order would have passed before.
- Inventory: the receipt and approval checks now name order 1001. Every inventory check except the last two can be broken by any wrong `ship_order` argument, because an unknown order or item rolls the whole shipment back, so such a failure is now the model's and not the application's.
- Reproducibility: a schedule counts as stable only if every trial judged it. One that never fired used to count. In the scripted results this changes one figure, support `reject-not-recorded` under `concurrent`, from 3/3 to 2/3; it was corrected by hand, because exactly one of those three schedules did not fire in any trial.
- A failed observation is counted as an error in each faulted arm, not only under `lost`.
- `lost` fires only if the first attempt was answered. An attempt that timed out used to count as a lost response.
- A request may take a minute in scripted and replay mode, instead of 10 seconds, so that a busy machine does not look like a failure of the app. Record mode already allowed five.
- Results are written after every trial, with one line per run in `runs.jsonl` (verdict, violations, model deviations, error). If a recording is interrupted, by a crash of the harness and not because of an outcome, it is started again from the first trial with the same cassettes: each trial keeps its model sample, no reply is paid for twice, and the new verdicts replace the old ones.
- The report lists the faults a trial had no runs for, and says that model calls leave out the two observation runs. The calls per trial in the estimate leave them out too; the paid calls are not affected, because those runs repeat recorded prompts.
- Service ports are reserved outside the range the system assigns by itself. Before, another run's model server could take a service's port, and a correct app then looked as if it had done nothing.
- The scripted results were not regenerated for these changes.

### Amendment, 2026-12-29, later the same day

- The scripted results were regenerated after the changes above. Every verdict count matches except one row, support `done-before-run` under `crash`, whose commit points vary between trials: one more run, and 33 of 33 schedules stable instead of 32.
- The live study on claude-haiku-5-5 has run: 10 trials of each correct app ([results](results/claude-haiku-5-5/RESULTS.md)).
- A second model, claude-sonnet-5-6, is run the same way. This is written before any call to it. `-model` selects it.
- Both live studies are complete. Every run ended in the correct state: 860 of 860 on [claude-haiku-5-5](results/claude-haiku-5-5/RESULTS.md) and 860 of 860 on [claude-sonnet-5-6](results/claude-sonnet-5-6/RESULTS.md). A repeated request is answered from the recording, so neither says how a model behaves when asked again. They say the three correct apps held up with real models choosing the tool calls.
- The first minutes of the claude-sonnet-5-6 study ran while the machine was busy with another test run, so some of its timings are high. No run failed.
