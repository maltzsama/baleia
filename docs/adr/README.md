# Architecture decision records

The ADRs in this directory are the current architectural truth for Baleia. CR documents remain the
change history; when an ADR and a CR disagree, the ADR wins.

Format: [MADR](https://adr.github.io/madr/), one decision per file, numbered in order. Start from
[`template.md`](template.md).

## Index

| ADR | Title | Status |
|---|---|---|
| [0001](0001-control-plane-only.md) | Baleia is a control plane, never a data plane | Accepted; BI clause amended by 0017 |
| [0002](0002-connections-engines-catalogs-bindings.md) | Connections, engines, catalogs and bindings | Accepted; access modes amended by 0021, direct-engine registration amended by 0029 |
| [0003](0003-trino-binding.md) | How a catalog reaches Trino (the Trino binder) | Accepted |
| [0004](0004-plugin-distribution.md) | Catalog-store plugin distribution | Accepted |
| [0005](0005-trino-security-model.md) | Trino security model | Accepted; Polaris identity superseded by 0015, scope added by 0018 |
| [0006](0006-multi-engine-scope.md) | Multi-engine scope | Accepted |
| [0007](0007-dispatch-and-wiring.md) | Adapters are constructed only at the wiring sites | Accepted |
| [0008](0008-error-and-secret-boundaries.md) | Error and secret boundaries | Accepted |
| [0009](0009-recurring-jobs.md) | Recurring jobs run on Temporal Schedules | Accepted |
| [0010](0010-dev-environments.md) | Development environments | Proposed |
| [0011](0011-direct-connections-security.md) | Security of direct connections to user-supplied hosts | Accepted; identity modes superseded by 0015 |
| [0012](0012-semantic-layer-roadmap.md) | Semantic layer roadmap (no dbt) | Accepted |
| [0013](0013-content-model.md) | Saved content model | Accepted |
| [0014](0014-workload-management.md) | Workload management: per-engine admission queues | Accepted |
| [0015](0015-per-user-catalog-identity.md) | Per-user identity to the catalog manager | Accepted |
| [0016](0016-access-layers-and-workspace-roles.md) | Three access layers and workspace roles | Accepted; layer 1 / grant flow superseded by 0018 |
| [0017](0017-bi-gateway.md) | BI tools reach the engines only through Baleia (the BI gateway) | Accepted; amends 0001; extended by 0030 |
| [0018](0018-workspace-catalog-scope.md) | Workspace-scoped catalog access | Accepted (implemented by #700 to #704); supersedes 0016 layer 1, extends 0005 |
| [0019](0019-sqlingo-editor-sql-intelligence.md) | sqlingo is the editor's SQL intelligence; the server keeps its own parser | Accepted |
| [0020](0020-gorm-store.md) | GORM is the store ORM; no handwritten SQL survives in the data layer | Accepted; amended by 0024 (partitioning behind a PartitionManager seam) and 0038 (test databases clone the migrated schema) |
| [0021](0021-unified-connection-model.md) | Unified connection model and Trino catalog support | Accepted, with open items (the `system` registration, Delta Lake and Hudi schemas); amends 0002; amended by 0029 (access-mode vocabulary) |
| [0022](0022-shared-realtime-backbone.md) | Redis is the shared real-time, cache and rate-limit backbone | Accepted |
| [0023](0023-portable-search-index.md) | Search reads a portable term index rebuilt per scope | Accepted |
| [0024](0024-cold-storage-and-retention.md) | Cold storage and retention for the audit trail and query history | Accepted; amends 0020 (table partitioning); interval, defaults and cadence amended by 0026 |
| [0025](0025-semantic-search.md) | Semantic search behind a vector store seam, embedded by Baleia | Proposed; extends 0023 |
| [0026](0026-daily-partitions-and-retention-cadence.md) | Daily partitions, configurable retention and a weekly drop cadence | Accepted; amends 0024 |
| [0027](0027-catalog-manager-rbac-administration.md) | Catalog-manager RBAC is administered through Baleia and owned by the manager | Proposed (amended by #994); 0035 proposes to limit it to the internal authorizer |
| [0028](0028-data-policies-opa-trino.md) | Row filters and column masks: authored in Baleia, decided by OPA, enforced by Trino | Accepted (spike #994; #1149 and #1152 settled); extends 0005; 0035 proposes to change its Polaris part |
| [0029](0029-connection-access-modes-determine-engine-and-catalog-lifecycle.md) | Connection access modes determine engine and catalog lifecycle | Accepted (implemented by #998); builds on 0002, 0006, 0021; amends 0002, 0021 |
| [0030](0030-semantic-catalog-through-the-bi-gateway.md) | External catalogs read the semantic catalog through the BI gateway | Accepted; extends 0017 |
| [0031](0031-data-policy-preview.md) | Data policy preview | Accepted; builds on 0028 |
| [0032](0032-sqe-experimental-engine.md) | SQE as an experimental federated engine | Accepted; builds on 0002, 0006, 0015, 0018 and 0028 |
| [0033](0033-external-data-policies-and-tags.md) | An external OPA in place of Baleia's, and column tags for data policies | Proposed; extends 0028 and 0032 |
| [0034](0034-custom-rego-data-policies.md) | Custom Rego for data policies | Superseded by 0039 |
| [0035](0035-polaris-enforces-object-access.md) | Polaris enforces object access through OPA, Trino enforces rows and columns | Proposed, pending a spike; would supersede parts of 0028, adjusts 0027, extends 0033 |
| [0036](0036-encrypted-query-results.md) | Encrypted query results | Accepted; builds on 0024 |
| [0037](0037-monthly-partitions-for-old-history.md) | Monthly partitions for old history where every partition is locked | Accepted; amends 0026 |
| [0038](0038-test-database-schema-cloning.md) | Test databases clone the migrated schema | Accepted; amends 0020 |
| [0039](0039-customer-rego-uses-the-engines-contract.md) | The customer's Rego uses the contract of the engine that asks | Accepted; supersedes 0034, extends 0033 |

## Owner decisions

The owner decisions referenced across the backlog and where each one is recorded:

| Decision | Summary | Recorded in |
|---|---|---|
| D1 (revised) | Baleia is multi-engine: federated engines and direct engines | [0006](0006-multi-engine-scope.md) |
| D2 | Compose stays as the quickstart; minikube/Helm for dev parity | [0010](0010-dev-environments.md) (Proposed) |
| D3 | Managed-only authority: adopted catalogs are reported, never mutated | [0003](0003-trino-binding.md) |
| D4 | Registry secrets: Phase A by default (env/file refs stored as references) | [0003](0003-trino-binding.md), #31 |
| D5 | Connection test topology: metadata, direct engine and `bind:<engine>` checks | [0011](0011-direct-connections-security.md), #12 |
| D6 | The workspace role matrix | [0016](0016-access-layers-and-workspace-roles.md) (supersedes #16) |
| D7 | Refresh token in an HttpOnly cookie; no tokens in URLs | #51, #55 |
| D8 | User SQL runs as a per-user Trino identity | [0005](0005-trino-security-model.md) |
| D9 | Semantic layer: simple metrics in v1, Lightdash-level in v2, no dbt | [0012](0012-semantic-layer-roadmap.md) |
| D10 | The four-concept model: connections, engines, catalogs, bindings | [0002](0002-connections-engines-catalogs-bindings.md) |
| D11 | v1 provider scope | [0002](0002-connections-engines-catalogs-bindings.md) |

## Superseding an ADR

Never edit the decision of an accepted ADR in place. To change it:

1. Add a new ADR with the next number and a `Supersedes: NNNN` line under its status.
2. Change the old ADR's status to `Superseded by NNNN` (the only edit an accepted ADR receives,
   besides its "Current compliance" section).
3. Update the index above.

Each ADR has a **Current compliance** section that says where the code does not follow the
decision yet and which issue fixes it. Update that section as those issues land.
