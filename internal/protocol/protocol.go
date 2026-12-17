package protocol

import (
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"
)

// Wire and shared domain constants.
const (
	ContentTypeJSON     = "application/json"
	HeaderAuthorization = "Authorization"
	HeaderContentType   = "Content-Type"
	BearerPrefix        = "Bearer "

	PathHealthz = "/healthz"
	PathInit    = "/v1/init"
	PathWake    = "/v1/wake"
	PathNote    = "/v1/note"
	PathNap     = "/v1/nap"
	PathRecall  = "/v1/recall"
	PathZoom    = "/v1/zoom"
	PathForget  = "/v1/forget"
	PathConfig  = "/v1/config"
	PathImport  = "/v1/import"
	PathList    = "/v1/ls"
	PathDelete  = "/v1/rm"

	DefaultNamespace = "/default"
	DateLayout       = "2006-01-02"
	DateLen          = 10
	MaxEntryChars    = 280

	KnobWakeLines  = "WAKE_LINES"
	KnobEntryChars = "ENTRY_CHARS"
	KnobPartChars  = "PART_CHARS"
	KnobPartLines  = "PART_LINES"
)

// ErrorCode classifies structured API error responses.
type ErrorCode string

const (
	ErrBadRequest      ErrorCode = "bad_request"
	ErrUnauthorized    ErrorCode = "unauthorized"
	ErrForbidden       ErrorCode = "forbidden"
	ErrNotFound        ErrorCode = "not_found"
	ErrConflict        ErrorCode = "conflict"
	ErrPayloadTooLarge ErrorCode = "payload_too_large"
	ErrInternal        ErrorCode = "internal"
)

// ErrorHint guides the CLI to append an actionable recovery command.
type ErrorHint string

const (
	HintNone   ErrorHint = ""
	HintInit   ErrorHint = "init"
	HintWake   ErrorHint = "wake"
	HintNap    ErrorHint = "nap"
	HintForget ErrorHint = "forget"
)

// WakeStatus describes the outcome of a wake call.
type WakeStatus string

const (
	WakeStatusEmpty    WakeStatus = "empty"
	WakeStatusOK       WakeStatus = "ok"
	WakeStatusNeedsNap WakeStatus = "needs_nap"
)

// NapStatus describes the outcome of a nap call.
type NapStatus string

const (
	NapStatusPrompt         NapStatus = "prompt"
	NapStatusSaved          NapStatus = "saved"
	NapStatusAlreadySettled NapStatus = "already_settled"
	NapStatusNothingPending NapStatus = "nothing_pending"
)

// ErrorResponse reports an API failure in JSON form.
type ErrorResponse struct {
	Code    ErrorCode `json:"code"`
	Message string    `json:"message"`
	Hint    ErrorHint `json:"hint,omitempty"`
	HintArg string    `json:"hint_arg,omitempty"`
}

// HealthResponse reports server liveness on GET /healthz.
type HealthResponse struct {
	Status string `json:"status"`
}

// Entry holds one raw memory record.
type Entry struct {
	ID   int    `json:"id"`
	Date string `json:"date"`
	Text string `json:"text"`
}

// SummaryLine holds one summary block and its text.
type SummaryLine struct {
	BlockID string `json:"block_id"`
	Text    string `json:"text"`
}

// NapPrompt contains the next pending merge prompt for the agent.
type NapPrompt struct {
	BlockID   string        `json:"block_id"`
	MaxBytes  int           `json:"max_bytes"`
	Entries   []Entry       `json:"entries,omitempty"`
	Halves    []SummaryLine `json:"halves,omitempty"`
	Remaining int           `json:"remaining"`
}

// KnobView describes one namespace configuration knob.
type KnobView struct {
	Name        string `json:"name"`
	Value       int    `json:"value"`
	Default     int    `json:"default"`
	Overridden  bool   `json:"overridden"`
	Description string `json:"description"`
}

// ImportItem represents one dated memory line in an import batch.
type ImportItem struct {
	Date string `json:"date"`
	Text string `json:"text"`
}

// ZoomHalf describes one child of a zoomed tree block.
type ZoomHalf struct {
	IsRaw      bool   `json:"is_raw"`
	Entry      *Entry `json:"entry,omitempty"`
	BlockID    string `json:"block_id,omitempty"`
	Summary    string `json:"summary,omitempty"`
	Compressed bool   `json:"compressed,omitempty"`
}

type InitRequest struct {
	Namespace string `json:"namespace"`
}

