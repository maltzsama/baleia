# Baleia against a real SQE

This opt-in suite runs Baleia with [SQE](https://github.com/schubergphilis/sqe)
0.59.1 on minikube (#1453-#1455, [ADR 0032](../../docs/adr/0032-sqe-experimental-engine.md)).
Everything lives in the `baleia-sqe-e2e` namespace, so the dev stack is not
touched: Postgres, Temporal, RustFS, Keycloak, Polaris 1.9.0 with OIDC, one SQE
coordinator, its two workers and the Baleia chart (`deploy/sqe-e2e`). All its secrets are
throwaway values; the CA, the certificates and the scope key are made at run
time and kept in Secrets of that namespace.

A stack made by an older checkout has no certificate for the workers: run
`make e2e-sqe-down` first. The `sqe-e2e` workflow runs the suite every night.

```sh
make e2e-sqe        # build the images, install, run every setup
make e2e-sqe-down   # remove the stack; the namespace and images stay
```

It needs `docker`, `go`, `helm`, `kubectl`, `minikube`, `npx` and `openssl`,
`npm ci` and `npm run e2e:install` done once in `web/`, and the
`baleia` profile running (`K8S_PROFILE` selects another). `make k8s-up` is not
required. The forwarded ports 18080, 18443 and 19090 must be free.

A run that fails during `helm upgrade` leaves a failed release, whose next
upgrade may keep settings of the failed one: run `make e2e-sqe-down` first.

## What it checks

The suite (`tests/sqe`, build tag `sqee2e`) uses only Baleia's HTTP and
WebSocket API, except for SQE's own metrics. Users sign in through Keycloak
with the authorization code flow. The same database goes through five setups,
one `helm upgrade` each (`SQE_E2E_SETUPS` picks some):

| Setup     | Checks                                                                                                                                                                   |
| --------- | ------------------------------------------------------------------------------------------------------------------------------------------------------------------------ |
| `sqe`     | SQE is registered and ready; a schema and a table are created through it; the table is browsed, read and a long query is cancelled. Then the security rules below.       |
| `both`    | The same without the security rules, then Trino reads the same rows of the same Polaris catalog, and a published row filter takes the catalog off SQE but not off Trino. |
| `workers` | One coordinator and two workers, with Trino beside them: everything `sqe` and `both` check, and a worker lost in the middle of a query.                                  |
| `union`   | SQE runs with `[session.catalog_scope] mode = "union"`: Baleia reports it `blocked` and refuses every run. `run.sh` puts `binding` back.                                 |
| `trino`   | SQE is off: it is not offered and cannot be registered; Trino reads the rows.                                                                                            |

`trino` reads the table that an earlier setup wrote, so run it after one.

After the `sqe` and `both` setups, Playwright drives the web app (`web/e2e-sqe`)
as alice, signed in through Keycloak: a query, a script with `USE`, a refused
`BEGIN` and the Snapshots tab, and in `both` a tab that changes engine. It uses
the tables the suite left.

There are two users and two Polaris catalogs: alice writes `lake` and `vault`,
bob only reads `lake`. The security rules of ADR 0032:

- Polaris decides: bob reads `lake`, cannot write it, and gets nothing of
  `vault` from a workspace that has it.
- The workspace scope: in a workspace with `lake` only, alice cannot reach
  `vault` by any way of naming it, nor through a view of `lake` over it. In
  another workspace she can, until the grant is removed.
- Two tabs on a table of the same name in both catalogs each read their own, and
  `USE` moves only the run that says it.
- `read_parquet`, `read_csv`, `read_json` and a path in `FROM` are refused.

SQE holds no working storage key: `deploy/sqe-e2e/sqe.toml` gives it a wrong
one, so every file is written and read with the credentials Polaris vends for
the table.

## Workers

The coordinator and the workers talk over TLS, both ways with a certificate of
the stack's CA, and share a secret (`coordinator.worker_secret`,
`worker.worker_secret`), which `secrets.sh` makes. SQE 0.59.1 can also ask for
client certificates, but `coordinator.tls.ca_file` would ask Baleia for one too,
so the coordinator trusts the CA through `SSL_CERT_FILE` instead. The workers
run `sqe.toml` too, with no storage key that works, and get the credentials
Polaris vends (`distributed_credentials = "vended"`). They are a StatefulSet, so
that each has a name its certificate covers.

A scan stays on the coordinator when it has fewer files than there are workers
and is under 128MB. `sqe.toml` lowers `distribution_threshold` and
`distribution_file_threshold` to 0 and `target_task_size` to 1MB, and
`e2e.numbers` is written as two files. `e2e.marker`, of one file, stays on the
coordinator. `e2e.big` has 100 million rows, and each worker is limited to 200m
of CPU, so that a scan of it takes over ten seconds. Before anything else the
suite checks that SQE counts both workers, and then that each of them ran scan
tasks of `e2e.big`.

The lost worker: its pod is deleted while both workers run `e2e.big`, and SQE
must have seen a scan task fail, or the check did not hit the query. The query
must then end within 140s (the 30s + 10s of HTTP/2 keepalive, about 30s for one
worker to read the table, twice over), with every row read once or with an error
code. The next query runs on the one worker left, and then both come back.
Of 26 losses at other moments (0 to 9s into the query, or as it was planned),
none ended with a wrong result or hung. 20 either failed with `worker_lost` or
finished with every row (SQE retries a lost scan task on the other worker only
if it had sent no rows). The other 6 reached the worker that
the loss before had just restarted, and failed (see Limitations).

Cancel: the workers setup also cancels a scan of `e2e.big` that both workers are
running, and logs how many scan tasks they still finish: they stop, after 55 to
79 of the 124 of a full read.

## Memory

The biggest setup is `workers`. Its containers took 5.9GiB together at the peak
(Baleia's worker up to 3.2GiB, Trino 1.4GiB, Keycloak 0.6GiB, the three SQE
under 0.2GiB), and Kubernetes itself comes on top. The nightly runs every setup
in one job, on a 4 CPU, 16GB runner, with 12GB for minikube. A run of every
setup takes about 10 minutes with the images built.

## Limitations

- A cancelled query is checked on SQE's side: it counts it as cancelled and
  has no active query. SQE goes on using CPU for it (ADR 0032), so `run.sh`
  restarts SQE after each setup.
- SQE 0.59.1 may stop answering everything, its health and metrics too, while
  it computes a heavy join, and it stays so after the client cancels, until it
  is restarted. A cross join of three copies of `e2e.numbers` (10000 rows) did it
  in 5 of 32 runs, with and without workers. The cancel check computes over
  `generate_series` instead (0 of 12).
- A worker that restarts keeps its name, and SQE 0.59.1 may give it scan tasks
  before its first heartbeat, about 5s later. Such a query fails with
  `worker_lost`, like one that lost a worker (#1507).
- A cancel reaches SQE with the worker's next heartbeat, about 5 seconds after
  the editor shows it. The suite fails above 15.
- Baleia refuses the file functions before SQE sees them, as it cannot tell what
  they read, so SQE's own refusal (`[storage.tvf]`) is not exercised.
- Publishing a data policy needs an engine that enforces them, so `sqe`, which
  has no Trino, cannot publish one: `both` does. It runs no OPA, so what Trino
  filters is not checked.
- The hops inside the namespace that reach Keycloak, Polaris and the scope keys
  are plain HTTP. Baleia reaches Keycloak and SQE over TLS.
