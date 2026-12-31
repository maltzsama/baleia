# 0039. The customer's Rego uses the contract of the engine that asks

- Status: Accepted
- Supersedes: [0034](0034-custom-rego-data-policies.md)
- Date: 2026-12-31
- Issues: #1561
- Extends: [0033](0033-external-data-policies-and-tags.md)

## Context

[0034](0034-custom-rego-data-policies.md) let a catalog have policies in Rego, but in a dialect of Baleia's
own: a library to read the input, a format for row conditions and masks, a ban on `input`, and rules on the
use of `not`. A policy for it runs nowhere else, and a policy an organization already has does not run in it.

The products that ask OPA already say what they send and what they expect:

- **Trino** documents the input of its OPA plugin and its answers: `allow`, the batch filter, `rowFilters`
  and `columnMask` with an `expression` in SQL
  ([Trino 484](https://trino.io/docs/484/security/opa-access-control.html)).
- **Polaris** documents the input of its OPA authorizer, which answers allow or deny
  ([Polaris 1.10](https://polaris.apache.org/releases/1.10.0/managing-security/external-pdp/opa/)).

People who write Rego for data know these contracts, and their examples, tests and tools are built on them.
Baleia is a control plane ([0001](0001-control-plane-only.md)). A policy format is not its to invent.

Nothing of 0034 was implemented.

## Decision

- **A customer who writes Rego writes it for the contract of the product that asks:** Trino's for Trino,
  Polaris's for Polaris. The same holds for any engine Baleia supports later.
- **It is ordinary Rego.** Baleia adds no library, no format for conditions or masks, and no rules of its own
  about the language.
- **It runs in the customer's OPA** (`BALEIA_DATA_POLICIES=external`, 0033). How it is kept, tested and
  distributed is theirs to decide, with OPA's own bundles for instance. Baleia does not host it.
- **Baleia checks it, and does not change it.** The checks of 0033 ask the questions the engine would ask and
  look for known security mistakes.
- **An engine that does not ask OPA gets no contract from Baleia.** Its catalogs are withheld from it, as in
  0033.
- **Baleia's own OPA keeps the form** (0028). Its Rego is Baleia's, already answers in Trino's contract, and
  takes no Rego from users.

## Consequences

- Rego an organization already runs for Trino or Polaris can be used with Baleia. It has to meet the
  requirements of 0033, such as letting Baleia's own identities through.
- Whoever wants to write Rego runs an OPA. Baleia does not do it for them.
- The customer's Rego carries the whole guarantee. Baleia finds known mistakes, and does not guarantee that a
  wrong policy only narrows what users see, as 0034 would have.
- #1574 to #1580 and #1586 to #1588 are not needed.
- The measurements in 0034 stay valid for what they measured on Trino and OPA: which writes Trino refuses,
  restarts, and the effect of a slow policy on other catalogs.

## Current compliance

The external OPA is not implemented yet: #1565 to #1568, #1583 and #1584.

## Alternatives considered

- **Keeping 0034.** Rejected: it is a policy format of Baleia's own, for a problem with an established answer.
- **Hosting the customer's Rego in Baleia's OPA, in Trino's contract.** Rejected: Baleia would have to store,
  distribute and roll back Rego, which OPA's bundles already do.
- **One contract of Baleia's for every engine, translated to each.** Rejected: it is one more format to learn,
  and it can only offer what every engine has.
