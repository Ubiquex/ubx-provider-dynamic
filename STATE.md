# STATE.md — current state

> Rewritten, not appended, as the LAST act of every session. See `HISTORY.md`
> for the narrative — why decisions were made, not what's true right now.

## In flight

UBI-405, branch `roozbeh/ubi-aws-types-get-through`, the first of two parts:
points 1 to 4 of the ticket. Names in lists, nulls, read-only and fixed
properties by their whole path, and a refusal of a change of what is fixed.

At AWS v4.0.0 1,521 of 1,723 types finish the circle, and it was 903 before.
187 more have no property that a change could touch, 12 have none that the
stand-in can change, and 3 have an identifier inside an object. How to run it is
in `README.md`, "How far each type gets".

The published snapshot doesn't say which operations a type has. In the registry
of 2026-12-30, 93 of those types have none in Cloud Control and 7 have no read,
so they can't work whatever the circle says.

Points 5 to 8 are not begun: the five types without a name of their own, the
three identifiers, what the generator throws away (writeOnlyProperties, handlers,
additionalProperties), and a second round with tags and optional properties. The
plan for them is in the comment on the ticket.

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
