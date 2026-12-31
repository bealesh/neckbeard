# From Vercel prototype to production

Run `neckbeard review -dir <app>` with a source build. Point it at one
application in a monorepo. Review works without a container or cloud account.

| Signal | Evidence to collect before launch |
| --- | --- |
| Database client or connection variable | Restore an isolated copy, verify a known record and record recovery time. Confirm preview credentials point elsewhere. |
| Local file writes | Upload a test file, redeploy in staging and retrieve it from another instance. |
| Public variable with a privileged-looking name | Check what reached the client without logging values. Rotate any exposed credential. |
| Authentication library | Verify a second test account cannot access the first account’s private records. |
| Object storage client | Verify private access and recovery of a deleted test object. |
| Vercel cron configuration | Test authorization, duplicate delivery and missed-run alerts in isolation. |
| Next.js | Rehearse an application rollback with the newer schema in staging. |

The CLI runs none of these tests. It reads package dependencies, Vercel cron
configuration and JS/TS source, printing the first example per category.
Matches can include unused dependencies, comments or test code. Local write
checks ignore direct package `scripts/` files and `build-*` files. The scanner includes `.well-known` routes and counts other hidden folders under app or pages as skipped. Other hidden files and directories, symlinks,
`tests` and `__tests__`, common dependency and output directories are ignored. A scan reports invalid
manifests, files over 1 MiB and truncation after 5,000 candidate files.
No match or a zero exit code gives no assurance of readiness.

For background see [Next.js public environment variables](https://nextjs.org/docs/app/guides/environment-variables)
and [Vercel cron behavior](https://vercel.com/docs/cron-jobs/manage-cron-jobs).

## Reading the report

Use `-format markdown` for a review document or `-format json` for schema 1.
Reports go to stdout. P1 means investigate first, P2 covers operational
checks and P3 covers release rehearsal. Confidence describes the source
signal only. A manifest declaration is high confidence, a line match is
medium. Neither proves a production defect. Unreadable children increment
the skipped count. An unreadable root fails the command.

Supabase packages prompt a row-policy check, Stripe prompts an event
replay check, and supported AI SDKs prompt a stubbed usage-limit check.
Only runtime dependencies and matching source lines are inspected. Test
and spec files, common package output folders and direct package scripts
are filtered as described above. See the [five-app trial](findings/2026-12-26-production-review.md)
for missed signals and false positives.

With the plugin installed, use `/neckbeard:harden` to investigate one
finding and test a local fix. Use `/neckbeard:escape` for an experimental
migration plan with rollback. These are agent workflows, not CLI commands.

The account check also recognizes selected awaited session helpers such
as `checkAuth(request)` and `verifyToken(session)`. Custom wrappers can
still go undetected. The local write check ignores direct Node, tsx and
ts-node entry points named by `setup` or `*:setup` package scripts. This
heuristic can miss a file shared with runtime code. Other checks still
scan those files. Compound shell commands are not interpreted.
