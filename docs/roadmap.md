# December 2026 roadmap

The [published beta](https://github.com/bealesh/neckbeard/releases/tag/v0.4.0-beta.1)
covers onboarding. Deployment remains experimental. Before adding providers,
work through these priorities in order.

## First priority for Vercel teams

Start with [production review](production-review.md). Ask three Next.js
teams to use it before showing them cloud onboarding. Record which checks
led to a verified fix, which were false alarms and which needed dashboard
evidence. Count a successful restore on the existing host as a win.
Prioritize the most common unresolved risk before adding another provider.

## Next onboarding experiment

Can someone decide whether to continue before giving the agent permission
to write files? Try `neckbeard analyze -preview` from a source build. It
reads the application, ignores reviewed profile decisions and prints
candidate needs, unsupported capabilities and open questions. It makes no
cloud calls. A successful scan does not certify deployment readiness.

Run the preview and the existing onboarding flow on the same three
[benchmark apps](../benchmarks/README.md). Ask reviewers to identify the
first blocking decision and cite the source. Compare time to that answer,
missed blockers and optional dependencies mistaken for requirements.
Keep the shortcut if it saves time without increasing errors. Use the
independent trials below to verify the result before adding more commands.

## Release work

1. **Keep policy coverage green.** Keep a failing policy fixture inside a local
   module under `.neckbeard/catalog`. Run the pinned Checkov against it and
   all generated stacks. Review any new findings individually before changing
   skips. Fixed in [#58](https://github.com/bealesh/neckbeard/issues/58).
2. **Exercise slow starts on AWS and Azure.** The catalog tests pass for
   240 seconds of ECS grace on load-balanced HTTP services and 24 startup
   attempts ten seconds apart on Azure. For
   [#44](https://github.com/bealesh/neckbeard/issues/44), deploy a fixture
   that takes 90 seconds to become healthy, then a revision that never
   becomes healthy. Record time to first traffic, failed rollout detection,
   continued service on the previous revision, rollback and cleanup.
   Static tests alone cannot establish these outcomes.
3. **Finish live acceptance.** [Two of twelve paths](tranche-2.md) have
   deployment, update, rollback and database evidence, both on GitHub
   serverless (AWS and Azure). The [GCP Umami trial](findings/2026-10-22-gcp-umami.md)
   proved a working deployment with operator intervention. Verify cleanup
   against its last billable checkpoint and run the full GCP/GitHub lifecycle
   next. Then cover three GitLab serverless paths and six Kubernetes paths.
   Attach the commit, run, persistence check and teardown evidence to
   [#30](https://github.com/bealesh/neckbeard/issues/30) for each path.
4. **Test the shipped guidance with independent users.** Recruit three
   people using their own applications across both VCSs and runtimes.
   Record every prompt, manual repair and unsupported dependency in
   [#28](https://github.com/bealesh/neckbeard/issues/28). Repeat the
   [release checklist](launch-plan.md#gate-5--independent-users-and-release-candidate)
   against the packaged candidate. Keep the [cost model corrections](findings/2026-10-22-cost-estimator-postmortem.md)
   in scope when reviewing estimates.

## Umami analyzer replay, December 21

Ran `neckbeard analyze` from a6db54d against a clean
[Umami checkout](https://github.com/umami-software/umami/tree/71b7be542490e6b7b342e4cf6873af592fbc1833).
It found one web service on port 3000, PostgreSQL, Redis, 23 candidate
secret names and two unsupported categories (queues and non-PostgreSQL
databases). Confirm optional integrations before provisioning services.

The draft proposed `/healthz` and asked the operator to verify it. The
[heartbeat handler](https://github.com/umami-software/umami/blob/71b7be542490e6b7b342e4cf6873af592fbc1833/src/app/api/heartbeat/route.ts)
returns a static JSON response at `/api/heartbeat`. Surface that route
as a candidate with evidence and check database readiness separately.
This was an analyzer replay only. It adds no independent user or live run.
