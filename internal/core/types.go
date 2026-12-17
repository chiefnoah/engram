package core

import (
	"context"
	"fmt"
	"strings"
	"unicode/utf8"

	"engram/internal/protocol"
)

// Default limits and tuning knobs for one memory namespace.
const (
	DefaultWakeLines  = 96
	DefaultEntryChars = protocol.MaxEntryChars
	MaxEntryChars     = protocol.MaxEntryChars
	DefaultPartChars  = 20000
	DefaultPartLines  = 500
	RawMax            = 16

	CoverSearchSteps = 60
	MaxNamespaceLen  = 256
	MaxPatternLen    = 1024
)

type knobMeta struct {
	name        string
	defaultVal  int
	description string
}

var knobOrder = []knobMeta{
	{protocol.KnobWakeLines, DefaultWakeLines, "the memory context: how many lines wake prints"},
	{protocol.KnobEntryChars, DefaultEntryChars, "the longest one memory can be, in bytes"},
	{protocol.KnobPartChars, DefaultPartChars, "output paging: largest part, in bytes"},
	{protocol.KnobPartLines, DefaultPartLines, "output paging: largest part, in lines"},
}

// ErrorKind categorizes domain failures for transport mapping.
type ErrorKind int

const (
	ErrInvalid ErrorKind = iota + 1
	ErrNotFound
	ErrConflict
	ErrCorrupt
	ErrInternal
)

// Error represents a structured domain failure with an optional CLI hint.
type Error struct {
	Kind    ErrorKind
	Message string
	Hint    protocol.ErrorHint
	HintArg string
}

// Error returns the human-readable failure message.
//
//noalloc:root
func (e *Error) Error() string {
	return e.Message
}

// NewError builds a domain error without a recovery hint.
func NewError(kind ErrorKind, format string, args ...any) *Error {
	return &Error{Kind: kind, Message: fmt.Sprintf(format, args...)}
}

// NewHintError builds a domain error with a typed CLI recovery hint.
func NewHintError(kind ErrorKind, hint protocol.ErrorHint, arg, format string, args ...any) *Error {
	return &Error{
		Kind:    kind,
		Message: fmt.Sprintf(format, args...),
		Hint:    hint,
		HintArg: arg,
	}
}

func newErr(kind ErrorKind, format string, args ...any) *Error {
	return NewError(kind, format, args...)
}

// DateCheckMode selects whether AppendMemories enforces monotonic dates.
type DateCheckMode int

const (
	DateCheckNone DateCheckMode = iota + 1
	DateCheckMonotonic
)

// PutStatus reports the atomic tree summary write outcome.
type PutStatus int

const (
	PutSaved PutStatus = iota + 1
	PutAlreadySettled
	PutWrongOrder
)

// InitResult holds the namespace initialization result.
type InitResult struct {
	Created     bool
	MemoryCount int
	Config      Config
}

// Config holds effective tuning values and explicit overrides for one namespace.
type Config struct {
	WakeLines  int
	EntryChars int
	PartChars  int
	PartLines  int
	Overrides  map[string]int
}

// ApplyOverrides builds a Config by overlay of overrides onto defaults.
func ApplyOverrides(over map[string]int) Config {
	cfg := Config{
		WakeLines:  DefaultWakeLines,
		EntryChars: DefaultEntryChars,
		PartChars:  DefaultPartChars,
		PartLines:  DefaultPartLines,
		Overrides:  make(map[string]int, len(over)),
	}

	for k, v := range over {
		cfg.Overrides[k] = v
		switch k {
		case protocol.KnobWakeLines:
			cfg.WakeLines = v
		case protocol.KnobEntryChars:
			cfg.EntryChars = v
		case protocol.KnobPartChars:
			cfg.PartChars = v
		case protocol.KnobPartLines:
			cfg.PartLines = v
		}
	}

	return cfg
}

// Views returns the ordered knob list for API responses.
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

// ValidateKnobVal checks that val is legal for knob key.
func ValidateKnobVal(key string, val int) error {
	if !protocol.IsValidKnob(key) {
		return newErr(ErrInvalid, "%s is not a size.", key)
	}
	if val < 1 {
		return newErr(ErrInvalid, "%s must be a positive whole number, not '%d'.", key, val)
	}
	if key == protocol.KnobEntryChars && val > MaxEntryChars {
		return newErr(ErrInvalid, "ENTRY_CHARS is at most %d.", MaxEntryChars)
	}
	return nil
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

// ReadView provides consistent read-only access to one namespace inside a transaction.
type ReadView interface {
	Exists() bool
	Config() (Config, error)
	LogLen() (int, error)
	LogGet(id int) (protocol.Entry, error)
	LogSlice(lo, hi int) ([]protocol.Entry, error)
	LogScan(fn func(protocol.Entry) error) error
	TreeGet(blk Block) (string, bool, error)
	TreeCounts() (map[int]int, error)
}

// Store defines the persistence boundary implemented by the SQLite driver.
type Store interface {
	InitNamespace(ctx context.Context, ns string) (InitResult, error)
	ListNamespaces(ctx context.Context, prefix string) ([]string, error)
	DeleteNamespace(ctx context.Context, ns string) error
	ReadTx(ctx context.Context, ns string, fn func(ReadView) error) error
	AppendMemories(ctx context.Context, ns string, items []protocol.ImportItem, mode DateCheckMode) (baseID int, total int, err error)
	PutSummary(ctx context.Context, ns string, blk Block, summary string) (PutStatus, error)
	DropSummaries(ctx context.Context, ns string, blk Block) ([]Block, error)
	UpdateConfig(ctx context.Context, ns string, updates map[string]*int) (Config, error)
}
