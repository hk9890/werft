package steps_test

import (
	"path/filepath"
	"testing"

	"github.com/hk9890/werft/internal/config"
	"github.com/hk9890/werft/internal/recipe"
	"github.com/hk9890/werft/internal/steps"
)

func TestExampleRecipeProvisions(t *testing.T) {
	rec, err := recipe.Load(filepath.Join("..", "..", "examples", "recipe.toml"), config.Default().Families.Names())
	must(t, err)
	w := newWorld(t)
	r, err := w.run(steps.FromRecipe(rec), false)
	if err != nil {
		t.Fatalf("provision: %v\n%s", err, w.out.String())
	}
	if r.Domain != "testvm-full" {
		t.Errorf("the run ends on %s, not the clone", r.Domain)
	}
	w.assertSequence("the example grants sudo, waits for apt, installs, then clones and snapshots",
		"^RevertSnapshot testvm provision-base$", "^StartDomain testvm$",
		"^ssh sudo .*NOPASSWD:ALL.* sh 'tester' '/etc/sudoers.d/90-werft-provision'$",
		"grep -q apt-daily .*done' || { echo 'apt is still busy.*exit 1; }; sudo apt-get update && .*apt-get .*install -y git curl$",
		"^ssh sudo .*rm -f .* sh '/etc/sudoers.d/90-werft-provision'$",
		"systemctl poweroff", "^DefineDomain testvm-full$", "^CreateSnapshot testvm-full clean$")
}
