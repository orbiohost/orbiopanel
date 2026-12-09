package audit

import (
	"log/slog"
	"strings"
)

// Redacted replaces any value whose key looks sensitive.
const Redacted = "[redacted]"

var sensitiveFragments = []string{
	"password", "passwd", "secret", "token", "code", "otp", "key", "credential",
	"cookie", "authorization", "session", "private", "signature", "challenge",
}

// IsSensitiveKey reports whether a map key must never be stored or logged.
func IsSensitiveKey(k string) bool {
	k = strings.ToLower(k)
	for _, f := range sensitiveFragments {
		if strings.Contains(k, f) {
			return true
		}
	}
	return false
}

// Redact returns a copy of v with sensitive keys replaced, recursively.
func Redact(v any) any {
	switch t := v.(type) {
	case map[string]any:
		out := make(map[string]any, len(t))
		for k, val := range t {
			if IsSensitiveKey(k) {
				out[k] = Redacted
			} else {
				out[k] = Redact(val)
			}
		}
		return out
	case []any:
		out := make([]any, len(t))
		for i, val := range t {
			out[i] = Redact(val)
		}
		return out
	default:
		return v
	}
}

// SlogReplaceAttr is a slog.HandlerOptions.ReplaceAttr that redacts sensitive keys
// in every log line, including nested groups.
func SlogReplaceAttr(_ []string, a slog.Attr) slog.Attr {
	if IsSensitiveKey(a.Key) {
		return slog.String(a.Key, Redacted)
	}
	return a
}
