BALEIA_DIR ?= $(CURDIR)

# The baleia-trino-catalog-store release Baleia runs and tests its contract
# against (#88, #39): the single pin for compose, the dev cluster and CI.
BALEIA_PLUGIN_VERSION ?= 0.12.1
TRINO_VERSION         ?= 484
BALEIA_PLUGIN_TARBALL  = baleia-catalog-store-$(BALEIA_PLUGIN_VERSION)+trino$(TRINO_VERSION).tar.gz
BALEIA_PLUGIN_URL     ?= https://github.com/maltzsama/baleia-trino-catalog-store/releases/download/v$(BALEIA_PLUGIN_VERSION)/$(BALEIA_PLUGIN_TARBALL)

# Fallback secret for local development. An exported or command-line
# JWT_SECRET wins, so credentials encrypted under a custom key stay readable.
JWT_SECRET ?= dev-secret-not-for-production

# Credentials are sealed with BALEIA_ENCRYPTION_KEY, never JWT_SECRET. Same
# override rule: an exported or command-line value wins.
BALEIA_ENCRYPTION_KEY ?= dev-encryption-key-not-for-production-0123

.PHONY: dev worker migrate-credentials migrate-oidc-providers store-migrate store-migrate-down store-migrate-status generate lint lint-all vuln deadcode test-authz build build-web build-all seed-tpch contract-fetch up down down-v logs restart-trino k8s-start k8s-up k8s-plugin-bundle k8s-data-policy-key k8s-reload k8s-forwardk8s-ldap-forward k8s-logs k8s-seed-tpch k8s-down k8s-source k8s-source-down e2e e2e-seed e2e-forward e2e-bi e2e-opa-down e2e-openmetadata e2e-sqe e2e-sqe-down e2e-down

dev:
	JWT_SECRET=$(JWT_SECRET) BALEIA_ENCRYPTION_KEY=$(BALEIA_ENCRYPTION_KEY) BALEIA_AGENTS_ENABLED=true SMTP_HOST=localhost SMTP_PORT=1025 SMTP_FROM=noreply@baleia.io PORT=9000 go run ./cmd/api

worker:
	JWT_SECRET=$(JWT_SECRET) BALEIA_ENCRYPTION_KEY=$(BALEIA_ENCRYPTION_KEY) BALEIA_AGENTS_ENABLED=true go run ./cmd/worker

# ── Trino plugin ──────────────────────────────────────────────────────────────
# The plugin is never built here: compose and the dev cluster install the
# released tarball (sha256-verified) into the official Trino image.

# contract-fetch extracts contract/ and opa/ (the Rego bundle and the OPA
# access-control properties, ADR 0028) of the pinned release into
# internal/contract/testdata for the contract tests (go test -tags contract).
.PHONY: contract-fetch
contract-fetch:
	@rm -rf internal/contract/testdata && mkdir -p internal/contract/testdata
	curl -fsSL -o internal/contract/testdata/p.tgz "$(BALEIA_PLUGIN_URL)"
	curl -fsSL -o internal/contract/testdata/p.sha256 "$(BALEIA_PLUGIN_URL).sha256"
	cd internal/contract/testdata && echo "$$(cut -d' ' -f1 p.sha256)  p.tgz" | sha256sum -c - \
		&& tar -xzf p.tgz contract opa VERSION \
		&& test "$$(cat VERSION)" = "$(BALEIA_PLUGIN_VERSION)+trino$(TRINO_VERSION)" \
		&& rm p.tgz p.sha256
	@echo ">>> contract of plugin $$(cat internal/contract/testdata/VERSION) in internal/contract/testdata"

# ── Compose ───────────────────────────────────────────────────────────────────

# up: brings up the full stack; trino-plugin-init installs the plugin release.
up:
	BALEIA_PLUGIN_VERSION=$(BALEIA_PLUGIN_VERSION) TRINO_VERSION=$(TRINO_VERSION) docker compose up -d

# down: tears down the stack without destroying volumes (data persists).
down:
	docker compose down

# down-v: tears down the stack and removes named volumes + stopped containers +
# orphaned volumes. WARNING: destroys postgres, temporal, etc. data.
down-v:
	docker compose rm -fsv
	docker compose down -v
	docker container prune -f
	docker volume prune -f

logs:
	docker compose logs -f api worker

restart-trino:
	docker compose restart trino

# ── Store migrations (GORM, ADR 0020) ─────────────────────────────────────────
# The store schema is versioned Go migrations applied by the GORM runner; there
# is no generated migration or query tooling left to run.

