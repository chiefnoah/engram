package core

import (
	"context"
	"fmt"
	"regexp"
	"strings"
	"time"

	"engram/internal/protocol"
)

// Service executes all memory operations against an injected Store and clock.
type Service struct {
	store Store
	now   func() time.Time
}

// NewService constructs a Service with the provided store and UTC clock.
func NewService(store Store, now func() time.Time) *Service {
	if now == nil {
		now = time.Now
	}

	return &Service{
		store: store,
		now:   now,
	}
}

// Init creates a namespace if absent and returns its current metadata.
func (s *Service) Init(ctx context.Context, req protocol.InitRequest) (protocol.InitResponse, error) {
	ns, err := ValidateNamespace(req.Namespace)
	if err != nil {
		return protocol.InitResponse{}, err
	}

	res, err := s.store.InitNamespace(ctx, ns)
	if err != nil {
		return protocol.InitResponse{}, err
	}

	return protocol.InitResponse{
		Namespace:   ns,
		Created:     res.Created,
		MemoryCount: res.MemoryCount,
		EntryChars:  res.Config.EntryChars,
		Knobs:       res.Config.Views(),
	}, nil
}

// Wake renders one paginated part of the memory context at snapshot T.
func (s *Service) Wake(ctx context.Context, req protocol.WakeRequest) (protocol.WakeResponse, error) {
	ns, err := ValidateNamespace(req.Namespace)
	if err != nil {
		return protocol.WakeResponse{}, err
	}

	part := req.Part
	if part == 0 {
		part = 1
	}

	if part < 1 {
		return protocol.WakeResponse{}, newErr(ErrInvalid, "Part must be at least 1.")
	}

	var resp protocol.WakeResponse

	err = s.store.ReadTx(ctx, ns, func(view ReadView) error {
		if !view.Exists() {
			return missingNamespaceErr(ns)
		}

		cfg, err := view.Config()
		if err != nil {
			return err
		}

		now, err := view.LogLen()
		if err != nil {
			return err
		}

		total := now
		if req.SnapshotT != nil {
			if *req.SnapshotT < 0 {
				return newErr(ErrInvalid, "T must be non-negative.")
			}
			if *req.SnapshotT > now {
				return newErr(ErrInvalid, "T=%d, but the log holds %s.", *req.SnapshotT, Plural(now, "memory"))
			}
			total = *req.SnapshotT
		}

		if total == 0 {
			resp = protocol.WakeResponse{Status: protocol.WakeStatusEmpty, Total: 0}
			return nil
		}

		lines, missing, err := buildWakeLines(view, cfg, total)
		if err != nil {
			return err
		}

		if missing != nil {
			counts, err := view.TreeCounts()
			if err != nil {
				return err
			}

			nap, err := buildNextNap(view, cfg, counts, total)
			if err != nil {
				return err
			}

			if nap == nil {
				return newErr(ErrCorrupt, "The summary of #%s is blank.", missing.String())
			}

			resp = protocol.WakeResponse{
				Status:       protocol.WakeStatusNeedsNap,
				Total:        total,
				MissingBlock: missing.String(),
				PendingCount: PendingCount(counts, total),
				NextNap:      nap,
			}
			return nil
		}

		parts := Paginate(lines, cfg.PartLines, cfg.PartChars)
		if part > len(parts) {
			return newErr(ErrInvalid, "No part %d: the memory has %s.", part, Plural(len(parts), "part"))
		}

		resp = protocol.WakeResponse{
			Status:     protocol.WakeStatusOK,
			Total:      total,
			Part:       part,
			TotalParts: len(parts),
			Lines:      parts[part-1],
		}

		if part == len(parts) {
			counts, err := view.TreeCounts()
			if err != nil {
				return err
			}

			nap, err := buildNextNap(view, cfg, counts, total)
			if err != nil {
				return err
			}

			resp.NextNap = nap
		}

		return nil
	})

	return resp, err
}

