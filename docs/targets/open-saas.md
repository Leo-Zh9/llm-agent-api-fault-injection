# wasp-lang/open-saas

stutter found that paid credits are lost for good if the server dies while granting them.

**Status (2026-12-29):** reported as [#796](https://github.com/wasp-lang/open-saas/issues/796). Fixed on `main` by a wasp maintainer in [#813](https://github.com/wasp-lang/open-saas/pull/813), which saves the event and grants the credits in one transaction. The newest released template, 0.27 (2026-12-23), does not have the fix.

| | |
|---|---|
| Repo | [wasp-lang/open-saas](https://github.com/wasp-lang/open-saas), 16.6k stars (read 2026-12-16) |
| Run | the `wasp-v0.26-template` tag (`5bcfcd9`, 2026-10-26), which `wasp new -t saas` gives users of Wasp 0.26.2 |
| Read, not run | `main` at `a7a9966` (2026-12-15), which needed Wasp 0.27, not released then |
| Code changed | one line of config: the email provider is set to SMTP so `wasp build` accepts it ([setup.md](../../targets/open-saas/setup.md)) |
| Config | [targets/open-saas](../../targets/open-saas) |

## The bug

`processWebhookEventOnce` saves the event id first and grants the credits second, as two separate statements ([processedWebhookEvent.ts#L21-L45](https://github.com/wasp-lang/open-saas/blob/a7a9966b84/template/app/src/payment/processedWebhookEvent.ts#L21-L45)). If the process dies between them (a deploy, an out-of-memory kill, a restart), the saved id stays. Every retry of that event is then skipped as already processed and answered 2xx. The payment provider stops retrying, and the user never gets the credits they paid for. The cleanup in the `catch` only runs when the handler throws, not when the process is gone.

On `main` at `a7a9966` the same helper guards the credit grant for Stripe, Polar, Lemon Squeezy and Paddle. In the released 0.26 template every Stripe event goes through it, so subscription changes can be lost the same way.

## How it was checked

- `stutter check -fault 'crash(#16@commit1)'` kills the server right after the first commit of `invoice.paid` (10 credits), restarts it and lets the delivery be retried. In 3 of 3 runs the user ends with 3 credits instead of 13.
- A standalone reproduction without stutter ([targets/open-saas/repro-claim](../../targets/open-saas/repro-claim)) inserts the row a crash leaves behind, then delivers the event once. With the row: HTTP 204, credits stay 3. Without it: credits 13.
- Output of that run against a production build ([issue-796-run.txt](../evidence/open-saas/issue-796-run.txt)). The app's own UI was not checked, because that needs a signed-in test account.

![open-saas #796 reproduction](../evidence/open-saas/issue-796.jpg)

## Full hunt (0.26 template, 2026-12-16)

The trace has 19 events: 16 subscription events and 3 credit purchases. 108 single faults ran in 696 s ([report](../../targets/open-saas/hunt/REPORT.md)).

| Fault | Run | Failed |
|---|---|---|
| lost | 19 | 0 |
| concurrent | 19 | 0 |
| reorder | 32 | 10 (1 more pair does nothing either way) |
| crash after commit | 38 | 14 |

| Failure | Findings | Effect on users | Upstream |
|---|---|---|---|
| Crash after saving the id of `invoice.paid` | crash on #16, #17, #18 | Paid credits are never granted | [#796](https://github.com/wasp-lang/open-saas/issues/796) |
| Crash after saving the id of a subscription event | crash on #4, #9, #11, #13, #15 | A cancellation or an activation is lost | 0.26 template only, covered in #796. Later versions read subscription state from the provider |
| Crash after saving the id of an event the app ignores | crash on #0, #8, #10, #12, #14 | None (a leftover row) | Not reported |
| Subscription events out of order | 10 reorder findings | A canceled user shows `active`, or a paying user `deleted` | Fixed by [#776](https://github.com/wasp-lang/open-saas/pull/776), released in the 0.27 template |

One more finding (crash on #5) failed with an empty diff, so no state change is attributed to it.

## What it takes to happen (checked 2026-12-16)

- **Path:** `POST /payments-webhook`, then the Stripe signature check, then `handleStripeEvent`. Stripe is the default processor and the 10-credit plan ships in the template.
- **Trigger:** a genuine delivery, then the process stops, or the database drops, between the two statements.
- **Shutdown:** the generated server has no SIGTERM handler ([Wasp template](https://github.com/wasp-lang/wasp/blob/c99579aa63/waspc/data/Generator/templates/server/src/server.ts), [wasp#592](https://github.com/wasp-lang/wasp/issues/592)), so a deploy ends requests that are in progress.
- **Database drop:** from reading the code, not run. The second write fails, the cleanup `delete` fails too, and the row stays.
- **How often:** the window is one database round trip, so it is rare for any one payment. When it happens the loss is permanent and silent.
