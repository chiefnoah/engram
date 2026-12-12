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

// NewAuthorizer builds an Authorizer from non-empty validated rules.
func NewAuthorizer(rules []TokenRule) (*Authorizer, error) {
	if len(rules) == 0 {
		return nil, newErr(ErrInvalid, "At least one auth token is required.")
	}

	merged := make([]TokenRule, 0, len(rules))
	indexBySecret := make(map[string]int, len(rules))

	for _, r := range rules {
		if r.secret == "" {
			return nil, newErr(ErrInvalid, "Token secret must not be empty.")
		}

		if len(r.prefixes) == 0 {
			return nil, newErr(ErrInvalid, "Token must grant at least one namespace prefix.")
		}

		if idx, exists := indexBySecret[r.secret]; exists {
			merged[idx].prefixes = append(merged[idx].prefixes, r.prefixes...)
			continue
		}

		indexBySecret[r.secret] = len(merged)
		copied := append([]string(nil), r.prefixes...)
		merged = append(merged, TokenRule{secret: r.secret, prefixes: copied})
	}

	return &Authorizer{rules: merged}, nil
}

// ParseTokenSpec parses token rules separated by newlines or semicolons.
// Each rule has form "<secret>" (grants "/") or "<secret>:<prefix1>,<prefix2>".
func ParseTokenSpec(spec string) ([]TokenRule, error) {
	var rules []TokenRule

	lines := strings.Split(spec, "\n")
	for lineNum, rawLine := range lines {
		line := strings.TrimSpace(rawLine)
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}

		entries := strings.Split(line, ";")
		for _, rawEntry := range entries {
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

	rawPrefixes := strings.Split(rest, ",")
	prefixes := make([]string, 0, len(rawPrefixes))

	for _, rawPrefix := range rawPrefixes {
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

// Authorize checks token in constant time across all rules and verifies namespace access.
func (a *Authorizer) Authorize(token, namespace string) AuthStatus {
	if token == "" {
		return AuthUnauthorized
	}

	tokenBytes := []byte(token)
	matchedIdx := -1

	// Scan all rules without early return to avoid timing differences across rule positions.
	for i := range a.rules {
		if subtle.ConstantTimeCompare(tokenBytes, []byte(a.rules[i].secret)) == 1 {
			matchedIdx = i
		}
	}

	if matchedIdx < 0 {
		return AuthUnauthorized
	}

	for _, prefix := range a.rules[matchedIdx].prefixes {
		if MatchPrefix(namespace, prefix) {
			return AuthAllowed
		}
	}

	return AuthForbidden
}