store-migrate:
	go run ./cmd/migrate -cmd=store-up

store-migrate-down:
	go run ./cmd/migrate -cmd=store-down

store-migrate-status:
	go run ./cmd/migrate -cmd=store-status

# One-shot: re-seal legacy connection credentials (encrypted under JWT_SECRET)
# as v1 envelopes under BALEIA_ENCRYPTION_KEY. Idempotent. Needs DATABASE_URL.
migrate-credentials:
	JWT_SECRET=$(JWT_SECRET) BALEIA_ENCRYPTION_KEY=$(BALEIA_ENCRYPTION_KEY) go run ./cmd/migrate -cmd=credentials

# One-shot: seal legacy plaintext auth_providers.config_enc values (and re-seal
# previous-key envelopes) under BALEIA_ENCRYPTION_KEY. Idempotent.
migrate-oidc-providers:
	BALEIA_ENCRYPTION_KEY=$(BALEIA_ENCRYPTION_KEY) go run ./cmd/migrate -cmd=oidc-providers

# ── Seed ──────────────────────────────────────────────────────────────────────

# Inserts the tpch_test test row into trino_catalog_registry, used by the
# T1-T9 acceptance tests of the baleia-trino-catalog-store plugin. Idempotent.
seed-tpch:
	docker compose exec -T postgres psql -U baleia -d baleia < db/seed/tpch_test.sql

# ── End-to-end (#106) ─────────────────────────────────────────────────────────
# The dev Trino's CA (#647), for the seed's HTTPS login.
E2E_TRINO_CA ?= $(or $(TMPDIR),/tmp)/baleia-e2e-trino-ca.pem
# The BI gateway JDBC e2e (ADR 0017): the reference Trino-protocol client.
BI_E2E_JDBC_VERSION ?= 484
BI_E2E_JDBC_JAR ?= $(or $(TMPDIR),/tmp)/trino-jdbc-$(BI_E2E_JDBC_VERSION).jar
BI_E2E_KEY_FILE ?= $(or $(TMPDIR),/tmp)/baleia-e2e-bi-key.secret
# The member's and the viewer's BI keys, for the data policy checks (#1145).
BI_E2E_MEMBER_KEY_FILE ?= $(or $(TMPDIR),/tmp)/baleia-e2e-bi-member-key.secret
BI_E2E_VIEWER_KEY_FILE ?= $(or $(TMPDIR),/tmp)/baleia-e2e-bi-viewer-key.secret
BI_E2E_URL ?= https://localhost:8444
BI_E2E_TLS_PROXY ?= $(or $(TMPDIR),/tmp)/baleia-bi-e2e-tlsproxy
# Runs against the minikube dev cluster (not compose). Port-forwards the API,
# Postgres (for the seed) and Trino (for the run smoke).
e2e:
	$(MAKE) k8s-up
	kubectl -n $(K8S_NS) delete job src-redpanda-seed --ignore-not-found
	$(MAKE) k8s-source NAME=redpanda
	kubectl -n $(K8S_NS) wait --for=condition=complete job/src-redpanda-seed --timeout=10m
	$(MAKE) e2e-seed
	$(MAKE) e2e-bi
	cd web && E2E_BASE_URL=http://localhost:8080 npx playwright test
	$(MAKE) e2e-opa-down

# Forwards the cluster's ports and seeds it with cmd/e2e-seed (accounts, the
# e2e_tpch target, a BI key, semantic content, and the data policies on
# e2e_governed with the member's and the viewer's BI keys). `e2e` and the
# OpenMetadata nightly call it after k8s-up.
e2e-seed:
	$(MAKE) e2e-forward
	@echo "waiting for the API on :8080…"
	@until curl -fsS http://localhost:8080/readyz >/dev/null 2>&1; do sleep 1; done
	@kubectl -n $(K8S_NS) wait --for=condition=ready pod -l app=postgres --timeout=120s
	@sleep 2
	@kubectl -n $(K8S_NS) get secret baleia-trino-tls -o jsonpath='{.data.ca\.crt}' | base64 -d > $(E2E_TRINO_CA)
	@grep -q 'BEGIN CERTIFICATE' $(E2E_TRINO_CA) || { echo "e2e: could not read ca.crt from secret baleia-trino-tls" >&2; exit 1; }
	@pw="$$(kubectl -n $(K8S_NS) get secret baleia-secret -o jsonpath='{.data.BALEIA_TRINO_PASSWORD}' | base64 -d)"; \
	if [ -z "$$pw" ]; then echo "e2e: could not read BALEIA_TRINO_PASSWORD from secret baleia-secret" >&2; exit 1; fi; \
	DATABASE_URL="postgresql://baleia:baleia@localhost:5433/baleia?sslmode=disable" \
		E2E_TRINO_URL=https://localhost:8081 \
		E2E_TRINO_CA_FILE=$(E2E_TRINO_CA) \
		E2E_TRINO_PASSWORD="$$pw" \
		E2E_BI_KEY_FILE=$(BI_E2E_KEY_FILE) \
		E2E_POLARIS_URL=http://localhost:18181 \
		E2E_BI_MEMBER_KEY_FILE=$(BI_E2E_MEMBER_KEY_FILE) \
		E2E_BI_VIEWER_KEY_FILE=$(BI_E2E_VIEWER_KEY_FILE) \
		go run -tags e2e ./cmd/e2e-seed

