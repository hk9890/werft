# Documenting

How werft writes its own docs. The generic standard is `instruction-writing:writing-project-docs`,
which the review applies ([REVIEWING.md](REVIEWING.md#docs-in-the-same-pr)). This file holds only
the local delta. Where the two conflict, this file wins.

## Language and citation

- Write in ASD-STE100 Simplified Technical English: short sentences, one instruction per line, active voice.
- Cite code by path and symbol, for example `internal/virt/libvirt/uefi_reset_live_test.go`
  and `TestUEFIResetPointRestoresNVRAMAndDisk`. Do not cite a line number.
- Cite a command as a mise task (`mise run test:live`) when `.mise.toml` has one.
- Use the generic values of [CODING.md, "Generic values"](CODING.md#where-code-goes) in docs too.

## Docs outside the canonical set

- [user-guide/](user-guide/README.md) owns what a user of werft does and sees. Write it for someone
  who installed werft and never opens this repository: no source path, no symbol, no `mise` task.
  Name a file or a key only when the user opens or sets it. One exception:
  ["Where werft keeps state"](user-guide/configuration.md#where-werft-keeps-state) lists every
  file werft writes, because OVERVIEW.md and MONITORING.md link to it.
  [cmd/werft/guide.txt](../cmd/werft/guide.txt) owns what an agent that leases a VM needs; link to
  `werft guide`, and do not repeat it.
- [CHANGELOG.md](../CHANGELOG.md) owns what changed for the user in each release; its section is
  the release text on GitHub. [RELEASING.md](RELEASING.md#what-goes-in-the-changelog-section)
  owns the rules for writing it.
- [SECURITY.md](../SECURITY.md) owns how to report a vulnerability, the supported versions, and
  the security scope.

## What has no doc

- How a mechanic works and why: the doc comment of its package or symbol. A design document restated
  the code, and nearly every code change had to edit both.
- A decision that is hard to reverse: a record in [decisions/](decisions/). The scopes that werft
  refuses are in [user-guide/concepts.md](user-guide/concepts.md#what-werft-is-not).
- An open question, a work item, a plan step or a roadmap: an issue
  ([CHANGE-WORKFLOW.md](CHANGE-WORKFLOW.md#issues)). The docs hold the target state, not the backlog.

## Before you land a doc change

Run `mise run docs:check`; `mise run quality` runs it too. It fails on:

- a relative link or `#anchor` that resolves to no file or heading;
- a `mise run` of a task that `.mise.toml` lacks;
- a backticked path under `cmd/`, `internal/`, `docs/`, `examples/`, `scripts/` or `.github/` that
  does not exist.

It reads no path in `CHANGELOG.md`, which is history.

Check by hand:

1. Every symbol you cited exists: `rg -n '<symbol>' cmd internal`.
2. Every command you wrote that is not a `mise run` runs.
3. Every path outside those directories, or not in backticks, exists: `ls <path>`.
