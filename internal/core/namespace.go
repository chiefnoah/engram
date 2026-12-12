package core

import "strings"

// ValidateNamespace checks that raw is a canonical POSIX-like namespace path.
// Valid examples: "/default", "/personal/main", "/org/team/bot-1".
func ValidateNamespace(raw string) (string, error) {
	if raw == "" {
		return "", newErr(ErrInvalid, "Namespace is required.")
	}

	if len(raw) > MaxNamespaceLen {
		return "", newErr(ErrInvalid, "Namespace exceeds %d bytes.", MaxNamespaceLen)
	}

	if raw[0] != '/' {
		return "", newErr(ErrInvalid, "Namespace must start with '/'.")
	}

	if raw == "/" {
		return "", newErr(ErrInvalid, "Namespace must contain at least one path segment.")
	}

	if strings.HasSuffix(raw, "/") {
		return "", newErr(ErrInvalid, "Namespace must not end with '/'.")
	}

	segments := strings.Split(raw[1:], "/")
	for _, seg := range segments {
		if !isValidSegment(seg) {
			return "", newErr(ErrInvalid, "Invalid namespace segment '%s'.", seg)
		}
	}

	return raw, nil
}

// ValidatePrefix validates a token authorization prefix such as "/" or "/work".
// A trailing slash on a non-root prefix like "/work/" normalizes to "/work".
func ValidatePrefix(raw string) (string, error) {
	if raw == "/" {
		return "/", nil
	}

	trimmed := strings.TrimSuffix(raw, "/")
	return ValidateNamespace(trimmed)
}

// MatchPrefix reports whether namespace ns falls under prefix on a segment boundary.
// Prefix "/work" matches "/work" and "/work/bot", not "/worker".
func MatchPrefix(ns, prefix string) bool {
	if prefix == "/" {
		return true
	}

	if ns == prefix {
		return true
	}

	return strings.HasPrefix(ns, prefix+"/")
}

func isValidSegment(seg string) bool {
	if seg == "" || seg == "." || seg == ".." {
		return false
	}

	for i := 0; i < len(seg); i++ {
		c := seg[i]
		isLower := c >= 'a' && c <= 'z'
		isUpper := c >= 'A' && c <= 'Z'
		isDigit := c >= '0' && c <= '9'
		isPunct := c == '.' || c == '_' || c == '-'

		if !isLower && !isUpper && !isDigit && !isPunct {
			return false
		}
	}

	return true
}
