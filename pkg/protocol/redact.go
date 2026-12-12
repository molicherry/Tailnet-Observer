package protocol

import (
	"errors"
	"log/slog"
	"regexp"
	"sort"
	"strings"
)

const (
	// RedactedPlaceholder is the canonical placeholder for redacted secret fields (PRD T40).
	RedactedPlaceholder = "[REDACTED]"

	redactedPrivateKeyPlaceholder = "[REDACTED_PRIVATE_KEY]"
	redactedTSKeyPlaceholder      = "[REDACTED_TSKEY]"
	redactedTokenPlaceholder      = "[REDACTED_TOKEN]"
	redactedUserinfoPlaceholder   = "[REDACTED_USERINFO]"
	unsetPlaceholder              = "<unset>"
)

var (
	rePEMPrivateKey = regexp.MustCompile(`(?s)-----BEGIN [A-Z0-9 ]*PRIVATE KEY-----.*?-----END [A-Z0-9 ]*PRIVATE KEY-----`)
	reTSKey         = regexp.MustCompile(`tskey-[A-Za-z0-9_-]+`)
	reObsToken      = regexp.MustCompile(`\bobs_(?:tok|boot|agent|mgr)_[A-Za-z0-9._~+/=-]+`)
	reCFToken       = regexp.MustCompile(`(?i)\bcf_[A-Za-z0-9_-]{8,}`)
	reBearerToken   = regexp.MustCompile(`(?i)\bBearer\s+[A-Za-z0-9._~+/=-]+`)
	reURLUserinfo   = regexp.MustCompile(`(https?://)([^/\s:@]+):([^/\s@]+)@`)
	reURLQueryCred  = regexp.MustCompile(`(?i)([?&](?:bootstrap_token|agent_token|access_token|auth_key|api_key|token|auth|secret|password|key)=)([^&#\s"']+)`)
	reJSONSecretKV  = regexp.MustCompile(`(?i)("(?:bootstrap_token|agent_token|access_token|auth_key|preauth_key|private_key_pem|private_key|api_key|client_secret|password|secret|token)"\s*:\s*)"([^"\\]*(?:\\.[^"\\]*)*)"`)
	reTextSecretKV  = regexp.MustCompile(`(?i)\b((?:[a-z0-9_]*_)?(?:bootstrap_token|agent_token|access_token|auth_key|preauth_key|private_key_pem|private_key|api_key|client_secret|password|secret|token))\b(\s*[:=]\s*)("[^"\r\n]*"|'[^'\r\n]*'|\[[^\r\n\]]*\][^\s,"'}\];&#]*|[^\s,"'}\];&#]+)`)
)

// RedactSecrets deterministically and idempotently strips explicit extra
// secrets, Tailscale auth/API keys, Observer tokens, Cloudflare DNS tokens,
// Bearer headers, PEM private keys, URL credentials, and secret key-value pairs
// from logs, telemetry payloads, and diagnostic strings (PRD T40, AT24).
//
// Invariant: RedactSecrets(RedactSecrets(s, secrets...), secrets...) == RedactSecrets(s, secrets...).
func RedactSecrets(input string, extraSecrets ...string) string {
	out := input
	if len(extraSecrets) > 0 {
		sorted := make([]string, 0, len(extraSecrets))
		for _, sec := range extraSecrets {
			if sec == "" || isRedactedMarker(sec) {
				continue
			}
			sorted = append(sorted, sec)
		}
		// Longest secrets first so shared prefixes do not leak trailing bytes.
		sort.Slice(sorted, func(i, j int) bool {
			if len(sorted[i]) != len(sorted[j]) {
				return len(sorted[i]) > len(sorted[j])
			}
			return sorted[i] < sorted[j]
		})
		for _, sec := range sorted {
			out = strings.ReplaceAll(out, sec, RedactedPlaceholder)
		}
	}

	out = rePEMPrivateKey.ReplaceAllString(out, redactedPrivateKeyPlaceholder)
	out = reTSKey.ReplaceAllString(out, redactedTSKeyPlaceholder)
	out = reObsToken.ReplaceAllString(out, redactedTokenPlaceholder)
	out = reCFToken.ReplaceAllString(out, RedactedPlaceholder)
	out = reBearerToken.ReplaceAllString(out, "Bearer "+redactedTokenPlaceholder)
	out = reURLUserinfo.ReplaceAllString(out, "${1}"+redactedUserinfoPlaceholder+"@")
	out = reURLQueryCred.ReplaceAllStringFunc(out, func(match string) string {
		sub := reURLQueryCred.FindStringSubmatch(match)
		if len(sub) != 3 || isAlreadySafePlaceholder(sub[2]) {
			return match
		}
		return sub[1] + RedactedPlaceholder
	})
	out = reJSONSecretKV.ReplaceAllStringFunc(out, func(match string) string {
		sub := reJSONSecretKV.FindStringSubmatch(match)
		if len(sub) != 3 {
			return match
		}
		if sub[2] == "" || isAlreadySafePlaceholder(sub[2]) {
			return match
		}
		return sub[1] + `"` + RedactedPlaceholder + `"`
	})
	out = reTextSecretKV.ReplaceAllStringFunc(out, func(match string) string {
		sub := reTextSecretKV.FindStringSubmatch(match)
		if len(sub) != 4 {
			return match
		}
		rawVal := strings.TrimSpace(sub[3])
		unquoted := trimMatchingQuotes(rawVal)
		if unquoted == "" || isAlreadySafePlaceholder(unquoted) {
			return match
		}
		return sub[1] + sub[2] + RedactedPlaceholder
	})

	return out
}

