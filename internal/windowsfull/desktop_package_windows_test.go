package windowsfull

import (
	"maps"
	"testing"
)

func TestDesktopReleaseMatchesWholeInventory(t *testing.T) {
	for revision, files := range map[string]map[string]string{"21h": Desktop21h(), "22b": Desktop22b(), "22d": Desktop22d(), "22e": Desktop22e(), "23a": Desktop23a(), "23b": Desktop23b()} {
		got, err := desktopRelease(files)
		if err != nil || got != revision || len(files) != len(DesktopFiles()) {
			t.Fatal("unrecognized desktop release", revision)
		}
		for _, name := range DesktopFiles() {
			copy := maps.Clone(files)
			delete(copy, name)
			if _, err := desktopRelease(copy); err == nil {
				t.Fatal("accepted partial release", revision, name)
			}
		}
		files["extra"] = files["BUILD.txt"]
		if _, err := desktopRelease(files); err == nil {
			t.Fatal("accepted extended release")
		}
	}
	for _, name := range []string{desktopName, monitorName, "BUILD.txt"} {
		for _, a := range []map[string]string{Desktop21h(), Desktop22b(), Desktop22d(), Desktop22e(), Desktop23a(), Desktop23b()} {
			for _, b := range []map[string]string{Desktop21h(), Desktop22b(), Desktop22d(), Desktop22e(), Desktop23a(), Desktop23b()} {
				if maps.Equal(a, b) {
					continue
				}
				mixed := maps.Clone(a)
				mixed[name] = b[name]
				if _, err := desktopRelease(mixed); err == nil {
					t.Fatal("accepted mixed releases", name)
				}
			}
		}
	}
}
