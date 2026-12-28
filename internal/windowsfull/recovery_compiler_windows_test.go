package windowsfull

import (
	"testing"

	"github.com/molicherry/Tailnet-Observer/internal/release"
)

func TestRecoveryRecordCompilerBinding(t *testing.T) {
	build := func(name string) []byte {
		return []byte("fixture\ngo\t" + name + "\npath\tgithub.com/molicherry/Tailnet-Observer/cmd/observer-migrate\n")
	}
	for _, v := range []string{release.WindowsGo, release.WindowsLegacyGo} {
		rec := build(v)
		if !recoveryCompiler(rec, v, revisionWizard) ||
			recoveryCompiler(append(rec, rec...), v, revisionWizard) ||
			recoveryCompiler(build("other"), v, revisionWizard) ||
			recoveryCompiler(rec, "other", revisionWizard) {
			t.Fatal("unbound recovery provenance", v)
		}
		for _, generation := range []wizardGeneration{previousWizard, stableWizard} {
			if recoveryCompiler(rec, v, generation) != (v == release.WindowsLegacyGo) {
				t.Fatal("historical compiler", v)
			}
		}
	}
	if recoveryCompiler(build(release.WindowsLegacyGo), release.WindowsGo, revisionWizard) ||
		recoveryCompiler(build(release.WindowsGo), release.WindowsLegacyGo, revisionWizard) {
		t.Fatal("mixed build generations")
	}
}
