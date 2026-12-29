# Development

## Prerequisites

- Docker (with Compose) and, for the Kubernetes environment, minikube, kubectl and Helm
- Go (the version in `go.mod`)
- Node.js 22+
- `oapi-codegen` is pinned and run through `go run` by `make generate`

## Environments

There are two ([ADR 0010](adr/0010-dev-environments.md)):

- **Compose**: the quickest way to run everything on one machine.

  ```bash
  make up      # Postgres, Temporal, RustFS, Polaris, Trino (with the catalog-store plugin), API, worker
  make logs    # follow the API and worker
  make down    # stop (keeps data); make down-v also deletes the volumes
  ```

  Open http://localhost:8080; the first visit runs the setup wizard that creates the admin account. Source databases for provider and dialect tests start with `docker compose --profile sources up -d`.

- **minikube with the Helm chart**: the development environment, with the same chart as production.

  ```bash
  make k8s-up          # start minikube, install the dependencies and the Baleia chart
  make k8s-forward     # port-forward the API, the Polaris console and Mailpit
  make k8s-logs        # follow every Baleia pod
  make k8s-down        # uninstall (keeps volumes unless K8S_PURGE=1)
  ```

Both stacks run the bundled Trino with HTTPS and password authentication (#647), as in production: it serves clients on port 8443 and refuses plain HTTP except for `/v1/info`. Baleia logs in as `baleia_admin` with `BALEIA_TRINO_PASSWORD`, a fixed development value in `docker-compose.yaml` and `deploy/dev/values-dev.yaml` that is never for production. To use the Trino CLI on minikube, extract `ca.crt` from the `baleia-trino-tls` Secret, port-forward `svc/baleia-trino 8443`, and connect with `--server https://localhost:8443 --truststore-path` on a truststore built from that CA (or `--insecure`), `--user baleia_admin` and `--password`.

### Edit loop

The backend runs in the minikube cluster, so there is one worker and every service is reachable under the names the stored connections use.

```bash
make k8s-up                       # once
make k8s-forward                  # the API on :8080
cd web && npm ci && npm run dev   # the web app with hot reload, on :5173
```

Stop the compose stack first (`make down`): it also serves the API on port 8080. The Vite dev server forwards `/api` to `http://localhost:8080`; set `BALEIA_API_URL` to point it elsewhere, for example `http://localhost:9000` for an API started with `make dev`. After changing Go code, `make k8s-reload` rebuilds the image and replaces the API and worker pods; run `make k8s-forward` again afterwards.

### Temporal version

The Temporal images are pinned in `docker-compose.yaml` and
`deploy/dev/temporal.yaml`. Bump the server (`temporalio/auto-setup`) and
`go.temporal.io/sdk` together, in one change, so workflow behavior does not
change under the SDK in `go.mod` (#525). The UI (`temporalio/ui`) runs no
workflows and moves on its own; keep both files on the same version.

### Polaris upgrade

Polaris 1.10 refuses every request on a database created with 1.6. Migrate it once, before the next `make k8s-up`. The bootstrap job goes first because Kubernetes cannot change the image of an existing job; `k8s-up` creates it again. Leave `polaris-seed` alone: running it again resets `analytics.events` to the sample rows.

```bash
kubectl -n baleia-dev delete job polaris-bootstrap
kubectl -n baleia-dev exec -i postgres-0 -- psql -U baleia -d polaris -v ON_ERROR_STOP=1 < deploy/dev/files/polaris-schema-v6.sql
```

With compose, before the next `make up`:

```bash
docker compose up -d --wait postgres
docker compose exec -T postgres psql -U baleia -d polaris -v ON_ERROR_STOP=1 < deploy/dev/files/polaris-schema-v6.sql
```

## Commands

| Command | What it does |
|---|---|
| `make dev` / `make worker` | Run the API (:9000) / the Temporal worker on the host |
| `make up` / `down` / `down-v` / `logs` | Compose stack |
| `make k8s-up` / `k8s-forward` / `k8s-logs` / `k8s-down` | minikube environment |
| `make k8s-reload` | Rebuild the API and worker image in minikube and restart them |
| `make store-migrate` / `store-migrate-down` / `store-migrate-status` | GORM store migrations (also applied at API start) |
| `make generate` | Regenerate the API handlers from `api/swagger.yaml` |
| `make lint` | golangci-lint |
| `make build` / `build-web` / `build-all` | Go binaries / web app / both |
| `make e2e` / `make e2e-down` | minikube, the e2e seed and the Playwright suite / tear the cluster down |

## Tests

- **Backend:** `go vet ./...` and `go test ./...`. Tests that need a database read `BALEIA_TEST_DATABASE_URL` and are skipped without it; the DSN picks the backend, so the same variable points at PostgreSQL or the MySQL/MariaDB go-sql-driver DSN. CI runs the store tests against PostgreSQL and a dedicated job repeats the migration and runner tests against MySQL and MariaDB.
- **DB-backed tests on minikube:** point `BALEIA_TEST_DATABASE_URL` at the node's NodePorts, not at a `kubectl port-forward`: every statement through a port-forward pays a round trip through the API server, and each test migrates a fresh database (about 11 000 statements), so the store suite runs over ten times slower. With `IP=$(minikube -p baleia ip)`:
  - PostgreSQL: `postgres://baleia:baleia@$IP:30432/baleia?sslmode=disable`
  - MySQL (`make k8s-source NAME=mysql`): `root:baleia_dev@tcp($IP:30306)/`
  - MariaDB (`make k8s-source NAME=mariadb`): `root:baleia_dev@tcp($IP:30307)/`

  The node's IP is reachable from Linux hosts. Where it is not (the Docker driver on macOS or Windows), `minikube -p baleia service -n baleia-dev <service> --url` opens a local tunnel to the NodePort; a `kubectl port-forward` still works, only much slower.
- **Web app:** from `web/`, `npm run check`, `npm run lint`, `npm run format:check`, `npm test` and `npm run build`. [`AGENTS.md`](../AGENTS.md) has the frontend rules.
- **End to end:** `make e2e` runs the Playwright suite (`web/e2e`) against minikube, seeded by `cmd/e2e-seed`.
- **API:** the Bruno collection in `bruno/` runs against a seeded minikube stack: `make e2e` seeds it with `cmd/e2e-seed` (a fresh `make k8s-up` has no accounts yet, only the setup wizard). Then `cd bruno && npx @usebruno/cli@2.13.0 run --env minikube --env-var admin_password=e2e-password` signs in as the seeded admin, `admin@e2e.test`. The environments leave the password empty: pass local-only values with `--env-var`, never commit them. Cases that need more setup are skipped, not failed: `07_update_password` (set `admin_password_new`) and `14_login_ldap` (an LDAP provider). The password-reset cases send real reset requests, which are limited to 5 per 15 minutes per IP: runs closer together than that answer 429.

## Repository layout

| Path | Contents |
|---|---|
| `api/swagger.yaml` | The OpenAPI contract, source of truth for the API |
| `cmd/` | Entry points: `api`, `worker`, `migrate`, and `e2e-seed` (test data, build tag `e2e`) |
| `internal/store` | GORM models, the domain repositories and the versioned Go migrations |
| `internal/api`, `internal/server` | Handlers (and the generated server), HTTP bootstrap and middleware |
| `internal/auth`, `authz`, `identity`, `policy` | Sign-in, authorization, directory mapping, what users may do |
| `internal/connections`, `catalogs`, `bindings`, `metadata` | Connection providers and the network dialer, catalogs, engine bindings, metadata snapshots |
| `internal/queryengine`, `dialect`, `trino`, `trinoidentity` | Engines, SQL dialects, the Trino client and user identities |
| `internal/temporal`, `storage`, `arrowipc`, `ws` | Workflows and activities, object storage, Arrow results, the execution WebSocket |
| `internal/content`, `semantic` | Saved content (spaces, versions, bundles) and the semantic layer |
| `internal/audit`, `metrics`, `obs` | Audit trail, Prometheus metrics, logging and tracing |
| `internal/mcp`, `agentpolicy`, `assistant` | MCP server for agents, agent policies, the assistant |
| `web/` | The SvelteKit web app and its Playwright suite |
| `deploy/helm`, `deploy/dev`, `deploy/prometheus` | Helm chart, minikube environment, alert rules |
| `docs/` | This documentation and the ADRs |
| `website/` | The documentation site: Docusaurus over `docs/`, published to GitHub Pages from `main` (`npm start` to preview) |

## Adding a connection provider

1. Add the kind to the `catalog_connections_type_check` CHECK constraint (new migration)
2. Implement `connections.Provider` in `internal/connections/<kind>/` (config schema, `Validate`, `Ping`, `OpenMetadata`). Every network connection goes through the injected `connections.Dialer`; a driver without a dial hook is not shipped ([ADR 0011](adr/0011-direct-connections-security.md))
3. Register it in `internal/connections/providers/providers.go` and add it to `TestEveryDriverUsesDialer`
4. Regenerate [`docs/connections.md`](connections.md): `BALEIA_UPDATE_DOCS=1 go test ./internal/connections/providers/`
5. To bind it into Trino, add its projection to the Trino binder (`internal/bindings/trino`: `Supports`, a projection function with a golden test, and `TestDDLHasNoSecrets`), then regenerate `docs/connections.md`
6. The API validates and stores connections through the provider's schema, and the connection wizard renders its form from `GET /connection-providers`, so neither the OpenAPI spec nor the web app needs a change

## Source databases and SQL dialects

Provider (#11) and dialect (#14) integration tests run against real databases. On the minikube dev cluster (`make k8s-up`), `make k8s-source NAME=<mysql|mariadb|sqlserver|oracle|clickhouse>` starts one from `deploy/dev/sources/` and `make k8s-source-down NAME=…` removes it. The tests read `BALEIA_TEST_<KIND>_URL`; the `Sources` workflow runs them all nightly and on PRs that touch providers or dialects.

Each dialect (`internal/dialect`) ships keyword and function lists generated from the real server and committed with its version. `scripts/gen-dialect-lists.sh <dialect>` regenerates one (starting and removing its source database) and runs that dialect's execution test; `make dialect-lists` regenerates them all.
