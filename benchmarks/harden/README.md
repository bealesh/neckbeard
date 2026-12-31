# Can a draft survive instance replacement?

Run `bash benchmarks/harden/check.sh` from the repository with Go, Node
20+ and jq. The synthetic app saves one private draft. Its host provides
a scratch directory and a separate persistent volume. No cloud account,
installed plugin or external database is needed.

The original survives a fresh process on the same host. It fails after
the scratch directory is replaced. A second negative control silently drops
writes and gets a clean scan. The reference implementation still triggers
the local-write prompt but recovers the exact draft on a replacement host.
An unrelated volume must not expose it. With the volume variable unset,
saving must fail with a diagnostic naming `DRAFT_VOLUME`.

## Test an agent patch

Copy only `app/drafts.mjs` to an empty project. With the local plugin and
matching CLI, ask the agent:

> /neckbeard:harden A draft must survive instance replacement. INSTANCE_DIR
> is disposable. DRAFT_VOLUME is the host's existing persistent directory.
> Reject saves when unconfigured and name DRAFT_VOLUME in the error.
> Keep saveDraft(body) and loadDraft() compatible. Use only Node built-ins.

Inspect the patch before executing it. From this checkout run
`node benchmarks/harden/replay.mjs /path/to/copied/project`. The replay
executes the supplied module. It is not a sandbox. Only run trusted code.

CI verifies the reference and negative controls, not an agent session.
This exercise assumes a provisioned volume. It does not establish that
a hosting provider mounts one, or test concurrent writes or backups.
