# Production review trial, December 26

Ran `neckbeard review -format json -dir <checkout>` on five public
repositories without executing their code. Each scan completed with zero
reported skips and no truncation. Standard directory exclusions still apply.
The counts measure prompts for verification, not confirmed defects.

| Source | Checks | What a reviewer should examine |
| --- | ---: | --- |
| [Vercel Postgres starter](https://github.com/vercel/nextjs-postgres-nextauth-tailwindcss-template/tree/fe026711c19ac3ee4589c86a738f59b84e611559) | 3 | Neon restore, account isolation and rollback |
| [Next.js Supabase example](https://github.com/vercel/next.js/tree/323db031ba0e13d87bc9f62eb231b3084ca49462/examples/with-supabase) | 4 | Client-facing row policies, restore, account isolation and rollback |
| [Vercel Chatbot](https://github.com/vercel/chatbot/tree/a8989b522fa3672a2ae52f053105e40993b36ca1) | 5 | AI budget, private uploads, restore, authentication and rollback |
| [SaaS starter](https://github.com/nextjs/saas-starter/tree/6e33e58b1e553a41fe22e6b941a7229a002de361) | 4 | Stripe retries, restore, rollback and one false positive |
| [Umami](https://github.com/umami-software/umami/tree/71b7be542490e6b7b342e4cf6873af592fbc1833) | 2 | Restore and rollback |

The SaaS starter writes Docker Compose configuration at
`lib/db/setup.ts:132`. That write does not hold customer data. The first
match can obscure another write. Umami's custom authentication produced
no account-boundary prompt. Dependency detection does not understand
custom authorization or verify that a database backup exists.

The [synthetic fixture](../../benchmarks/fixtures/review) adds local
writes, a public variable candidate and a cron configuration. It is an
AI-authored test case, not a deployed app. No independent users, live
accounts or production migrations were involved. Before stable release,
repeat with independent teams and record the changes they actually made.

## December 31 replay

Compared RC1 with the updated scanner on the five revisions above. All
five completed without reported skips or truncation. The SaaS starter's
`db:setup` entry explains the Compose write. That warning disappeared and
`lib/auth/session.ts:43` now prompts an account isolation test. Umami's
`src/lib/request.ts:58` prompts the same test. The other three projects
and the eight-check fixture retained the same categories. These prompts
identify code worth testing. We did not test access to live records.