// Note appends one memory line and returns the next due compression if any.
func (s *Service) Note(ctx context.Context, req protocol.NoteRequest) (protocol.NoteResponse, error) {
	ns, err := ValidateNamespace(req.Namespace)
	if err != nil {
		return protocol.NoteResponse{}, err
	}

	date := req.Date
	if date == "" {
		date = s.now().UTC().Format(DateLayout)
	} else if err := ValidateDate(date); err != nil {
		return protocol.NoteResponse{}, err
	}

	var cfg Config
	err = s.store.ReadTx(ctx, ns, func(view ReadView) error {
		if !view.Exists() {
			return missingNamespaceErr(ns)
		}
		var cfgErr error
		cfg, cfgErr = view.Config()
		return cfgErr
	})
	if err != nil {
		return protocol.NoteResponse{}, err
	}

	text, err := CheckEntry(req.Text, cfg.EntryChars)
	if err != nil {
		return protocol.NoteResponse{}, err
	}

	baseID, _, err := s.store.AppendMemories(ctx, ns, []protocol.ImportItem{{Date: date, Text: text}}, DateCheckNone)
	if err != nil {
		return protocol.NoteResponse{}, err
	}

	var nextNap *protocol.NapPrompt
	err = s.store.ReadTx(ctx, ns, func(view ReadView) error {
		counts, err := view.TreeCounts()
		if err != nil {
			return err
		}
		nextNap, err = buildNextNap(view, cfg, counts, baseID+1)
		return err
	})
	if err != nil {
		return protocol.NoteResponse{}, err
	}

	return protocol.NoteResponse{
		ID:      baseID,
		NextNap: nextNap,
	}, nil
}

// Nap returns the next pending compression or submits one completed summary.
func (s *Service) Nap(ctx context.Context, req protocol.NapRequest) (protocol.NapResponse, error) {
	ns, err := ValidateNamespace(req.Namespace)
	if err != nil {
		return protocol.NapResponse{}, err
	}

	if req.BlockID == "" {
		return s.napPromptOnly(ctx, ns)
	}

	blk, err := ParseBlock(req.BlockID)
	if err != nil {
		return protocol.NapResponse{}, err
	}

	var cfg Config
	var total int
	var nextPending *Block
	var settled bool

	err = s.store.ReadTx(ctx, ns, func(view ReadView) error {
		if !view.Exists() {
			return missingNamespaceErr(ns)
		}

		var readErr error
		cfg, readErr = view.Config()
		if readErr != nil {
			return readErr
		}

		total, readErr = view.LogLen()
		if readErr != nil {
			return readErr
		}

		counts, readErr := view.TreeCounts()
		if readErr != nil {
			return readErr
		}

		todo := Pending(counts, total, 1)
		if len(todo) > 0 {
			b := todo[0]
			nextPending = &b
		}

		_, settled, readErr = view.TreeGet(blk)
		return readErr
	})
	if err != nil {
		return protocol.NapResponse{}, err
	}

	if nextPending == nil {
		return protocol.NapResponse{Status: protocol.NapStatusNothingPending}, nil
	}

	if blk != *nextPending {
		if settled {
			nextNap, err := s.readNextNap(ctx, ns, total)
			if err != nil {
				return protocol.NapResponse{}, err
			}
			return protocol.NapResponse{
				Status:  protocol.NapStatusAlreadySettled,
				BlockID: blk.String(),
				NextNap: nextNap,
			}, nil
		}

		return protocol.NapResponse{}, newErr(
			ErrConflict,
			"Wrong block: %s. Blocks are built in order; the next is %s.",
			req.BlockID,
			nextPending.String(),
		)
	}

	summary, err := CheckEntry(req.Summary, cfg.EntryChars)
	if err != nil {
		return protocol.NapResponse{}, err
	}

	status, err := s.store.PutSummary(ctx, ns, blk, summary)
	if err != nil {
		return protocol.NapResponse{}, err
	}

	nextNap, err := s.readNextNap(ctx, ns, total)
	if err != nil {
		return protocol.NapResponse{}, err
	}

	if status == PutAlreadySettled {
		return protocol.NapResponse{
			Status:  protocol.NapStatusAlreadySettled,
			BlockID: blk.String(),
			NextNap: nextNap,
		}, nil
	}

	if status == PutWrongOrder {
		return protocol.NapResponse{}, newErr(ErrConflict, "%s was settled or forgotten meanwhile.", blk.String())
	}

	return protocol.NapResponse{
		Status:  protocol.NapStatusSaved,
		BlockID: blk.String(),
		NextNap: nextNap,
	}, nil
}

