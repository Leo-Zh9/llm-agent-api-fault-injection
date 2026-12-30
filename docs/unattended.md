# Unattended hunting

[.github/workflows/hunt.yml](../.github/workflows/hunt.yml) runs `stutter hunt` against real apps on GitHub-hosted runners. It is plain scripts: no model, no API key, no secrets, nothing to pay for.

**When it runs.** Every six hours, on push to `hunt/**`, and by hand (`gh workflow run hunt.yml`, add `-f force=true` to rerun everything). The schedule and the manual trigger work only once the workflow is on `main`. GitHub turns schedules off after 60 days without activity in the repository; re-enable the workflow on the Actions tab, or push a commit before then.

**What a run does, per target.** It takes the newest commit of the upstream default branch (for Medusa, the latest release). If that commit and this repository's harness code were both checked before, it stops there and names the run that has the result. Otherwise it builds the app, records a fresh trace, checks that the handler actually changed the database, and runs every single fault.

| Result | Meaning |
|---|---|
| pass | every fault that was judged ended in the same state as the run without faults |
| fail | some did not. Read the report before believing it |
| N unstable | N faults ended differently when run a second time. They are counted as neither passed nor failed, so they are worth a look |
| BROKEN | the harness could not build, boot or finish, so there is no result. The job is red and is retried once a day |

"Passed" plus "failed" can be less than "schedules run": some faults never fire, and unstable ones are left out. A failed target does not turn the job red; only BROKEN does.

A PR target is skipped, with the reason in the table, once the PR is closed or conflicts with its base.

**Targets.** wasp-lang/open-saas (main; a second entry for [PR 802](https://github.com/wasp-lang/open-saas/pull/802) is skipped since that PR was closed on 2026-12-29), kriasoft/react-starter-kit, nextjs/saas-starter, boxyhq/saas-starter-kit, talivia-group/talivia, getpaykit/paykit, and medusajs/medusa (its latest release, installed from npm: admin payment capture and refund with the built-in system provider). Build steps are in [scripts/hunt/target.sh](../scripts/hunt/target.sh). Medusa's run also sends the same requests with plain HTTP, psql and kill ([targets/medusa/plain.mjs](../targets/medusa/plain.mjs)).

A push to a branch named `hunt/<target>` runs that target only.

[stripe/sync-engine](targets/sync-engine.md) is no longer run, because upstream removed the webhook server the harness drives. Formance Ledger is in `targets/` but not in the workflow.

open-saas and react-starter-kit read subscriptions back from Stripe while handling a webhook. The harness points each app's Stripe client at [a local stand-in](../targets/stripe/fake-stripe.mjs) that answers with the final state of every subscription. That makes a pass weaker for these two apps: it says nothing about races between two of those reads, and the first event for a subscription can already write its final state, so a handler that mishandled a later update could still pass. A run in which the app asked the stand-in for anything else is BROKEN.

react-starter-kit's development server uses a single database connection, so a duplicate waits for the first delivery to finish. Concurrent faults never fire there, and a pass says nothing about them.

## Reading results

Public logs show only the target, commit, counts, and the stage a BROKEN run stopped at. Full reports, repro scripts and build logs are encrypted to [.github/findings-cert.pem](../.github/findings-cert.pem). With the matching private key at `~/.stutter/findings-key.pem`:

```bash
scripts/fetch-findings.sh          # newest result per target, into hunt-results/
less hunt-results/open-saas/hunt/REPORT.md
less hunt-results/open-saas-broken/run.log   # why something is BROKEN
```

Artifacts last 90 days. Keep a copy of the key: without it the reports cannot be read. To replace it, make a new pair and commit the certificate:

```bash
openssl req -x509 -newkey rsa:4096 -nodes -days 3650 -subj /CN=stutter-findings \
  -keyout ~/.stutter/findings-key.pem -out .github/findings-cert.pem
chmod 600 ~/.stutter/findings-key.pem
```

A failure count is not a bug report. Before reporting anything, reproduce it on the upstream's current branch and check its issues and PRs.

## Third-party code

Each target has its own runner. The app is built and run there by a separate user in a systemd sandbox ([isolate.sh](../scripts/hunt/isolate.sh)): no sudo, no Docker, none of the runner's environment, no view of its files, and nothing outside its own home directory writable except temporary files. All its processes are killed before the result is encrypted. If the sandbox does not hold, the job fails before running anything. The workflow token is read-only and no job saves a cache.

What this does not stop: stutter runs beside the app, as the same user and with internet access, so an app written to cheat could fake its own result or send it somewhere. It cannot touch another target's.
