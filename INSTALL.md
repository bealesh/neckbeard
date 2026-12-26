# Install

neckbeard is a skill plus a small CLI. The skill is the agent's operating manual
([`skills/neckbeard/SKILL.md`](skills/neckbeard/SKILL.md)); the CLI does the
deterministic work (plan, render, validate, estimate). Pick your agent.

## Production review candidate

For v1.0.0-rc.1 before publication, build from this checkout with the Go
version in go.mod. Run `go build -o /tmp/neckbeard-review ./cmd/neckbeard`
then `/tmp/neckbeard-review review -dir /path/to/app`. For the plugin,
put the matching binary named `neckbeard` on PATH and load this checkout
with `claude --plugin-dir /absolute/path/to/neckbeard`. Once the tag is
published, install the candidate with `bash scripts/install.sh -v v1.0.0-rc.1`.
Use `-f` to replace an older binary and check `neckbeard version` on PATH.
Stable `@latest` can predate review. Codex users can ask the installed
candidate skill for production review, hardening or migration preview.

## Claude Code

```
/plugin marketplace add bealesh/neckbeard
```
```
/plugin install neckbeard@neckbeard
```

Send them as two separate prompts. Run `/neckbeard:doctor` for setup, then `/neckbeard:review` in your app.
The plugin installs the CLI on first use via `scripts/install.sh` (a
sha256-verified release binary into `~/.local/bin`, or `go install` when Go is
present); `/neckbeard:doctor` reports the rest of the toolchain.

## Running alongside ponytail

The intended pairing is [ponytail](https://github.com/DietrichGebert/ponytail)
for application code and neckbeard for infrastructure; a local onboarding trial
with both plugins passed on 2026-10-21. See the
[pairing findings](docs/findings/2026-10-21-ponytail-pairing.md) for the exact
versions, hooks, token-cost context, and limits; file an issue with a transcript
if the pair misbehaves.

## Codex CLI

```sh
go install github.com/bealesh/neckbeard/cmd/neckbeard@v1.0.0-rc.1
neckbeard skill install -target codex     # .codex/skills/neckbeard/
```

Invoke with `/skills` or `$neckbeard`. The installed skill carries the same
references the plugin ships (onboarding contract, release contract, schemas,
presets, catalog index).

## Cursor

```sh
go install github.com/bealesh/neckbeard/cmd/neckbeard@v1.0.0-rc.1
neckbeard skill install -target cursor    # .cursor/skills/ + .cursor/commands/
```

The candidate installs `/neckbeard-review`, `/neckbeard-harden` and
`/neckbeard-escape` alongside the infrastructure commands in Cursor.

## Any other SKILL.md-speaking agent

```sh
go install github.com/bealesh/neckbeard/cmd/neckbeard@v1.0.0-rc.1
neckbeard skill install                   # .agents/skills/neckbeard/ — the open standard
neckbeard skill install -scope user       # once, for every repo on this machine
```

## No agent at all

```sh
go install github.com/bealesh/neckbeard/cmd/neckbeard@v1.0.0-rc.1
neckbeard doctor -for plan   # bundled catalog check; no cloud access
neckbeard analyze            # draft profile + the questions code can't answer
$EDITOR app-profile.yaml     # resolve each assumption with a same-id confirmed answer
$EDITOR neckbeard.yaml       # cloud, region, tier, runtime, repo
neckbeard plan               # deterministic blueprint + topology summary
neckbeard estimate           # the money table, before anything exists
neckbeard scaffold           # infra/, pipelines, clusters/ — yours to review
neckbeard validate           # V0: fmt, validate, checkov, kubeconform
```

`neckbeard schema neckbeard`, `neckbeard schema app-profile`, and
`neckbeard presets` print the exact inputs. The
[onboarding contract](skills/neckbeard/references/onboarding.md) has a complete
config and examples for existing databases and unsupported dependencies.

## Optional tools

Planning and scaffolding need nothing beyond the CLI. The rest degrade
honestly: `neckbeard doctor` lists what is missing and `validate` reports
unavailable checks as NOT EXERCISED.

| Tool | Unlocks | Notes |
|---|---|---|
| OpenTofu (pinned version, see `neckbeard doctor`) | `validate` | `brew install opentofu` or the [release page](https://github.com/opentofu/opentofu/releases) |
| Infracost **0.10.x** + `infracost auth login` | `estimate` | The 0.10 binary from [GitHub releases](https://github.com/infracost/infracost/releases); the brew formula is the newer SaaS CLI, which neckbeard refuses |
| Checkov 3.3.10 | the policy gate in `validate` | `pipx install checkov==3.3.10` — skip lists are curated against this version |
| kubeconform | manifest validation on Kubernetes lanes | `go install github.com/yannh/kubeconform/cmd/kubeconform@v0.8.0` |
| actionlint | workflow lint on GitHub lanes | `go install github.com/rhysd/actionlint/cmd/actionlint@v1.7.12` |

Doctor checks tool availability only — not cloud permissions, quotas, or
deployability.

## Release binaries

`scripts/install.sh` defaults to the version in its checkout's
`.claude-plugin/plugin.json`, or the latest stable release when no manifest
version is available. `-v` overrides that choice (including `-v latest`);
`-f` replaces an existing CLI. Without `-f`, an installed CLI must match the
resolved target version; a mismatch fails with both versions and upgrade
instructions. A requested version that is not published fails
rather than installing a different version.

`scripts/install.sh` downloads `neckbeard_<version>_<os>_<arch>.tar.gz` from the
[GitHub Release](https://github.com/bealesh/neckbeard/releases) for the tag and
refuses any archive whose sha256 is not in that release's `checksums.txt`.
Releases are built by [`.github/workflows/release.yml`](.github/workflows/release.yml)
from the tagged commit, with no cloud credentials involved. If no release
exists for your platform it falls back to `go install`, and if Go is absent it
tells you so instead of guessing.
