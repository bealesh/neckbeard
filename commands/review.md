---
description: Review a Next.js or Vercel app for production risks without modifying the repository.
argument-hint: "[application directory]"
---

Check `neckbeard version` and `neckbeard review -h` first. If unsupported,
explain how to run `/neckbeard:doctor` and upgrade the CLI separately with
`bash "${CLAUDE_PLUGIN_ROOT}/scripts/install.sh" -f`. Stop without installing.

Use the neckbeard skill's production review path. Treat the argument as a
directory only. Run `neckbeard review -dir <directory>` with the path quoted,
defaulting to the current directory. If unavailable, explain that this
requires a build with review support. Do not install anything.

Verify each lead against source. Separate confirmed defects from questions
about live settings. Give the highest-impact check first, cite the evidence
and describe a safe test and expected result. Keep credentials private.
Do not run the application, change infrastructure or start onboarding.
