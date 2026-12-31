# STATE.md — current state

> Rewritten, not appended, as the LAST act of every session. See `HISTORY.md`
> for the narrative — why decisions were made, not what's true right now.

## In flight

UBI-399, second part, branch `roozbeh/ubi-provider-login`. Each provider takes its login
from where its own tools have it, when the first request needs it. It is renewed in a
long wait, compared with `account_id`, `tenant_id` and `team_uuid`, sent only to its own
cloud, and nothing of it is in an error or a log. `README.md`, "Where the login comes
from", has the rules. The first part (settings, `needs`) is merged, and so is the
engine's side (UBI-402).

**No real login has been used with any of this.** Every way is tested with a stand-in, in
a network without a way out. The accounts are needed to see the real ones.

**A cluster of EKS needs a profile.** `aws eks get-token` in a kubeconfig gets the
variables of the provider and no others, and `ubx` gives the keys in `AWS_ACCESS_KEY_ID`
only to the provider of AWS. So keys that are only in variables, as in many CI jobs,
don't reach it.

**The engine forgets a namespace that was left out when the thing is changed.** Inside
an object it takes what a change leaves out as taken away, also if the provider has
filled it in. The change is right at the API, and the provider's answer has the
namespace, but a delete after that is refused as not what was approved. Until the
engine keeps it, a change has to write `metadata.namespace`.

The specs of Azure and Google come from lists that a program makes (`cmd/spec-list`,
`internal/specs`), and the tests use snapshots made from them. **They aren't
published.** The steps for that are in `README.md`, "Which specs a provider is made
from". How many types work, of those that are offered:

| | finish the circle | work without a change | stop | offered |
| -- | -- | -- | -- | -- |
| GitHub v2.0.0 | 56 | 20 | 0 | 76 |
| Datadog v3.0.0 | 135 | 17 | 0 | 152 |
| Cloudflare v1.0.2 | 219 | 51 | 2 | 272 |
| DigitalOcean v1.0.1 | 32 | 18 | 0 | 50 |
| Azure after v2.1.0 | 1,559 | 109 | 7 | 1,675 |
| Kubernetes v3.0.3 | 92 | 0 | 0 | 92 |
| AWS v4.0.0 | 1,540 | 188 | 0 | 1,728 |
| Google after v3.0.0 | 1,335 | 324 | 0 | 1,659 |

With everything set they get as far, but for a few: Azure has 16 that stop then, and
one more of AWS and of Cloudflare does.

Until it is ready, Azure takes 9 s and 1.5 GB (it was 26 s and 1.4 GB), Google 5 s and
1.0 GB (10 s and 0.9 GB), and AWS 5 s and 0.8 GB (6 s and 0.7 GB). UBI-413 is the real
answer.

Six types of Azure and 22 of Google that were offered are gone, because the service
is shut down or the API has no way any more to make or delete them. They are marked
`gone` in `internal/typename/names`.

Known and open in Google: the key of a service account is only in the answer to
its create, and a later read doesn't have it. 77 types have something that only a
method of its own changes, like the labels of many things in Compute and the number
of nodes of a node pool. A change of that is refused with nothing sent.

Only a real run can prove three rules of Google (UBI-404; counted in v3.0.0). 29 types have a PATCH that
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

A release needs new snapshots of all eight providers. The published ones have no
`needs`, so this program sends nothing for them, and no address from the settings. Only
the one of AWS has an `identity.json`, and it has no `aws_region`.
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