// Recall searches all memories in a namespace with a case-insensitive RE2 regex.
func (s *Service) Recall(ctx context.Context, req protocol.RecallRequest) (protocol.RecallResponse, error) {
	ns, err := ValidateNamespace(req.Namespace)
	if err != nil {
		return protocol.RecallResponse{}, err
	}

	if req.Pattern == "" {
		return protocol.RecallResponse{}, newErr(ErrInvalid, "Search regex is required.")
	}

	if len(req.Pattern) > MaxPatternLen {
		return protocol.RecallResponse{}, newErr(ErrInvalid, "Regex exceeds %d bytes.", MaxPatternLen)
	}

	pat, err := regexp.Compile("(?i)" + req.Pattern)
	if err != nil {
		return protocol.RecallResponse{}, newErr(ErrInvalid, "bad regex: %s", err.Error())
	}

	var resp protocol.RecallResponse

	err = s.store.ReadTx(ctx, ns, func(view ReadView) error {
		if !view.Exists() {
			return missingNamespaceErr(ns)
		}

		cfg, err := view.Config()
		if err != nil {
			return err
		}

		hits := 0
		totalBytes := 0
		var matches []string

		scanErr := view.LogScan(func(e protocol.Entry) error {
			line := formatEntry(e)
			if !pat.MatchString(line) {
				return nil
			}

			hits++
			matches = append(matches, line)
			totalBytes += len(line) + 1

			for totalBytes > cfg.PartChars && len(matches) > 0 {
				totalBytes -= len(matches[0]) + 1
				matches = matches[1:]
			}

			return nil
		})
		if scanErr != nil {
			return scanErr
		}

		resp = protocol.RecallResponse{
			Matches:   matches,
			TotalHits: hits,
			Truncated: len(matches) < hits,
		}
		return nil
	})

	return resp, err
}

// Zoom opens one tree block into its two child halves.
func (s *Service) Zoom(ctx context.Context, req protocol.ZoomRequest) (protocol.ZoomResponse, error) {
	ns, err := ValidateNamespace(req.Namespace)
	if err != nil {
		return protocol.ZoomResponse{}, err
	}

	blk, err := ParseBlock(req.BlockID)
	if err != nil {
		return protocol.ZoomResponse{}, err
	}

	var resp protocol.ZoomResponse

	err = s.store.ReadTx(ctx, ns, func(view ReadView) error {
		if !view.Exists() {
			return missingNamespaceErr(ns)
		}

		total, err := view.LogLen()
		if err != nil {
			return err
		}

		if blk.Lo >= total {
			return newErr(ErrInvalid, "#%s is beyond the memory: it holds %s.", req.BlockID, Plural(total, "memory"))
		}

		mid := (blk.Lo + blk.Hi) / 2
		children := [2]Block{{Lo: blk.Lo, Hi: mid}, {Lo: mid, Hi: blk.Hi}}
		halves := make([]protocol.ZoomHalf, 0, 2)

		for _, child := range children {
			if child.Lo >= total {
				continue
			}

			if child.Size() == 1 {
				entry, err := view.LogGet(child.Lo)
				if err != nil {
					return err
				}
				halves = append(halves, protocol.ZoomHalf{IsRaw: true, Entry: &entry})
				continue
			}

			summary, ok, err := view.TreeGet(child)
			if err != nil {
				return err
			}

			halves = append(halves, protocol.ZoomHalf{
				IsRaw:      false,
				BlockID:    child.String(),
				Summary:    summary,
				Compressed: ok,
			})
		}

		resp = protocol.ZoomResponse{Halves: halves}
		return nil
	})

	return resp, err
}

