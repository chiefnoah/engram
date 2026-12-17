package core

import (
	"crypto/subtle"
	"strings"
)

// AuthStatus reports the token and namespace check result.
type AuthStatus int

const (
	AuthAllowed AuthStatus = iota + 1
	AuthUnauthorized
	AuthForbidden
)

// TokenRule pairs one static bearer secret with allowed namespace prefixes.
type TokenRule struct {
	secret   string
	prefixes []string
}

// Authorizer checks bearer tokens against namespace path prefixes.
type Authorizer struct {
	rules []TokenRule
}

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

	for _, seg := range strings.Split(raw[1:], "/") {
		if !isValidSegment(seg) {
			return "", newErr(ErrInvalid, "Invalid namespace segment '%s'.", seg)
		}
	}

	return raw, nil
}

// ValidatePrefix checks a token authorization prefix such as "/" or "/work".
func ValidatePrefix(raw string) (string, error) {
	if raw == "/" {
		return "/", nil
	}
	return ValidateNamespace(strings.TrimSuffix(raw, "/"))
}

// MatchPrefix reports whether namespace ns falls under prefix on a segment boundary.
//
//noalloc:root
func MatchPrefix(ns, prefix string) bool {
	if prefix == "/" || ns == prefix {
		return true
	}
	return len(ns) > len(prefix) && ns[len(prefix)] == '/' && strings.HasPrefix(ns, prefix)
}

//noalloc:root
func isValidSegment(seg string) bool {
	if seg == "" || seg == "." || seg == ".." {
		return false
	}

	for i := 0; i < len(seg); i++ {
		c := seg[i]
		ok := (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') ||
			(c >= '0' && c <= '9') || c == '.' || c == '_' || c == '-'
		if !ok {
			return false
		}
	}

	return true
}

// NewAuthorizer builds an Authorizer from non-empty validated rules.
func NewAuthorizer(rules []TokenRule) (*Authorizer, error) {
	if len(rules) == 0 {
		return nil, newErr(ErrInvalid, "At least one auth token is required.")
	}

	merged := make([]TokenRule, 0, len(rules))
	bySecret := make(map[string]int, len(rules))

	for _, r := range rules {
		if r.secret == "" {
			return nil, newErr(ErrInvalid, "Token secret must not be empty.")
		}
		if len(r.prefixes) == 0 {
			return nil, newErr(ErrInvalid, "Token must grant at least one namespace prefix.")
		}

		if idx, exists := bySecret[r.secret]; exists {
			merged[idx].prefixes = append(merged[idx].prefixes, r.prefixes...)
			continue
		}

		bySecret[r.secret] = len(merged)
		merged = append(merged, TokenRule{
			secret:   r.secret,
			prefixes: append([]string(nil), r.prefixes...),
		})
	}

	return &Authorizer{rules: merged}, nil
}

// ParseTokenSpec parses rules separated by newlines or semicolons.
// Each rule has form "<secret>" (grants "/") or "<secret>:<prefix1>,<prefix2>".
func ParseTokenSpec(spec string) ([]TokenRule, error) {
	var rules []TokenRule

	for lineNum, rawLine := range strings.Split(spec, "\n") {
		line := strings.TrimSpace(rawLine)
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}

		for _, rawEntry := range strings.Split(line, ";") {
			entry := strings.TrimSpace(rawEntry)
			if entry == "" {
				continue
			}

			rule, err := parseOneTokenRule(entry, lineNum+1)
			if err != nil {
				return nil, err
			}
			rules = append(rules, rule)
		}
	}

	return rules, nil
}

func parseOneTokenRule(entry string, lineNum int) (TokenRule, error) {
	secret, rest, hasColon := strings.Cut(entry, ":")
	secret = strings.TrimSpace(secret)
	if secret == "" || strings.ContainsAny(secret, " \t\r\n") {
		return TokenRule{}, newErr(ErrInvalid, "Token rule on line %d has an invalid secret.", lineNum)
	}

	if !hasColon {
		return TokenRule{secret: secret, prefixes: []string{"/"}}, nil
	}

	var prefixes []string
	for _, rawPrefix := range strings.Split(rest, ",") {
		p := strings.TrimSpace(rawPrefix)
		if p == "" {
			return TokenRule{}, newErr(ErrInvalid, "Token rule on line %d has an empty prefix.", lineNum)
		}

		norm, err := ValidatePrefix(p)
		if err != nil {
			return TokenRule{}, newErr(ErrInvalid, "Token rule on line %d: %s", lineNum, err.Error())
		}
		prefixes = append(prefixes, norm)
	}

	return TokenRule{secret: secret, prefixes: prefixes}, nil
}

func (a *Authorizer) lookupRule(token string) int {
	if token == "" {
		return -1
	}

	tokenBytes := []byte(token)
	matchedIdx := -1

	// Scan every rule without early exit to prevent rule-position timing leaks.
	for i := range a.rules {
		if subtle.ConstantTimeCompare(tokenBytes, []byte(a.rules[i].secret)) == 1 {
			matchedIdx = i
		}
	}

	return matchedIdx
}

// PrefixesFor returns a copy of allowed namespace prefixes for token in constant time.
func (a *Authorizer) PrefixesFor(token string) ([]string, bool) {
	idx := a.lookupRule(token)
	if idx < 0 {
		return nil, false
	}

	return append([]string(nil), a.rules[idx].prefixes...), true
}

// Authorize checks token in constant time across all rules and verifies namespace access.
func (a *Authorizer) Authorize(token, namespace string) AuthStatus {
	idx := a.lookupRule(token)
	if idx < 0 {
		return AuthUnauthorized
	}

	if AllowsNamespace(a.rules[idx].prefixes, namespace) {
		return AuthAllowed
	}

	return AuthForbidden
}

// AllowsNamespace reports whether any allowed prefix permits namespace ns.
//
//noalloc:root
func AllowsNamespace(allowed []string, ns string) bool {
	for _, prefix := range allowed {
		if MatchPrefix(ns, prefix) {
			return true
		}
	}
	return false
}

// CanListPrefix reports whether any allowed prefix overlaps target prefix.
//
//noalloc:root
func CanListPrefix(allowed []string, prefix string) bool {
	for _, p := range allowed {
		if MatchPrefix(prefix, p) || MatchPrefix(p, prefix) {
			return true
		}
	}
	return false
}
