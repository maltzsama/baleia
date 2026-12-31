# AGENTS.md

Guidance for coding agents working in this repository, and for the people who
run them, whether maintainers or outside contributors. People new to the project
should start with [CONTRIBUTING.md](CONTRIBUTING.md); this file holds the full
rules. The backend rules follow the ADRs under `docs/adr/`; the frontend rules
below are the ones issues reference as **FD1–FD17**.

## Before you start

- **Act for your person, not for the project.** Do not open issues, comment,
  claim work or open pull requests unless the person you work for asks you to.
- **Start from an issue.** Pick one labelled `good first issue` or
  `help wanted`, or one a maintainer pointed you to. Before writing a large
  change, comment on the issue (or open one) so the approach is agreed first.
- **`proposal` issues are not accepted scope.** Discuss them, but do not
  implement one until a maintainer removes the label.
- **Stay inside the issue.** A bug you find on the way gets its own issue or
  its own PR, linked from your PR description. Fix it in the same PR, as its
  own `fix` commit, only when the issue cannot be finished without it. Do not
  refactor, rename or reformat code the issue does not touch.
- **Never report a vulnerability in public.** Use GitHub's private
  vulnerability reporting.

## Repository commands

| Command | What it does |
|---|---|
| `make dev` / `make worker` | Run the API / Temporal worker locally. |
| `make up` / `make down` | Start / stop the compose stack. |
| `make k8s-reload` | Rebuild and restart the API and worker in minikube (the backend edit loop, `docs/development.md`). |
| `make generate` | Regenerate OpenAPI handlers. |
| `make lint` / `make lint-all` | `golangci-lint` on what is new since `origin/main` / on everything. |
| `make vuln` | `govulncheck`. |
| `make deadcode` | Fails on functions nothing calls (binaries, tests and the `contract`/`e2e`/`integration`/`sqee2e` tags). |
| `cd website && npm ci && npm run build` | Build the documentation site (Docusaurus over `docs/`); `npm start` serves it with reload. |
| `make build` / `build-web` / `build-all` | Compile binaries / frontend / both. |
| `make e2e` | minikube (`make k8s-up`) + `cmd/e2e-seed` + the BI gateway JDBC e2e (`make e2e-bi`) + Playwright (`web/e2e`). |
| `make e2e-openmetadata` | OpenMetadata 2.0.9 and 2.1.0 against the seeded cluster (Trino connector through the BI gateway, semantic catalog routes); opt-in, and nightly in `openmetadata-e2e`. |
| `make e2e-sqe` / `make e2e-sqe-down` | Baleia against a real SQE 0.59.1 on minikube, in its own namespace (`tests/sqe`, `scripts/sqe-e2e/README.md`): SQE alone, with Trino, with two workers, and Trino alone, with browser tests (`web/e2e-sqe`). Opt-in, and nightly in `sqe-e2e`. |
| `make e2e-down` | Tear minikube down (`k8s-down` with `K8S_PURGE=1`). |

