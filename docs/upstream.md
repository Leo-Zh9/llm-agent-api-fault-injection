# Reports filed upstream

Bugs that stutter found in other projects, ordered by how much they can hurt the people using them. Run `scripts/check-upstream.sh` to see what has moved since the last check.

| Impact on users | Report | Status on 2026-12-29 | Next step |
|---|---|---|---|
| A customer pays and never gets the credits | [open-saas #796](https://github.com/wasp-lang/open-saas/issues/796) | Open. Another contributor's fix, [#802](https://github.com/wasp-lang/open-saas/pull/802), passes stutter's fault cases ([comment](https://github.com/wasp-lang/open-saas/pull/802#issuecomment-8178462329)) | Wait for a maintainer to review #802 |
| A webhook is answered 200 and never processed | [paykit #223](https://github.com/getpaykit/paykit/issues/223) | Open, no reply | Offer a fix |
| A canceled subscription comes back, or the current one ends | [paykit #222](https://github.com/getpaykit/paykit/issues/222) | Open, no reply | Offer a fix |
| A canceled subscription comes back and shows as current | [boxyhq #2590](https://github.com/boxyhq/saas-starter-kit/issues/2590) | Open, one suggestion from another user | Offer a fix |
| A canceled subscription is saved as active | [better-auth #13458](https://github.com/better-auth/better-auth/pull/13458), a fix for [#12642](https://github.com/better-auth/better-auth/issues/12642) | Draft, not reviewed | Mark ready for review |

## What a report contains

1. What happens, and who it affects.
2. What I think causes it.
3. The steps to reproduce it.
4. One line saying it was found with stutter, with a link.
