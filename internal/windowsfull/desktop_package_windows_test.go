package windowsfull

import (
	"maps"
	"testing"
)

func TestDesktopReleaseMatchesWholeInventory(t *testing.T) {
	inventory := map[string]map[string]string{
		"21h": Desktop21h(), "22b": Desktop22b(), "22d": Desktop22d(), "22e": Desktop22e(),
		"23a": Desktop23a(), "23b": Desktop23b(), "23c": Desktop23c(), "23d": Desktop23d(),
		"23e": Desktop23e(), "23f": Desktop23f(), "24a": Desktop24a(), "24b": Desktop24b(), "24c": Desktop24c(),
		"24d": Desktop24d(), "25c": Desktop25c(), "25d": Desktop25d(), "25e": Desktop25e(), "25f": Desktop25f(),
		"25g": Desktop25g(), "25h": Desktop25h(), "25h-r4": Desktop25hR4(), "25i": Desktop25i(),
	}
	for revision, files := range inventory {
		got, err := desktopRelease(files)
		if err != nil || got != revision || len(files) != len(DesktopFiles()) {
			t.Fatal("unrecognized desktop release", revision)
		}
		for _, name := range DesktopFiles() {
			tampered := maps.Clone(files)
			tampered[name] = "bad-digest"
			if _, err := desktopRelease(tampered); err == nil {
				t.Fatal("accepted changed release", revision, name)
			}
			copy := maps.Clone(files)
			delete(copy, name)
			if _, err := desktopRelease(copy); err == nil {
				t.Fatal("accepted partial release", revision, name)
			}
		}
		extra := maps.Clone(files)
		extra["extra"] = files["BUILD.txt"]
		if _, err := desktopRelease(extra); err == nil {
			t.Fatal("accepted extended release")
		}
	}
	sameRecord := func(v string) bool { return v == "24b" || v == "24c" || v == "24d" }
	for _, name := range []string{desktopName, monitorName, "BUILD.txt"} {
		for left, a := range inventory {
			for right, b := range inventory {
				if left == right {
					continue
				}
				mixed := maps.Clone(a)
				mixed[name] = b[name]
				if name == "BUILD.txt" && (left == "23f" && right == "24a" || left == "24a" && right == "23f" ||
					sameRecord(left) && sameRecord(right) ||
					left == "25d" && right == "25e" || left == "25e" && right == "25d" ||
					left == "25f" && right == "25g" || left == "25g" && right == "25f") {
					if got, err := desktopRelease(mixed); !maps.Equal(a, mixed) || err != nil || got != left {
						t.Fatal("identical build record must preserve the original revision", left, right)
					}
					continue
				}
				if _, err := desktopRelease(mixed); err == nil {
					t.Fatal("accepted mixed releases", left, right, name)
				}
			}
		}
	}
}
