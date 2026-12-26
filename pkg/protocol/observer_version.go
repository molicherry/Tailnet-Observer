package protocol

import "regexp"

// Version headers belong to the verified private upload channel only.
// They are display metadata, never capabilities or installation evidence.
const (
	ClientVersionHeader     = "X-Observer-Client-Version"
	ServerVersionHeader     = "X-Observer-Server-Version"
	MaxObserverVersionBytes = 32
)

// Private builds (24e) or project tags. No free-form suffixes, build
// metadata, host information, environment values or user-supplied strings.
var observerVersion = regexp.MustCompile(`^([1-9][0-9]{1,3}[a-z]|v(0|[1-9][0-9]{0,3})(\.(0|[1-9][0-9]{0,3})){2}(-(alpha|beta|rc)\.[1-9][0-9]{0,3})?)$`)

func ValidObserverVersion(s string) bool {
	return len(s) <= MaxObserverVersionBytes && observerVersion.MatchString(s)
}

// ReportedVersion treats legacy, ambiguous and malformed reports as absent.
func ReportedVersion(values []string) string {
	if len(values) == 1 && ValidObserverVersion(values[0]) {
		return values[0]
	}
	return ""
}
