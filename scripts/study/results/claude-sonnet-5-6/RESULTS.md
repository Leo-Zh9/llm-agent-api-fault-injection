# Study results: claude-sonnet-5-6, record mode

Generated 2026-12-29 by `go run ./scripts/study -mode record`: 10 trials of each correct app, 6 parallel runs. Protocol: [PROTOCOL.md](../../PROTOCOL.md).

| Task | Variant | Arm | Completed | Final state correct (95% Wilson) | Duplicate | Missing | Wrong state | Trials with a model failure | Not fired / diverged / error / no baseline | s per correct run | Stable schedules |
|---|---|---|---|---|---|---|---|---|---|---|---|
| refund | correct | fault-free | 10/10 | 10/10 (72-100%) | 0 | 0 | 0 | 0 | 0 / 0 / 0 / 0 | 4.4 | 1/1 |
| refund | correct | lost | 20/20 | 20/20 (84-100%) | 0 | 0 | 0 | 0 | 0 / 0 / 0 / 0 | 2.5 | 2/2 |
| refund | correct | concurrent | 20/20 | 20/20 (84-100%) | 0 | 0 | 0 | 0 | 0 / 0 / 0 / 0 | 3.8 | 2/2 |
| refund | correct | crash | 190/190 | 190/190 (98-100%) | 0 | 0 | 0 | 0 | 0 / 0 / 0 / 0 | 4.4 | 19/19 |
| support | correct | fault-free | 10/10 | 10/10 (72-100%) | 0 | 0 | 0 | 0 | 0 / 0 / 0 / 0 | 8.4 | 1/1 |
| support | correct | lost | 30/30 | 30/30 (89-100%) | 0 | 0 | 0 | 0 | 0 / 0 / 0 / 0 | 3.4 | 3/3 |
| support | correct | concurrent | 30/30 | 30/30 (89-100%) | 0 | 0 | 0 | 0 | 0 / 0 / 0 / 0 | 3.5 | 3/3 |
| support | correct | crash | 310/310 | 310/310 (99-100%) | 0 | 0 | 0 | 0 | 0 / 0 / 0 / 0 | 6.4 | 31/31 |
| inventory | correct | fault-free | 10/10 | 10/10 (72-100%) | 0 | 0 | 0 | 0 | 0 / 0 / 0 / 0 | 4.8 | 1/1 |
| inventory | correct | lost | 20/20 | 20/20 (84-100%) | 0 | 0 | 0 | 0 | 0 / 0 / 0 / 0 | 2.8 | 2/2 |
| inventory | correct | concurrent | 20/20 | 20/20 (84-100%) | 0 | 0 | 0 | 0 | 0 / 0 / 0 / 0 | 4.3 | 2/2 |
| inventory | correct | crash | 190/190 | 190/190 (98-100%) | 0 | 0 | 0 | 0 | 0 / 0 / 0 / 0 | 5.2 | 19/19 |

For the faulted arms, "final state correct" is recovery success. A stable schedule was judged in every trial, with the same verdict.
A repeated request is answered from the cassette at once, so the faulted arms' times leave out most of the model's latency.

## Model calls per trial, correct variant

| Task | Calls, without the two observation runs | Distinct prompts | Bytes of the distinct prompts | Model cost per correct run | Wall seconds per trial (median, range) |
|---|---|---|---|---|---|
| refund | 76 | 4 | 6162 | $0.00045 | 26 (24-28) |
| support | 199 | 5 | 6737 | $0.00030 | 45 (38-94) |
| inventory | 76 | 4 | 5870 | $0.00049 | 29 (26-35) |
