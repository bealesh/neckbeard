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
checks ignore top-level `scripts/` and `build-*` files. Hidden files and directories, symlinks,
`tests` and `__tests__`, common dependency and output directories are ignored. A scan reports invalid
manifests, files over 1 MiB and truncation after 5,000 candidate files.
No match or a zero exit code gives no assurance of readiness.

For background see [Next.js public environment variables](https://nextjs.org/docs/app/guides/environment-variables)
and [Vercel cron behavior](https://vercel.com/docs/cron-jobs/manage-cron-jobs).
