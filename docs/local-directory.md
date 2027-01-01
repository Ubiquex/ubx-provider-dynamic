# Try the providers before they are published

One command puts this provider and the snapshots of all eight providers into a directory,
and `ubx` takes them from there. It works on macOS and Linux. You need Go and git, and about
300 MB of disk for it and as much again while it works.

## 1. Make the directory

```
git clone https://github.com/Ubiquex/ubx-provider-dynamic
cd ubx-provider-dynamic
go run ./cmd/local-mirror ~/ubx-local
```

It takes one to five minutes. It fetches the published snapshots and the specs of the providers
from GitHub, and no login is used. At the end it prints a version, such as
`0.0.0-local-e53bc5316178`, and two variables:

```
export UBX_SCHEMA_MIRROR='/Users/you/ubx-local/schemas'
export UBX_DYNAMIC_PROVIDER_MIRROR='/Users/you/ubx-local/programs'
```

The version has the commit in it, and all eight have the same one. Nothing is published as
0.0.0, so nobody can take it for a release. If the checkout has changes that aren't
committed, the version says so and is another one each time.

Run the command again after a `git pull`. The older version stays beside the new one, so a stack
that has it still works. To get rid of everything, delete the directory.

## 2. Get ubx

```
git clone --recurse-submodules https://github.com/Ubiquex/ubiquex
cd ubiquex
go build -o ~/ubx-local/ubx ./cmd/ubx
```

## 3. Give it to your agent

An agent starts `ubx mcp` itself, and doesn't always see the variables of your terminal. So
they go into its settings. For Claude Code that is a file `.mcp.json` in the directory
that you start it in:

```json
{
  "mcpServers": {
    "ubx": {
      "command": "/Users/you/ubx-local/ubx",
      "args": ["mcp", "--serve", "/Users/you/my-stack"],
      "env": {
        "UBX_SCHEMA_MIRROR": "/Users/you/ubx-local/schemas",
        "UBX_DYNAMIC_PROVIDER_MIRROR": "/Users/you/ubx-local/programs"
      }
    }
  }
}
```

`/Users/you/my-stack` is an empty directory for the new stack. Make it first.

**Tell the agent the version.** For example:

> Begin a stack called try with the provider ubiquex/aws at version
> 0.0.0-local-e53bc5316178, in the region eu-central-1.

If you leave it out, `ubx` takes the newest published one, because it never chooses a
version like this by itself. You see the version on the page where you approve the
settings.

Then ask which types there are for a Kubernetes cluster, for example. That needs no login.
Each provider needs some settings:

| | settings |
| -- | -- |
| `ubiquex/aws` | `region` |
| `ubiquex/azure` | `subscription_id` |
| `ubiquex/google` | `project` |
| `ubiquex/cloudflare` | `account_id` |
| `ubiquex/github` | `owner` |
| `ubiquex/kubernetes` | `server`, the address of the cluster |
| `ubiquex/datadog`, `ubiquex/digitalocean` | none |

A login is only needed for what reaches the provider's API, such as an apply. The
[README](../README.md#where-the-login-comes-from) says where each provider looks for it. An apply
makes real things, and they can cost money.

## If something is wrong

- `ubx` says that it is running the program "from UBX_DYNAMIC_PROVIDER_MIRROR, where nothing checks
  that it is that release". That is right: you have made it yourself.
- The command stops with a digest that is another one than in `snapshots.txt`. Then a
  snapshot came out in another way than in CI. Please report it, with the output.
- The command was stopped, and the directory has a folder `making-...`. Delete that and
  run it again. What was done already stays.
