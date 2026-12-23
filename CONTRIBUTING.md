# Contributing to Baleia

Thanks for your interest in Baleia. Testers, developers, designers and writers are all welcome, and you don't need to write code to help.

By taking part you agree to follow the [Code of Conduct](CODE_OF_CONDUCT.md). Issues, pull requests, commit messages, code comments and docs are written in English.

## Ways to help

- **Try it and report what breaks.** Run Baleia against your own engines, catalogs and object stores, and open an issue with the versions you used, what you expected and what happened. Reports about setups the CI does not cover (Ceph, GCS, OCI, Unity, Glue, SQL Server, Oracle, ClickHouse…) are especially useful.
- **Pick up an issue.** Issues labelled [`good first issue`](https://github.com/maltzsama/baleia/labels/good%20first%20issue) are small and self-contained; [`help wanted`](https://github.com/maltzsama/baleia/labels/help%20wanted) needs a bit more context. Issues labelled `proposal` are still being evaluated: comment on them, but wait until the label is gone before you implement one.
- **Review the design.** Screenshots with notes, flows or mockups are welcome as issues, even when they come without code.
- **Improve the docs.** The documentation in [`docs/`](docs/) is published at https://baleia.galileostd.io/, and a fix there is a normal pull request.
- **Translate.** UI strings live in `web/messages/<locale>.json`. Open an issue before starting a new language, because the backend and the e-mails have to support it too.

Before you start on something bigger than a small fix, comment on the issue, or open one, so we can agree on the approach first.

## Setting up

You need Docker with Compose, `make`, Go (the version in `go.mod`) and Node.js 22+.

[Fork the repository](https://github.com/maltzsama/baleia/fork), then clone your fork and add the project as `upstream`, so you can bring your branch up to date with its `main`:

```bash
git clone https://github.com/<your-user>/baleia.git
cd baleia
git remote add upstream https://github.com/maltzsama/baleia.git
make up                    # Postgres, Temporal, S3-compatible storage, Polaris, Trino, API and worker
```

Open http://localhost:8080. The first visit runs the setup wizard, which creates the admin account.

After changing the code, rebuild the API and worker images, which include the web app, and restart them:

```bash
docker compose up -d --build api worker
```

For a faster loop, with hot reload for the web app, use minikube (it also needs `kubectl` and Helm). Run `make down` first, since both serve the API on port 8080, then follow the [edit loop](docs/development.md#edit-loop).

The end-to-end suite and the integration tests against real databases run on minikube (`make k8s-up`, `make e2e`). [Development](docs/development.md) covers both environments, the repository layout and how to add a connection provider.

## Before you open a pull request

Run the checks for the part you changed. CI runs the same ones.

**Backend (Go)**

```bash
go vet ./cmd/... ./internal/... ./tests/...
go test -race ./cmd/... ./internal/... ./tests/...   # DB-backed tests need BALEIA_TEST_DATABASE_URL, see docs/development.md
make lint                  # golangci-lint on what changed since origin/main
make vuln
make deadcode
```

- `make lint` compares your branch with `origin/main`, which in a fork is your fork's `main`. Sync it with the project first (GitHub's **Sync fork** button followed by `git fetch origin`, or `git fetch upstream && git push origin upstream/main:main && git fetch origin`); otherwise project changes your fork hasn't picked up count as new and can fail the check.

- If you change the API contract (`api/swagger.yaml`), run `make generate` and add a [Bruno](bruno/) case for every new endpoint.
- Database changes are versioned Go migrations in `internal/store`, never raw SQL.

**Web app (`web/`)**

```bash
cd web
npm ci                     # once, and again when package-lock.json changes
npm run check              # svelte-check, plus the i18n checks
npm run lint
npm run format:check
npm test
npm run build
```

- User-facing text goes through Paraglide, and only the English text is required. Add every new key to `web/messages/en.json`, and add it to `web/messages/pt-BR.json` too, because `npm run check` fails when the two files have different keys. If you don't speak Portuguese, copy the English text into `pt-BR.json`; the translation can come later.
- Every interactive element is keyboard accessible and has a label.

[AGENTS.md](AGENTS.md) lists the full backend and frontend conventions, and the [decision records](docs/adr/README.md) explain why things are the way they are.

## Commits and pull requests

- **Commits follow [Conventional Commits](https://www.conventionalcommits.org/):** `type(scope): subject`, for example `fix(workbench): keep the cursor after formatting`. The type describes the outcome: `fix` for a bug fix (even if it adds code), `feat` only for a new capability a user can ask for, and `docs`, `test`, `refactor`, `chore` or `ci` for the rest. The changelog and the version number are built from these types.
- **Keep commits atomic**, and don't give two commits in the same PR the same subject.
- **The PR title is a plain sentence**, not a conventional commit, for example `Keep the cursor after formatting in the workbench`.
- **One issue per pull request.** Link it in the PR description with `Closes #<number>`. Issues share a pull request only when one does not work without the other: link each of them and say why. An issue that needs several pull requests is split into sub-issues first.
- An automated reviewer (CodeRabbit) and CI run on every pull request. Address their findings, or reply to explain why a finding doesn't apply.
- A maintainer merges your pull request with a merge commit, so your commits stay in the history as you wrote them.

## Reporting security issues

Please don't open a public issue for a vulnerability. Use GitHub's [private vulnerability reporting](https://github.com/maltzsama/baleia/security/advisories/new) instead.

## License

Baleia is licensed under [Apache 2.0](LICENSE). By contributing, you agree that your contributions are licensed under the same terms.
