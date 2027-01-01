# ubx-provider-dynamic

UBI-158's Dynamic Provider: a real `tfplugin` v6 provider binary that
derives its own resource schema and CRUD behavior at runtime from a real
OpenAPI 3.x spec, instead of shipping hand-written, per-service Go code.

Launched by `ubx` exactly like any HashiCorp provider binary
(`provider.Acquire` / `provider.Launch`, same subprocess-launch mechanism,
same tfplugin gRPC handshake) — zero special-casing in `ubx` core.

## Where this sits

Launched by [ubiquex](https://github.com/Ubiquex/ubiquex) as a real
subprocess for every provider not hand-written directly against a real
HashiCorp binary, currently the eight that this org maintains
(`aws`, `azure`, `google`, `kubernetes`, `github`, `datadog`, `cloudflare`,
`digitalocean`). Nothing
depends on this repo; it is a binary `ubx` launches, not a library
anything imports.

## What it contains, top level

- `cmd/ubx-provider-dynamic/`: the real binary entry point
- `cmd/local-mirror/`: the program and the eight snapshots in a directory, for `ubx`
- `internal/dynserver/`, `internal/cloudformation/server/`: the tfplugin
  gRPC surfaces, one for APIs with a path for each thing and one for AWS
- `internal/schema/`, `internal/discoverydoc/`, `internal/cloudformation/`:
  schema translation, with a package for each kind of source
- `internal/resourcemap/`: OpenAPI paths and operations into CRUD
  resources
- `internal/names/`: the names that an API has, and what of a type is
  read-only, fixed at creation or never shown. AWS and the OpenAPI
  providers share it
- `internal/about/`: the description of each type (see "What a type says of itself")
- `internal/sensitive/`: which attributes are secrets (see "What is a secret")
- `internal/owned/`: what only a server sets, where the spec doesn't mark it
- `internal/auth/`: the logins (see "Where the login comes from")
- `internal/secret/`: keeps every part of a login out of errors and logs
- `internal/offline/`: the closed network that every test with a login runs in
- `internal/restexec/`, `internal/wire/`: real HTTP execution and
  wire-format glue a Dynamic Provider needs that a real, hand-written
  provider never does

ubx's own providers have no data sources yet (ADR 0026).

The numbered list below walks the same layout in real architectural
depth.

1. **tfplugin server** (`internal/dynserver`, `cmd/ubx-provider-dynamic`) —
   the real gRPC surface, served via `terraform-plugin-go`'s own
   `tfprotov6`/`tf6server` (protocol v6, matching what `ubx`'s own executor
   negotiates against a dual v5/v6-capable client).
2. **Schema translation** (`internal/schema`) — OpenAPI 3.x schemas into
   tfplugin's type system, using protocol v6's real nested-attributes
   feature. Every lossy decision (`oneOf`/`anyOf` collapse, free-form
   objects, mixed-type unions, self-referential schemas) is recorded as a
   `Note`, never silently flattened.
3. **Resource mapping** (`internal/resourcemap`) — OpenAPI paths/operations
   into CRUD resources. The path that a thing is read at says which thing it
   is, and gives it its name (see "What a type is called").
4. **Config layer** (`internal/config`) — reads a stack's own
   `.ubx/config`, a `[dynamic_providers.<name>]` table (`schema_source`,
   `schema_url`, `base_url`, `auth`). See the package doc comment for why
   this table is named differently from the ticket's original
   `[providers.<name>]` text, and why it's read directly off disk rather
   than delivered via `ConfigureProvider`.
5. **Auth** (`internal/auth`) — pluggable, not a fixed enum: each real type
   self-registers a `Factory` (the same shape `database/sql` drivers use).
   Real implementations: `api_key_header` (one or more header/env pairs —
   covers GitHub's single `Authorization: Bearer` and Datadog's real
   two-header `DD-API-KEY`/`DD-APPLICATION-KEY` scheme with no
   service-specific code), `oauth2_client_credentials` (RFC 6749 §4.4,
   built on `golang.org/x/oauth2/clientcredentials`) and `aws_sigv4`. These
   are for `.ubx/config`. ubx's own providers have a kind of their own each
   (see "Where the login comes from").
   Credentials are always an env var *reference* (`value_env`,
   `client_secret_env`, ...), never a literal value in config.
6. **Execution semantics** (`internal/restexec`, `internal/dynserver`) —
   real transport-level retry/backoff (`Retry-After`, a configurable
   rate-limit-reset header, exponential-with-jitter fallback), per-CRUD-
   operation timeouts independent of `ubx`'s own ambient `--ship` budget,
   waiting until the work of an operation is done (see "When the API goes on
   after its answer"), and field-level drift rules (`ignore`/`normalize`,
   declared per resource type). The load-bearing correctness piece: every real REST
   failure is classified terminal (a real, structured rejection — reported
   as a tfplugin Diagnostic) or ambiguous (returned as a plain Go error
   from the RPC method instead) — see `internal/dynserver/server.go`'s own
   `classifyRESTError` doc comment for why this specific split is what lets
   `ubx` core's own reconcile-by-query (`docs/executor.md` in the
   `ubiquex` monorepo) do its job instead of this provider guessing.
7. **SigV4 signing** (`internal/auth/sigv4.go`) -- real AWS SigV4 via `aws-sdk-go-v2/aws/signer/v4`, all three real
   credential sources (`env`/`profile`/`instance_role`) via
   `aws-sdk-go-v2/config`'s own real, standard credential chain, wrapped in
   `aws.CredentialsCache` for real, automatic refresh. Confirmed live: the
   `Authenticator` interface (`Apply(req *http.Request) error`) needed no
   change at all -- `req.GetBody`, already populated for every real
   `*bytes.Reader`-backed request this repo builds, is exactly what a real
   signer needs to hash the body and restore it afterward.

