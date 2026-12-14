# Security policy

## Supported versions

Baleia is in beta. Security fixes go into the latest release only; upgrade to it to receive them.

| Version | Supported |
|---|---|
| Latest minor release | ✅ |
| Older releases | ❌ |

## Reporting a vulnerability

**Please don't open a public issue, discussion or pull request for a vulnerability.**

Report it privately through [GitHub's private vulnerability reporting](https://github.com/maltzsama/baleia/security/advisories/new). If you can't use GitHub, e-mail <demetrius.albuquerque@yahoo.com.br>.

A useful report includes:

- the affected version or commit,
- the component (API, web app, worker, Helm chart, MCP server, BI gateway…),
- steps to reproduce, or a proof of concept,
- the impact you expect: what an attacker can read, change or run.

We will acknowledge the report and keep you updated while we work on a fix. Once a fix is released, we publish a GitHub security advisory and credit you, unless you prefer to stay anonymous.

## Scope

In scope: the code in this repository, the container images built from it and the Helm chart in `deploy/helm`.

Out of scope:

- Vulnerabilities in the engines and services Baleia connects to (Trino, Polaris, Temporal, the databases). Report those to their projects. A Baleia setting or default that exposes them is in scope.
- The public demo at demo.baleia.galileostd.io. Don't test against it; run Baleia locally instead (see [CONTRIBUTING.md](CONTRIBUTING.md)).
- Denial of service through sheer traffic volume, and reports that come only from automated scanners without a demonstrated impact.
