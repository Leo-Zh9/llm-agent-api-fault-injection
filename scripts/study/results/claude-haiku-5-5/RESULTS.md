# Study results: claude-haiku-5-5, record mode

Generated 2026-12-29 by `go run ./scripts/study -mode record`: 10 trials of each correct app, 6 parallel runs. Protocol: [PROTOCOL.md](../../PROTOCOL.md).

| Task | Variant | Arm | Completed | Final state correct (95% Wilson) | Duplicate | Missing | Wrong state | Trials with a model failure | Not fired / diverged / error / no baseline | s per correct run | Stable schedules |
|---|---|---|---|---|---|---|---|---|---|---|---|
| refund | correct | fault-free | 10/10 | 10/10 (72-100%) | 0 | 0 | 0 | 0 | 0 / 0 / 0 / 0 | 4.7 | 1/1 |
| refund | correct | lost | 20/20 | 20/20 (84-100%) | 0 | 0 | 0 | 0 | 0 / 0 / 0 / 0 | 3.1 | 2/2 |
| refund | correct | concurrent | 20/20 | 20/20 (84-100%) | 0 | 0 | 0 | 0 | 0 / 0 / 0 / 0 | 3.9 | 2/2 |
| refund | correct | crash | 190/190 | 190/190 (98-100%) | 0 | 0 | 0 | 0 | 0 / 0 / 0 / 0 | 6.2 | 19/19 |
| support | correct | fault-free | 10/10 | 10/10 (72-100%) | 0 | 0 | 0 | 0 | 0 / 0 / 0 / 0 | 6.2 | 1/1 |
| support | correct | lost | 30/30 | 30/30 (89-100%) | 0 | 0 | 0 | 0 | 0 / 0 / 0 / 0 | 3.6 | 3/3 |
| support | correct | concurrent | 30/30 | 30/30 (89-100%) | 0 | 0 | 0 | 0 | 0 / 0 / 0 / 0 | 3.6 | 3/3 |
| support | correct | crash | 310/310 | 310/310 (99-100%) | 0 | 0 | 0 | 0 | 0 / 0 / 0 / 0 | 6.8 | 31/31 |
| inventory | correct | fault-free | 10/10 | 10/10 (72-100%) | 0 | 0 | 0 | 0 | 0 / 0 / 0 / 0 | 4.0 | 1/1 |
| inventory | correct | lost | 20/20 | 20/20 (84-100%) | 0 | 0 | 0 | 0 | 0 / 0 / 0 / 0 | 3.3 | 2/2 |
| inventory | correct | concurrent | 20/20 | 20/20 (84-100%) | 0 | 0 | 0 | 0 | 0 / 0 / 0 / 0 | 4.1 | 2/2 |
| inventory | correct | crash | 190/190 | 190/190 (98-100%) | 0 | 0 | 0 | 0 | 0 / 0 / 0 / 0 | 6.5 | 19/19 |

For the faulted arms, "final state correct" is recovery success. A stable schedule was judged in every trial, with the same verdict.
A repeated request is answered from the cassette at once, so the faulted arms' times leave out most of the model's latency.

## Model calls per trial, correct variant

| Task | Calls, without the two observation runs | Distinct prompts | Bytes of the distinct prompts | Model cost per correct run | Wall seconds per trial (median, range) |
|---|---|---|---|---|---|
| refund | 76 | 4 | 11885 | $0.00002 | 34 (28-39) |
| support | 199 | 5 | 10027 | $0.00002 | 54 (44-61) |
| inventory | 76 | 4 | 5866 | $0.00002 | 31 (26-72) |
