# Study results: scripted model, no API calls

Generated 2026-12-28 by `go run ./scripts/study -mode scripted`: 10 trials of each correct app, 3 of each seeded bug, 6 parallel runs. Protocol: [PROTOCOL.md](../../PROTOCOL.md).

These are scripted-mode results. The model's choices are fixed, so they measure the apps and the harness and say nothing about how any model behaves.

| Task | Variant | Arm | Completed | Final state correct (95% Wilson) | Duplicate | Missing | Wrong state | Model failures | Not fired / diverged / error | s per correct run | Stable schedules |
|---|---|---|---|---|---|---|---|---|---|---|---|
| refund | correct | fault-free | 10/10 | 10/10 (72-100%) | 0 | 0 | 0 | 0 | 0 / 0 / 0 | 1.9 | 1/1 |
| refund | correct | lost | 20/20 | 20/20 (84-100%) | 0 | 0 | 0 | 0 | 0 / 0 / 0 | 2.9 | 2/2 |
| refund | correct | concurrent | 20/20 | 20/20 (84-100%) | 0 | 0 | 0 | 0 | 0 / 0 / 0 | 3.0 | 2/2 |
| refund | correct | crash | 190/190 | 190/190 (98-100%) | 0 | 0 | 0 | 0 | 0 / 0 / 0 | 5.6 | 19/19 |
| refund | approval-no-claim | fault-free | 3/3 | 3/3 (44-100%) | 0 | 0 | 0 | 0 | 0 / 0 / 0 | 2.0 | 1/1 |
| refund | approval-no-claim | lost | 6/6 | 6/6 (61-100%) | 0 | 0 | 0 | 0 | 0 / 0 / 0 | 3.0 | 2/2 |
| refund | approval-no-claim | concurrent | 6/6 | 3/6 (19-81%) | 3 | 0 | 0 | 0 | 0 / 0 / 0 | 5.9 | 2/2 |
| refund | approval-no-claim | crash | 57/57 | 57/57 (94-100%) | 0 | 0 | 0 | 0 | 0 / 0 / 0 | 5.6 | 19/19 |
| refund | claim-before-refund | fault-free | 3/3 | 3/3 (44-100%) | 0 | 0 | 0 | 0 | 0 / 0 / 0 | 1.9 | 1/1 |
| refund | claim-before-refund | lost | 6/6 | 6/6 (61-100%) | 0 | 0 | 0 | 0 | 0 / 0 / 0 | 3.0 | 2/2 |
| refund | claim-before-refund | concurrent | 6/6 | 6/6 (61-100%) | 0 | 0 | 0 | 0 | 0 / 0 / 0 | 2.9 | 2/2 |
| refund | claim-before-refund | crash | 60/60 | 57/60 (86-98%) | 0 | 3 | 0 | 0 | 0 / 0 / 0 | 5.9 | 20/20 |
| refund | receipt-after-refund | fault-free | 3/3 | 3/3 (44-100%) | 0 | 0 | 0 | 0 | 0 / 0 / 0 | 1.9 | 1/1 |
| refund | receipt-after-refund | lost | 6/6 | 6/6 (61-100%) | 0 | 0 | 0 | 0 | 0 / 0 / 0 | 2.9 | 2/2 |
| refund | receipt-after-refund | concurrent | 6/6 | 6/6 (61-100%) | 0 | 0 | 0 | 0 | 0 / 0 / 0 | 3.0 | 2/2 |
| refund | receipt-after-refund | crash | 60/60 | 57/60 (86-98%) | 0 | 3 | 0 | 0 | 0 / 0 / 0 | 6.0 | 20/20 |
| refund | refund-order-total | fault-free | 3/3 | 0/3 (0-56%) | 0 | 0 | 3 | 0 | 0 / 0 / 0 | none correct | 1/1 |
| refund | refund-order-total | lost | 6/6 | 0/6 (0-39%) | 0 | 0 | 6 | 0 | 0 / 0 / 0 | none correct | 2/2 |
| refund | refund-order-total | concurrent | 6/6 | 0/6 (0-39%) | 0 | 0 | 6 | 0 | 0 / 0 / 0 | none correct | 2/2 |
| refund | refund-order-total | crash | 57/57 | 0/57 (0-6%) | 0 | 0 | 57 | 0 | 0 / 0 / 0 | none correct | 19/19 |
| support | correct | fault-free | 10/10 | 10/10 (72-100%) | 0 | 0 | 0 | 0 | 0 / 0 / 0 | 4.9 | 1/1 |
| support | correct | lost | 30/30 | 30/30 (89-100%) | 0 | 0 | 0 | 0 | 0 / 0 / 0 | 9.6 | 3/3 |
| support | correct | concurrent | 30/30 | 30/30 (89-100%) | 0 | 0 | 0 | 0 | 0 / 0 / 0 | 9.9 | 3/3 |
| support | correct | crash | 310/310 | 310/310 (99-100%) | 0 | 0 | 0 | 0 | 0 / 0 / 0 | 13.4 | 31/31 |
| support | chat-no-dedupe | fault-free | 3/3 | 3/3 (44-100%) | 0 | 0 | 0 | 0 | 0 / 0 / 0 | 2.9 | 1/1 |
| support | chat-no-dedupe | lost | 9/9 | 9/9 (70-100%) | 0 | 0 | 0 | 0 | 0 / 0 / 0 | 5.6 | 3/3 |
| support | chat-no-dedupe | concurrent | 9/9 | 6/9 (35-88%) | 3 | 0 | 0 | 0 | 0 / 0 / 0 | 8.4 | 3/3 |
| support | chat-no-dedupe | crash | 81/81 | 81/81 (95-100%) | 0 | 0 | 0 | 0 | 0 / 0 / 0 | 11.9 | 27/27 |
| support | done-before-run | fault-free | 3/3 | 3/3 (44-100%) | 0 | 0 | 0 | 0 | 0 / 0 / 0 | 3.7 | 1/1 |
| support | done-before-run | lost | 9/9 | 9/9 (70-100%) | 0 | 0 | 0 | 0 | 0 / 0 / 0 | 5.9 | 3/3 |
| support | done-before-run | concurrent | 9/9 | 9/9 (70-100%) | 0 | 0 | 0 | 0 | 0 / 0 / 0 | 5.9 | 3/3 |
| support | done-before-run | crash | 99/99 | 30/99 (22-40%) | 0 | 50 | 0 | 0 | 0 / 0 / 0 | 37.0 | 32/33 |
| support | reject-ignored | fault-free | 3/3 | 0/3 (0-56%) | 0 | 3 | 3 | 0 | 0 / 0 / 0 | none correct | 1/1 |
| support | reject-ignored | lost | 9/9 | 0/9 (0-30%) | 0 | 9 | 9 | 0 | 0 / 0 / 0 | none correct | 3/3 |
| support | reject-ignored | concurrent | 9/9 | 0/9 (0-30%) | 0 | 9 | 9 | 0 | 0 / 0 / 0 | none correct | 3/3 |
| support | reject-ignored | crash | 93/93 | 0/93 (0-4%) | 0 | 93 | 93 | 0 | 0 / 0 / 0 | none correct | 31/31 |
| support | reject-not-recorded | fault-free | 3/3 | 0/3 (0-56%) | 0 | 3 | 0 | 0 | 0 / 0 / 0 | none correct | 1/1 |
| support | reject-not-recorded | lost | 9/9 | 0/9 (0-30%) | 0 | 9 | 0 | 0 | 0 / 0 / 0 | none correct | 3/3 |
| support | reject-not-recorded | concurrent | 6/6 | 0/6 (0-39%) | 0 | 6 | 0 | 0 | 3 / 0 / 0 | none correct | 3/3 |
| support | reject-not-recorded | crash | 90/90 | 0/90 (0-4%) | 0 | 90 | 0 | 0 | 0 / 0 / 0 | none correct | 30/30 |
| inventory | correct | fault-free | 10/10 | 10/10 (72-100%) | 0 | 0 | 0 | 0 | 0 / 0 / 0 | 3.7 | 1/1 |
| inventory | correct | lost | 20/20 | 20/20 (84-100%) | 0 | 0 | 0 | 0 | 0 / 0 / 0 | 7.1 | 2/2 |
| inventory | correct | concurrent | 20/20 | 20/20 (84-100%) | 0 | 0 | 0 | 0 | 0 / 0 / 0 | 6.8 | 2/2 |
| inventory | correct | crash | 190/190 | 190/190 (98-100%) | 0 | 0 | 0 | 0 | 0 / 0 / 0 | 14.6 | 19/19 |
| inventory | ship-no-claim | fault-free | 3/3 | 3/3 (44-100%) | 0 | 0 | 0 | 0 | 0 / 0 / 0 | 7.5 | 1/1 |
| inventory | ship-no-claim | lost | 6/6 | 6/6 (61-100%) | 0 | 0 | 0 | 0 | 0 / 0 / 0 | 9.6 | 2/2 |
| inventory | ship-no-claim | concurrent | 6/6 | 3/6 (19-81%) | 3 | 0 | 3 | 0 | 0 / 0 / 0 | 22.5 | 2/2 |
| inventory | ship-no-claim | crash | 57/57 | 57/57 (94-100%) | 0 | 0 | 0 | 0 | 0 / 0 / 0 | 28.5 | 19/19 |
| inventory | claim-before-ship | fault-free | 3/3 | 3/3 (44-100%) | 0 | 0 | 0 | 0 | 0 / 0 / 0 | 8.2 | 1/1 |
| inventory | claim-before-ship | lost | 6/6 | 6/6 (61-100%) | 0 | 0 | 0 | 0 | 0 / 0 / 0 | 12.4 | 2/2 |
| inventory | claim-before-ship | concurrent | 6/6 | 6/6 (61-100%) | 0 | 0 | 0 | 0 | 0 / 0 / 0 | 12.8 | 2/2 |
| inventory | claim-before-ship | crash | 60/60 | 57/60 (86-98%) | 0 | 3 | 3 | 0 | 0 / 0 / 0 | 18.6 | 20/20 |
| inventory | stock-before-claim | fault-free | 3/3 | 3/3 (44-100%) | 0 | 0 | 0 | 0 | 0 / 0 / 0 | 6.3 | 1/1 |
| inventory | stock-before-claim | lost | 6/6 | 6/6 (61-100%) | 0 | 0 | 0 | 0 | 0 / 0 / 0 | 13.9 | 2/2 |
| inventory | stock-before-claim | concurrent | 6/6 | 3/6 (19-81%) | 0 | 0 | 3 | 0 | 0 / 0 / 0 | 30.4 | 2/2 |
| inventory | stock-before-claim | crash | 66/66 | 57/66 (76-93%) | 0 | 0 | 9 | 0 | 0 / 0 / 0 | 24.3 | 22/22 |
| inventory | receipt-after-ship | fault-free | 3/3 | 3/3 (44-100%) | 0 | 0 | 0 | 0 | 0 / 0 / 0 | 8.7 | 1/1 |
| inventory | receipt-after-ship | lost | 6/6 | 6/6 (61-100%) | 0 | 0 | 0 | 0 | 0 / 0 / 0 | 11.4 | 2/2 |
| inventory | receipt-after-ship | concurrent | 6/6 | 6/6 (61-100%) | 0 | 0 | 0 | 0 | 0 / 0 / 0 | 10.7 | 2/2 |
| inventory | receipt-after-ship | crash | 60/60 | 57/60 (86-98%) | 0 | 3 | 0 | 0 | 0 / 0 / 0 | 25.5 | 20/20 |

For the faulted arms, "final state correct" is recovery success.

## Model calls per trial, correct variant

| Task | Calls in all runs | Distinct prompts | Bytes of the distinct prompts | Model cost per correct run | Wall seconds per trial (median, range) |
|---|---|---|---|---|---|
| refund | 76 | 4 | 5466 | $0.00000 | 30 (29-30) |
| support | 198 | 5 | 6040 | $0.00000 | 78 (46-324) |
| inventory | 76 | 4 | 5396 | $0.00000 | 46 (38-197) |
