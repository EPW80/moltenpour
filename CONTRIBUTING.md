# Contributing to MoltenPour

Start with the [local setup](README.md#running-it) and
[verification commands](README.md#verifying). Match the surrounding
TypeScript or Go conventions. Add regression coverage when behavior changes
and explain any new dependency in the pull request.

## Pull requests

- Use a branch for one coherent change and link its GitHub issue when one
  exists. Explain the user-visible or operational impact and give reviewers
  the commands and results needed to verify it.
- Include compatibility, data migration, or rollback details when they apply.
  Make corresponding operational documentation updates in the same change.
- Run `npm run preflight` to check relative Markdown links and workflow
  pins. Run the relevant local checks and wait for GitHub CI before merging.

## Review and release

- Have the maintainer review changes affecting owner cookies, secrets,
  payments, ledger data, public API contracts, or CI and Fly configuration.
  Treat AI review as input for that review.
- Review pricing or payment activation separately from the implementation.
  Record the intended rollout and verification in the pull request.
- Merges to `main` can deploy to Fly after CI passes. Before merging a
  production-sensitive change, review the
  [deployment and recovery procedures](README.md#deploying). Use a
  [runbook](docs/templates/runbook.md) when operators need a repeatable
  procedure.

Use the [decision record](docs/templates/adr.md) for a lasting architecture
decision and the [postmortem](docs/templates/postmortem.md) after an incident.
Report vulnerabilities through [the security procedure](SECURITY.md).
