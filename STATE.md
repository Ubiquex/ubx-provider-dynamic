# STATE.md — current state

> Rewritten, not appended, as the LAST act of every session. See `HISTORY.md`
> for the narrative — why decisions were made, not what's true right now.

## In flight

UBI-400, second of two PRs, branch `roozbeh/ubi-ids-and-wrappers-2`: a create
never makes two, the properties of every branch, collections of open elements,
what isn't offered, and the second round for every provider that has a client.
The rules are in `README.md`. How many types work, of those that are offered:

| | finish the circle | work without a change | stop | offered |
| -- | -- | -- | -- | -- |
| GitHub v2.0.0 | 44 | 17 | 0 | 61 |
| Datadog v3.0.0 | 131 | 18 | 0 | 149 |
| Cloudflare v1.0.2 | 191 | 43 | 1 | 235 |
| DigitalOcean v1.0.1 | 31 | 17 | 0 | 48 |
| Azure v2.1.0 | 933 | 34 | 0 | 967 |
| Kubernetes | 92 | 0 | 0 | 92 |
| AWS | 1,540 | 188 | 0 | 1,728 |

With everything set they get as far, but for two types of Azure and one of AWS.
Google has no client yet.

The one of Cloudflare is `cloudflare_firewall_firewalluablock_response_single`:
its spec contradicts itself about `ua`.

A droplet can't be recorded by the engine until UBI-414: its size has a price
with a fraction.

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