type InitResponse struct {
	Namespace   string     `json:"namespace"`
	Created     bool       `json:"created"`
	MemoryCount int        `json:"memory_count"`
	EntryChars  int        `json:"entry_chars"`
	Knobs       []KnobView `json:"knobs"`
}

type WakeRequest struct {
	Namespace string `json:"namespace"`
	Part      int    `json:"part"`
	SnapshotT *int   `json:"snapshot_t,omitempty"`
}

type WakeResponse struct {
	Status       WakeStatus `json:"status"`
	Total        int        `json:"total"`
	Part         int        `json:"part"`
	TotalParts   int        `json:"total_parts"`
	Lines        []string   `json:"lines,omitempty"`
	MissingBlock string     `json:"missing_block,omitempty"`
	PendingCount int        `json:"pending_count,omitempty"`
	NextNap      *NapPrompt `json:"next_nap,omitempty"`
}

type NoteRequest struct {
	Namespace string `json:"namespace"`
	Text      string `json:"text"`
	Date      string `json:"date,omitempty"`
}

type NoteResponse struct {
	ID      int        `json:"id"`
	NextNap *NapPrompt `json:"next_nap,omitempty"`
}

type NapRequest struct {
	Namespace string `json:"namespace"`
	BlockID   string `json:"block_id,omitempty"`
	Summary   string `json:"summary,omitempty"`
}

type NapResponse struct {
	Status  NapStatus  `json:"status"`
	BlockID string     `json:"block_id,omitempty"`
	NextNap *NapPrompt `json:"next_nap,omitempty"`
}

type RecallRequest struct {
	Namespace string `json:"namespace"`
	Pattern   string `json:"pattern"`
}

type RecallResponse struct {
	Matches   []string `json:"matches,omitempty"`
	TotalHits int      `json:"total_hits"`
	Truncated bool     `json:"truncated"`
}

type ZoomRequest struct {
	Namespace string `json:"namespace"`
	BlockID   string `json:"block_id"`
}

type ZoomResponse struct {
	Halves []ZoomHalf `json:"halves"`
}

type ForgetRequest struct {
	Namespace string `json:"namespace"`
	BlockID   string `json:"block_id"`
}

type ForgetResponse struct {
	DroppedCount int    `json:"dropped_count"`
	FirstBlock   string `json:"first_block"`
}

type ConfigRequest struct {
	Namespace string          `json:"namespace"`
	Updates   map[string]*int `json:"updates,omitempty"`
}

type ConfigResponse struct {
	Knobs []KnobView `json:"knobs"`
}

type ImportRequest struct {
	Namespace string       `json:"namespace"`
	Items     []ImportItem `json:"items"`
}

type ImportResponse struct {
	BaseID       int `json:"base_id"`
	Count        int `json:"count"`
	PendingCount int `json:"pending_count"`
}

type ListRequest struct {
	Prefix string `json:"prefix,omitempty"`
}

type ListResponse struct {
	Namespaces []string `json:"namespaces,omitempty"`
}

type DeleteRequest struct {
	Namespace string `json:"namespace"`
}

type DeleteResponse struct {
	Namespace string `json:"namespace"`
}

// IsValidKnob reports whether name is a supported namespace knob.
//
//noalloc:root
func IsValidKnob(name string) bool {
	switch name {
	case KnobWakeLines, KnobEntryChars, KnobPartChars, KnobPartLines:
		return true
	default:
		return false
	}
}

// ParseUint parses a base-10 non-negative ASCII integer.
func ParseUint(raw string) (int, error) {
	if raw == "" {
		return 0, errors.New("empty integer")
	}

	for i := 0; i < len(raw); i++ {
		if raw[i] < '0' || raw[i] > '9' {
			return 0, errors.New("non-digit")
		}
	}

	v, err := strconv.Atoi(raw)
	if err != nil || v < 0 {
		return 0, errors.New("out of range")
	}

	return v, nil
}

// ValidateDate verifies strict YYYY-MM-DD syntax and a real calendar date.
func ValidateDate(raw string) error {
	if len(raw) != DateLen || raw[4] != '-' || raw[7] != '-' {
		return fmt.Errorf("%s is not a valid YYYY-MM-DD date", raw)
	}

	for i, ch := range raw {
		if i == 4 || i == 7 {
			continue
		}
		if ch < '0' || ch > '9' {
			return fmt.Errorf("%s is not a valid YYYY-MM-DD date", raw)
		}
	}

	if _, err := time.Parse(DateLayout, raw); err != nil {
		return fmt.Errorf("%s is not a real date", raw)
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
