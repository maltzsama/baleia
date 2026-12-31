# 0034. Custom Rego for data policies, hosted in Baleia, in the engine's contract

- Status: Accepted
- Date: 2026-12-31
- Issues: #1561, #1573 (spike)
- Extends: [0028](0028-data-policies-opa-trino.md), [0033](0033-external-data-policies-and-tags.md)
- Extended by: [0035](0035-polaris-enforces-object-access.md)

## Context

Some organizations want their data policies as code, written in Rego and reviewed in Git. Baleia already
runs an OPA beside the Trino it installs ([0028](0028-data-policies-opa-trino.md)) and already lets an
organization run its own OPA in place of Baleia's ([0033](0033-external-data-policies-and-tags.md)).
Two needs remain on the hosted side:

- **A catalog's policy written in Rego**, kept, tested and published in Baleia, so an organization can
  write rules the form of 0028 cannot express, without running its own OPA.
- **The same policy in the engine's own contract**, not in a format of Baleia's making.

The products that ask OPA already say what they send and what they expect:

- **Trino** documents the input of its OPA plugin and its answers: `allow`, the batch filter, `rowFilters`
  and `columnMask` with an `expression` in SQL
  ([Trino 484](https://trino.io/docs/484/security/opa-access-control.html)).
- **Polaris** documents the input of its OPA authorizer, which answers allow or deny
  ([Polaris 1.10](https://polaris.apache.org/releases/1.10.0/managing-security/external-pdp/opa/)).

Facts the design must respect:

- **Baleia applies no Rego.** Trino applies SQL; OPA decides. Baleia stores, checks and publishes the
  policy, and its OPA sidecar (0028) evaluates it.
- **Baleia is a control plane** ([0001](0001-control-plane-only.md)). A policy format is not its to invent.
- **Trino reads "undefined" as "no filter" and "no mask".** A misspelled field, an untagged table or a
  misspelled group name shows every row, and `opa check --strict` accepts it (measured in #1573). The
  checks of 0033 exist to catch this class of mistake.
- **Untrusted Rego can hang or exhaust memory.** A slow rule delays every statement on the engine
  (measured in #1573), so a policy is evaluated in isolation with limits.
- **The preview and the checks need Baleia's data**: the subject map, the tags from table metadata and the
  trusted identities. They run server-side.
- **The plugin's core and the policy are versioned together** (0028): `baleia.core` and its adapters stay
  in the plugin release; a catalog's Rego is one more input to them, never their replacement.

## Decision

### Two modes, one contract

`BALEIA_DATA_POLICIES=off|opa|external` (0028, 0033):

- **`opa` (Baleia's OPA).** A catalog's policy is either the form of 0028 or Rego written in Baleia's
  editor. Baleia stores, checks, publishes and runs it in its OPA sidecar.
- **`external` (the customer's OPA).** The customer writes and runs the Rego in their own OPA. Baleia
  checks it, and does not host, store or publish it (0033).

In both modes the Rego is the same: ordinary Rego in the contract of the engine that asks.

### It is ordinary Rego, in the engine's contract

- **A policy is written for the contract of the product that asks:** Trino's for Trino, Polaris's for
  Polaris (0035). The same holds for any engine Baleia supports later.
- **Baleia adds no library, no format for conditions or masks, and no rules of its own about the
  language.** There is no `baleia.lib` and no dialect: a policy an organization already runs for Trino or
  Polaris is a starting point.
- **Baleia checks it, and does not change it.**

### Each catalog has its own Rego

- **A catalog's policy applies only to that catalog**, even when two catalogs have tables with the same
  names. Each catalog's policy is published in its own package root so two catalogs never overlap; a file
  with another catalog's package is refused, and the core asks only the policy of the table's catalog.
  This is packaging, not a dialect.
- **A catalog without one is not affected.** It keeps its form, or no policies at all.
- **Changing a catalog from the form to Rego, or back, says what is replaced.** Published revisions and
  rollback stay as in 0028.

### The backend validates; the web app only edits

Validation is authoritative in the worker. The frontend never decides whether a policy is valid.

- **Static checks** run in Go with the OPA library (`github.com/open-policy-agent/opa/ast` and
  `rego.New(...).Compile()`), the same checks as `opa check --strict`: syntax, types, undefined rule
  references and conflicting rules.
- **Behavioural checks** run the policy against recorded engine inputs (`testdata/trino484`) and the checks
  of 0033: an unknown user is denied, `ImpersonateUser` is denied, the side doors (`$files`,
  `table_changes`) are denied, missing data denies, the trusted identities pass unfiltered, and the test
  user gets a filter or a mask. A policy that fails a check cannot be published.
- **Untrusted Rego is evaluated in a subprocess** of the OPA binary with limits on time and memory, not in
  the worker process, so a slow or heavy rule cannot take the worker down.
- **The preview** ([0031](0031-data-policy-preview.md)) and the checks query the real OPA with Baleia's
  data in the request; the preview is no longer a copy of the rules in Go.
- **The web app** edits the policy and its tests in CodeMirror (the SQL editor's base, with a Rego mode),
  shows errors on their lines from a debounced call to the validator, and publishes or rolls back with
  confirmation. It embeds no client-side validator (no `opa-wasm`, no JS parser): one validator, one source
  of truth.

### Publication

- **The Rego is published in Baleia's signed revision**, next to the form's data bundle: immutable, leased
  and rolled back together (0028). OPA refuses a bundle that claims the core's roots.
- **An engine pinned to an older plugin release denies**, and does not ignore the Rego.

### With an external OPA

- The customer's Rego runs in the customer's OPA, kept and distributed by the customer (0033).
- Baleia runs the same two tiers of checks on the running OPA (#1583), and documents how the customer's CI
  runs `opa check --strict` and `opa test` on the files. It does not host or publish the policy.

### Tags

Tags live in the table's metadata (0033). Rego reads them as part of its input, and masks by tag are
expanded into column masks at publish as 0033 says.

## Consequences

- An organization can write a catalog's policy in ordinary Rego in Baleia, without running its own OPA.
- The same Rego can run in an external OPA when the organization has one.
- Baleia cannot guarantee that a mistyped rule only narrows what users see; the behavioural checks find the
  known mistakes, and the rest is the author's responsibility — the same limit as with an external OPA.
- A slow rule delays every catalog on the engine (measured in #1573); the timeout and connection limit of
  Trino's plugin are part of the guide.
- Untrusted Rego needs isolation: evaluation runs in a bounded subprocess, not in the worker.
- The form of 0028 remains for catalogs that do not need Rego.

## Current compliance

The form path of 0028 is implemented. The hosted Rego editor is not implemented: #1577 (store, check and
publish) and #1580 (web app). The external OPA is not implemented: #1565 to #1568 and #1583.

## Alternatives considered

- **Hosting the customer's Rego only in their own OPA** (an earlier rewrite of this record). Rejected: an
  organization that wants Rego in Baleia's OPA would still have to run its own OPA, though Baleia already
  runs one beside Trino.
- **A Rego library and a policy format of Baleia's own** (`baleia.lib`, `baleia.custom`, bans on `not`).
  Rejected: a policy for it runs nowhere else, and one an organization already has does not run in it.
- **Trusting the Rego without checks.** Rejected: the mistakes above are easy to make and silent.
- **Client-side validation in the web app** (`opa-wasm`, a JS parser). Rejected: two validators drift, the
  security boundary is the server, and the preview needs server-side data.