// Forget drops a summary block and every higher summary that depends on it.
func (s *Service) Forget(ctx context.Context, req protocol.ForgetRequest) (protocol.ForgetResponse, error) {
	ns, err := ValidateNamespace(req.Namespace)
	if err != nil {
		return protocol.ForgetResponse{}, err
	}

	blk, err := ParseBlock(req.BlockID)
	if err != nil {
		return protocol.ForgetResponse{}, err
	}

	gone, err := s.store.DropSummaries(ctx, ns, blk)
	if err != nil {
		return protocol.ForgetResponse{}, err
	}

	if len(gone) == 0 {
		return protocol.ForgetResponse{}, newErr(ErrNotFound, "No summary at %s.", req.BlockID)
	}

	return protocol.ForgetResponse{
		DroppedCount: len(gone),
		FirstBlock:   gone[0].String(),
	}, nil
}

// Config reads or updates per-namespace configuration knobs.
func (s *Service) Config(ctx context.Context, req protocol.ConfigRequest) (protocol.ConfigResponse, error) {
	ns, err := ValidateNamespace(req.Namespace)
	if err != nil {
		return protocol.ConfigResponse{}, err
	}

	if len(req.Updates) == 0 {
		var resp protocol.ConfigResponse
		err = s.store.ReadTx(ctx, ns, func(view ReadView) error {
			if !view.Exists() {
				return missingNamespaceErr(ns)
			}
			cfg, err := view.Config()
			if err != nil {
				return err
			}
			resp = protocol.ConfigResponse{Knobs: cfg.Views()}
			return nil
		})
		return resp, err
	}

	normalized := make(map[string]*int, len(req.Updates))
	for rawKey, valPtr := range req.Updates {
		key := strings.ToUpper(strings.TrimSpace(rawKey))
		if !IsValidKnob(key) {
			return protocol.ConfigResponse{}, newErr(ErrInvalid, "%s is not a size.", rawKey)
		}

		if valPtr != nil {
			if err := ValidateKnobVal(key, *valPtr); err != nil {
				return protocol.ConfigResponse{}, err
			}
		}

		normalized[key] = valPtr
	}

	cfg, err := s.store.UpdateConfig(ctx, ns, normalized)
	if err != nil {
		return protocol.ConfigResponse{}, err
	}

	return protocol.ConfigResponse{Knobs: cfg.Views()}, nil
}

// Import validates and appends a batch of historical dated memories atomically.
func (s *Service) Import(ctx context.Context, req protocol.ImportRequest) (protocol.ImportResponse, error) {
	ns, err := ValidateNamespace(req.Namespace)
	if err != nil {
		return protocol.ImportResponse{}, err
	}

	if len(req.Items) == 0 {
		return protocol.ImportResponse{}, newErr(ErrInvalid, "Import contains no memories.")
	}

	var cfg Config
	err = s.store.ReadTx(ctx, ns, func(view ReadView) error {
		if !view.Exists() {
			return missingNamespaceErr(ns)
		}
		var readErr error
		cfg, readErr = view.Config()
		return readErr
	})
	if err != nil {
		return protocol.ImportResponse{}, err
	}

	cleaned := make([]protocol.ImportItem, 0, len(req.Items))
	prevDate := "0000-00-00"

	for idx, item := range req.Items {
		lineNum := idx + 1
		if err := ValidateDate(item.Date); err != nil {
			return protocol.ImportResponse{}, newErr(ErrInvalid, "item %d: %s", lineNum, err.Error())
		}

		if item.Date < prevDate {
			return protocol.ImportResponse{}, newErr(
				ErrInvalid,
				"item %d: date %s precedes the previous memory (%s).",
				lineNum,
				item.Date,
				prevDate,
			)
		}

		text, err := CheckEntry(item.Text, cfg.EntryChars)
		if err != nil {
			return protocol.ImportResponse{}, newErr(ErrInvalid, "item %d: %s", lineNum, err.Error())
		}

		cleaned = append(cleaned, protocol.ImportItem{Date: item.Date, Text: text})
		prevDate = item.Date
	}

	baseID, total, err := s.store.AppendMemories(ctx, ns, cleaned, DateCheckMonotonic)
	if err != nil {
		return protocol.ImportResponse{}, err
	}

	pendingN := 0
	err = s.store.ReadTx(ctx, ns, func(view ReadView) error {
		counts, err := view.TreeCounts()
		if err != nil {
			return err
		}
		pendingN = PendingCount(counts, total)
		return nil
	})
	if err != nil {
		return protocol.ImportResponse{}, err
	}

	return protocol.ImportResponse{
		BaseID:       baseID,
		Count:        len(cleaned),
		PendingCount: pendingN,
	}, nil
}

