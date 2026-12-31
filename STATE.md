# STATE.md — current state

> Rewritten, not appended, as the LAST act of every session. See `HISTORY.md`
> for the narrative — why decisions were made, not what's true right now.

## In flight

UBI-403, branch `roozbeh/ubi-google-sends-changes`, the second of two parts: a
change of a thing of Google is sent. The rules are in `README.md`. How many types
work, of those that are offered:

| | finish the circle | work without a change | stop | offered |
| -- | -- | -- | -- | -- |
| GitHub v2.0.0 | 56 | 20 | 0 | 76 |
| Datadog v3.0.0 | 135 | 17 | 0 | 152 |
| Cloudflare v1.0.2 | 219 | 51 | 2 | 272 |
| DigitalOcean v1.0.1 | 32 | 18 | 0 | 50 |
| Azure v2.1.0 | 1,013 | 36 | 0 | 1,049 |
| Kubernetes v3.0.3 | 92 | 0 | 0 | 92 |
| AWS v4.0.0 | 1,540 | 188 | 0 | 1,728 |
| Google v3.0.0 | 1,285 | 319 | 0 | 1,604 |

With everything set they get as far, but for two types of Azure, one of AWS and
one of Cloudflare.

Known and open in Google: the key of a service account is only in the answer to
its create, and a later read doesn't have it. 77 types have something that only a
method of its own changes, like the labels of many things in Compute and the number
of nodes of a node pool. A change of that is refused with nothing sent.

Only a real run can prove three rules of Google (UBI-404). 29 types have a PATCH that
doesn't say how it reads its body, and a Cloud Run job is one of them. 58 more are in
the older JSON APIs (Compute, Storage, DNS, Deployment Manager). They get a JSON merge
patch like their neighbours, and their own text doesn't say that it is one. And 36 methods
say in a sentence which fields they change, or which they don't, and those are written
down by hand (`onlyThese` and `notThese` in `changes.go`).

**A value at the top that is taken out doesn't reach the other providers.** The engine
sends an unknown value for it, and they keep what is there. If it is the only change,
it is refused with nothing sent. If there is another one beside it, the change is
recorded as shipped, and the next scan shows the difference.

The two of Cloudflare contradict themselves in the spec:
`cloudflare_firewall_ua_rule` about `ua`, and `cloudflare_workflow_instance`
about `params`.

`identity.json` can only name attributes at the top of a state, because the
engine looks nowhere else. So a thing in Kubernetes is found with its whole
`metadata`. That works, and the engine records more than it needs.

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