e2e-forward:
	kubectl -n $(K8S_NS) port-forward svc/baleia-api 8080:8080 &
	kubectl -n $(K8S_NS) port-forward svc/postgres 5433:5432 &
	kubectl -n $(K8S_NS) port-forward svc/baleia-trino 8081:8443 &
	kubectl -n $(K8S_NS) port-forward svc/baleia-bi-gateway 8443:8443 &
	kubectl -n $(K8S_NS) port-forward svc/polaris 18181:8181 &

# Drives the Trino protocol through the gateway with the Trino JDBC driver:
# Basic auth, a query, multi-page follows, every replica validating a nextUri,
# cancellation, a scope-denied catalog, read-only enforcement, inline pages
# despite the spooling header, and key revocation. cmd/e2e-seed (called by e2e)
# wrote the BI key secret.
e2e-bi:
	@command -v java >/dev/null || { echo "e2e-bi: java (17+) is required" >&2; exit 1; }
	@test -f $(BI_E2E_JDBC_JAR) || curl -fsSL -o $(BI_E2E_JDBC_JAR) \
		https://repo1.maven.org/maven2/io/trino/trino-jdbc/$(BI_E2E_JDBC_VERSION)/trino-jdbc-$(BI_E2E_JDBC_VERSION).jar
	@go build -o $(BI_E2E_TLS_PROXY) ./scripts/bi-e2e
	@BI_E2E_TLS_ADDR=127.0.0.1:8444 BI_E2E_TLS_TARGET=127.0.0.1:8443 \
		$(BI_E2E_TLS_PROXY) > /tmp/baleia-bi-e2e-tls.log 2>&1 & \
	proxy=$$!; \
	pids=""; \
	trap 'kill $$proxy $$pids 2>/dev/null' EXIT; \
	api_pods="$$(kubectl -n $(K8S_NS) get pods -l app.kubernetes.io/component=api -o jsonpath='{.items[*].metadata.name}')"; \
	pods=""; port=8540; \
	for pod in $$api_pods; do \
		port=$$((port+1)); \
		kubectl -n $(K8S_NS) port-forward pod/$$pod $$port:8443 >/dev/null 2>&1 & \
		pids="$$pids $$!"; \
		for _ in $$(seq 1 50); do curl -s --max-time 2 -o /dev/null http://127.0.0.1:$$port/v1/info && break; sleep 0.2; done; \
		curl -sS -o /dev/null http://127.0.0.1:$$port/v1/info || { echo "e2e-bi: pod $$pod is not reachable on port $$port" >&2; exit 1; }; \
		pods="$$pods,http://127.0.0.1:$$port"; \
	done; \
	for _ in $$(seq 1 50); do curl -s --max-time 2 -k -o /dev/null $(BI_E2E_URL)/v1/info && break; sleep 0.2; done; \
	curl -sSk -o /dev/null $(BI_E2E_URL)/v1/info || { echo "e2e-bi: the gateway is not reachable at $(BI_E2E_URL)" >&2; exit 1; }; \
	BI_E2E_URL=$(BI_E2E_URL) BI_E2E_USER=admin@e2e.test \
		BI_E2E_KEY_FILE=$(BI_E2E_KEY_FILE) BI_E2E_CATALOG=e2e_tpch BI_E2E_SCHEMA=tiny \
		BI_E2E_MEMBER_KEY_FILE=$(BI_E2E_MEMBER_KEY_FILE) BI_E2E_VIEWER_KEY_FILE=$(BI_E2E_VIEWER_KEY_FILE) \
		BI_E2E_PODS="$${pods#,}" \
		java -cp $(BI_E2E_JDBC_JAR) scripts/bi-e2e/BiGatewayE2E.java

