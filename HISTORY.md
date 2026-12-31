# HISTORY.md — narrative archive

> Consulted only when a session needs to know why a decision was made, not on
> every open. For what's current, read `STATE.md` instead.

This file is new as of UBI-183 (2026-08-27) — this repo had no `STATE.md` to
carry forward, so there's no prior narrative to relocate here. Real history
predating this file lives in `ubiquex`'s own `HISTORY.md` (search for `UBI-158`,
`UBI-175`, `UBI-182`, `UBI-186`, `UBI-189`, `UBI-193` — this binary's own
generic-engine build, per-source snapshot generation, and Azure external-ref
bundling work all happened in sessions coordinated from there) and in this
repo's own real `git log`/merged-PR history, which is authoritative for what
actually shipped and when — this file does not attempt to re-derive it.

## UBI-194 (2026-08-27): publish and acquire this binary itself

Real gap: `ubx` launched this binary as a separate process, but it only ever
existed via a local checkout pointed at by `UBX_PROVIDER_DYNAMIC_REPO` — no
schema repo's real pin was resolvable by anyone outside this project.

Version-resolution design went through two real rounds before landing:
an explicit table keyed by `schema_format` was rejected (AWS's own pre-#24 and
post-#24 snapshots both declare the same format number, so a table entry can't
tell them apart). Landed on `Snapshot.MinBinaryVersion`, stamped by
`AssembleGroup` at generation time from the real build's own `BinaryVersion` —
exact by construction, self-heals on every real regeneration, no table to
maintain.