8. **CloudFormation schema source + Cloud Control API execution**
   (`internal/cloudformation`, `internal/cloudformation/ccapi`,
   `internal/cloudformation/server`), `schema_source = "cloudformation"`:
   AWS's own real, published CloudFormation resource-provider schema
   registry (`schema.cloudformation.<region>.amazonaws.com`, one real
   JSON-Schema-shaped file per real `AWS::<Namespace>::<Type>`), converted
   into the identical `openapi3.Schema` tree Phase 1's translator already
   consumes. Real, confirmed finding: unlike every other real source here,
   a CFN schema is explicitly resource-shaped, with no operation-name
   inference or create/read-response merge needed at all.

   A type is called after its service and its own name:
   `AWS::RefactorSpaces::Route` is `aws_refactor_spaces_route`. A few go
   without the service, such as `aws_instance` and `aws_route`, because
   people know them that way from HashiCorp's provider. `naming.go` has the
   list. If two types end up with one name, the snapshot isn't generated.

   AWS says which operations a type has (`handlers`). One without a create, a
   read or a delete isn't offered. Who asks for `aws_sqs_queue_policy` or a few
   others hears which type to take in its place.

   AWS takes some properties and never shows them again
   (`writeOnlyProperties`), most passwords among them. The state keeps the
   value that was sent, so the same program gives no difference on the next
   plan. It goes to AWS again only if it changed, or if something else in the
   same attribute did. A password that somebody changed elsewhere can't be
   seen. Snapshots up to v4.0.0 have neither of the two fields. With them all
   types are offered, and such a value is a difference in each plan.

   Real execution goes through Cloud Control API's own real, fixed,
   generic operation set (CreateResource/GetResource/UpdateResource/
   DeleteResource/ListResources), never a path for each type, and it is a
   purpose-built `internal/cloudformation/ccapi`
   client (real `awsJson1_0`, real target prefix `CloudApiService`,
   confirmed against the real, locally-installed AWS CLI's own botocore
   model, not guessed) reusing `restexec.Client` for SigV4/retry. Real,
   confirmed-live finding: CCAPI's own real async contract is a
   `RequestToken`, polled via a *separate* `GetResourceRequestStatus`
   operation with its own fixed `OperationStatus` enum.
   `internal/cloudformation/server` is a `tfprotov6.ProviderServer` of its own,
   because that is another way to work than the REST paths of
   `dynserver.Server`.

`internal/wire` (tftypes ↔ plain JSON) and `internal/restexec` (real HTTP
CRUD execution) are the layer-4/6 glue a Dynamic Provider needs that a real
HashiCorp provider never does — a real provider's own SDK speaks Go
structs on its side of the wire, not raw untyped JSON.

## Running it

To try all eight with `ubx` before they are published, see
[docs/local-directory.md](docs/local-directory.md). One command makes what it takes:

```
go run ./cmd/local-mirror <dir>
```

With a spec of your own:

```
export UBX_DYNAMIC_PROVIDER_NAME=github
cd /path/to/a/stack/with/.ubx/config
go run ./cmd/ubx-provider-dynamic
```

`.ubx/config`:

```toml
[dynamic_providers.github]
schema_source = "openapi"
schema_url = "https://raw.githubusercontent.com/github/rest-api-description/main/descriptions/api.github.com/api.github.com.json"
base_url = "https://api.github.com"

[dynamic_providers.github.auth]
type = "api_key_header"
[[dynamic_providers.github.auth.params.headers]]
name = "Authorization"
value_env = "GITHUB_TOKEN"
value_prefix = "Bearer "

[dynamic_providers.datadog]
schema_source = "openapi"
schema_url = "https://raw.githubusercontent.com/DataDog/datadog-api-client-go/master/.generator/schemas/v1/openapi.yaml"
base_url = "https://api.datadoghq.com"

[dynamic_providers.datadog.auth]
type = "api_key_header"
[[dynamic_providers.datadog.auth.params.headers]]
name = "DD-API-KEY"
value_env = "DATADOG_API_KEY"
[[dynamic_providers.datadog.auth.params.headers]]
name = "DD-APPLICATION-KEY"
value_env = "DATADOG_APP_KEY"
```

