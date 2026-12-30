package buildversion

import (
	"regexp"
	"strconv"
)

var (
	publicTag  = regexp.MustCompile(`^v(0|[1-9][0-9]{0,3})\.(0|[1-9][0-9]{0,3})\.(0|[1-9][0-9]{0,3})(?:-beta\.([1-9][0-9]{0,3}))?$`)
	privateTag = regexp.MustCompile(`^([1-9][0-9]{1,3})([a-z])$`)
)

// Only the two published tag forms and the private development sequence are
// ordered. A beta or development build cannot enter a stable channel.
func Parts(channel, v string) ([4]int, bool) {
	var x [4]int
	switch channel {
	case "preview":
		m := privateTag.FindStringSubmatch(v)
		if m == nil {
			return x, false
		}
		n, err := strconv.Atoi(m[1])
		if err != nil {
			return x, false
		}
		x[0] = n
		x[1] = int(m[2][0])
		return x, true
	case "stable", "beta":
		m := publicTag.FindStringSubmatch(v)
		if m == nil || (m[4] != "") != (channel == "beta") {
			return x, false
		}
		for i, s := range m[1:] {
			if s != "" {
				n, err := strconv.Atoi(s)
				if err != nil {
					return x, false
				}
				x[i] = n
			}
		}
		return x, true
	}
	return x, false
}

func Compare(channel, a, b string) (int, bool) {
	x, ok := Parts(channel, a)
	y, ok2 := Parts(channel, b)
	if !ok || !ok2 {
		return 0, false
	}
	for i, n := range x {
		if n > y[i] {
			return 1, true
		}
		if n < y[i] {
			return -1, true
		}
	}
	return 0, true
}

// Newer only compares releases from the same distribution channel.
func Newer(next, current string) bool {
	for _, channel := range []string{"preview", "stable", "beta"} {
		if d, ok := Compare(channel, next, current); ok {
			return d > 0
		}
	}
	return false
}
