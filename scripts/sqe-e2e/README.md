# Baleia against a real SQE

This opt-in suite runs Baleia with [SQE](https://github.com/schubergphilis/sqe)
0.59.1 on minikube (#1453, [ADR 0032](../../docs/adr/0032-sqe-experimental-engine.md)).
Everything lives in the `baleia-sqe-e2e` namespace, so the dev stack is not
touched: Postgres, Temporal, RustFS, Keycloak, Polaris 1.9.0 with OIDC, one SQE
coordinator and the Baleia chart (`deploy/sqe-e2e`). All its secrets are
throwaway values; the CA, the certificates and the scope key are made at run
time and kept in Secrets of that namespace.

```sh
make e2e-sqe        # build the images, install, run every setup
make e2e-sqe-down   # remove the stack; the namespace and images stay
```

It needs `docker`, `go`, `helm`, `kubectl`, `minikube` and `openssl`, and the
`baleia` profile running (`K8S_PROFILE` selects another). `make k8s-up` is not
required. The forwarded ports 18080, 18443 and 19090 must be free.

A run that fails during `helm upgrade` leaves a failed release, whose next
upgrade may keep settings of the failed one: run `make e2e-sqe-down` first.

## What it checks

The suite (`tests/sqe`, build tag `sqee2e`) uses only Baleia's HTTP and
WebSocket API, except for SQE's own metrics. Users sign in through Keycloak
with the authorization code flow. The same database goes through four setups,
one `helm upgrade` each (`SQE_E2E_SETUPS` picks some):

| Setup | Checks |
|---|---|
| `sqe` | SQE is registered and ready; a schema and a table are created through it; the table is browsed, read and a long query is cancelled. Then the security rules below. |
| `both` | The same without the security rules, then Trino reads the same rows of the same Polaris catalog, and a published row filter takes the catalog off SQE but not off Trino. |
| `union` | SQE runs with `[session.catalog_scope] mode = "union"`: Baleia reports it `blocked` and refuses every run. `run.sh` puts `binding` back. |
| `trino` | SQE is off: it is not offered and cannot be registered; Trino reads the rows. |

`trino` reads the table that an earlier setup wrote, so run it after one.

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

## Limitations

- A cancelled query is checked on SQE's side: it counts it as cancelled and
  has no active query. SQE goes on using CPU for it (ADR 0032), so `run.sh`
  restarts SQE after each setup.
- SQE 0.59.1 may stop answering everything, its health and metrics too, while
  it computes a heavy join, and it stays so after the client cancels, until it
  is restarted. A cross join of three copies of `e2e.numbers` (10000 rows) did it
  in 5 of 32 runs. The cancel check computes over `generate_series` instead (0
  of 12).
- A cancel reaches SQE with the worker's next heartbeat, about 5 seconds after
  the editor shows it. The suite fails above 15.
- One SQE coordinator: workers are #1455. No workflow runs this suite yet
  (#1455).
- Baleia refuses the file functions before SQE sees them, as it cannot tell what
  they read, so SQE's own refusal (`[storage.tvf]`) is not exercised.
- Publishing a data policy needs an engine that enforces them, so `sqe`, which
  has no Trino, cannot publish one: `both` does. It runs no OPA, so what Trino
  filters is not checked.
- The hops inside the namespace that reach Keycloak, Polaris and the scope keys
  are plain HTTP. Baleia reaches Keycloak and SQE over TLS.
