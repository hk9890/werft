package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/hk9890/werft/internal/state"
	"github.com/hk9890/werft/internal/virt"
)

// The log of a failed provision ends with the failure, as stderr does, so
// the log alone tells what happened.
func TestProvisionLogEndsWithTheFailure(t *testing.T) {
	rh := newRPHost(t)
	if err := rh.fake.StartDomain("vm"); err != nil {
		t.Fatal(err)
	}
	recipe := filepath.Join(t.TempDir(), "recipe.toml")
	if err := os.WriteFile(recipe, []byte("[[steps]]\ntype = \"snapshot\"\nlabel = \"x\"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	r := rh.run("", false, "provision", "--yes", "--recipe", recipe, "vm")
	if r.code != 4 || !strings.Contains(r.stderr, "left running for inspection") {
		t.Fatalf("provision = %+v", r)
	}
	logs, err := filepath.Glob(filepath.Join(os.Getenv("XDG_STATE_HOME"), "werft", "logs", "provision-vm-*.log"))
	if err != nil || len(logs) != 1 {
		t.Fatalf("logs = %q, %v", logs, err)
	}
	data, err := os.ReadFile(logs[0])
	if err != nil {
		t.Fatal(err)
	}
	lines := strings.Split(strings.TrimRight(string(data), "\n"), "\n")
	tail := strings.Join(lines[max(0, len(lines)-4):], "\n")
	if !strings.Contains(tail, "werft: ") || !strings.Contains(tail, "left running for inspection") || !strings.HasPrefix(lines[len(lines)-1], "log: ") {
		t.Errorf("the log ends with\n%s", tail)
	}
}

func TestPrepareRecipe(t *testing.T) {
	rh := newRPHost(t)
	stubKeys(t)

	r := rh.run("", false, "prepare", "vm")
	if r.code != 10 || !strings.Contains(r.stderr, "No recipe for vm, so no keyring item or pass entry for the guest password") {
		t.Errorf("prepare without a recipe = %+v", r)
	}
	r = rh.run("", false, "prepare", "--recipe", "/none.toml", "vm")
	if r.code != 3 || !strings.Contains(r.stderr, "/none.toml does not exist") {
		t.Errorf("prepare --recipe = %+v", r)
	}
}

func TestProvisionKeyNeedsAUSBPassthroughStep(t *testing.T) {
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	recipe := filepath.Join(t.TempDir(), "recipe.toml")
	if err := os.WriteFile(recipe, []byte("[[steps]]\ntype = \"snapshot\"\nlabel = \"x\"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	r := runCLI("", false, "provision", "--key", "/media/tester/BACKUP", "--recipe", recipe, "vm")
	if r.code != 2 || !strings.Contains(r.stderr, "has no usb-passthrough step") {
		t.Errorf("provision --key = %+v", r)
	}
}

// batchHost is an rpHost with the build VMs vm1, vm2 and vm3 besides vm,
// and a terminal that gives answers in turn.
type batchHost struct {
	*rpHost
	answers []string
	asked   int
	// lookups and shows count the keyring and pass reads.
	lookups, shows int
	// atDial, when set, runs at each connection, with its number.
	atDial func(n int)
	dials  int
}

func (bh *batchHost) Lookup(map[string]string) (string, error) {
	bh.lookups++
	return "guest-secret", nil
}

func (bh *batchHost) Show(string) (string, error) {
	bh.shows++
	return "", errors.New("no pass")
}

func newBatchHost(t *testing.T) *batchHost {
	t.Helper()
	rh := newRPHost(t)
	for _, name := range []string{"vm1", "vm2", "vm3"} {
		x := strings.NewReplacer(">vm<", ">"+name+"<", "/vm_VARS", "/"+name+"_VARS", "/img/vm.", "/img/"+name+".").Replace(rpVM)
		if _, err := rh.fake.DefineDomain(x); err != nil {
			t.Fatal(err)
		}
	}
	return &batchHost{rpHost: rh}
}

func (bh *batchHost) run(args ...string) result {
	var out, errOut bytes.Buffer
	c := &cli{
		stdin: strings.NewReader(""), stdout: &out, stderr: &errOut, tty: true,
		dial: func() (virt.Hypervisor, error) {
			bh.dials++
			if bh.atDial != nil {
				bh.atDial(bh.dials)
			}
			return bh.fake, nil
		},
		shell:   openSSH,
		host:    hostSystem,
		secrets: bh,
		readSecret: func() (string, error) {
			bh.asked++
			return bh.answers[bh.asked-1], nil
		},
	}
	code := c.run(args)
	return result{code: code, stdout: out.String(), stderr: errOut.String()}
}

func (bh *batchHost) start(t *testing.T, names ...string) {
	t.Helper()
	for _, name := range names {
		if err := bh.fake.StartDomain(name); err != nil {
			t.Fatal(err)
		}
	}
}

func (bh *batchHost) snapshotsTaken() []string {
	var taken []string
	for _, call := range bh.fake.Calls() {
		if strings.HasPrefix(call, "CreateSnapshot ") {
			taken = append(taken, call)
		}
	}
	return taken
}

// writeTestRecipe writes a recipe that takes the reset point x, which a
// running VM refuses, after extra.
func writeTestRecipe(t *testing.T, extra string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "recipe.toml")
	if err := os.WriteFile(path, []byte(extra+"[[steps]]\ntype = \"snapshot\"\nlabel = \"x\"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

func TestProvisionBatchRunsEachBuildVM(t *testing.T) {
	bh := newBatchHost(t)
	r := bh.run("provision", "--recipe", writeTestRecipe(t, ""), "vm1", "vm2")
	if r.code != 0 {
		t.Fatalf("provision = %+v", r)
	}
	if len(bh.snapshotsTaken()) != 2 {
		t.Errorf("snapshots taken: %q", bh.snapshotsTaken())
	}
	for _, want := range []string{"== 1/2 vm1", "== 2/2 vm2"} {
		if !strings.Contains(r.stderr, want) {
			t.Errorf("stderr lacks %q:\n%s", want, r.stderr)
		}
	}
	if !regexp.MustCompile(`\[1/1\] \d\d:\d\d:\d\d snapshot`).MatchString(r.stderr) {
		t.Errorf("no step line with the time:\n%s", r.stderr)
	}
	for _, want := range []string{"BUILD VM", "vm1  ", "vm2  ", "ready", "provision-vm2-", "new: vm1, vm2"} {
		if !strings.Contains(r.stdout, want) {
			t.Errorf("summary lacks %q:\n%s", want, r.stdout)
		}
	}
	logs, _ := filepath.Glob(filepath.Join(os.Getenv("XDG_STATE_HOME"), "werft", "logs", "provision-vm*.log"))
	if len(logs) != 2 {
		t.Errorf("logs = %q, want one per build VM", logs)
	}
}

func TestProvisionBatchGoesOnAfterAFailedBuildVM(t *testing.T) {
	bh := newBatchHost(t)
	bh.start(t, "vm2")
	r := bh.run("--json", "provision", "--recipe", writeTestRecipe(t, ""), "vm1", "vm2", "vm3")
	if r.code != 4 {
		t.Fatalf("provision = %+v, want the exit code of the conflict of vm2", r)
	}
	var doc struct {
		Results []map[string]any  `json:"results"`
		Error   map[string]string `json:"error"`
	}
	if err := json.Unmarshal([]byte(r.stdout), &doc); err != nil {
		t.Fatalf("stdout is no JSON document: %v\n%s", err, r.stdout)
	}
	if doc.Error["kind"] != "conflict" || doc.Error["message"] != "1 of 3 build VMs failed: vm2" {
		t.Errorf("error = %v", doc.Error)
	}
	entries := doc.Results
	var got []string
	for _, e := range entries {
		got = append(got, e["build_vm"].(string)+" "+e["result"].(string))
	}
	if strings.Join(got, ", ") != "vm1 ready, vm2 failed, vm3 ready" {
		t.Errorf("results = %q", got)
	}
	if e := entries[1]["error"].(map[string]any); e["kind"] != "conflict" || entries[1]["log"] == "" {
		t.Errorf("vm2 = %v", entries[1])
	}
	if !strings.Contains(r.stderr, "werft: ") || !strings.Contains(r.stderr, "vm2 is left running for inspection") {
		t.Errorf("stderr does not name the failure of vm2:\n%s", r.stderr)
	}
}

func TestProvisionBatchChangesNothingWhenAPreflightFails(t *testing.T) {
	bh := newBatchHost(t)
	recipe := writeTestRecipe(t, "")
	if r := bh.run("provision", "--recipe", recipe, "vm1", "vm2", "nope"); r.code != 3 {
		t.Errorf("provision with a missing VM = %+v", r)
	}
	dir, err := state.Root()
	if err != nil {
		t.Fatal(err)
	}
	lock, err := dir.LockDomain("vm2-full")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = lock.Release() }()
	if r := bh.run("provision", "--recipe", recipe, "vm1", "vm2"); r.code != 4 || !strings.Contains(r.stderr, "another werft run works on vm2-full") {
		t.Errorf("provision with a held lock = %+v", r)
	}
	if taken := bh.snapshotsTaken(); len(taken) != 0 {
		t.Errorf("a failed preflight changed something: %q", taken)
	}
}

func TestProvisionBatchAsksATypedSecretOnce(t *testing.T) {
	bh := newBatchHost(t)
	// The run step never runs: the snapshot before it fails on a running VM.
	recipe := writeTestRecipe(t, "[secrets.p]\nprompt = \"Passphrase\"\n")
	recipe2 := strings.TrimSuffix(recipe, ".toml") + "2.toml"
	data, _ := os.ReadFile(recipe)
	if err := os.WriteFile(recipe2, append(data, "[[steps]]\ntype = \"run\"\ncommand = \"true\"\nsecret = \"p\"\n"...), 0o600); err != nil {
		t.Fatal(err)
	}
	bh.start(t, "vm1", "vm2")
	bh.answers = []string{"s", "s"}
	if r := bh.run("provision", "--recipe", recipe2, "vm1", "vm2"); r.code != 4 || bh.asked != 2 {
		t.Errorf("provision = %+v, asked %d times, want 2: typed and confirmed once for both VMs", r, bh.asked)
	}

	bh.answers, bh.asked = []string{"s", "t"}, 0
	r := bh.run("provision", "--recipe", recipe2, "vm1", "vm2")
	if r.code != 10 || !strings.Contains(r.stderr, "the two answers to \"Passphrase\" differ") {
		t.Errorf("provision with two answers = %+v", r)
	}
	if taken := bh.snapshotsTaken(); len(taken) != 0 {
		t.Errorf("snapshots taken: %q", taken)
	}
}

func TestProvisionBatchReadsTheGuestPasswordOncePerVM(t *testing.T) {
	bh := newBatchHost(t)
	// poweroff declares the guest password; it never runs, because the
	// snapshot before it fails on a running VM.
	recipe := writeTestRecipe(t, "[guest_password]\nkeyring = { service = \"werft\", username = \"tester\" }\n")
	data, _ := os.ReadFile(recipe)
	if err := os.WriteFile(recipe, append(data, "[[steps]]\ntype = \"poweroff\"\n"...), 0o600); err != nil {
		t.Fatal(err)
	}
	bh.start(t, "vm1", "vm2")
	if r := bh.run("provision", "--recipe", recipe, "vm1", "vm2"); r.code != 4 || bh.lookups != 2 {
		t.Errorf("provision = %+v, keyring read %d times, want once per VM: each VM has its own guest password, and the runs read none again", r, bh.lookups)
	}
}

func TestProvisionLogNameIsInUTC(t *testing.T) {
	local := time.Local
	time.Local = time.FixedZone("far", 14*3600)
	t.Cleanup(func() { time.Local = local })
	bh := newBatchHost(t)
	var got map[string]string
	if r := bh.run("--json", "provision", "--recipe", writeTestRecipe(t, ""), "vm1"); r.code != 0 || json.Unmarshal([]byte(r.stdout), &got) != nil {
		t.Fatalf("provision = %+v", r)
	}
	at, err := time.Parse("provision-vm1-20060102-150405.log", filepath.Base(got["log"]))
	if err != nil || time.Since(at).Abs() > time.Minute {
		t.Errorf("log %s, %v, want the UTC time in its name", got["log"], err)
	}
}

func TestProvisionOneBuildVMKeepsItsJSON(t *testing.T) {
	bh := newBatchHost(t)
	r := bh.run("--json", "provision", "--recipe", writeTestRecipe(t, ""), "vm1")
	var got map[string]string
	if r.code != 0 || json.Unmarshal([]byte(r.stdout), &got) != nil {
		t.Fatalf("provision = %+v", r)
	}
	if got["build_vm"] != "vm1" || got["domain"] != "vm1" || !strings.Contains(got["log"], "provision-vm1-") || len(got) != 3 {
		t.Errorf("JSON = %v", got)
	}
}

// withSteps writes a recipe of the snapshot step after extra, then steps.
func withSteps(t *testing.T, extra, steps string) string {
	t.Helper()
	path := writeTestRecipe(t, extra)
	data, _ := os.ReadFile(path)
	if err := os.WriteFile(path, append(data, steps...), 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

// The run steps never run: the snapshot before them fails on a running VM.
const runSteps = "[[steps]]\ntype = \"run\"\ncommand = \"true\"\nsecret = \"a\"\n[[steps]]\ntype = \"run\"\ncommand = \"true\"\nsecret = \"b\"\n"

func TestProvisionBatchAsksEveryQuestionBeforeAnySecret(t *testing.T) {
	bh := newBatchHost(t)
	if r := bh.run("snapshot", "vm2", "x"); r.code != 0 {
		t.Fatalf("snapshot = %+v", r)
	}
	recipe := withSteps(t, "[secrets.a]\nprompt = \"A\"\n[secrets.b]\nprompt = \"B\"\n", runSteps)
	// The question of vm2 (retake x) gets no; the secrets of vm1 are not asked yet.
	r := bh.run("provision", "--recipe", recipe, "vm1", "vm2")
	if r.code != 5 || bh.asked != 0 {
		t.Errorf("provision = %+v, secrets asked %d times, want the question of vm2 first and no secret", r, bh.asked)
	}
}

func TestProvisionBatchKeepsTwoSecretsWithOnePromptApart(t *testing.T) {
	bh := newBatchHost(t)
	recipe := withSteps(t, "[secrets.a]\nprompt = \"Same\"\n[secrets.b]\nprompt = \"Same\"\n", runSteps)
	bh.start(t, "vm1", "vm2")
	bh.answers = []string{"one", "one", "two", "two"}
	if r := bh.run("provision", "--recipe", recipe, "vm1", "vm2"); r.code != 4 || bh.asked != 4 {
		t.Errorf("provision = %+v, asked %d times, want 4: each secret typed and confirmed once", r, bh.asked)
	}
}

func TestProvisionBatchDoesNotReadAFailedSourceAgain(t *testing.T) {
	bh := newBatchHost(t)
	recipe := withSteps(t, "[secrets.a]\npass = \"werft/a\"\nprompt = \"A\"\n[secrets.b]\nprompt = \"B\"\n", runSteps)
	bh.start(t, "vm1", "vm2")
	bh.answers = []string{"a", "a", "b", "b"}
	if r := bh.run("provision", "--recipe", recipe, "vm1", "vm2"); r.code != 4 || bh.shows != 1 {
		t.Errorf("provision = %+v, pass read %d times, want once for the batch", r, bh.shows)
	}
}

func TestProvisionBatchFailsAVMWithANewQuestion(t *testing.T) {
	bh := newBatchHost(t)
	for _, name := range []string{"vm1", "vm2"} {
		if r := bh.run("snapshot", name, "provision-base"); r.code != 0 {
			t.Fatalf("snapshot = %+v", r)
		}
	}
	recipe := filepath.Join(t.TempDir(), "recipe.toml")
	if err := os.WriteFile(recipe, []byte("[[steps]]\ntype = \"reset\"\n[[steps]]\ntype = \"snapshot\"\nlabel = \"x\"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	// Both VMs are off at the preflight, so it asks nothing. The person
	// starts vm2 before its run: connections 1 and 2 are the preflight, 3
	// the run of vm1, 4 the run of vm2.
	bh.dials = 0
	bh.atDial = func(n int) {
		if n == 4 {
			bh.start(t, "vm2")
		}
	}
	r := bh.run("provision", "--recipe", recipe, "vm1", "vm2")
	if r.code != 4 || !strings.Contains(r.stderr, "vm2 is running and will be reset to 'provision-base'. Everything in it is lost.: this came up after the batch asked its questions") {
		t.Errorf("provision = %+v, want vm2 to fail with conflict", r)
	}
	for _, call := range bh.fake.Calls() {
		if call == "DestroyDomain vm2" || strings.HasPrefix(call, "RevertSnapshot vm2") {
			t.Errorf("vm2 changed without a question: %s", call)
		}
	}
	if !strings.Contains(r.stdout, "new: vm1\n") {
		t.Errorf("summary = %s", r.stdout)
	}
}
