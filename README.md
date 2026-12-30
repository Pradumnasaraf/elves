# Elves

Elves tries every outdated npm dependency of a GitHub repository on a
locked-down [Fly.io Sprite](https://fly.io/docs/sprites/), repairs the code
when an upgrade breaks the tests, rejects any package that misbehaves, and
opens a pull request for each upgrade that comes out clean and passing.

Your dependencies run code on your machine the moment you install them.
Elves runs that code somewhere it cannot hurt you, and watches what it does.

## How it works

Elves uses two Sprites:

| Sprite | Runs | Holds |
|---|---|---|
| **brain** (`elves-brain`) | the agent and Claude Code | a GitHub connector, your Claude login, a token for the bench only |
| **bench** (`elves-lab`) | `npm install` and `npm test`, untrusted code | nothing |

For each upgrade, the agent:

1. Starts the bench from a checkpoint of the project with its current
   dependencies installed. The bench's network policy allows the package
   registries and nothing else.
2. Installs the new version and runs the tests.
3. If the tests fail, gives the failure to Claude Code on the brain. Claude
   has file tools only, no shell, and edits the brain's copy of the source.
   Elves copies the edits to the bench and runs the tests again, up to
   `-fixes` times.
4. Rolls the bench back to the checkpoint.

An upgrade is **quarantined** if, during install or tests, it wrote outside
the project (for example `~/.bashrc`) or tried to reach a host the policy
refuses. Elves reads the refusals from the Sprite's egress audit. Quarantined
and broken upgrades get no pull request.

GitHub is reached only through the Sprites GitHub connector: the token stays
with Fly.io, and neither Sprite ever holds it.

## Run it

```sh
fly sprites create elves-brain
fly sprites create elves-lab
```

In the Fly.io dashboard, connect GitHub under Sprites → Connectors and allow
the Sprite `elves-brain`. Log in to Claude Code on the brain
(`fly sprites console -s elves-brain`, then `claude`). Give the brain a token
that can act on the bench and nothing else:

```sh
fly tokens create sprites --sprite elves-lab --expiry 72h
```

Store it on the brain as `SPRITES_TOKEN`, copy the `elves` binary there
(`GOOS=linux GOARCH=amd64 go build ./cmd/elves`), and run:

```sh
elves -try ./vendor/tinselog-2.0.0.tgz Pradumnasaraf/elves-demo
```

| Flag | Default | Meaning |
|---|---|---|
| `-bench` | `elves-lab` | the bench Sprite |
| `-fixes` | `2` | how many times Claude may try to repair a failing upgrade |
| `-try` | | a package to try adding: `name@version` or `./path/name-version.tgz`; repeatable |
| `-dry-run` | off | report only, open no pull requests |
| `-report` | | also write the report to this file |

## Limits

- npm projects only, tested one upgrade at a time.
- A package that waits until it runs in production, or that behaves only
  when it is not watched, is not caught. Elves raises the cost of an attack
  at install and test time; it does not prove a package safe.
