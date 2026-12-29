# STATE.md — current state

> Rewritten, not appended, as the LAST act of every session. See `HISTORY.md`
> for the narrative — why decisions were made, not what's true right now.

## In flight

UBI-398, branch `roozbeh/ubi-measure-every-type`: a test that takes every type
of the eight published snapshots through create, read, change and delete. It
fixes nothing. How to run it is in `README.md`, "How far each type gets".

As of 2026-12-29, at the versions in `internal/published/snapshots.txt`, 914 of
5,080 types finish: 903 of 1,723 for AWS, 8 of 91 for GitHub, 3 of 178 for
Datadog, and none for Cloudflare (266), DigitalOcean (58), Kubernetes (92),
Azure (1,106) and Google (1,566). `internal/circle/testdata` has the reason for
each of the others, and the headers of those files are newer than this line.

The fixes are tickets of their own, under UBI-394.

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
