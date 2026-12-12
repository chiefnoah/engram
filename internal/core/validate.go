package core

import (
	"fmt"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"engram/internal/protocol"
)

// Config holds effective tuning values and explicit overrides for one namespace.
type Config struct {
	WakeLines  int
	EntryChars int
	PartChars  int
	PartLines  int
	Overrides  map[string]int
}

// DefaultConfig returns a Config initialized with all default knob values.
func DefaultConfig() Config {
	return Config{
		WakeLines:  DefaultWakeLines,
		EntryChars: DefaultEntryChars,
		PartChars:  DefaultPartChars,
		PartLines:  DefaultPartLines,
		Overrides:  map[string]int{},
	}
}

// ApplyOverrides builds a Config by applying validated overrides onto defaults.
func ApplyOverrides(over map[string]int) Config {
	cfg := DefaultConfig()
	if len(over) == 0 {
		return cfg
	}

	cfg.Overrides = make(map[string]int, len(over))
	for k, v := range over {
		cfg.Overrides[k] = v
		switch k {
		case KnobWakeLines:
			cfg.WakeLines = v
		case KnobEntryChars:
			cfg.EntryChars = v
		case KnobPartChars:
			cfg.PartChars = v
		case KnobPartLines:
			cfg.PartLines = v
		}
	}

	return cfg
}

// Views returns the ordered knob list for API responses and CLI output.
func (c Config) Views() []protocol.KnobView {
	out := make([]protocol.KnobView, 0, len(knobOrder))

	for _, meta := range knobOrder {
		val, ok := c.Overrides[meta.name]
		if !ok {
			val = meta.defaultVal
		}

		out = append(out, protocol.KnobView{
			Name:        meta.name,
			Value:       val,
			Default:     meta.defaultVal,
			Overridden:  ok,
			Description: meta.description,
		})
	}

	return out
}

// IsValidKnob reports whether name is a supported namespace knob.
func IsValidKnob(name string) bool {
	for _, meta := range knobOrder {
		if meta.name == name {
			return true
		}
	}
	return false
}

// ValidateKnobVal checks that val is legal for knob key.
func ValidateKnobVal(key string, val int) error {
	if !IsValidKnob(key) {
		return newErr(ErrInvalid, "%s is not a size.", key)
	}

	if val < 1 {
		return newErr(ErrInvalid, "%s must be a positive whole number, not '%d'.", key, val)
	}

	if key == KnobEntryChars && val > MaxEntryChars {
		return newErr(ErrInvalid, "ENTRY_CHARS is at most %d.", MaxEntryChars)
	}

	return nil
}

// ParseKnobValue parses and validates a string knob value.
func ParseKnobValue(key, raw string) (int, error) {
	if !IsValidKnob(key) {
		return 0, newErr(ErrInvalid, "%s is not a size.", key)
	}

	if raw == "" {
		return 0, newErr(ErrInvalid, "%s must be a positive whole number, not ''.", key)
	}

	for i := 0; i < len(raw); i++ {
		if raw[i] < '0' || raw[i] > '9' {
			return 0, newErr(ErrInvalid, "%s must be a positive whole number, not '%s'.", key, raw)
		}
	}

	v, err := strconv.Atoi(raw)
	if err != nil {
		return 0, newErr(ErrInvalid, "%s must be a positive whole number, not '%s'.", key, raw)
	}

	if err := ValidateKnobVal(key, v); err != nil {
		return 0, err
	}

	return v, nil
}

// CheckEntry validates one memory or summary line against UTF-8, newline, and byte caps.
func CheckEntry(raw string, maxBytes int) (string, error) {
	if !utf8.ValidString(raw) {
		return "", newErr(ErrInvalid, "Text is not valid UTF-8.")
	}

	text := strings.TrimSpace(raw)
	if text == "" {
		return "", newErr(ErrInvalid, "Empty. A memory is one line of text.")
	}

	if strings.ContainsAny(text, "\n\r") {
		lines := strings.Count(text, "\n") + 1
		return "", newErr(ErrInvalid, "%d lines. A memory is one line: merge them, or note them separately.", lines)
	}

	if len(text) > maxBytes {
		return "", newErr(
			ErrInvalid,
			"Too long: %d bytes, limit %d. Accented characters cost 2 bytes. Compress it further.",
			len(text),
			maxBytes,
		)
	}

	return text, nil
}

// ValidateDate verifies strict YYYY-MM-DD format and a real calendar date.
func ValidateDate(raw string) error {
	if len(raw) != DateLen || raw[4] != '-' || raw[7] != '-' {
		return newErr(ErrInvalid, "%s is not a valid YYYY-MM-DD date.", raw)
	}

	for i, ch := range raw {
		if i == 4 || i == 7 {
			continue
		}
		if ch < '0' || ch > '9' {
			return newErr(ErrInvalid, "%s is not a valid YYYY-MM-DD date.", raw)
		}
	}

	if _, err := time.Parse(DateLayout, raw); err != nil {
		return newErr(ErrInvalid, "%s is not a real date.", raw)
	}

	return nil
}

// Plural formats an English singular or plural noun phrase.
func Plural(n int, word string) string {
	if n == 1 {
		return fmt.Sprintf("1 %s", word)
	}

	if strings.HasSuffix(word, "y") {
		return fmt.Sprintf("%d %sies", n, word[:len(word)-1])
	}

	if strings.HasSuffix(word, "s") || strings.HasSuffix(word, "h") || strings.HasSuffix(word, "x") {
		return fmt.Sprintf("%d %ses", n, word)
	}

	return fmt.Sprintf("%d %ss", n, word)
}
