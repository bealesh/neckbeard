<p align="center">
  <img src="docs/assets/neckbeard.png" alt="neckbeard" width="320">
</p>

# neckbeard

**You vibe coded it. Now get it ready for real customers.**

Your Vercel demo works. Can you restore a deleted customer record? Can a preview
deployment touch production data? Will uploads survive the next deploy?

Start with a read-only production review. Keep running on Vercel while you
work through the findings. If you need your own cloud infrastructure later,
neckbeard can generate a reviewable plan and monthly estimate.

### Try the production review

From the 1.0 release candidate source checkout with Go installed:

```sh
go run ./cmd/neckbeard review -dir /path/to/your-next-app
```

No Dockerfile, provider login or migration required. On Vercel’s
[Next.js Postgres starter](https://github.com/vercel/nextjs-postgres-nextauth-tailwindcss-template/tree/fe026711c19ac3ee4589c86a738f59b84e611559),
the first check is **database recovery**. The app reads its connection in
`lib/db.ts:17`. Restore a backup in isolation and verify a known record
before you rely on it.

The review points to source evidence and suggests tests. It cannot see
live backups, permissions or deployment settings. [Scope and limitations](docs/production-review.md).

### When you want to run on your own infrastructure

[neckbeard.sh](https://neckbeard.sh)

Coding agents are great at application code and weirdly confident about
infrastructure. Ask one to "deploy this to AWS" and you'll get three hundred
lines of plausible HCL, a security group open to the world, an IAM policy with
a star in it, and no idea what any of it costs. It reads like the work of
someone who has absorbed every blog post and never once been paged. The model
isn't lying to you. It has simply never seen the invoice.

neckbeard splits the job. Humans maintain a catalog of OpenTofu modules that
are versioned, tested in CI on every change, and scoped to one honest workload
shape: a container image, up to ten HTTP, worker, and cron processes, Postgres,
object storage, secrets. The agent reads your repo, works out what the app
needs, asks you the questions code can't answer, and maps the answers onto
catalog inputs. Everything in between is deterministic Go. The planner writes a
hash-verified `blueprint.yaml`, the renderer is a pure function of it, and
regeneration refuses to overwrite a file you've touched. The agent never
invents infrastructure. Redis can be provisioned alongside the app on Disco
or referenced as an existing service. The cloud catalog still refuses Redis
provisioning explicitly rather than inventing a module.

It covers AWS, GCP, and Azure, with GitHub Actions or GitLab CI, as serverless
containers (Cloud Run, ECS Fargate, Container Apps) or Kubernetes (EKS, GKE,
AKS). The plugin shape is borrowed from
[ponytail](https://github.com/DietrichGebert/ponytail), which proved a plugin
can be mostly one good prompt. There is also a Hetzner lane for the apps that don't need a cloud at all:
one server per environment running your containers under docker compose,
Postgres on the box with nightly dumps to Object Storage, a managed load
balancer in front, priced from a dated list-price table because Infracost
doesn't know Hetzner. It is honest about what it isn't: no autoscaling, no
standby database, no OIDC, solo and smallteam tiers only.

## Install

Claude Code, as two separate prompts:

```
/plugin marketplace add bealesh/neckbeard
```
```
/plugin install neckbeard@neckbeard
```

Run `/neckbeard:doctor` for setup, then `/neckbeard:review` in your app.
Review requires a matching CLI. For unpublished builds use [source setup](INSTALL.md).
Cost estimates and validation lean on tools you may already have, namely
Infracost, OpenTofu, and Checkov. `/neckbeard:doctor` tells you what's missing
and what each one buys you.

Codex, Cursor, or anything else that reads a `SKILL.md`: see
[INSTALL.md](INSTALL.md).

## What it's like to use

You run `/neckbeard:analyze` and the agent reads the repo the way a careful
new hire would. Dockerfiles, exposed ports, environment variables, health
endpoints, the Procfile, the corner of `settings.py` where Django quietly
reads `DATABASE_URL`. It writes an app profile in which every fact carries a
file and line number, every inference carries a confidence, and every
assumption is loud. Then it asks you the things it genuinely can't know: how
much traffic to expect, how much downtime you'll tolerate, whether that
Postgres is one you already run or one you want built, what the worker is for.
Your answers get recorded next to the assumptions they resolve, and planning
refuses to run while any of them is still open.

`/neckbeard:estimate` plans against the catalog and shows you the bill before
anything exists. `/neckbeard:sync` scaffolds the infrastructure, the
pipelines, and on Kubernetes the cluster manifests, then validates them and
tells you precisely what it did and didn't prove. From there you review the
files like any other pull request and follow the generated `docs/bootstrap.md`
once per environment, with real credentials in your own hands. The agent never
gets those.

| Command | What it does |
|---------|--------------|
| `/neckbeard:review` | Identify production checks with source evidence. |
| `/neckbeard:harden` | Verify one risk and test a local application fix. |
| `/neckbeard:escape` | Preview a migration and rollback plan without changing cloud resources. |
| `/neckbeard:analyze` | Read the repo into an evidence-backed `app-profile.yaml`, ask the open questions, propose `neckbeard.yaml`. |
| `/neckbeard:estimate [comparison]` | Plan against the catalog and show the monthly cost table, including everything that couldn't be priced. `serverless vs kubernetes` or `solo vs smallteam` runs both. |
| `/neckbeard:sync` | Plan, estimate, scaffold, validate. Your edits are never silently overwritten. Ends with PASSED, FAILED, or NOT EXERCISED for each check. |
| `/neckbeard:doctor [plan\|estimate\|validate\|all]` | Install the CLI if it's missing and report which tools are present. |
| `/neckbeard:help` | The short version of this page. |

## Disco on a VPS (experimental)

For a self-hosted [Disco](https://disco.cloud) server, run
`/neckbeard:disco myapp`. It uses the same reviewed app profile and generates
`disco.json` plus `docs/disco.md`, the human-run setup and deployment guide.
Without an agent:

```sh
neckbeard disco -project myapp
```

One app image, one HTTP service, optional workers and cron jobs, Postgres, and
an optional authenticated Redis companion on the server (or connections to
existing services). Redis has its own persistent volume and survives app
redeploys; it is operated outside Disco's app deployment lifecycle. You supply and operate the
server, including backups. This path has no cost estimate, spending ceiling,
or cloud validation integration. Existing outputs are refused unless you use
`-force`, which replaces both files, including edits. See the
[Disco reference](skills/neckbeard/references/disco.md) for scope and test evidence.

## The bill

neckbeard prices the infrastructure before scaffolding, with editable usage
assumptions and a breakdown of idle, expected, and higher-usage scenarios.

The reference application now has live-price checks across all six lanes.
Unlike the withdrawn table, these totals include the always-on worker, explicit
HTTP active hours and previously missed charges; the AWS baseline also includes
VPC endpoints and $15/month of Container Insights metrics. The
[postmortem](docs/findings/2026-10-22-cost-estimator-postmortem.md) explains the
old undercounts and changed workload assumptions:

| One development environment, USD/month | Idle baseline | Expected | High |
|---|---|---|---|
| AWS Fargate | $149.35 | $155.91 | $180.50 |
| AWS EKS | $183.20 | $189.75 | $196.31 |
| Azure Container Apps | $82.91 | $137.97 | $193.04 |
| Azure AKS | $235.59 | $250.41 | $265.23 |
| GCP Cloud Run | $61.69 | $120.66 | $179.63 |
| GCP GKE | $126.47 | $132.85 | $139.22 |

October 26, 2026 pricing, solo tier, one HTTP service, one always-on worker,
one daily job, Postgres and object storage. Each lane uses its own catalog
sizes; these are not equal-capacity benchmarks or three-environment totals.
Expected uses 730 active instance-hours per HTTP service, 20 GB internet
transfer, 2 GB ingress, 5 GB logs and the minimum node count. Free allowances,
discounts and taxes are excluded. These are usage scenarios, not measured bills.

The [reference matrix](docs/findings/2026-10-26-cost-model-matrix.md) records the
full inputs, USD/EUR results and reproducible price-only checks. The
[cost model](skills/neckbeard/references/cost-model.md) explains calculations,
coverage and workload assumptions. The
[postmortem](docs/findings/2026-10-22-cost-estimator-postmortem.md) preserves the
original failures and withdrawn figures.

## What it will and won't claim

Infrastructure tooling has a long tradition of implying more than it has
proven. A passing `tofu validate` has never once meant a thing deploys.
neckbeard reports in three levels and insists on showing you the third:

```
V0   PASSED         tofu validate [prd]
V0   PASSED         checkov policy [prd]        every skip carries a written reason
V0   PASSED         kubeconform (clusters/)
V1   NOT EXERCISED  authenticated plan          requires cloud credentials
V2   NOT EXERCISED  deployment verification     requires cloud credentials
```

V0 is syntax and policy. Every Checkov skip in the generated config carries a
written reason, because a skip without one is a lie about your security
posture. V1 is an authenticated plan and V2 is a verified deployment; both
need credentials, and both stay NOT EXERCISED until a human runs them. When
live runs break, the failures go into the public
[findings ledger](docs/findings/) and from there into the catalog. The first
real deployment produced ten of them, and five became module fixes the same
afternoon. Degraded paths say why: an Azure plus GitLab merge-request plan
can't federate, so the generated pipeline says that out loud instead of
failing in a way you'd lose an evening to.

## What's in the box

Three isolated environments with their own state, sized by tier presets that
spell out traffic, availability, recovery objectives, and how many people are
actually around to operate the thing. Every preset value is visible and
overridable within the catalog's tested envelope, and anything outside that
envelope is marked rather than blessed. Pipelines come from one internal model
for either CI: test, build, scan (Trivy blocks HIGH and CRITICAL), push, plans
on pull requests under a read-only identity, applies on main under a write
identity, production gated behind environment protection. There are no static
cloud keys anywhere. It's OIDC federation end to end, and a test fails the
build if a rendered pipeline so much as mentions `AWS_SECRET_ACCESS_KEY`.
Networks are private by default, secret managers hold the names the operator
fills in (values never pass through neckbeard, its state, or your git
history), and managed WAF rules switch on where the tier calls for them. Money
gets two controls that are never confused with each other: `monthly_budget_alert`
renders a real cloud budget per environment that notifies people, and
`monthly_ceiling` is the one that actually refuses, enforced at the only point
a limit can be enforced, before the resources exist.

## Where it actually stands

Pre-alpha, and specific about which parts.

| Claim | Evidence |
|---|---|
| analyze, plan, estimate, scaffold, validate on all 12 cloud × VCS × runtime paths, plus Hetzner × GitHub/GitLab | Static matrix runs in CI on every PR; three unrelated fixture apps onboard end to end |
| Live deploy, update, and rollback on serverless containers | Passed on AWS/GitHub and Azure/GitHub with real database checks ([evidence](docs/tranche-2.md)) |
| Full lifecycle on GCP, the GitLab lanes, Kubernetes, Hetzner, promotion, recovery drills | [GCP deployment trial](docs/findings/2026-10-22-gcp-umami.md) passed with manual steps. Full acceptance remains open ([roadmap](docs/roadmap.md)) |
| The plugin changes what the agent produces, not just how fast | Same agent, same prompts, with and without the plugin, 36 runs on three apps: half the wall time, under half the HCL, V0 on 9 of 9 against 0 of 9, and no help at all on two tasks it was not built for ([benchmarks](benchmarks/README.md)) |

The plugin's product today is the front half: reviewable infrastructure,
pipelines, a cost estimate, and a runbook you can hand to whoever holds the
credentials. The deployment lifecycle underneath it (`neckbeard release`,
documented in the skill) exists and has worked for real on two lanes, but it
stays experimental until it clears the gates in the
[launch plan](docs/launch-plan.md). Static validation is not deployment proof.
Landing zones, meaning org structure and guardrails, the Path F story in
[DESIGN.md](DESIGN.md), are designed and not built.

## How it's put together

```
            you / your agent                      deterministic core
        ┌──────────────────────┐            ┌───────────────────────────┐
repo ──▶│ analyze: facts w/    │  profile   │ plan: catalog @ pinned    │
        │ evidence, questions, ├───────────▶│ versions → blueprint.yaml │
        │ judgment, answers    │  config    │ (hash-verified lockfile)  │
        └──────────────────────┘            └─────────┬─────────────────┘
                                       ┌──────────────┼──────────────┐
                                       ▼              ▼              ▼
                                   estimate       scaffold        validate
                                   Infracost,     ownership       V0 static,
                                   scenarios,     contract:       V1 plan,
                                   unpriced       never silently  V2 deploy,
                                   named          overwrite       each reported
```

The repository root is the plugin. [`skills/neckbeard/SKILL.md`](skills/neckbeard/SKILL.md)
is the agent's operating manual, [`commands/`](commands/) holds the slash
commands, and the Go CLI under [`cmd/`](cmd/neckbeard) plus the module catalog
under [`catalog/`](catalog/) is the deterministic half. The CLI runs fine
without an agent at all:

```sh
go install github.com/bealesh/neckbeard/cmd/neckbeard@latest
neckbeard analyze && $EDITOR app-profile.yaml neckbeard.yaml
neckbeard plan && neckbeard estimate && neckbeard scaffold && neckbeard validate
```

If you've run anything in production for long enough, you know the expensive
mistakes rarely live in the application code. They live in the account bill
and the 3am page. This is a tool for catching them while they're still a diff.

More, if you want it: [DESIGN.md](DESIGN.md) is the full design, kept honest
since day one. [docs/findings/](docs/findings/) is what reality taught us.
[CONTRIBUTING.md](CONTRIBUTING.md) is how to help.

## License

Apache-2.0, see [LICENSE](LICENSE).