(the `params` segment is required — `config.Auth.Params` decodes from TOML's own `params` key, confirmed by an end-to-end parse test, `internal/config/auth_integration_test.go`.)

`oauth2_client_credentials` example:

```toml
[dynamic_providers.<name>.auth]
type = "oauth2_client_credentials"
[dynamic_providers.<name>.auth.params]
token_url = "https://example.com/oauth/token"
client_id_env = "EXAMPLE_CLIENT_ID"
client_secret_env = "EXAMPLE_CLIENT_SECRET"
scopes = ["read", "write"]
```

Execution semantics example:

```toml
[dynamic_providers.<name>.retry]
max_attempts = 5
initial_backoff = "200ms"
max_backoff = "30s"
jitter = true
respect_retry_after = true
rate_limit_reset_header = "X-RateLimit-Reset"   # real, confirmed live against GitHub's own API

[dynamic_providers.<name>.timeouts]
create = "90s"
read = "20s"
default = "30s"

[dynamic_providers.<name>.resources.<derived_type_name>.drift]
ignore = ["updated_at"]
[dynamic_providers.<name>.resources.<derived_type_name>.drift.normalize]
homepage = "lowercase"
```

`<derived_type_name>` is this provider's own `<provider>_<resource>` name
(e.g. `github_repository`) — run discovery once (any command, or the
live validation tests) to see the real, derived names for a given spec.

CloudFormation (`schema_url` points at the real, full registry zip --
every real `AWS::` resource type in one config entry; `base_url` is CCAPI's own real, regional
endpoint, a single fixed URL regardless of how many resource types this
entry serves):

```toml
[dynamic_providers.aws]
schema_source = "cloudformation"
schema_url = "https://schema.cloudformation.us-east-1.amazonaws.com/CloudformationSchema.zip"
base_url = "https://cloudcontrolapi.us-east-1.amazonaws.com"

[dynamic_providers.aws.auth]
type = "aws_sigv4"
[dynamic_providers.aws.auth.params]
region = "us-east-1"
service = "cloudcontrolapi"
credential_source = "profile"
```

Real, live-fetched counts against the real registry: 1,705 real `AWS::`
resource types, 1,700 successfully translated, 15,678 real top-level
fields. Real execution verified hermetically (`internal/cloudformation/server`'s
own `TestCreateAndDestroy_RealAsyncPollCycle`) — a real create+destroy
cycle against a local fake CCAPI server proving the full async
Create→poll→read / Delete→poll path, never against real AWS (this
project's own standing rule against a live apply).

## Conformance

The `ubiquex` monorepo's own `conformance/` package (UBI-50/UBI-58) can run
its full four-probe adversarial suite against this binary directly --
`conformance/dynamic_provider_live_test.go`, requiring a local
`ubx-provider-dynamic` checkout (`UBX_PROVIDER_DYNAMIC_REPO`, defaulting to
a sibling directory) and real credentials for whichever target provider
(`GITHUB_TOKEN` with `delete_repo` scope for the destroy-honesty probe). See that file's own doc comment
for the full real design, and the `ubiquex` monorepo's own STATE.md for
real findings from the first live run.

## Testing

```
go test ./...
```

stays hermetic (no network) by default. A test with a login runs in a network of its own
(`internal/offline`), in which every address is this machine. A stand-in is behind the
names that a test gives it, and the test fails if something tries any other. The programs
of this machine that have a login, such as `az`, can't be started there. It takes a
Linux where a user can make a namespace. Elsewhere those tests are skipped, and in CI they
fail then. On Ubuntu 24.04 this allows it:

```
sudo sysctl -w kernel.apparmor_restrict_unprivileged_userns=0
```

No test uses a real login, also not a live one. Live validation against real, published
OpenAPI specs is gated separately:

```
UBX_LIVE_VALIDATION=1 go test ./internal/dynserver/... -run TestLive -v
```

### How a provider starts

A provider makes its schema from the specs in the snapshot at every start, and four
are read at a time. Azure is ready after about 6 s with 1.0 GB, Cloudflare after 5 s with
0.5 GB, Google after 3 s with 0.8 GB, and AWS after 2 s with 0.3 GB, on four cores.

### How far each type gets

`internal/circle` takes every type of ubx's own providers, at the versions in
`internal/published/snapshots.txt`, through a create, two reads, a change, a
read, a delete and a last read. The provider is the real binary, and
`internal/standin` answers in place of the API. It is made from the spec in the
snapshot and shares no code with the provider.

`internal/circle/testdata/<provider>.txt` has the step that each type stops at
and why. The test compares with it. A type that gets worse fails, and one that
gets better asks for `-update`.

```
scripts/fetch-schemas.sh /tmp/schemas
UBX_SCHEMAS=/tmp/schemas go test ./internal/circle
UBX_SCHEMAS=/tmp/schemas go test ./internal/circle -update
UBX_SCHEMAS=/tmp/schemas go test ./internal/circle -behind=/tmp/out
```

`-behind` also writes the request that each type stopped with and every other
reason in its way. It takes a few minutes. Without `UBX_SCHEMAS` these tests are
skipped, except in CI, where they fail.

A type that finishes was created with the smallest valid input. That says
nothing about its optional properties. So every provider goes through
a second round with everything that a user can set, tags included, and with a
change of everything that can be changed. `<provider>-full.txt` has how far each
type gets there. A VPC, an S3 bucket and an SQS queue also go through it with a
tag, which is changed and taken away, and with a change that AWS can't make.

Three types of Azure with a password or a secret, two without, and a deployment,
a config map and a namespace of Kubernetes go through more than that, in
`named_test.go`: tags or labels are changed and taken away, optional values are
taken out, a change of what is fixed is refused with nothing sent, and a secret
makes no difference, also if the API shows a mask for it.

Fifteen types of GitHub, Datadog, Cloudflare and DigitalOcean go through it too,
among them a repository, a monitor, a DNS record and a droplet. For those whose ID the
API gives, a create with the ID set is refused with nothing sent, the state has
the ID, and the thing can be adopted by it.

Every type also has changes that are refused: without any value, with nothing to
change, with a login that has no right to read or to change, and a delete that wasn't
planned. The answer has to say that nothing was sent if that is so, and only then.

A type that is made with a PUT is made a second time in the circle. That is
refused with nothing sent, and the thing is as it was.

Some properties are taken only when a thing is created. A plan of a change of one
names it as one that needs a new resource, and an apply refuses it before
anything is sent. A type that has nothing else stops at `no_change`, or at
`nothing_to_change` if the API has an operation for it that ubx has no use for:
it takes nothing that an answer shows, or wants something that nobody knows. The first line of a result file counts both as types that work without
a change: a change is refused, and a destroy and a create do the same.

### Which specs a provider is made from

For Azure and Google a program works it out, and `internal/specs` has what it
found. `<provider>.txt` has the commit of the public repository, every spec that
is used, and under it each thing with its address, its methods and what a create
has to have. `<provider>-left-out.txt` has what isn't used, with a reason for
each. The head of the list counts both.

```
go run ./cmd/spec-list azure                    # the newest commit
go run ./cmd/spec-list -commit <sha> azure      # that one again
```

It reads the tree of the repository and the files it needs, takes about 15
seconds, and gives the same for the same commit. It prints what a new commit
changes: a thing that goes away, one that needs more in its create, and one that
no rule knows yet. The same is in the diff of the list.

**In Azure** each thing comes from the newest stable spec that has its address.
A service can have parts with versions of their own, as disks and virtual
machines do, so the newest folder alone isn't the whole. If a newer version of
the same file doesn't have a thing any more, it is `dropped`. If only a preview
version has it, it is left out and counted.

**In Google** nothing in a document says whether an API is infrastructure. The
documents that are used stay, and a person adds others.

What a person has decided is in `<provider>-rules.txt`, a line for each: what is
shut down and since when, samples, mirrors of other clouds, advertising, and what
is used all the same. A thing of Google that nobody has looked at is `new`, and a
test fails until somebody has.

The addresses in a snapshot have the commit in them and not `main`, so one list
gives one snapshot.

**The other six** have one spec each, and Datadog two, so there is nothing to
choose. `sources.txt` has the address of the newest one and the commit that is
used. AWS has its schemas only as a zip, without a version, so a copy of the zip is
there. In the snapshot is the address of the newest one. A command writes down the
newest commit, or fetches the newest zip:

```
go run ./cmd/spec-list cloudflare
```

DigitalOcean's spec is 2,000 files, and only Redocly can put them together. The command
does that, so for this one it needs `npx` and `git`. What comes out is in
`internal/specs/digitalocean.json.gz`, with the commit in it, and the snapshot is made
from that without either.

All eight are made in the same way, without anything else than the published
snapshot, which has the address of the API and the login:

```
ubx-provider-dynamic --generate-snapshot-group <dir> --group-repo-name azure \
  --group-list internal/specs --prev-snapshot <the published one>
```

A line of `internal/published/snapshots.txt` has the published snapshot, and the
digest of the one that is made after it. `scripts/fetch-schemas.sh` makes that one
from the fixed sources and compares the digest, and the tests use it. So a change that breaks
the generation of one of the eight, or changes what comes out, fails in CI. The digest
is over the members, `identity.json` and `needs`, so the published one has to have the
same. To publish it:

1. Release this provider.
2. In the schema repository, let `hash-watch.yml` pass `--group-list` with the
   `internal/specs` of the release that it builds. Without it the workflow reads the
   newest spec, and for Azure and Google whole specs, and not the things of the list.
3. Run it, and compare `go run ./cmd/spec-list digest <the repository>` with the
   digest here before the tag.
4. Write the new version and commit in `snapshots.txt`. The digest stays, because
   the same is made after it. Run the circle with `-update`: only the first line of
   each result file changes.

A weekly run then changes nothing until this repository has a new list or a new commit.

### What a type is called

The name of a type is in every ledger that has a thing of it. So it comes from
the address of the thing, which an API can't change without breaking everybody,
and never from the name of a schema in the spec. The rule is in
`internal/typename/address.go`:

- The fixed words of the path that the thing is read at, in the singular:
  `/accounts/{account_id}/access/apps/{app_id}` is `cloudflare_access_app`.
- The version isn't in it, and neither is what only says where the thing is, such
  as `/repos/{owner}/{repo}` or `/accounts/{account_id}`.
- In Azure it is the official type after the last `providers/`:
  `Microsoft.Network/virtualNetworks/subnets` is
  `azure_network_virtual_network_subnet`.
- In Kubernetes it is the group and the kind: `kubernetes_apps_deployment`. A
  version that isn't stable is always in it: `kubernetes_scheduling_v1beta1_workload`.
- A word that repeats the one before it goes: `azure_storage_account`.

If two addresses would get one name, the longer names say the place
(`github_organization_ruleset`) or the version (`datadog_v1_downtime`).

`internal/typename/names/<provider>.txt` has the name of every type, its address,
and a word that says why if the name isn't the shortest one of the rule: `place`,
`version`, `known` (people know it that way from another provider), `trap` (the
short name is something else in another provider), `clear` (the address doesn't
say what it is), or `same` (a second address of the same thing, which isn't
used). `fixed.go` explains them.

A name that is in the file stays. `TestNames` fails if a spec renames a type or
has no address for one any more. A type that is new gets the first name that no
other one has, and `-update` writes it down. It never changes or takes out a
line, so a person does that by hand. Two types with one name stop the generation.

```
UBX_SCHEMAS=/tmp/schemas go test ./internal/circle -run Names -update
```

`internal/circle/testdata/<provider>-paths.txt` counts the paths of a spec that
can be read and deleted, and has a reason for each one without a type.

In Google the name has the API in front, and not the project or the place:
`//run.googleapis.com/v2/projects/{}/locations/{}/services/{}` is
`google_run_service`. The address has the host of the API, because two APIs can
have the same path. A version that isn't stable is always in the name
(`google_compute_beta_address`), and so is the older one of two that are. If a
thing is in more than one place, the short name is for the place that people
mean most, and the others say theirs: `google_compute_address` is in a region,
and there is a `google_compute_global_address`.

AWS has a rule of its own (above).

### What a type says of itself

An agent finds a type with the `search` of the `schema` tool of `ubx`, which reads the names and
the descriptions. So every type has a description, and `internal/about` makes it at
each start, from the first of these that says more than the name does:

1. a sentence in `internal/about/words/<provider>.txt`, for well-known types whose spec says nothing
   or something else than what the thing is
2. what the spec says of the schema of the thing
3. the text of the create, without "Creates a new ..."
4. the group that the spec has the operation in, and what it says about it
5. the address and the service: "An agent pool of a managed cluster in Azure Kubernetes Service."

HTML, Markdown, addresses and advice such as "For more information, see ..." are left out. The
words that people use for the types they need most are in the same files and come last:
"Also called GKE cluster, GKE, Kubernetes cluster or K8s cluster." What begins with "to" there
becomes "Use it to open a port." `services.txt` has what people
call a service, such as Azure Cosmos DB for `Microsoft.DocumentDB`.

The search counts a word in a description half as much as one in a name. So more words don't
help if another type has the word in its name, and a word that stands at every type of a service
helps none of them.

`internal/snapshot/testdata/no-words/<provider>.txt` has the types that only have the last of the
five, and a test fails for a new one until somebody has looked at it. The descriptions are in no
snapshot, so a better one needs only a new release of this provider.

### What a stack says to a provider

Each provider has settings, in `internal/settings/providers.go` (ADR 0025). A `!` is
for one that a stack has to have:

| | settings |
| -- | -- |
| AWS | `region`!, `account_id` |
| Azure | `subscription_id`!, `tenant_id` |
| Google | `project`! |
| Cloudflare | `account_id`! |
| GitHub | `owner`!, `server` |
| Kubernetes | `server`!, `namespace` |
| Datadog | `site` |
| DigitalOcean | `team_uuid` |

`ConfigureProvider` refuses a value that can't be one, like a region that isn't
written like one. `account_id` of AWS, `tenant_id` and `team_uuid` are only looked at
there, and compared with the login before the first request.

**Where the API is** comes from them. A snapshot has the address as a template:
`https://cloudcontrolapi.{region}.{domain}`, `https://api.{site}` or `{server}`. The
regions of China have the domain `amazonaws.com.cn`, those of the European Sovereign
Cloud `amazonaws.eu`, and GovCloud the same as the others. The secret regions are
refused. The API of a GitHub Enterprise is at `/api/v3` of its server, and for one at
`ghe.com` at `api.` in front.

**What a setting stands for can be left out of a resource**: `project`,
`subscription_id`, `account_id`, `owner` and `metadata.namespace`. The state has what
was used, so another setting later changes nothing for what is there. A plan of a
change of it names it as one that needs a new resource. Which attributes these are is
in `internal/settings/stands.go`: only the first parameter of a path, by its name and
what is in front of it. An `account_id` in a body can be another account, and stays as
it was. A path of Google that begins with a project, a folder or an organization as
one parameter needs it written, because the setting doesn't say which it is.

Every type of AWS has `aws_region` for this. It isn't called `region`, because five
types have a `Region` of their own. The request goes there and is signed for it.

### What a provider needs, and where it sends

`manifest.json` says it, and the generation makes it:

```
"needs": {
  "environment": ["GITHUB_TOKEN"],
  "talks_to": ["api.github.com"],
  "stays": ["server"]
}
```

`environment` has the variables that the logins of the members read, `talks_to` the
hosts of the members and of what gives a login, and `stays` the settings that can't
change while a stack has a resource of the provider.

A request leaves only to a host in `talks_to` or to one that a setting names, such as
the server of a cluster, and only with `https`. For `localhost` it can be `http`, if
`talks_to` has it, which only tests have. `internal/hosts` decides that before the
login is put on the request. A redirect, and an address in an answer, can only be on
the same host. The libraries that ask for a login get the same list. They can also ask
at the addresses inside a machine or a container of a cloud, such as `169.254.169.254`:
all of `169.254.0.0/16`, and `fd00:ec2::/32` of AWS. Those aren't hosts that somebody
else can have, so nobody declares them.

A snapshot without `needs` sends nowhere else than where a setting says. It has to be
made again.

`TestPlace` in `internal/circle` runs the program with the real addresses and
made-up logins, behind a proxy that is every host. It compares `needs` with the
variables that the program reads and the hosts that it sends to, and a second process
with other settings reads, changes and deletes what the first one has made.

### Where the login comes from

Each provider of ubx has a kind of login that is named like it, and takes it from where
the tools of that provider have it. The first one that is there counts:

| | in this order |
| -- | -- |
| AWS | the chain of its SDK: variables, a profile (keys, a role, single sign-on, a program), a federation, the role of a container or a machine |
| Azure | the variables of an application (a secret, a certificate, a file with a token), the identity of a machine, `az` |
| Google | the file in `GOOGLE_APPLICATION_CREDENTIALS`, the file that `gcloud auth application-default login` writes, the metadata server. The file can have a key, the login of a person or a federation |
| GitHub | `GH_TOKEN`, `GITHUB_TOKEN`, `gh auth token`. For a GitHub Enterprise Server `GH_ENTERPRISE_TOKEN`, `GITHUB_ENTERPRISE_TOKEN`, `gh auth token --hostname` |
| Kubernetes | the context in the kubeconfig whose cluster is at `server`, and in a cluster its service account |
| Cloudflare | `CLOUDFLARE_API_TOKEN` |
| Datadog | `DD_API_KEY` and `DD_APP_KEY`, or the names with `DATADOG_` |
| DigitalOcean | `DIGITALOCEAN_TOKEN`, `DIGITALOCEAN_ACCESS_TOKEN` |

**It is looked for when the first request needs it.** A provider starts, gives its
schema and answers a plan without one. If there is none, the error says what
to do, and a change has the mark for "nothing was sent".

**It is renewed** four minutes before it ends, or after three quarters of its time if
that is short. If who gives it is away for a moment, the old one is used to its end. If
the API doesn't take one any more before that, a new one is looked for, and if there is
another one the request goes out once more.

**The account is compared** each time that a login is found, if a setting names one. AWS
is asked `sts:GetCallerIdentity` in the region of the stack, which every login may ask. A
token of Azure has its tenant in it. DigitalOcean is asked `/v2/account`, for which a
token with scopes needs `account:read`. With another account nothing is read and nothing
is changed, and the error names both. `az` can have logins for more tenants, and is asked
for the one of the stack if it gives another one.

**It goes only to its own cloud**, whatever a snapshot says: a token of Azure to
`management.azure.com`, one of Google to an API of Google (`pubsub.googleapis.com`, or
`pubsub.europe-west1.rep.googleapis.com`, and not `x.storage.googleapis.com`, which is
the bucket of whoever has `x`), one of GitHub to `api.github.com`, and one for a GitHub
Enterprise or a cluster to the server of the settings. The variables of these logins
don't go anywhere else with `api_key_header` or `oauth2_client_credentials` either.

**A program that gives a login**, such as `az`, `gh` or the one in a kubeconfig, has the
variables of the provider and no others, and those that the kubeconfig names. So
`aws eks get-token` finds a profile, and doesn't find keys that are only in
`AWS_ACCESS_KEY_ID`: `ubx` gives those only to the provider of AWS. A file of Google that
names a program is refused.

**The certificate of a cluster** is checked against the `certificate-authority` of the
kubeconfig, or the one of the service account. `insecure-skip-tls-verify` doesn't count,
because the login would go to whoever answers. kind, minikube, k3d and Docker Desktop
write their certificate into the kubeconfig. If a cluster is reached by a name that isn't
in its certificate, `tls-server-name` in the kubeconfig says the one that is.

**Nothing of a login is in what a provider says.** The texts of `internal/auth` have only
the code of an error, and never the text of an answer. An API can say a request back, so
`internal/secret` knows each part of a login that was found and takes it out of all
errors, warnings and the log. A state stays as the API gives it.

The library of Azure and the one of Google make the program 7.8 % larger, with the code
around them (25.2 MB, stripped). client-go alone would have been 16 %, so the kubeconfig
is read in `internal/auth/kubernetes.go`. What isn't supported there is refused, and not
skipped.

A login of the hosted service comes later. It is another way to find one, and all of the
above stays.

### Which operation creates a type

The create is a POST to the collection that the thing is in, or a PUT to the path
of the thing itself. What is further away counts only by the list in
`internal/resourcemap/create.go`. An operation that restores, copies or renames
something also answers with the thing, and doesn't count. The operations are read
in a fixed order, so every start has the same types with the same operations.

Some creates of Cloudflare take a list. They get a list of one, if the answer
then has one thing with its ID. If it has two all the same, the end isn't known.

One type has a rule of its own, in `internal/dynserver/repository.go`: a
repository of GitHub. If its owner is an organization, it is made at
`/orgs/{org}/repos`. If it is the account of the login, it is made at
`/user/repos`. Two reads find that out. For any other owner the create is refused
with nothing sent.

### An ID that the API gives

The last parameter of the path that a thing is read at is computed if the API
gives it. A user can't set it, and to take over what exists is an adoption. The
parameters before it are required, but for the first one if a setting has it.

A spec has no word for who gives an ID. The rule is in
`internal/dynserver/given.go`. The stand-in has its own in
`internal/standin/who.go`, and `TestWhoGivesTheID` compares them for every type.
Where they differ, somebody has looked, and the test has the list.

If the user gives the ID, it can be in the address and in the body under two
names: a repository is read at `/repos/{owner}/{repo}` and created with a `name`.
The user writes it once, where the thing itself has it, and the address is made
from that. So a repository has a `name` and no `repo`, and everything in
Kubernetes has its `metadata.name` and `metadata.namespace` and no `name` and
`namespace` beside the metadata (`internal/dynserver/own.go`).

A new name in a change is what the thing is called after it, if a change takes
one. An ID never changes, and neither does what the spec says cannot be updated,
like the name of a thing in Kubernetes.

If the API made a thing and the answer has no ID, that is an error that says so
and what the answer had. The thing is there, and `ubx` doesn't know it.

`identity.json` of a snapshot has the attributes that the read path is made from,
for every type with an OpenAPI spec or a Discovery document. For AWS it has the
identifier of the type and `aws_region`. The engine finds a thing with them. A dot is
for an attribute inside an object: a config map has `metadata.namespace` and
`metadata.name`. The engine records an object with only those two in it, and
somebody who adopts a config map writes the same:
`{"metadata": {"name": "a", "namespace": "b"}}`. A snapshot that was
generated before this has no such file, or one without these types, so a release
of this provider needs new snapshots.

### What an answer is wrapped in

Cloudflare answers with the thing in `result`, and DigitalOcean with a droplet in
`droplet`. A resource has the attributes of the thing, and none of what is around
it. If the request has the same wrapper, it belongs to the resource and stays, as
`data` does at Datadog. This comes from the spec (`internal/dynserver/thing.go`),
and there is no list of providers.

An answer with `success: false` is an error with the text of the API, also with a
200.

### Which properties have an attribute

`testdata/<provider>-attributes.txt` counts the properties that the requests and
the answers of the offered types have in the spec, and those without an
attribute, by reason. The stand-in reads the spec for it, and not the translator.
A number that changes fails the test in both directions. `-update` writes it.

An object has its own properties, those of every part that it is put together
from (`allOf`, however deep), those of its branches (`oneOf`, `anyOf`) and those
of its kinds. In Swagger 2 a base with a `discriminator` doesn't say which kinds
it has. The provider looks for the schemas that have the base in their `allOf`.
All of it is in `internal/schema/object.go`.

If one property is in two places, the rule depends on where:

- The object's own counts before that of a part.
- All parts hold at once. Objects, and lists of objects, have what each part
  says. If that isn't possible, the later part counts, unless it says less than
  the earlier one.
- That of a part counts before that of a branch.
- Only one branch holds, and nobody knows which. The attribute has what all of
  them have inside of the property. If they can't agree on a type, it is open
  (dynamic).

A property that only a change takes has an attribute too, like `archived` of a
repository at GitHub. A create that has one is refused with nothing sent, and a
change after it can set it. A second word for the name, like `new_name` of a
label, has none.

An object, a list of objects and a map of them are nested attributes, and each
attribute in them says whether the user has to set it, can set it, or only the
API does. A list in a list has no place for that. What is inside itself is open
where it comes again.

A list or a map with open elements is open as a whole. The elements can be a text
and a number, and `terraform-plugin-go` refuses two types in one list.

### What an answer has in another form

A droplet is created with the slug of its region, and an answer has the region as
an object. An attribute has one type, so there are two: `region` is what a
request takes, and `region_shown` is what the API shows. The same goes for a
Cloudflare zone and its account, and for roles that are IDs in a request.

What the user wrote stays in `region` until the region that the API shows is
another one. Then `region` is that one's slug, or its ID or name, whichever has
the type that the request takes. After an adoption it comes from there too. If
the object has nothing like that, `region` stays empty.

### What is a secret

For an attribute that the schema calls sensitive, `ubx` takes only the name of a declared
secret, and the plan, the page and the ledger have a fingerprint in the place of the
value. For any other the value is there in clear, and a ledger can't be changed
afterwards. So if in doubt, it is a secret. What a server makes and shows counts too, like
a connection string.

- What the spec calls a secret is one: `x-ms-secret`, `x-sensitive` and others like them,
  and `format: password`. `writeOnly` alone says nothing.
- The lists in `internal/sensitive/lists` have the rest. A line says `secret` or `none`, a
  type and a path.
- A spec can be wrong, as Azure's is about the ID of a workspace. A `none` for one type and
  one path with a reason, `# the ID of the workspace`, wins over its mark.
- An attribute whose name sounds like a secret has to be on a list, and the generation of
  a snapshot fails until it is. The words are those of `core/secretnames.go` in `ubiquex`.

An object isn't marked itself, but everything in it that can hold a secret. A number, a
flag or one of a few words that the spec lists never does. Nothing can be said of what is
in an open value, so if there is a secret in it, all of it is one.

What an address is made from can't be a secret, because a read gets no secret from `ubx`.
`datadog_shared_dashboard.token` is such a one. The variables of a function, a
container or a virtual machine are none either. Every ordinary one would need a declared
secret, and these services can name one from a secret store.

### What only the server sets

Nobody can set what a spec marks with `readOnly`. Kubernetes has no such mark, and others
leave it out here and there. So a description counts that says it in fixed words, such as
"Populated by the system. Read-only.", and `internal/owned/lists` has the rest.

Some of it changes with nobody doing anything: the `resourceVersion` of Kubernetes, its
`managedFields`, its `generation` and every `status`. `ubx` would call that drift. So a read gives
back what the state has for these, and a value from now only where the state has none.
What `ubx state` shows for a status is from the last create or change. The `uid` is the
one of now, because another one means that somebody made the thing anew.

`kubectl apply` keeps the whole thing once more in the annotation
`kubectl.kubernetes.io/last-applied-configuration`, and for a Secret that is its data in
clear. No state has this annotation, no change takes it away from the thing, and a config
with it is refused.

### What a change sends

This is about every provider but Google and AWS. Google has a part of its own
below.

For a type with an OpenAPI spec, a change goes to the operation that can say all
of it. A PATCH has only what is different. In Azure and in Kubernetes it is a
JSON merge patch, and a null in it takes something out. A PUT has the whole. In
Azure it is the first choice if something is taken out. If no operation has a
place for a part of the change, all of it is refused with nothing sent.

Where a request takes only one value, it gets that one, also if a change has
another than the create, as for `data.type` in Datadog. An object that has to be
there and has nothing for a user to set is sent empty, and so is a body that a
delete has to have and that the spec says nothing about.

What an answer has for a `writeOnly` property or an `x-ms-secret` is never the
value. The state keeps what was sent, so somebody who changes a password
elsewhere isn't seen. The same goes for what a request takes and the answer to a
read doesn't have in its schema, like the password of a certificate in Azure or
the value of a secret in GitHub, in the elements of a list too. If the API shows one all the same, that counts.

AWS takes what it never shows only as a whole, and refuses a patch with something in it
that is fixed at creation. If such a part is also required, as the queue of an ActiveMQ
broker is for a pipe, no change of what it is in can be sent. The plan then names it as
one that needs a new resource. The identifier of a type of AWS is always fixed, also
where AWS doesn't list it as that.

### A create never makes two

If the connection is lost after a POST, nobody knows whether the API made the
thing. The provider sends a create again only if the API surely didn't make it:
no connection came about, or the answer is a 429, or a 503 with `Retry-After`.
Otherwise the end isn't known, and `ubx` hears that (`internal/restexec/making.go`).
A PUT to the address of the thing makes the same one again, so it is sent again.
AWS gets a `ClientToken`, and makes one thing of two requests with the same one.
So do many creates of Google, with a `requestId`. Each create has its own, and
every attempt of it has the same.

### When nothing was sent

If a create, a change or a delete is refused before a request for it left, the answer
says so: `Private` is `{"ubx":{"sent":false}}`, beside the error (`internal/unsent`).
`ubx` then records it as failed, and it can be planned again without a look at the
API. Reads may have been made. Every other error has no mark, also when the API
refused the request, because a mark that is wrong could make two of something, and
one that is missing only costs a look.

There is one refusal with nothing sent that has no mark either. A create with a PUT
reads first, and the API can answer that what the new thing is in doesn't exist. If
that was made a moment ago in the same change, `ubx` tries the create again, and it
does that only without the mark.

The circle compares the answer to every change of every type with the requests that
the stand-in got.

### When something is there already

Azure makes a thing with a PUT on the address of the thing itself, and such a PUT
overwrites what is there. So a create with a PUT reads the address first, for
every provider. If something is there, nothing is sent, and the error says that
it exists and can be adopted. If the read fails, nothing is sent either. If the
API knows `If-None-Match`, the PUT has it, in case somebody else is faster.

Some things are there from the start, like the settings of a server that has
only one of them. A create of one is refused in the same way, and it can be
adopted.

### When a change needs an ETag

Some operations of Azure require `If-Match`. They get the ETag of the last read,
which the engine makes right before the change. If somebody changed the thing
since then, the API refuses it. **If no ETag is known, the request has
`If-Match: *`, and it can overwrite what somebody else did meanwhile.** That is
so if no answer of the API has an ETag, and only where the header is required.

### When the API goes on after its answer

A create, a change and a delete come back when the work is done. The provider
waits up to two hours, for AWS as well (`internal/wait`), and there is no setting
for it. A `Retry-After` is followed. In Azure an operation says where to ask in
`Azure-AsyncOperation` or `Location`, and the state is what a read shows after
the end. A delete in Kubernetes is done when a read finds nothing.

In Google the answer itself is an operation. It has `done`, or a `status` that is
`DONE` at the end, and the document has a place where one can ask for it: in the
same project, in the zone, or everywhere. If it has an error at the end, it has
failed, and what counts for the state is a read.

The address in such a header is a whole one. A login is only sent to the host of
the provider, so another host is an error, and nothing is sent there.

An operation that fails is an error with the text of the API. If the connection
is lost on the way, the provider goes on asking. If it can't, it says that the
end isn't known, and `ubx` looks what is there.

### What is Google's own

Google describes its APIs in Discovery documents. `internal/discoverydoc` makes
an OpenAPI document of one, and everything after that is the code that the other
providers have. What OpenAPI has no word for is in an extension at the operation
(`own.go`):

- The methods of a thing are together in a Discovery document, so a read, a create
  and a delete stand at one address, also if one of them is sent elsewhere.
- The `name` of a thing is its whole path. The user writes the project, the place
  and the ID, each once, and the name is only shown.
- The ID of a new thing goes into the query (`serviceId`), into the body, or beside
  the thing in the body. If the API makes it up, it is computed. The document
  doesn't say which it is, so `openapi.go` has the rule, with Google's guide for it
  (https://google.aip.dev/133), and a short list of what no text says.
- Nothing in a document says that a property is required. The descriptions do, in
  fixed words at the beginning: "Required.", "Output only.", "Immutable.",
  "Input only." (`marks.go`). Words in the middle of a text don't count.
- Compute doesn't write "Required.", and has a list of methods at a property instead
  (`annotations.required`). It counts if one of them makes something.
- A number of 64 bits is a text, as it is in the JSON.
- Some things aren't made and deleted. A version of a secret is added to its secret
  and destroyed, and a read then shows `DESTROYED` for ever, which counts as gone. A
  service is enabled for a project and disabled. A bucket gets Firebase and loses it.
  If a service is enabled already, a create is refused like any other that would take
  something over.

### What a change of Google sends

`changes.go` reads from a document how an API wants to hear a change, and
`internal/dynserver/sends.go` sends it. A PATCH is the first choice, and an
`update` comes after it.

- **With a mask** a request has the paths of what differs, and only that in its
  body. What is taken out is in the mask and not in the body. A path doesn't go
  into a list or a map.
- **A PATCH without a mask, and its text says that it is a merge patch,** or the
  API is one of the older JSON ones: a JSON merge patch, and a null takes something
  out.
- **A PATCH without a mask, and nothing says how it is read:** each property at the
  top that differs, as a whole, and a null for one that is taken out. That is right
  if the API merges, and also if it puts one property in place of the other. It is
  wrong if the API puts the body in place of the whole thing.
- **An `update`, and a PATCH that says that it overwrites:** all that is there, with
  the change in it. What the schema doesn't know stays in it.
- **A cluster and a node pool of GKE** take one change in a request. They go one
  after the other, each to its end. If one fails, the error says what was done, what
  failed and what wasn't sent.

There is a read right before each request. If something that the change touches is
another value there than the one `ubx` knows, nothing is sent. If something else
differs, that is no reason to stop, and it stays as it is. The `etag`, the
`fingerprint` or the `metageneration` comes from that read, so an API that knows one
refuses the change if somebody was faster.

Some methods say in their text that they change only certain fields. What isn't
among them is fixed at creation. What has a method of its own (`setLabels`,
`setSize`) and isn't in the ordinary change is refused with the name of the method,
and nothing is sent. Somebody has read those texts (`onlyThese` and `notThese`), and
`internal/discoverydoc/testdata/read.txt` has them. If Google changes one, a test fails.

Compute gets `mostDisruptiveAllowedAction=REFRESH`. So it refuses a change of a
machine that takes a restart, because nobody approved one.

The engine removes the key of a value that is taken out, and the provider hears of
an unknown value for it. For Google that means taken out (`takenOut` in
`sends.go`). For the other providers it means that the value stays.

### Who may do what at Google

Google keeps the rights to a thing in a policy on the thing itself. The policy is always
there, it is read whole and written whole, and everybody's rights are in it. `ubx` has a type
for one member with one role: `google_storage_bucket_iam_member` is a right to a bucket,
and `google_resource_manager_project_iam_member` one to a project. There is none for a
whole policy or a whole role, because one mistake with it locks everybody out.

`internal/discoverydoc/policy.go` finds the things that have a policy, and
`internal/dynserver/member.go` reads and writes it. All of a right is fixed at creation,
and all of it together finds it, so one that is there can be adopted.

- **A create** reads the policy, puts the member in and writes it with the `etag` of the
  read. **A delete** takes only that member out, and a binding that has nobody left.
  Everything else goes back as it came, also what this program doesn't know.
- If the member has the role already, the create is refused, because a destroy later would
  take away a right that somebody else has given. The answer has the lookup to adopt it.
- Changes of one policy go one after the other. If somebody else was faster, Google refuses
  the write, and all of it begins again with a new read, up to 12 times with a pause. If a
  write got no answer, the next read says whether it was done.
- Every read asks for version 3 of the policy. Without that the conditions of others are
  missing in the answer, and the write would take them away. An API that can't be asked, as for an
  object in a bucket, has no `condition`, and a write is refused if somebody's right there has one.
- Google writes an email in small letters, and a scan doesn't call that drift. A member that
  begins with `deleted:` isn't the account that has the email now.

An API of which the list has nothing but a policy, like the one of billing accounts, is in it
for that (`keep` in `internal/specs/google-rules.txt`).

### What isn't offered

A type that the API can't create, read or delete isn't offered. Without a delete
`ubx` would say that something is gone, and it is still there. Neither is one
where the API wants something for it that nobody can know:

- a query parameter that has to be there for a create, a read or a delete, and
  the spec doesn't say which of its values is meant
- a body for a read or a delete with something in it
- a create that takes no JSON, or of which the spec doesn't say that it is an
  object
- a create that takes a list and answers with something else, a list that
  replaces all there are, or a list in the place where a read shows one thing
- an ID or a key that the API makes up, and the spec has it in no answer
- a secret that only the answer to the create has, like the one of a
  `digitalocean_spaces_key`. No read shows it, and `ubx` has no place for it yet

These are rules in `internal/dynserver/offered.go`, and there is no list of
types. The one exception is a secret that a type is of use without, and those types
are in `internal/dynserver/once.go` with the reason. If a later spec says more, the type is there. The generator notes each
one, and the provider says the reason to whoever asks: "the API has no way to
delete it". A thing whose read isn't JSON, like the script of a Worker, is no
type at all.

## Constraints

- Never self-merge.
- No em dashes.
- Real tests, no transport-level mocking.
- Every claim verified against real, current source and real specs, not
  memory.

<!-- README-GEN:BEGIN -->
## Links

- Docs: https://docs.ubiquex.io
- Internals (architecture and design): https://github.com/Ubiquex/ubiquex-internals
- Linear board: https://linear.app/ubiquex
<!-- README-GEN:END -->
