# STATE.md — current state

> Rewritten, not appended, as the LAST act of every session. See `HISTORY.md`
> for the narrative — why decisions were made, not what's true right now.

## In flight

UBI-401, branch `roozbeh/ubi-azure-kubernetes-wait`, the second of two parts:
points 6 to 10 of the ticket. A create, a change and a delete come back when the
work is done, and a login goes only to the host of the provider. A create with a
PUT refuses to overwrite what is there. A change has the ETag that the API
requires, a body has the type that the operation takes, and a scope keeps its
slashes. A type that the API can't delete isn't offered.

At Azure v2.1.0 865 of 961 types finish the circle, and 33 more work without a
change. All 92 types of Kubernetes v3.0.3 finish it. With
everything set it is 732 and 90, and nearly all of the rest is UBI-409, a schema
without some of the properties. How to run it is in `README.md`, "How far each
type gets".

The generator now keeps `readOnly`, `x-ms-mutability` and `x-ms-secret` beside a
reference in a Swagger 2 document. The published snapshots don't have them yet.
The one of AWS doesn't have `writeOnlyProperties` and `handlers` yet either.

The other providers are tickets of their own, under UBI-394. Nothing is published
until all of them work.

## Blocked

Nothing.

## Current release

Latest published: `v1.0.1` (verify directly — `gh api
repos/Ubiquex/ubx-provider-dynamic/releases/latest`, don't trust this file if
it's gone stale). Carries:

- `internal/snapshot.MinBinaryVersion` stamped at generation time from the
  build's own `BinaryVersion` (ldflags target), not inferred from
  `schema_format` — a table keyed by format alone can't distinguish a
  pre-fix from a post-fix snapshot at the same format number (AWS's own real
  mixed-source case proved this).
- `AssembleGroup` forces at least a Patch-level version bump when a prior
  snapshot's `MinBinaryVersion` differs from this build's, even if no member's
  own translated content changed — otherwise a regeneration whose only real
  change is picking up a new `MinBinaryVersion` gets silently discarded by
  every schema repo's own `hash-watch.yml` "is this newer" gate.
- `provider.AcquireDynamicProviderBinary` (in `ubiquex`) is this binary's own
  real acquisition path — mirror-then-cache-then-verify, matching
  `Acquire`/`AcquireSchema`'s existing discipline. `UBX_PROVIDER_DYNAMIC_REPO`
  is checked first only as an explicit local-checkout dev override, never
  required on the normal path.

## Before touching anything

- A schema repo's `hash-watch.yml` must build this binary from a real, tagged
  release, not `main` HEAD — confirm with `-ldflags` and a `--version` check
  before trusting a generation run (this bit six repos at once, UBI-194).
- A change that makes a type get further, or less far, changes
  `internal/circle/testdata`. Run `go test ./internal/circle -update` with
  `UBX_SCHEMAS` set, and look at the diff.
- Never self-merge in this repo. See `CLAUDE.md`.
