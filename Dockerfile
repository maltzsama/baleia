# web and go run on the build platform: the web build is static and Go
# cross-compiles, so a multi-arch build emulates only the final stage (#516).
FROM --platform=$BUILDPLATFORM node:22-alpine AS web
WORKDIR /web

RUN apk add --no-cache python3 make g++

# The network here answers in ~0.3 s per TCP connection, but Node's happy
# eyeballs gives each address only 250 ms (net.autoSelectFamily), so every
# connection to the npm registry aborts with ETIMEDOUT and `npm ci` dies with
# "Exit handler never called!". Give each address long enough to connect while
# keeping the fallback to the next one.
ENV NODE_OPTIONS=--network-family-autoselection-attempt-timeout=2000

COPY web/package.json web/package-lock.json* ./

RUN npm ci

COPY web/ ./
# The login page shows the release version from this manifest (#513).
COPY .release-please-manifest.json /
RUN npm run build

FROM --platform=$BUILDPLATFORM golang:1.26-alpine AS go
WORKDIR /app
COPY go.mod go.sum ./
RUN go mod download
COPY . ./
ARG VERSION=dev
ARG COMMIT=dev
ARG TARGETOS
ARG TARGETARCH
ENV GOOS=$TARGETOS GOARCH=$TARGETARCH
# The compiler cache is a BuildKit cache mount: `COPY . ./` above invalidates
# the build layer on any source change, so as a layer it would be recompiled
# from scratch every run. The Image job persists this mount across runs with
# buildkit-cache-dance (the gha layer cache does not carry cache mounts), so
# only the packages a change touches recompile (#516 keeps it keyed per GOARCH).
RUN --mount=type=cache,target=/root/.cache/go-build \
    CGO_ENABLED=0 go build -ldflags "-X github.com/maltzsama/baleia/internal/version.Version=${VERSION} -X github.com/maltzsama/baleia/internal/version.Commit=${COMMIT}" -o /api ./cmd/api
RUN --mount=type=cache,target=/root/.cache/go-build \
    CGO_ENABLED=0 go build -ldflags "-X github.com/maltzsama/baleia/internal/version.Version=${VERSION} -X github.com/maltzsama/baleia/internal/version.Commit=${COMMIT}" -o /worker ./cmd/worker
RUN --mount=type=cache,target=/root/.cache/go-build \
    CGO_ENABLED=0 go build -o /migrate ./cmd/migrate
RUN --mount=type=cache,target=/root/.cache/go-build \
    CGO_ENABLED=0 go build -o /opa-validator ./cmd/opa-validator

FROM alpine:3.20
RUN apk --no-cache add ca-certificates && adduser -D -u 10001 baleia
WORKDIR /
COPY --from=go /api /api
COPY --from=go /worker /worker
COPY --from=go /migrate /migrate
COPY --from=go /opa-validator /opa-validator
COPY --from=web /web/build /web/build
COPY api/ /api-spec/
# Apache 2.0, section 4(a): recipients of the image get a copy of the license.
COPY LICENSE /usr/share/licenses/baleia/LICENSE
USER 10001
