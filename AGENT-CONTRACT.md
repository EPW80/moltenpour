# Repository agent contract

Use [Contributing](CONTRIBUTING.md) for pull requests and review, and the
[README](README.md) for local commands and operating procedures. Check the
source, tests, and workflow on the current branch before relying on a handoff
or a previous release report.

| Change | Read and verify |
| --- | --- |
| Sigil identity, rarity, telemetry, or tier prices | [Sigil guide](app/sigil/CLAUDE.md) and [engine pinning](app/sigil/ENGINE-PINNING.md). Keep the shared TypeScript and Go behavior aligned. Regenerate the corpus on Node 22 only for an intended corpus change and review the diff. |
| Ceremony, intro, gallery, or certificate | [Browser checks](README.md#verifying). Preserve the rig as the source of measured telemetry and verify the affected journey or print behavior. |
| API, sessions, or SQLite | [Owner scoping](README.md#whose-pours-are-they) and [security guidance](SECURITY.md). Check compatibility with existing clients and ledger records. |
| Fly, CI, or ledger recovery | [Deployment and backup procedures](README.md#deploying) and [release review](CONTRIBUTING.md#review-and-release). Verify that the database remains on its mounted volume and the app serves the frontend and API from the same origin. |

Use disposable ledgers and development credentials for local checks. Run
`npm run preflight` for changes to documentation or workflow files and the
affected checks from the README for behavior changes. Report the checks that
ran and any verification still needed.
