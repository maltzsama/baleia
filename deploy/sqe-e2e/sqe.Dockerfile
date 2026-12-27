# SQE from its official release archive, pinned by checksum.
FROM ubuntu:24.04
ARG SQE_VERSION=0.59.1
ARG SQE_SHA256=50868736bf0590ee258324e4e427d2137decae7891dd34456bb9cb417ce7a5da
RUN apt-get update && apt-get install -y --no-install-recommends ca-certificates curl \
 && name="sqe-${SQE_VERSION}-x86_64-unknown-linux-gnu" \
 && curl -fsSL --retry 3 -o /tmp/sqe.tar.gz \
      "https://github.com/schubergphilis/sqe/releases/download/v${SQE_VERSION}/${name}.tar.gz" \
 && echo "${SQE_SHA256}  /tmp/sqe.tar.gz" | sha256sum -c - \
 && tar -xzf /tmp/sqe.tar.gz -C /usr/local/bin --strip-components=1 "${name}/sqe-server" "${name}/sqe-cli" \
 && rm -rf /tmp/sqe.tar.gz /var/lib/apt/lists/*
USER 65532
ENTRYPOINT ["/usr/local/bin/sqe-server"]