Backend definition of done (`DoD-standard`): `go vet` and `go test -race` over
`./cmd/... ./internal/... ./tests/...` (the Makefile's `GO_PACKAGES`; a bare
`./...` walks into the compose stack's `tmp/postgres-data` and fails), with
`BALEIA_TEST_DATABASE_URL` for the DB-backed tests, `make lint`,
`make vuln`, `make deadcode`, regenerated OpenAPI when the contract changes, and a Bruno
case for every new endpoint. CI (`.github/workflows/ci.yml`) runs the same:
`Test` with Postgres and `-race`, `Store` (the store suite once per backend:
Postgres, MySQL, MariaDB), a `Checks` job (golangci-lint with `.golangci.yml`
on new issues only, govulncheck, deadcode and the binary build) and `OPA`
(`opa check`, `opa fmt` and `opa test` over the data policy Rego in
`deploy/opa/baleia` and the starting point for an external OPA in
`deploy/opa/external`). On a pull request the `Changes` job
skips the jobs its paths cannot affect; pushes run everything. The release
workflow starts only after CI succeeds on `main`, and a failed nightly
(`web-e2e`, `k8s-smoke`, `sources`, `openmetadata-e2e`, `sqe-e2e`) opens a `Nightly failure` issue.

## Pull requests

One issue per PR: each PR closes a single issue and keeps unrelated changes out,
so every change can be traced from its issue to its PR and its changelog entry.
Join issues in one PR only when one does not work without the other, and say why
in the PR description. Split an issue that needs several PRs into sub-issues.
There is no limit on open PRs, so many people can work at the same time. A PR
that depends on another one says so in its description and waits for that PR to
merge. When two PRs touch the same files, whichever merges second resolves the
conflicts (step 5).

Outside contributors work from a fork and open the PR against `main`;
maintainers may push branches to this repository.

1. **Write every PR, issue and comment in English.** This includes the PR title, body, review replies and commit messages. Code comments and docs are English too.
2. Run the full DoD for what the PR touches (`DoD-standard`, `DoD-web`, or both) **before** opening it, and say in the PR description which checks you ran and which you could not run (the minikube e2e, for example). Write `Closes #<issue>` for the issue the PR closes, or one for each when the PR joins issues.
3. **CodeRabbit reviews every PR.** If no review appears, comment `@coderabbitai review`.
   - Read **all** of its findings (the review body and every inline comment), fix the valid ones and push. Reply to a finding you don't fix with the reason.
   - After a finding is fixed, **resolve its review thread** (`resolveReviewThread` in the GitHub GraphQL API, or the button in the UI); do not leave a fixed finding open.
   - If it is rate-limited or skips the review, the human review and CI decide.
4. **Only maintainers merge**, never an agent working for an outside contributor. Maintainers merge with a merge commit, and only a merge commit: squash and rebase merges are never used here (`gh pr merge <n> --merge --delete-branch`). The repository history keeps the PR's atomic commits and a merge commit.
5. **A PR with conflicts is not merged.** A branch that is only behind `main` merges as it is, as long as CI is green. To resolve conflicts:
   - Run `git fetch origin && git rebase origin/main` on the branch, or `git fetch upstream && git rebase upstream/main` from a fork, then `git push --force-with-lease`.
   - Resolve the conflicts in the rebase, re-run the DoD for the affected area and push.
   - Rebasing your own unmerged branch is fine; `main` is never rewritten.
6. After merging, the maintainer switches to `main`, runs `git pull --ff-only` and checks that each `Closes` issue is closed.

### Titles, commits and the changelog

release-please builds `CHANGELOG.md` from the commits that reach `main`, and it
turns each merge commit into an entry too, using the PR title. A PR title that
is itself a conventional commit therefore repeats its own commits in the
changelog, as does a subject that two commits of a PR share.

- Every commit is atomic and conventional: `type(scope): subject`.
- The **PR title is a plain sentence, not a conventional commit**: no
  `feat:` or `fix(scope):` prefix (for example `Federated search, glossary,
  palette and MCP`). The merge commit then carries no changelog entry of its
  own and the PR's commits are what the changelog lists.
- **No two commits of a PR share a subject**, and none repeats the PR title.
  Fold a fixup into the commit it fixes (`git commit --fixup=<sha>`, then
  `git rebase -i --autosquash origin/main`) before the PR is merged. Rewriting
  your own unmerged branch is fine (`git push --force-with-lease`); `main` is
  never rewritten.

#### Commit types

- **The type describes the outcome, not the code touched.** A fix for a bug is
  `fix`, even when it adds a prop, a helper, a route or a field to make the fix
  work. `feat` is reserved for new capability a user can ask for; when in
  doubt, use `fix`.
- **The issue label points at the type, and the outcome decides.** `bug` →
  `fix`, `feature` / `enhancement` → `feat`, documentation → `docs`. When the
  two disagree (a `feature` issue that only fixes a bug), the outcome wins,
  because the version and the changelog follow it. A maintainer corrects the
  label; a contributor points out the mismatch in the PR.
- **A wrong type is permanent and ships.** release-please turns the type into
  the next version and the changelog section: for non-breaking changes `feat`
  is a minor bump under "Features" and `fix` a patch under "Bug Fixes" (before
  1.0, `bump-minor-pre-major` still lifts a breaking `fix` to a minor bump).
  `main` is never rewritten, so a merge commit cannot be relabeled afterwards,
  and reverting the PR keeps the original type in history. Before opening the
  PR, run `git log origin/main..HEAD --oneline` and confirm every subject has
  the type the outcome calls for.

## Frontend

The SPA lives in `web/` (SvelteKit, Svelte 5 runes, Tailwind v4, adapter-static).

### Definition of done (`DoD-web`)

From `web/`:

```bash
npm run check        # svelte-kit sync + svelte-check (strict)
npm run lint         # eslint flat config
npm run format:check # prettier
npm test             # vitest + testing-library + MSW
npm run build        # adapter-static
```

CI (`.github/workflows/ci.yml`, job `web`) runs all five. The Playwright suite
runs in `.github/workflows/web-e2e.yml` for PRs that touch `web/**`,
`api/swagger.yaml` or `cmd/e2e-seed/**`, and nightly on `main`.

### Info architecture

```
/sql                  Workbench (editor + explorer + results)
/sql/q/{query_id}     Workbench with a saved query open
/data                 Data explorer (metadata-driven)
/explore?q=           Semantic explore (model fields -> compiled SQL, FD5 share link)
/models               Semantic models; /models/{model_id} is the model editor
/connections          Connections, catalogs and bindings
/monitoring           Cluster, queries, table health and maintenance
/history              Query history
/settings/*           Settings and administration
```

`/datasources` and `/lens` redirect to `/connections` and `/monitoring`.
Workspace/catalog/namespace/table/tab selection is URL-backed through
`src/lib/stores/selection.svelte.ts` (`?ws=&catalog=&ns=&tab=`).

### State

- Typed stores only (`src/lib/stores/`): `auth`, `workspace`, `editor`,
  `savedQueries`, `selection`. Never use `window.dispatchEvent` or
  `window.addEventListener` for app state; a lint rule enforces this.
- Every API call goes through `src/lib/api/client.ts` (typed from
  `api/swagger.yaml`). `apiFetch` is only for non-JSON responses (Arrow) and
  the legacy explorer routes that #23 replaces.
- Regenerate types with `npm run gen:api`; CI fails if the checked-in
  `src/lib/api/schema.d.ts` is stale.
- Authorization comes from `allowed_actions` on resources and
  `global_actions` on `/auth/me` (helpers in `src/lib/authz/can.ts`). Never
  compare roles in the client.
- User-facing text goes through Paraglide: `import { m } from
  '#lib/paraglide/messages.js'`. `npm run check` enforces key parity between
  `messages/en.json` and `messages/pt-BR.json`. Only the English text is
  required: without a Portuguese translation, copy the English text into
  `pt-BR.json` and say so in the PR. The generated
  `src/lib/paraglide/` is never edited or committed.
- `scripts/check-i18n.mjs` (part of `npm run check`) fails on hard-coded copy
  in markup (every branch, text attributes, literals in expressions) and in
  script code (strings assigned to error/message/label-like names, toasts,
  label tables in `.ts`). SQL in `<code>`/`CodeBlock`, class lists, routes and
  identifiers are not copy.
- Labels in module-level tables are getters (`get label() { return m.x(); }`)
  so a language switch re-renders them. Counts use `plural(n, m.x_one,
  m.x_other)` from `#lib/i18n/plural.js`.
- pt-BR glossary: engine → motor, binding → vínculo, connector → conector,
  catalog → catálogo, grant → concessão, sync → sincronização, read-only →
  somente leitura, space → espaço; workspace, query, retriever, token,
  snapshot and namespace stay in English.

### UI layers

- `src/lib/ui/` — primitives: `Button`, `Input`, `Textarea`, `Select`,
  `Checkbox`, `Modal`, `Drawer`, `Table`, `Badge`, `Tabs`, `Skeleton`,
  `EmptyState`, `ErrorState`, `Toast`/`Toaster`.
- `src/lib/ui/patterns/` — product patterns: `StatusBadge`, `KindIcon`,
  `EngineBadge`, `ConfirmDialog`, `KeyValueEditor`, `FilterBar`, `DataTable`,
  `RelativeTime`, `Duration`, `CopyButton`, `CodeBlock`, `DiffView`,
  `MarkdownView`, `MarkdownEditor`, `OneTimeSecret`, `ErrorPanel`,
  `StateTimeline`.
- `src/lib/util/poll.ts`, `src/lib/util/time.ts`, `src/lib/errors/catalog.ts`.
- Provider/engine kind literals live only in `ui/patterns/kindIcon.ts` (FD6).
- Icons: interface glyphs are `@lucide/svelte`, imported one icon at a time
  (`import XIcon from '@lucide/svelte/icons/x'`) and sized with Tailwind classes.
  Brand marks come from `simple-icons` or vendored official SVGs, only through
  `kindIcon.ts`. Fonts, icons and CSS are always bundled, never loaded from a
  CDN (`src/lib/no-external-assets.spec.ts` enforces it).
- Content kinds (query, metric, model) get their label and route from
  `src/lib/content/kinds.ts`; a new kind is one more entry.
- The explore query (`src/lib/semantic/explore.ts`) is the only Explore state:
  it is serialized into `?q=` as base64url of canonical JSON (FD5) and the UI
  never sends raw SQL to the compiler.
- SQL shown read-only goes through `CodeBlock` (named, focusable, AA syntax colors
  from `ui/patterns/codeHighlight.ts`), with the engine's `codemirror_base`.
- Workbench autocomplete: `src/lib/workbench/sqlContext.ts` says what fits at
  the cursor (statement keyword, table, column, clause keyword);
  `sqlCompletion.ts` fills it from the tab catalog's stored metadata, by prefix,
  never from a workspace-wide search; `completionTheme.ts` styles the popup.
- Markdown is rendered only through `MarkdownView` (sanitized, images never
  rendered).
- Every async view has loading, empty and error states; empty `catch` blocks
  are a lint error.
- Dev-only pattern gallery: `/_dev/patterns` (never prerendered, dynamically
  imported).

### Page tests (MSW)

- `src/test/server.ts` creates typed handlers with `openapi-msw` and a
  `baseUrl` of `/api/v1`; `src/test/setup.ts` starts the server with
  `onUnhandledFrame: 'error'`.
- `src/test/factories.ts` has a factory per schema (`makeWorkspace`,
  `makeSavedQuery`, `makeEngine`, `makeMe`, `asViewer`, `asOwner`).
- `src/test/render.ts` exports `renderPage(Component, { me, url })` to mount a
  route with the auth store and URL initialized.
- **An unmocked request fails the test.** Add a handler instead of stubbing
  `fetch`.
- A handler whose response does not match the OpenAPI schema fails
  `npm run check`.

```ts
import { http, server } from '#lib/test/server.js';
import { makeWorkspace } from '#lib/test/factories.js';

server.use(http.get('/workspaces', ({ response }) => response(200).json([makeWorkspace()])));
```

### Smoke tests (Playwright)

- `web/e2e/` runs against the **minikube dev cluster** (not compose);
  `make e2e` runs `k8s-up`, port-forwards the API/Postgres/Trino/gateway, seeds
  with `cmd/e2e-seed`, runs the JDBC e2e and then the suite. `make e2e-down`
  purges the cluster.
- Tag every spec with `@issue-<number>` in the title and run one with
  `npm run e2e -- --grep @issue-118`.
- `make e2e-bi` drives the BI gateway (`scripts/bi-e2e/BiGatewayE2E.java`) with
  the Trino JDBC driver: Basic auth, a query, follows on every API replica,
  cancellation, read-only enforcement, a scope-denied catalog and key revocation.
- `loginAs('admin' | 'member' | 'viewer')` and
  `expectNoA11yViolations(page)` come from `e2e/fixtures.ts`.
- Seeded accounts: `admin@e2e.test`, `member@e2e.test`, `viewer@e2e.test`
  with `E2E_PASSWORD` (default `e2e-password`).
- Never seed through raw SQL; extend `cmd/e2e-seed` (build tag `e2e`).
- Do not depend on execution order across spec files.

### Frontend rules referenced by issues

- **FD1** — frontend stays in this repository's `web/`.
- **FD3** — content is space-scoped; saved queries and metrics carry a target.
- **FD4** — destructive actions require confirmation with consequences.
- **FD6** — provider/engine kind literals only in `kindIcon.ts`.
- **FD7** — errors are rendered from `errors/catalog.ts`; never show a raw
  engine message as the headline.
- **FD8** — secrets are shown once, never stored in a store or URL.
- **FD9** — authorization uses `allowed_actions`/`global_actions`.
- **FD10** — polling uses `util/poll.ts` (pauses when hidden, bounded).
- **FD11** — every interactive element is keyboard accessible and labelled.
- **FD13** — timestamps show relative time with an absolute tooltip.
- **FD14** — typed mock handlers and `renderPage` for page tests.
- **FD16** — content-as-code: upsert by slug, never delete omitted items.
- **FD17** — a copy control next to other copy controls needs visible text;
  an icon-only copy button is only for a single value that is obvious from
  its position (a slug, an id).

## Backend conventions

- The OpenAPI spec (`api/swagger.yaml`) is the source of truth; regenerate
  with `make generate`. The database schema is not generated: the GORM store
  (`internal/store`) owns versioned Go migrations, applied by `store.Runner`
  (`make store-migrate`).
- `internal/api.API` composes one handler group per domain (`AuthHandlers`,
  `WorkspaceHandlers`, `CatalogHandlers`, `QueryHandlers`, `SemanticHandlers`,
  `AgentHandlers`, `OpsHandlers`) over a shared `core` (database, engines,
  audit, settings). A new operation goes on its domain's group; state only
  that group needs is a field of the group, not of `core`. Tests build the
  API with `testAPI(handlerFields{...})`.
- Every credential write goes through the keyring; decrypt fails closed.
- Every outbound connection goes through `connections.Dialer`.
- Audit events are best-effort and append-only; versions are transactional.
- No raw SQL in commands: use the store (`internal/store/repo`) or the
  service layer.
- API errors use the closed `ErrorCode` enum in `api/swagger.yaml`. A new code
  must be added there and as `error_<code>` in `web/messages/{en,pt-BR}.json`;
  `TestErrorCodesClosed` fails otherwise. Field errors use `FieldCode`
  (`field_<code>`). The server sends a stable `code` + `params`; only e-mail is
  localized server-side.
