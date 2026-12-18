# werft

Disposable test VMs from stock images, on one Linux workstation with libvirt. Built for agents first: get a VM, reach it over SSH, test something in it, give it back.

## Requirements

- Linux with libvirt 11.4 or later (`qemu:///system`), and the user in group `libvirt`
- OpenSSH client; `virt-viewer` for `--view`

## Install

Install a release with mise, or with Go. [CHANGELOG.md](CHANGELOG.md) says what changed in each
release.

```sh
mise use -g github:hk9890/werft@X.Y.Z               # a version from the releases page
go install github.com/hk9890/werft/cmd/werft@latest   # version prints "dev"
```

To verify a release archive, download it with its `werft_X.Y.Z_checksums.txt` and
`werft_X.Y.Z_checksums.txt.bundle`, then check the checksum, the signature (cosign 3.x) and the
build provenance:

```sh
sha256sum --ignore-missing -c werft_X.Y.Z_checksums.txt
cosign verify-blob --bundle werft_X.Y.Z_checksums.txt.bundle \
  --certificate-identity https://github.com/hk9890/werft/.github/workflows/release.yml@refs/tags/vX.Y.Z \
  --certificate-oidc-issuer https://token.actions.githubusercontent.com werft_X.Y.Z_checksums.txt
gh attestation verify werft_X.Y.Z_linux_x64.tar.gz --repo hk9890/werft
```

To build from source, see [CONTRIBUTING.md](CONTRIBUTING.md).

## Usage

```sh
werft images                       # which images and tiers exist
werft lease ubuntu-26-04           # boot a plain lease; prints its id and ssh command when SSH answers
werft run <id> 'uname -a'          # run a command in it
werft release <id>                 # destroy the VM, its disk and its key
```

The images come from build VMs that you install once and seal: see
[build VMs](docs/user-guide/build-vms.md). Point an agent at `werft guide`; it prints how an agent
leases, uses and releases a VM.

Every command takes `--json` and then prints one JSON document on stdout. `werft help <command>`
shows the flags; `werft help`, or `werft` with no command, lists the exit codes.

For zsh completion of commands, VM names, reset points, images and lease ids, add
`source <(werft completion zsh)` to `~/.zshrc`.

## Further reading

- [User guide](docs/user-guide/README.md): every user-facing page, indexed by task
- [CONTRIBUTING.md](CONTRIBUTING.md): build from source and propose a change
- [SECURITY.md](SECURITY.md): report a vulnerability

## License

MIT, see [LICENSE](LICENSE). The licenses of the linked modules are in
[THIRD_PARTY_LICENSES](THIRD_PARTY_LICENSES).