# Data policies fail closed (ADR 0028, #1145): with the coordinator's OPA
# stopped, every statement fails, the trusted admin's too, and the policies
# hold again once it resumes. It pauses OPA, so `e2e` runs it last.
e2e-opa-down:
	scripts/data-policies-e2e/opa-down.sh

# Runs the pinned OpenMetadata Trino connector against the already seeded BI
# gateway. The target is separate from e2e because OpenMetadata starts a
# multi-container quickstart and is intentionally opt-in for local/nightly
# validation.
# Every supported OpenMetadata release, one after the other (#1135).
OPENMETADATA_VERSIONS ?= 2.0.9 2.1.0

e2e-openmetadata:
	@test -r $(BI_E2E_KEY_FILE) || { echo "e2e-openmetadata: run the e2e seed first; missing $(BI_E2E_KEY_FILE)" >&2; exit 1; }
	@for version in $(OPENMETADATA_VERSIONS); do \
		echo "e2e-openmetadata: OpenMetadata $$version"; \
		BI_E2E_KEY_FILE=$(BI_E2E_KEY_FILE) OPENMETADATA_VERSION=$$version scripts/openmetadata-e2e/run.sh || exit 1; \
	done

# Opt-in: Baleia against a real SQE, in its own namespace (scripts/sqe-e2e).
e2e-sqe:
	K8S_PROFILE=$(K8S_PROFILE) scripts/sqe-e2e/run.sh

e2e-sqe-down:
	K8S_PROFILE=$(K8S_PROFILE) scripts/sqe-e2e/down.sh

e2e-down:
	K8S_PURGE=1 $(MAKE) k8s-down

# ── Code Generation ───────────────────────────────────────────────────────────

# Pin the generators so a different local binary cannot rewrite the checked-in
# code and break the build (#208).
OAPI_CODEGEN_VERSION ?= v2.4.1

generate:
	go run github.com/oapi-codegen/oapi-codegen/v2/cmd/oapi-codegen@$(OAPI_CODEGEN_VERSION) --config=config/oapi-models.yaml api/swagger.yaml
	go run github.com/oapi-codegen/oapi-codegen/v2/cmd/oapi-codegen@$(OAPI_CODEGEN_VERSION) --config=config/oapi-server.yaml api/swagger.yaml

# ── Build ─────────────────────────────────────────────────────────────────────

# Lint and vulnerability scan (#369). The pins match CI. `lint` reports only
# what is new since the merge base with origin/main (existing findings are a
# baseline); `lint-all` reports everything.
GOLANGCI_LINT_VERSION ?= v2.15.0
GOVULNCHECK_VERSION ?= v1.9.0
DEADCODE_VERSION ?= v0.38.0
GOLANGCI_LINT = go run github.com/golangci/golangci-lint/v2/cmd/golangci-lint@$(GOLANGCI_LINT_VERSION)

# The module's Go packages. Not ./...: that walks every directory, including a
# local tmp/ (e.g. a root-owned Postgres data dir) it cannot read (#637).
GO_PACKAGES ?= ./cmd/... ./internal/... ./tests/...

lint:
	$(GOLANGCI_LINT) run --new-from-merge-base=origin/main $(GO_PACKAGES)

lint-all:
	$(GOLANGCI_LINT) run $(GO_PACKAGES)

vuln:
	go run golang.org/x/vuln/cmd/govulncheck@$(GOVULNCHECK_VERSION) $(GO_PACKAGES)

# Functions nothing reaches: not a binary, a test, nor a build-tagged suite.
# golangci-lint's unused skips exported names and counts any use from a test of
# the same package; this catches a helper whose last caller was removed.
# deadcode exits 0 on findings, so any output fails the target.
DEADCODE_TAGS ?= contract e2e integration sqee2e
deadcode:
	@out="$$(go run golang.org/x/tools/cmd/deadcode@$(DEADCODE_VERSION) -test -tags '$(DEADCODE_TAGS)' $(GO_PACKAGES))" || exit 1; \
	if [ -n "$$out" ]; then echo "$$out"; echo "unreachable functions: remove them or call them" >&2; exit 1; fi

# Focused authorization regression gate: the authorization plane and the BI-key
# checks. The direct-request tests live in internal/api, whose full package runs
# in the Test job; pulling that 18-minute package in here added no coverage, only
# latency.
test-authz:
	go test -race -shuffle=on -count=1 -timeout 30m ./internal/authz ./internal/identity/bikeys