func isRedactedMarker(v string) bool {
	switch v {
	case RedactedPlaceholder,
		redactedPrivateKeyPlaceholder,
		redactedTSKeyPlaceholder,
		redactedTokenPlaceholder,
		redactedUserinfoPlaceholder:
		return true
	default:
		return false
	}
}

func isAlreadySafePlaceholder(v string) bool {
	return isRedactedMarker(v) || v == unsetPlaceholder
}

func trimMatchingQuotes(v string) string {
	if len(v) >= 2 {
		if (v[0] == '"' && v[len(v)-1] == '"') || (v[0] == '\'' && v[len(v)-1] == '\'') {
			return v[1 : len(v)-1]
		}
	}
	return v
}

type redactedError struct {
	msg   string
	cause error
}

func (e *redactedError) Error() string {
	return e.msg
}

// Is preserves sentinel error matching (errors.Is) without exposing Unwrap(),
// preventing callers from reading unredacted underlying error strings.
func (e *redactedError) Is(target error) bool {
	return errors.Is(e.cause, target)
}

// RedactError returns an error whose Error() string has been scrubbed by
// RedactSecrets while preserving errors.Is matching against wrapped sentinels.
func RedactError(err error, extraSecrets ...string) error {
	if err == nil {
		return nil
	}
	orig := err.Error()
	redacted := RedactSecrets(orig, extraSecrets...)
	if redacted == orig {
		return err
	}
	return &redactedError{
		msg:   redacted,
		cause: err,
	}
}

// SecretString wraps sensitive credential values so fmt, slog, encoding/json,
// and encoding.TextMarshaler never emit plaintext secrets (PRD T40).
type SecretString struct {
	value string
}

// NewSecretString wraps a raw credential value in a SecretString.
func NewSecretString(v string) SecretString {
	return SecretString{value: v}
}

// Value returns the underlying secret value for explicit authorized use.
func (s SecretString) Value() string {
	return s.value
}

// IsSet reports whether a non-empty secret value is stored.
func (s SecretString) IsSet() bool {
	return s.value != ""
}

// Clear wipes the in-memory secret string on target switch or teardown.
func (s *SecretString) Clear() {
	if s != nil {
		s.value = ""
	}
}

// String implements fmt.Stringer without leaking the secret.
func (s SecretString) String() string {
	if !s.IsSet() {
		return ""
	}
	return RedactedPlaceholder
}

// GoString implements fmt.GoStringer without leaking the secret.
func (s SecretString) GoString() string {
	return s.String()
}

// LogValue implements slog.LogValuer without leaking the secret.
func (s SecretString) LogValue() slog.Value {
	return slog.StringValue(s.String())
}

// MarshalText implements encoding.TextMarshaler without leaking the secret.
func (s SecretString) MarshalText() ([]byte, error) {
	return []byte(s.String()), nil
}

// UnmarshalText implements encoding.TextUnmarshaler.
func (s *SecretString) UnmarshalText(text []byte) error {
	if string(text) == RedactedPlaceholder {
		s.value = ""
		return nil
	}
	s.value = string(text)
	return nil
}

// MarshalJSON redacts non-empty values so JSON encoding never exposes secrets.
func (s SecretString) MarshalJSON() ([]byte, error) {
	if !s.IsSet() {
		return []byte(`""`), nil
	}
	return []byte(`"` + RedactedPlaceholder + `"`), nil
}
