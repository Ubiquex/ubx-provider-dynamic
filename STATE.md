# STATE.md — current state

> Rewritten, not appended, as the LAST act of every session. See `HISTORY.md`
> for the narrative — why decisions were made, not what's true right now.

## In flight

UBI-428, branch `roozbeh/ubi-types-say-what-they-are`. Every type has a description now, for the
`search` of `ubx` (`README.md`, "What a type says of itself"), and
`go run ./cmd/local-mirror <dir>` makes a directory with this program and all eight
snapshots, for the real runs (`docs/local-directory.md`).

Of 320 searches, 297 have the right type among the first three, and 168 had it before.
The rest is mostly the engine's: a word in a description counts half as much as one in a
name. So "gke" finds the types of Backup for GKE before `google_container_cluster`.

What this can't do yet:

- `ubx` refuses a `$ref` to a sensitive attribute, so a generated key or a connection
  string can't go into another resource.
- A `$ref` stands for a whole value. So the `member` of a service account made in the same
  plan is written by hand, as `serviceAccount:{email}`, with a `depends_on`.
- A right to one object in a bucket can't have a condition, because that API can't be asked
  for the version that shows them.
- There is no type for a whole policy or a whole role, on purpose, and none for what has
  rights of another kind: the `access` of a dataset in BigQuery, and the ACLs of Storage.
- A scan calls it drift when `updated_at`, `etag` or another value that only the server sets
  is another one. For Kubernetes the provider hides that, so `ubx state` shows the status of
  the last create or change. The right place is the engine (`core/scan.go`).
- 19 types whose secret is only in the answer to the create aren't offered, like
  `digitalocean_spaces_key` and `google_iam_service_account_key`. They come back when `ubx`
  has a place for it (UBI-427).

**No real login has been used with any of this.** Every way is tested with a stand-in, in
a network without a way out. The accounts are needed to see the real ones.

**A cluster of EKS needs a profile.** `aws eks get-token` in a kubeconfig gets the
variables of the provider and no others, and `ubx` gives the keys in `AWS_ACCESS_KEY_ID`
only to the provider of AWS. So keys that are only in variables, as in many CI jobs,
don't reach it.

**The eight snapshots aren't published.** `internal/published/snapshots.txt` has the
digest of each, and the tests use them. The published ones have no `needs`, so this
program sends nothing for them, and only the one of AWS has an `identity.json`. They are
a major version, because the data sources are gone. The schema repositories have to
change first: `publish.yml` reads `data_sources` from `--dump-group-summary`, which isn't
there any more, and `hash-watch.yml` copies the new members over the old ones, so the old
data sources stay until somebody removes them.

How many types work, of those that are offered:

| | finish the circle | work without a change | stop | offered |
| -- | -- | -- | -- | -- |
| GitHub | 62 | 23 | 0 | 85 |
| Datadog | 172 | 30 | 0 | 202 |
| Cloudflare | 240 | 57 | 3 | 300 |
| DigitalOcean | 49 | 26 | 0 | 75 |
| Azure | 1,559 | 108 | 7 | 1,674 |
| Kubernetes | 92 | 0 | 0 | 92 |
| AWS | 1,647 | 208 | 0 | 1,855 |
| Google | 1,334 | 757 | 0 | 2,091 |

With everything set they get as far, but for a few: Azure has 14 that stop then,
Cloudflare 4 and AWS 1.

Until it is ready, Azure takes 7 s and 1.1 GB, Cloudflare 7 s and 0.5 GB, Google 4 s and
0.8 GB, and AWS 2 s and 0.3 GB. To look for secrets is about a second of that for Azure, and
half of one for AWS and Google.
UBI-413 is the real answer.

Types that were offered and are gone: 10 of Cloudflare and Datadog, 6 of Azure and 22 of
Google, marked `gone` in `internal/typename/names`, and 108 of AWS. AWS has no list, because its
types have the names that AWS gives them. 6 of the 108 are not in its registry any more,
and 102 can't be made, read or deleted through Cloud Control.

Known and open in Google: 77 types have something that only a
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

Four of Cloudflare stop because of their spec. `cloudflare_firewall_ua_rule` and
`cloudflare_workflow_instance` contradict themselves about `ua` and `params`. The create
of `cloudflare_one_integration` needs `use_cases`, and a read shows them in another form,
so one that is adopted can't have them. `cloudflare_cloudforce_one_threat_signal_skill`
shows a number for `is_active`, and a change takes a boolean. In the round with everything
set a read of `cloudflare_cloudforce_one_collection_item` also loses something.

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
  pre-fix from a post-fix snapshot at the same format number.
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
