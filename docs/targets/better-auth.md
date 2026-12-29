# @better-auth/stripe: webhooks out of order

stutter found four root causes in `@better-auth/stripe` through [kriasoft/react-starter-kit](react-starter-kit.md): webhooks that arrive out of order leave subscriptions in the wrong state.

**Status (2026-12-29):** none is fixed. Two were already reported by others. The other two are reported as [#12642](https://github.com/better-auth/better-auth/issues/12642), and a fix for one of them is open as draft PR [#13458](https://github.com/better-auth/better-auth/pull/13458). No maintainer has answered either.

## The four causes

Numbers are from [react-starter-kit.md](react-starter-kit.md#root-causes-read-after-the-push).

| Cause | Issue | Open fix PR |
|---|---|---|
| 1. A late `updated` overwrites newer state | [#12255](https://github.com/better-auth/better-auth/issues/12255) | [#12267](https://github.com/better-auth/better-auth/pull/12267) |
| 2. A `deleted` for an unknown subscription is dropped, so the late `created` saves it as active | [#12642](https://github.com/better-auth/better-auth/issues/12642), case 2 | [#13458](https://github.com/better-auth/better-auth/pull/13458) (from this project) |
| 3. An `updated` with no row is answered 200 and dropped | [#10534](https://github.com/better-auth/better-auth/issues/10534) | [#11943](https://github.com/better-auth/better-auth/pull/11943) |
| 4. An event for one subscription rewrites the customer's other row | [#12642](https://github.com/better-auth/better-auth/issues/12642), case 1 | [#12695](https://github.com/better-auth/better-auth/pull/12695) |

The newest release, v1.7.32 (2026-12-23), has the same stripe plugin source as v1.7.30. A change for causes 1 and 4 ([#13317](https://github.com/better-auth/better-auth/pull/13317)) was merged and then reverted on 2026-12-11.

## The fix for cause 2

When `onSubscriptionDeleted` finds no row, it first runs `onSubscriptionCreated` with its own event, whose status is `canceled`, then applies the normal delete. The late `created` finds the row and skips it. No Stripe API call is added. For such a subscription the app's `onSubscriptionCreated` and `onSubscriptionDeleted` callbacks both fire, as they would in order.

The change is one branch of one handler, with one test that fails without it. All 200 tests of the stripe package pass.

## Before and after

### Standalone reproduction

[targets/better-auth-repro](../../targets/better-auth-repro) uses better-auth 1.7.30 from npm and `@better-auth/stripe` packed from each commit. Outputs: [main](../../targets/better-auth-repro/runs/main-8f192d7.txt), [fix](../../targets/better-auth-repro/runs/fix-38cf6e1.txt). The fix was run at commit `38cf6e1`, which differs from the PR's `1c4d2fc` only in one comment.

| Case, events swapped | `main` 8f192d7 | With the fix | In Stripe's order |
|---|---|---|---|
| 1. Pro `updated` before its `created` | wrong: `sub_b` only | wrong: not addressed by this fix | `sub_a` starter, `sub_b` pro |
| 2. `deleted` before `created` | wrong: `sub_a` active | `sub_a` canceled | `sub_a` canceled |

![Case 2 before and after](../evidence/better-auth/pr-13458.jpg)

### Real app

The same hunt as [react-starter-kit](react-starter-kit.md) (16 events, every single fault). Reports: [main](../../targets/react-starter-kit/hunt-ba1730-main/REPORT.md), [fix](../../targets/react-starter-kit/hunt-ba1730-fix/REPORT.md). Packages: [tarballs](../../targets/react-starter-kit/tarballs).

| `@better-auth/stripe` | Failing reorders (of 23) | Explained by cause 2 alone |
|---|---|---|
| `main` 8f192d7 | 15 | 3 |
| With the fix | 13 | 0 |

The fix removes cause 2 and nothing else. The three pairs it targets still fail in the full trace, because moving `deleted` early also puts it ahead of older `updated` events, which then overwrite the canceled row (cause 1) or rewrite another row (cause 4). One of the two pairs that stop failing does so by chance: cause 4 still happens there, and the late `deleted` restores the row it removed. Lost, concurrent and crash faults failed in neither run. All 13 findings with the fix reproduced in 10 of 10 replays and 10 of 10 runs of their `repro.sh`.