build:
	go build -o bin/api ./cmd/api
	go build -o bin/worker ./cmd/worker

build-web:
	cd web && npm run build

build-all: build-web build

# ── Kubernetes (minikube) ─────────────────────────────────────────────────────

K8S_PROFILE ?= baleia
K8S_NS      ?= baleia-dev
# CI overrides these to fit the runner; the default fits a workstation.
K8S_CPUS    ?= 6
K8S_MEMORY  ?= 12g
K8S_DRIVER  ?=
K8S_DRIVER_FLAG = $(if $(K8S_DRIVER),--driver=$(K8S_DRIVER),)
K8S_PLUGIN_IMAGE      ?= baleia-plugins
K8S_PLUGIN_VERSION    ?= $(BALEIA_PLUGIN_VERSION)
# The bundle image is tagged with the plugin release it carries (the plugin repo
# owns that version), so it matches trino.plugin.image in deploy/dev/values-dev.yaml.
K8S_PLUGIN_TAG        ?= $(K8S_PLUGIN_VERSION)

# Bundle the RELEASED catalog-store plugin (deploy/dev/plugins.Dockerfile
# downloads the GitHub-release tarball and verifies its sha256) into a sidecar
# image for the Trino initContainer. Builds on the host docker and loads into
# minikube (the node's overlay is small and GitHub may be blocked there).
k8s-plugin-bundle:
	docker build --build-arg K8S_PLUGIN_VERSION=$(K8S_PLUGIN_VERSION) \
		-t $(K8S_PLUGIN_IMAGE):$(K8S_PLUGIN_TAG) -f deploy/dev/plugins.Dockerfile .
	minikube -p $(K8S_PROFILE) image load $(K8S_PLUGIN_IMAGE):$(K8S_PLUGIN_TAG)

# The dev cluster runs with data policies on (ADR 0028). Their bundle signing
# key pair is made once per workstation and never committed. K8S_HELM_ARGS
# passes extra flags to the chart.
K8S_DATA_POLICY_KEY ?= $(or $(TMPDIR),/tmp)/baleia-dev-data-policy.pem
K8S_HELM_ARGS       ?=

k8s-data-policy-key:
	@test -s $(K8S_DATA_POLICY_KEY) || openssl genrsa -out $(K8S_DATA_POLICY_KEY) 2048
	@openssl rsa -in $(K8S_DATA_POLICY_KEY) -pubout -out $(K8S_DATA_POLICY_KEY).pub 2>/dev/null

# Set to any value when k8s-start already ran and baleia:dev already exists on the
# host Docker: k8s-up then neither starts the cluster again (45 s) nor builds the
# image on the node, and loads that one. CI does both at the same time.
K8S_PREPARED ?=

K8S_BUILD_IMAGE = eval "$$(minikube -p $(K8S_PROFILE) docker-env --shell bash)" && docker build --network=host -t baleia:dev .
# `minikube image load` can exit 0 without loading anything. The node's old image
# goes first, so the last inspect passes only on the one just loaded.
K8S_LOAD_IMAGE = docker image inspect --format '{{.Id}}' baleia:dev && \
	minikube -p $(K8S_PROFILE) ssh "docker image rm -f baleia:dev" && \
	minikube -p $(K8S_PROFILE) image load baleia:dev && \
	minikube -p $(K8S_PROFILE) ssh "docker image inspect --format '{{.Id}}' baleia:dev"

# Its own target so CI can start the cluster while it builds the image. The
# dependency stack comes with it, so its images are pulled during that build.
k8s-start:
	minikube start -p $(K8S_PROFILE) $(K8S_DRIVER_FLAG) --container-runtime=docker --cpus=$(K8S_CPUS) --memory=$(K8S_MEMORY)
	kubectl apply -k deploy/dev