func (s *Service) napPromptOnly(ctx context.Context, ns string) (protocol.NapResponse, error) {
	var resp protocol.NapResponse

	err := s.store.ReadTx(ctx, ns, func(view ReadView) error {
		if !view.Exists() {
			return missingNamespaceErr(ns)
		}

		cfg, err := view.Config()
		if err != nil {
			return err
		}

		total, err := view.LogLen()
		if err != nil {
			return err
		}

		counts, err := view.TreeCounts()
		if err != nil {
			return err
		}

		nap, err := buildNextNap(view, cfg, counts, total)
		if err != nil {
			return err
		}

		if nap == nil {
			resp = protocol.NapResponse{Status: protocol.NapStatusNothingPending}
			return nil
		}

		resp = protocol.NapResponse{
			Status:  protocol.NapStatusPrompt,
			NextNap: nap,
		}
		return nil
	})

	return resp, err
}

func (s *Service) readNextNap(ctx context.Context, ns string, total int) (*protocol.NapPrompt, error) {
	var nap *protocol.NapPrompt

	err := s.store.ReadTx(ctx, ns, func(view ReadView) error {
		cfg, err := view.Config()
		if err != nil {
			return err
		}

		counts, err := view.TreeCounts()
		if err != nil {
			return err
		}

		nap, err = buildNextNap(view, cfg, counts, total)
		return err
	})

	return nap, err
}

func buildWakeLines(view ReadView, cfg Config, total int) ([]string, *Block, error) {
	blocks := Cover(total, cfg.WakeLines)
	lines := make([]string, 0, len(blocks))

	for _, b := range blocks {
		if b.Size() == 1 {
			entry, err := view.LogGet(b.Lo)
			if err != nil {
				return nil, nil, err
			}
			lines = append(lines, formatEntry(entry))
			continue
		}

		summary, ok, err := view.TreeGet(b)
		if err != nil {
			return nil, nil, err
		}

		if !ok || strings.TrimSpace(summary) == "" {
			missing := b
			return nil, &missing, nil
		}

		lines = append(lines, fmt.Sprintf("#%s %s", b.String(), summary))
	}

	return lines, nil, nil
}

func buildNextNap(view ReadView, cfg Config, counts map[int]int, total int) (*protocol.NapPrompt, error) {
	todo := Pending(counts, total, 1)
	if len(todo) == 0 {
		return nil, nil
	}

	blk := todo[0]
	remaining := PendingCount(counts, total) - 1

	prompt := &protocol.NapPrompt{
		BlockID:   blk.String(),
		MaxBytes:  cfg.EntryChars,
		Remaining: remaining,
	}

	if blk.Size() <= RawMax {
		entries, err := view.LogSlice(blk.Lo, blk.Hi)
		if err != nil {
			return nil, err
		}
		prompt.Entries = entries
		return prompt, nil
	}

	mid := (blk.Lo + blk.Hi) / 2
	children := [2]Block{{Lo: blk.Lo, Hi: mid}, {Lo: mid, Hi: blk.Hi}}
	halves := make([]protocol.SummaryLine, 0, 2)

	for _, child := range children {
		summary, ok, err := view.TreeGet(child)
		if err != nil {
			return nil, err
		}

		if !ok || strings.TrimSpace(summary) == "" {
			return nil, newErr(ErrCorrupt, "The summary of #%s is blank.", child.String())
		}

		halves = append(halves, protocol.SummaryLine{
			BlockID: child.String(),
			Text:    summary,
		})
	}

	prompt.Halves = halves
	return prompt, nil
}

func formatEntry(e protocol.Entry) string {
	return fmt.Sprintf("#%d %s %s", e.ID, e.Date, e.Text)
}

func missingNamespaceErr(ns string) *Error {
	return newErr(ErrNotFound, "No memory at %s.", ns)
}
