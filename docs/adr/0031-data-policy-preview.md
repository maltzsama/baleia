# 0031. Data policy preview

- Status: Accepted. Builds on [0028](0028-data-policies-opa-trino.md).
- Date: 2026-12-04
- Issues: #1264

## Context

"By subject" shows the expressions that apply to a person, but it cannot say whether they produce
the expected result, and it mixes draft and published rules. An author may find a mistake only
after publishing.

Facts the design must respect:

- Managing a catalog's policies (the owner of its connection, or a global admin) is not permission
  to read the protected data. A manager may be refused the very rows a filter protects.
- The engine decides with OPA (`deploy/opa/baleia/core`); Baleia never rewrites SQL
  ([0028](0028-data-policies-opa-trino.md)). A preview that disagrees with the Rego is worse than
  none.
- The identity-provider groups of a person are read when they sign in and kept for their latest
  session. They are not a directory Baleia can query, and a manager has no business reading another
  person's group membership.

## Decision

**A preview is metadata-only.** `POST /catalogs/{id}/data-policies/preview` evaluates a catalog's
policies for one subject and returns, per table, the row filter the engine would receive, which row
policies contribute, and the winning mask of each column with the masks it hides. It reads no data,
opens no engine connection and runs no statement, as the subject or as anyone. A data preview (real
rows, counts or masked values) is **not provided**: showing it faithfully would mean running a query
as someone else, or as a service identity that sees unmasked values, and both break the rule above.
Nothing in this decision needs one.

**Permissions.** The caller must be able to administer the catalog (`dataPolicyCatalog`: the owner of
its connection or a global admin), the same check as reading its draft changes. The response holds
only what that caller can already read from the policies and revisions: names, subjects and
compiled expressions. It carries no row count, no value, and nothing from the data catalog.

**Identity.** The subject is one reference: a user, team, group, service account or everyone, with
no exceptions. For a user or a service account (enforcement gives both teams), the teams they belong to are read
from Baleia, limited to those the caller may read; for a team or a group the subject is a
member of it. Identity-provider groups are never read for a person. The response says
`missing: ["groups"]` and lists the groups the policies name (`referenced_groups`); the caller may
assume any of them (`assumed_groups`, up to 50) and the result is then "if they are in these
groups". Nothing is assumed by default.

**Draft and published are separate.** The result has a `draft` side (what publishing now would make
of the catalog's enabled, valid policies) and a `published` side (the revision in force, or null).
Enabled policies a publish would leave out because they are not valid are listed in
`draft.excluded`, so an expression the language refuses (a subquery, a function outside the
allowlist) shows as left out and is never evaluated.

**Faithfulness.** `datapolicy.PreviewCatalog` mirrors `core.rego` (permissive filters OR-ed and
restrictive ones AND-ed into one expression, default deny, highest-priority mask, "everyone except").
Several masks tied at the highest priority, which Rego cannot decide and a publish refuses, are shown
as a conflict, not resolved.
`deploy/opa/baleia/testdata/conformance/data.json` holds the cases; `core_test.rego` runs them
against the real policy and `TestPreviewCatalog_MatchesTheEnforcingRego` runs them against the Go
code. A change to either side that breaks a case fails CI.

**Audit.** Every preview is recorded as `data_policy.preview` on the catalog, with the subject
(`user:<id>`, `team:<id>`, `group:<name>`, `service_account:<id>`, `everyone`) and the assumed groups;
a caller refused by authorization is recorded as denied, and an invalid request, a feature that is off or
an internal failure as failed, like the other policy operations. It records who looked at what a person is subject to, not what was
returned.

**Limits.** One subject per request, at most 50 assumed groups, tables of one catalog. The published
side shows the rules of the revision in force; it does not say whether the engine has activated it
(that is the engine status) or whether its lease has expired.

## Consequences

- A manager can check a draft before publishing without any data access, and see exactly what
  changes against what is in force.
- The web "By subject" screen reads the preview instead of re-deriving effects in the browser, so the
  screen and the engine cannot drift.
- Whoever previews does not learn team memberships the team routes would hide: only the teams the
  caller may read take part, and `missing` says `teams` when some were left out. A team-based rule
  for a person whose team the caller cannot read therefore shows as not applying, with that warning.
- Group-based rules cannot be settled for a person without their groups; the preview shows the
  uncertainty instead of guessing.

## Current compliance

Implemented by #1264.

## Alternatives considered

- **Run the policy on the engine as the subject.** Rejected: it is impersonation, and it needs a
  session Baleia does not hold.
- **Run it with a service identity and apply the masks in Baleia.** Rejected: Baleia never rewrites
  or post-processes engine results ([0028](0028-data-policies-opa-trino.md)), and the service
  identity sees unmasked values.
- **Read the groups of a person's latest sign-in.** Rejected: it discloses membership to a manager
  who has no need of it, and it can be stale; assuming groups states the question explicitly.
- **Keep computing effects in the browser.** Rejected: two implementations of the Rego semantics,
  and the browser cannot resolve teams without extra permissions.
