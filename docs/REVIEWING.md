# Reviewing

The local review rules of werft. Call the Skill tool with `project-review:project-review-change`
for the generic lens; this file holds only the local delta. Where the two conflict, this file wins.

## What to prioritise

- **Build VMs**: a finding under [Host safety](#host-safety) is blocking.
- **Agent contract**: a change that breaks one rule of [Agent contract](#agent-contract) is a
  blocking finding. Agents parse the output and the exit code; a break fails them silently.
- **Destructive order**: a pipeline step that can change a VM before preflight ends is a blocking
  finding.

## Agent contract

Agents run werft with no terminal and parse what it prints. The mechanisms are in
[CODING.md, "Where code goes"](CODING.md#where-code-goes). Check each command the diff adds or
changes:

- **JSON**: flag a write to stdout under `--json` other than the one result document.
- **Exit codes**: flag a changed code for an existing kind, or a new kind without its entry
  in `exitCodes` and `cmd/werft/guide.txt`.
- **No prompt without a TTY**: flag a question that reads stdin directly instead of using the
  confirmation mechanism, and a refusal that does not name the flag that gives the confirmation.
- **Secrets**: flag a secret in argv of any process, in a log line, in an error message, or in
  JSON. JSON may give the path of a lease key.
- **Lease handover**: flag a `werft lease` that returns before the VM accepts an SSH login, or that
  opens a window without `--view`.

## Pipeline

The step rules are in [CODING.md, "Add a provision step"](CODING.md#add-a-provision-step). Check
each step the diff adds or changes in `internal/steps/`:

- **Preflight**: flag a validation, question or secret declaration in `Run` that can fail after an
  earlier step changed a VM. Every question comes before any secret is read, and both come
  before any destructive step.
- **Guest password**: flag a pipeline that checks the guest password later than right after SSH
  comes up.
- **Disk password**: flag code that types the LUKS disk password more than once per boot.
- **Cleanup**: flag a temporary change in the guest (sudo grant, autologin, pinentry) that stays
  after success or failure, and a cleanup that fails when run twice, after a half-done `Run`, or
  when the thing it removes is already gone.

## Tests

The test layers are in [TESTING.md](TESTING.md).

- **Policy paths**: each refusal, guard and error kind the diff adds has a unit test on the fake
  hypervisor `virttest.New()`; `Fake.FailOn` injects a libvirt error, `Fake.Calls` proves that no
  change happened. Flag a policy path without one.
- **libvirt behavior**: a change that relies on how libvirt or QEMU behaves has a live test with a
  control step that shows the effect is real, as in
  `internal/virt/libvirt/uefi_reset_live_test.go`.

## Host safety

- Flag a test that names any domain without `livetest.DomainPrefix` for anything but a read.
- Flag code or a test that breaks [CODING.md, "Act only on test domains"](CODING.md#act-only-on-test-domains).

## Docs in the same PR

- A change a user can see updates its [user-guide/](user-guide/README.md) page in the same PR: a
  step or a recipe key in [recipes.md](user-guide/recipes.md), a `config.toml` key or a state path in
  [configuration.md](user-guide/configuration.md). Flag a statement there that the diff makes false.
- A change to a mechanic keeps the doc comment of its symbol true, with the reason. Flag a comment
  that the diff makes false.
- **Doc text**: a new, changed or moved Markdown file in this repository meets the
  `instruction-writing:writing-project-docs` standard.
  - Call the Skill tool with `instruction-writing:writing-project-docs`, even where the skill loaded
    earlier in this session.
  - Say in the argument that the review only reads the standard.
  - Apply every rule of the files that the skill names as its standard to the lines the change wrote.
  - Apply the same rules to the name and place of each doc the change creates or moves.

## Out of scope / non-blocking

- Formatting and the checks of `.golangci.yml` belong to `mise run quality`; do not flag what it
  reports.
- `mise run quality` also checks these rules; do not flag what it reports:
  - a go-libvirt import outside `internal/virt/libvirt`, in a file that is not a test (depguard);
  - a host-code `exec.Command` whose program is the literal `virsh` or `sudo`, also as a path
    (`internal/repocheck`);
  - a home or mount path, a `user`, `username` or `User` value, or a GitHub repository that is not
    generic (`internal/repocheck`);
  - a broken doc link, anchor or `mise run` task, or a backticked path under `cmd/`, `internal/`,
    `docs/`, `examples/`, `scripts/` or `.github/` that does not exist (`internal/repocheck`).