# Start minikube, deploy the dependency stack, build baleia:dev into the node,
# then install the chart. The build runs on the node's Docker daemon with the
# node's network: the node's Docker bridge has no IPv6, and apk hangs on the
# Alpine CDN's IPv6 addresses there. It goes through docker-env rather than
# `minikube image build --build-opt=network=host`, which minikube 1.39 passes
# on as a flag its builder rejects. docker-env needs the Docker runtime, which
# minikube start asks for explicitly.
k8s-up: $(if $(K8S_PREPARED),,k8s-start)
	$(if $(K8S_PREPARED),$(K8S_LOAD_IMAGE),$(K8S_BUILD_IMAGE))
	$(MAKE) k8s-plugin-bundle
	$(MAKE) k8s-data-policy-key
	helm upgrade --install baleia deploy/helm/baleia -n $(K8S_NS) \
		-f deploy/dev/values-dev.yaml \
		--set-string config.BALEIA_PLUGIN_VERSION=$(K8S_PLUGIN_VERSION) \
		--set trino.plugin.image=$(K8S_PLUGIN_IMAGE):$(K8S_PLUGIN_TAG) \
		--set trino.plugin.version=$(K8S_PLUGIN_VERSION) \
		--set-file secrets.values.BALEIA_DATA_POLICY_SIGNING_KEY=$(K8S_DATA_POLICY_KEY) \
		--set-file trino.dataPolicies.publicKey=$(K8S_DATA_POLICY_KEY).pub \
		$(K8S_HELM_ARGS) \
		--wait --timeout 10m
	# The image tag is mutable ("dev") and the chart has no checksum
	# annotation, so the upgrade leaves the pod spec unchanged and the API
	# and the worker keep running the previous image. Restart them so a
	# rebuilt image is actually deployed. A first install (revision 1) has
	# just created the pods from it.
	if ! helm status baleia -n $(K8S_NS) | grep -qx 'REVISION: 1'; then \
		kubectl -n $(K8S_NS) rollout restart deploy/baleia-api deploy/baleia-worker; \
	fi
	kubectl -n $(K8S_NS) rollout status deploy/baleia-api --timeout=5m
	kubectl -n $(K8S_NS) rollout status deploy/baleia-worker --timeout=5m
	@echo ">>> api:   kubectl -n $(K8S_NS) port-forward svc/baleia-api 8080:8080"
	@echo ">>> usage: make k8s-forward && scripts/smoke.sh"

# Rebuild the API and worker image inside minikube and replace their pods: the
# backend edit loop. Run k8s-forward again afterwards, since a port-forward
# ends with the pod it was attached to.
k8s-reload:
	$(K8S_BUILD_IMAGE)
	kubectl -n $(K8S_NS) rollout restart deploy/baleia-api deploy/baleia-worker
	kubectl -n $(K8S_NS) rollout status deploy/baleia-api --timeout=5m
	kubectl -n $(K8S_NS) rollout status deploy/baleia-worker --timeout=5m

# Port-forward the UIs for local debugging.
k8s-forward:
	kubectl -n $(K8S_NS) port-forward svc/baleia-api 8080:8080 &
	kubectl -n $(K8S_NS) port-forward svc/polaris-console 4000:80 &
	kubectl -n $(K8S_NS) port-forward svc/mailpit 8025:8025 &

k8s-logs:
	kubectl -n $(K8S_NS) logs -f -l app.kubernetes.io/name=baleia --all-containers

k8s-seed-tpch:
	kubectl -n $(K8S_NS) exec -i statefulset/postgres -- psql -U baleia -d baleia < db/seed/tpch_test.sql

# Start one source (deploy/dev/sources/<NAME>.yaml) for provider, dialect and
# directory tests; k8s-source-down removes it. `NAME=ldap` also (re)creates
# the seed ConfigMap from deploy/dev/ldap/50-baleia.ldif.
k8s-source:
	@if [ "$(NAME)" = "ldap" ]; then \
		kubectl -n $(K8S_NS) create configmap baleia-ldap-seed \
			--from-file=50-baleia.ldif=deploy/dev/ldap/50-baleia.ldif \
			--dry-run=client -o yaml | kubectl apply -f -; \
	fi
	kubectl apply -f deploy/dev/sources/$(NAME).yaml
	kubectl -n $(K8S_NS) rollout status deployment/src-$(NAME) --timeout=15m

k8s-source-down:
	kubectl delete -f deploy/dev/sources/$(NAME).yaml

# Port-forward the LDAP source so the integration test (and a manual browser
# login) can reach it at ldap://localhost:1389. The local ports are above 1024
# because a non-root kubectl cannot bind 389/636 locally.
k8s-ldap-forward:
	kubectl -n $(K8S_NS) port-forward svc/src-ldap 1389:389 1636:636 &

k8s-down:
	helm -n $(K8S_NS) uninstall baleia || true
	kubectl delete -k deploy/dev || true
	if [ -n "$${K8S_PURGE:-}" ]; then \
		minikube -p $(K8S_PROFILE) delete; \
	fi
