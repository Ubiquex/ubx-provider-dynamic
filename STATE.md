# STATE.md — current state

> Rewritten, not appended, as the LAST act of every session. See `HISTORY.md`
> for the narrative — why decisions were made, not what's true right now.

## In flight

UBI-400, first of two PRs, branch `roozbeh/ubi-ids-and-wrappers`: which operation
creates a type, IDs that the API gives, and wrappers. The rules are in
`README.md`. How many types work, of those that are offered:

| | finish the circle | work without a change | offered |
| -- | -- | -- | -- |
| GitHub v2.0.0 | 39 | 16 | 63 |
| Datadog v3.0.0 | 121 | 18 | 150 |
| Cloudflare v1.0.2 | 151 | 34 | 245 |
| DigitalOcean v1.0.1 | 30 | 13 | 50 |
| Azure v2.1.0 | 932 | 31 | 969 |

**Don't release between the two PRs.** A droplet, a volume, a load balancer and
some others are now made, and then the provider can't read the answer. Before,
nothing was sent for them. The second PR fixes them or stops offering them, and a
create that is sent again can still make two things until then.

A release needs new snapshots of every provider with an OpenAPI spec, because the
engine finds a thing with `identity.json`. The published ones don't have it yet.
They don't have the marks beside a reference in a Swagger 2 document either
(`readOnly`, `x-ms-mutability`, `x-ms-secret`), and the one of AWS has no
`writeOnlyProperties` and `handlers`.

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
