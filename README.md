# Elves

Elves tries every outdated npm dependency of a GitHub repository on a
locked-down [Fly.io Sprite](https://fly.io/docs/sprites/), repairs the code
when an upgrade breaks the tests, rejects any package that misbehaves, and
opens a pull request for each upgrade that comes out clean and passing.

Your dependencies run code on your machine the moment you install them.
Elves runs that code somewhere it cannot hurt you, and watches what it does.

[![Elves demo: a real run on Fly.io Sprites quarantines a bad package and opens two pull requests (1:27)](docs/demo.jpg)](https://youtu.be/QmvzDkixnWk)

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

An upgrade is **quarantined** if, during install or tests, it:

- wrote anywhere on the bench's disk outside the project, npm's cache and
  temporary folders (for example `~/.bashrc`). Elves compares inode change
  times against a start time kept on the brain, so a package cannot hide a
  write by resetting timestamps or deleting a marker;
- changed `package.json` beyond its own entry, such as adding a script or a
  dependency;
- tried to reach a host the network policy refuses. Elves reads every refusal
  from the Sprite's egress audit after the last trial, and blames each one on
  every trial running at that moment.

Quarantined and broken upgrades get no pull request. Each pull request is
built on the exact commit Elves tested, so it shows conflicts instead of
undoing newer work.

Claude sees test output written by untrusted code. It runs without the
Sprites token in its environment, may not read the brain's credential files
or `/proc`, and is told to treat that output as data.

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
(`GOOS=linux GOARCH=amd64 go build ./cmd/elves`), and run it on the brain:

```sh
elves -try ./vendor/tinselog-2.0.0.tgz Pradumnasaraf/elves-demo
```

| Flag | Default | Meaning |
|---|---|---|
| `-bench` | `elves-lab` | the bench Sprite |
| `-fixes` | `2` | how many times Claude may try to repair a failing upgrade |
| `-try` | | a package to try adding: `name@1.2.3` or `./path/name-1.2.3.tgz`, exact versions only; repeatable |
| `-dry-run` | off | report only, open no pull requests |
| `-report` | | also write the report to this file |

## Limits

- npm projects only, tested one upgrade at a time.
- `package-lock.json` is taken from the bench as npm wrote it; Elves checks
  `package.json` but not the lockfile's resolved URLs.
- A package that waits until it runs in production, or that behaves only
  when it is not watched, is not caught. Elves raises the cost of an attack
  at install and test time; it does not prove a package safe.
