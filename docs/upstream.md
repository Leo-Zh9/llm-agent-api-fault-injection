# Reports filed upstream

Bugs that stutter found in other projects, ordered by how much they can hurt the people using them. Run `scripts/check-upstream.sh` to see what has moved since the last check.

| Impact on users | Report | Status on 2026-12-29 | Next step |
|---|---|---|---|
| A customer pays and never gets the credits | [open-saas #796](https://github.com/wasp-lang/open-saas/issues/796) | Open. A maintainer [is taking over the fix](https://github.com/wasp-lang/open-saas/issues/796#issuecomment-8180466548) | Run stutter's fault cases against the fix when it appears |
| A webhook is answered 200 and never processed | [paykit #223](https://github.com/getpaykit/paykit/issues/223) | Open, no reply | Offer a fix |
| A canceled subscription comes back, or the current one ends | [paykit #222](https://github.com/getpaykit/paykit/issues/222) | Open, no reply | Offer a fix |
| A canceled subscription comes back and shows as current | [boxyhq #2590](https://github.com/boxyhq/saas-starter-kit/issues/2590) | Open, one suggestion from another user | Offer a fix |
| A canceled subscription is saved as active | [better-auth #13458](https://github.com/better-auth/better-auth/pull/13458), a fix for [#12642](https://github.com/better-auth/better-auth/issues/12642) | Draft, not reviewed | Mark ready for review |

## What a report contains

1. What happens, and who it affects.
2. The suspected cause.
3. The steps to reproduce it.
4. One line saying it was found with stutter, with a link.

## Status words in the README table

[findings/bugs.json](../findings/bugs.json) lists the reports. Every day [scripts/bugstable](../scripts/bugstable) reads their state from GitHub and rewrites the table.

| Status | Meaning |
|---|---|
| Awaiting response | No one else has commented, labeled or linked a PR. It does not show whether a maintainer has read it. |
| Community comment | Someone without a role in the project commented. |
| Maintainer replied | An owner, member or collaborator commented. |
| Triaged | Someone else added a label, assignee or milestone. |
| Fix in progress | An open pull request links the issue. It does not mean a maintainer accepted it. |
| Fixed, Closed | The issue or pull request is closed. |
| Draft, Open, Approved, Changes requested, Fixed (merged) | State of a pull request. |

Comment counts and dates leave out bots and the reporter.