`PR #27`: `MinBinaryVersion` field + `BinaryVersion` build var + `--version`
flag + `publish.yml` (this repo's first real release process). Merged.

A real, live gap found while actually attempting the first post-#27
regeneration (not hypothetical): a snapshot regenerated against unchanged
upstream content kept the SAME version number (`NextVersion` on `NoChange`
returns the input unmodified), so a caller's own "is this newer" gate saw no
change and discarded the freshly-stamped `MinBinaryVersion` — confirmed via a
real `ubx-schema-kubernetes` `hash-watch.yml` run that skipped its own "Open
PR" step entirely. `PR #28`: `AssembleGroup` now forces at least a Patch bump
when only `MinBinaryVersion` changed. Merged, `v1.0.1` cut, Kubernetes
regenerated past the fallback and confirmed via a real, live, zero-network pin
resolution — no more `UBX_PROVIDER_DYNAMIC_REPO` needed anywhere in that path.

## UBI-400, first part (2026-12-30): IDs that the API gives

388 of 506 types of GitHub, Datadog, Cloudflare and DigitalOcean stopped before
the first request, because a user had to type an ID that only the API can give.
Most of them also got the wrong create, or a schema of the envelope.

Two rules say who gives an ID, one in the provider and one in the stand-in. If
they shared the code, the circle couldn't see a mistake in it. They differ for
six types, and `given_test.go` says who is right for each.

The rule for wrappers looks at what the answer and the request share. A list of
names wouldn't do: Datadog has `data` in the request too, and DigitalOcean names
the wrapper after the type.

## UBI-400, second part (2026-12-30): what was left of the four

An API can take one form of a property and show another: a slug, and the region
that has it. One attribute can't have two types, and the engine compares what it
sent with what it reads. So there are two, `region` and `region_shown`. To turn
the object back into the slug alone would have lost what the API shows.

A create that is sent again after a lost answer makes two, and none of the four
has a key against that. So it isn't sent again, and the end isn't known.

What nobody can know is a reason not to offer a type. That is a rule and no list,
because a list would go out of date with the next spec.

Six types that stopped were the stand-in's fault: it asked for changes that
nobody could make. Making it stricter about lists found a value of the user that
the provider lost there. Both read the schema of a new NAT gateway of
DigitalOcean the same wrong way, so the circle couldn't see it. A list of the
types whose address is a name in the body showed it.

## UBI-411 (2026-12-31): names of types

A type was called after the schema that a read answers with. 632 of 1,468 had
words like `response` or `contract` in the name, or a number that counted
schemas. Such a name changes when somebody tidies a spec, and it is in every
ledger. An address can't change without breaking the users of the API.

The rule alone would let a new version of a spec rename a type, because a second
thing with the same words makes both names longer. So the names are in a file,
and what is there counts. The file also has the choices of a person: what people
know from another provider, and what would mislead them.

Two types with one name were one type and a note. Now that stops the generation,
and 143 types are there that nobody could use before.

A name that is both in the address and in the body is written once, where the
thing has it. The other way round, with `name` at the top and none in the
metadata, a manifest of Kubernetes couldn't be copied as it is.

The circle fills in whatever a schema asks for, so it couldn't see that a name
is asked for twice. `TestWhoGivesTheID` compares the place with the one that the
stand-in finds.

## UBI-403, first part (2026-12-31): Google sends requests

Google had a server of its own that served schemas and sent nothing. The choice
was a client for it, or a translation of its documents into OpenAPI. The
translation won, because names, waiting, IDs, errors and the circle came with it.
What Google has of its own is about a dozen facts at an operation
(`discoverydoc.Own`).

A document doesn't say who gives a thing its ID, and that decides what a user
writes. The provider and the stand-in each got a rule of their own, from the
descriptions. They differed for 58 types. Somebody read the document of each, and
now they agree for all.

The changes are a part of their own. In between, a type of Google looked like one
that can't be changed, and a plan would have said that a database has to be made
again to get a label. So the read says that there is a way to change the thing.

Three types aren't offered because the answer to the create has a secret beside
the thing, and no read has it: `ubx` would have lost it without a word.

## UBI-403, second part (2026-12-31): Google's changes

A document says a lot about a change, and in sentences: whether a PATCH merges,
which fields it takes, and that a cluster takes one at a time. What has fixed words
is a rule. What has none is a table with the sentence beside it.

29 types have a PATCH that says nothing. Sending only what differs inside an object
would lose the rest of the object if the API replaces it, and sending the whole thing
would name fields that the API refuses. So a property at the top goes as a whole. That
is right in two of the three ways an API can read it.

The read before a change was there for the `etag` at first. It also keeps what
somebody else did in the same object, and it finds out that what the change is about
isn't what the approver saw.

The circle takes values out with a null, and the engine doesn't: it removes the key,
and the provider gets an unknown. The circle was at 100 of 100 while a Cloud Run
service kept a description that was approved to go. Only the real engine showed that.

## UBI-416 (2026-12-31): all of Azure's services, and a rule for the specs

The 302 specs of Azure were picked by hand, and nobody could see what was missing:
disks, registries, container groups and vaults were. The rule is by thing and not by
service, because a service can have parts with versions of their own, and the newest
folder of Compute doesn't have disks.

The hard part was what isn't there any more. A thing that the newest version of its
file doesn't have can be moved to another file, renamed, taken back or shut down, and
the tree looks the same for all four. So the program finds the first two itself, and
the others need a line that a person writes.

Google's documents came from an address that gives another answer from day to day. Its
own repository of them has commits, and it doesn't have seven that we had. They stay as
they were.

A newer document makes a type worse as easily as better. Eleven of Google's stopped with
the new ones, most by rules of ours that were too wide, and some by a sentence that
somebody had read and Google had changed since. `testdata/read.txt` has those sentences
now.

The new snapshot of Azure has half again as many types as the published one, and starts
in three quarters of the time with half the memory. The published one has whole specs,
and the new one only the paths of the list and what they need.

## UBI-406, second part (2026-12-31): nothing was sent

Every refusal before a request is marked by hand, where it is returned, with one
function. A tracker that sees whether a request left would need fewer lines, and it
would mark by default. What is forgotten by hand has no mark, and that is the safe side.
The circle finds it anyway, because it counts the requests.

`ubx` tries a create again when the API says that something isn't there and what the
new thing depends on was made in the same change. It knows that by words in the error,
and a mark ends it before that. Only one read before a create can say such words: the
one that looks whether something is there already. So a refusal with those words has
no mark.

The specs were read twice because a snapshot has a member for the resources and one for
the data sources, with the same text in both. Reading them once saved so much memory
that four at a time take hardly more than one did.

## UBI-399, first part (2026-12-31): settings

Where an API is was fixed in each snapshot, so AWS was only us-east-1. The address is a
template in the snapshot now, and not a rule in the code beside it, so that an approver
who reads the snapshot sees which part of it a stack can choose.

What a setting stands for could have been filled in on each request. Then a new default
would have moved everything that exists, without a word in a plan. So it is written into
the state at the create, like something that the API gives.

A host is allowed by its name in the manifest. The check is before the login, because a
token that has left can't be taken back. A redirect to another host of the same list is
refused too: none of the APIs needs it, and `*.googleapis.com` is wide.

The first version of a test for the login of AWS named another address for STS in a
profile. The SDK doesn't read it there, and one request with made-up keys went to the
real STS, which refused it. Every test that has a login now uses addresses that can't
exist, or first looks whether its proxy is used.

## UBI-399, second part (2026-12-31): the login

A snapshot said where a login is and where it goes, by the name of a variable and of a
header. Whoever makes a snapshot could have sent the login of a cloud to a host of their
own. So the kind of login decides both now, and a snapshot only names the kind. The
generic kinds stay for `.ubx/config` and for others, and refuse the variables of a cloud
anywhere else.

The ticket has `GITHUB_TOKEN` before `GH_TOKEN`. `gh` has them the other way round, and a
person who has set both sees what `gh` does, so it is that order.

A token for github.com went to the server that the setting `server` names. The setting is
in a program that an agent writes, and a plan already reads there, before anybody has
approved something. It is like `gh` now, which has other variables for another server.

A login is missing for good, or for a moment. The first version took an answer of Entra
with a 503 for the first of these and ended a wait of an hour. A test with a stand-in that
is away for two seconds found it.

A request that the API refuses because of the login has done nothing. That is why it can
go out again after a renewal, also a create, which otherwise never goes out twice.

All that is remembered as secret is taken out of errors before a long one is cut. The
other way round half of a token can be left at the end, and nothing finds it there.

A profile of AWS can name a program, and the SDK gives it the stderr of the provider.
What it wrote there came out in the log. The test with a secret in each place found that,
once it had such a profile.

The tests of the first part used addresses that can't exist, or looked first whether the
proxy is used. That depends on somebody thinking of it. In a network where every address
is this machine nothing can leave, and what tries is seen and fails the test.

On the machines of GitHub nothing was found in that network at first, because their
resolv.conf names 127.0.0.53. That is how it came out that a connection without an answer
wasn't tested: the program crashed when STS was away, and for Azure and Google it said
that there is no login. Now each way is tried with somebody who hangs up.
