# Security

## Reporting a vulnerability

Use the repository's private vulnerability reporting form if it is available.
Otherwise contact the maintainer privately. Include the affected component,
when you observed the issue, and a minimal description of its impact. Keep
vulnerability details, credentials, owner cookies, and ledger data out of
public issues. [GitHub vulnerability reporting](https://github.com/EPW80/moltenpour/security/advisories/new)

## Handling credentials and ledger data

- Store runtime secrets in Fly secrets and deployment credentials in GitHub
  Actions secrets. Use environment-specific values and local development
  credentials for local work.
- Keep tokens, signing secrets, owner cookies, and database snapshots out of
  Git, Docker build contexts, test fixtures, and logs. Use synthetic or
  disposable ledgers for tests.
- Rotate and revoke exposed credentials, notify the maintainer, and review
  available logs for use during the exposure window. Rotating the owner-cookie
  signing secret invalidates existing owner cookies, so coordinate the
  recovery with the maintainer. See the [runtime and backup notes](README.md#deploying).
