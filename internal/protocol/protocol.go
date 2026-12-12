package protocol

// Wire constants for HTTP JSON requests and responses.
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
	BlockID    string        `json:"block_id"`
	MaxBytes   int           `json:"max_bytes"`
	Entries    []Entry       `json:"entries,omitempty"`
	Halves     []SummaryLine `json:"halves,omitempty"`
	Remaining  int           `json:"remaining"`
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

// InitRequest creates or inspects a namespace.
type InitRequest struct {
	Namespace string `json:"namespace"`
}

// InitResponse returns namespace creation state and active knobs.
type InitResponse struct {
	Namespace   string     `json:"namespace"`
	Created     bool       `json:"created"`
	MemoryCount int        `json:"memory_count"`
	EntryChars  int        `json:"entry_chars"`
	Knobs       []KnobView `json:"knobs"`
}

// WakeRequest requests one paginated slice of the memory context.
type WakeRequest struct {
	Namespace string `json:"namespace"`
	Part      int    `json:"part"`
	SnapshotT *int   `json:"snapshot_t,omitempty"`
}

// WakeResponse returns rendered wake lines or a blocking nap prompt.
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

// NoteRequest appends one memory line to a namespace.
type NoteRequest struct {
	Namespace string `json:"namespace"`
	Text      string `json:"text"`
	Date      string `json:"date,omitempty"`
}

// NoteResponse returns the assigned memory ID and optional nap prompt.
type NoteResponse struct {
	ID      int        `json:"id"`
	NextNap *NapPrompt `json:"next_nap,omitempty"`
}

// NapRequest inspects or submits one pending tree compression.
type NapRequest struct {
	Namespace string `json:"namespace"`
	BlockID   string `json:"block_id,omitempty"`
	Summary   string `json:"summary,omitempty"`
}

// NapResponse returns the submission result and optional next nap prompt.
type NapResponse struct {
	Status  NapStatus  `json:"status"`
	BlockID string     `json:"block_id,omitempty"`
	NextNap *NapPrompt `json:"next_nap,omitempty"`
}

// RecallRequest searches every memory in a namespace by regex.
type RecallRequest struct {
	Namespace string `json:"namespace"`
	Pattern   string `json:"pattern"`
}

// RecallResponse returns the newest matching memory lines within the byte cap.
type RecallResponse struct {
	Matches   []string `json:"matches,omitempty"`
	TotalHits int      `json:"total_hits"`
	Truncated bool     `json:"truncated"`
}

// ZoomRequest opens one tree block into its two halves.
type ZoomRequest struct {
	Namespace string `json:"namespace"`
	BlockID   string `json:"block_id"`
}

// ZoomResponse returns one or two child halves of a tree block.
type ZoomResponse struct {
	Halves []ZoomHalf `json:"halves"`
}

// ForgetRequest deletes a summary block and every dependent ancestor.
type ForgetRequest struct {
	Namespace string `json:"namespace"`
	BlockID   string `json:"block_id"`
}

// ForgetResponse reports how many summaries the server removed.
type ForgetResponse struct {
	DroppedCount int    `json:"dropped_count"`
	FirstBlock   string `json:"first_block"`
}

// ConfigRequest reads or updates namespace knobs.
// A nil map value clears the override and restores the default.
type ConfigRequest struct {
	Namespace string          `json:"namespace"`
	Updates   map[string]*int `json:"updates,omitempty"`
}

// ConfigResponse returns the effective knob table for the namespace.
type ConfigResponse struct {
	Knobs []KnobView `json:"knobs"`
}

// ImportRequest appends a dated batch of historical memories.
type ImportRequest struct {
	Namespace string       `json:"namespace"`
	Items     []ImportItem `json:"items"`
}

// ImportResponse reports the imported ID range and pending merge count.
type ImportResponse struct {
	BaseID       int `json:"base_id"`
	Count        int `json:"count"`
	PendingCount int `json:"pending_count"`
}
