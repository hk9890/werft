# werft user guide

werft manages libvirt VMs on one Linux workstation. Agents and people get a disposable VM from it,
test something in it, and give it back. To install werft, see the [README](../../README.md#install).

An agent needs none of these pages: `werft guide` prints how an agent leases, uses and releases a
VM, and it matches the installed version.

## Find it by task

| I want to… | Read |
|---|---|
| Know what a build VM, a stock image, a tier and a lease are | [Concepts](concepts.md) |
| Know what werft does not do | [Concepts, "What werft is not"](concepts.md#what-werft-is-not) |
| Get a disposable VM, use it, and give it back | [Leases](leases.md) |
| See which VM uses the memory, and how much is free for a lease | [Leases, "Capacity"](leases.md#capacity) |
| Know what a lease can reach, and which secrets it holds | [Leases, "Access and trust"](leases.md#access-and-trust) |
| Start, stop, save and roll back a VM I installed | [Build VMs](build-vms.md) |
| Rehearse a full install of a machine | [Build VMs, "Provision"](build-vms.md#provision) |
| Make a stock image, refresh it, or delete old versions | [Build VMs, "Stock images"](build-vms.md#stock-images) |
| Write a recipe for `werft provision` | [Recipes](recipes.md) |
| Start my own program when a lease does not fit in memory | [Configuration, "Memory pressure"](configuration.md#memory-pressure) |
| Change a default, store a password, or find a file werft wrote | [Configuration](configuration.md) |

`werft help` lists every command and the exit codes. `werft help <command>` shows the flags. Every
command takes `--json` and then prints one JSON document on stdout.
