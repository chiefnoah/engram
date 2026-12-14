package core

import (
	"context"
	"fmt"
	"regexp"
	"strings"
	"time"

	"engram/internal/protocol"
)

// Service executes memory operations against an injected Store and clock.
type Service struct {
	store Store
	now   func() time.Time
}

// NewService builds a Service with the provided store and UTC clock.
func NewService(store Store, now func() time.Time) *Service {
	if now == nil {
		now = time.Now
	}
	return &Service{store: store, now: now}
}

// Init creates a namespace when absent and returns its metadata.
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
	part := req.Part
	if part == 0 {
		part = 1
	}
	if part < 1 {
		return protocol.WakeResponse{}, newErr(ErrInvalid, "Part must be at least 1.")
	}

	var resp protocol.WakeResponse
	err := s.readNS(ctx, req.Namespace, func(_ string, view ReadView) error {
		cfg, now, err := readMeta(view)
		if err != nil {
			return err
		}

		total, err := resolveSnapshot(req.SnapshotT, now)
		if err != nil {
			return err
		}

		if total == 0 {
			resp = protocol.WakeResponse{Status: protocol.WakeStatusEmpty}
			return nil
		}

		lines, missing, err := buildWakeLines(view, cfg, total)
		if err != nil {
			return err
		}

		if missing != nil {
			resp, err = buildWakeNeedsNap(view, cfg, total, *missing)
			return err
		}

		parts := Paginate(lines, cfg.PartLines, cfg.PartChars)
		if part > len(parts) {
			return NewHintError(
				ErrInvalid,
				protocol.HintWake,
				"",
				"No part %d: the memory has %s.",
				part,
				protocol.Plural(len(parts), "part"),
			)
		}

		resp = protocol.WakeResponse{
			Status:     protocol.WakeStatusOK,
			Total:      total,
			Part:       part,
			TotalParts: len(parts),
			Lines:      parts[part-1],
		}

		if part == len(parts) {
			resp.NextNap, err = readNextNap(view, cfg, total)
		}
		return err
	})

	return resp, err
}

// Note appends one memory line and returns the next due compression if any.
func (s *Service) Note(ctx context.Context, req protocol.NoteRequest) (protocol.NoteResponse, error) {
	date := req.Date
	if date == "" {
		date = s.now().UTC().Format(protocol.DateLayout)
	} else if err := protocol.ValidateDate(date); err != nil {
		return protocol.NoteResponse{}, newErr(ErrInvalid, "%s.", err.Error())
	}

	ns, cfg, err := s.readConfig(ctx, req.Namespace)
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

	nextNap, err := s.nextNapAt(ctx, ns, baseID+1)
	if err != nil {
		return protocol.NoteResponse{}, err
	}

	return protocol.NoteResponse{ID: baseID, NextNap: nextNap}, nil
}

// Nap returns the next pending compression or submits one completed summary.
func (s *Service) Nap(ctx context.Context, req protocol.NapRequest) (protocol.NapResponse, error) {
	if req.BlockID == "" {
		var resp protocol.NapResponse
		err := s.readNS(ctx, req.Namespace, func(_ string, view ReadView) error {
			cfg, total, err := readMeta(view)
			if err != nil {
				return err
			}

			nap, err := readNextNap(view, cfg, total)
			if err != nil {
				return err
			}

			if nap == nil {
				resp = protocol.NapResponse{Status: protocol.NapStatusNothingPending}
				return nil
			}

			resp = protocol.NapResponse{Status: protocol.NapStatusPrompt, NextNap: nap}
			return nil
		})
		return resp, err
	}

	blk, err := ParseBlock(req.BlockID)
	if err != nil {
		return protocol.NapResponse{}, err
	}

	var ns string
	var cfg Config
	var total int
	var nextPending *Block
	var settled bool

	err = s.readNS(ctx, req.Namespace, func(validNS string, view ReadView) error {
		ns = validNS
		var readErr error
		cfg, total, readErr = readMeta(view)
		if readErr != nil {
			return readErr
		}

		counts, readErr := view.TreeCounts()
		if readErr != nil {
			return readErr
		}

		if todo := Pending(counts, total, 1); len(todo) > 0 {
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
		if !settled {
			return protocol.NapResponse{}, NewHintError(
				ErrConflict,
				protocol.HintNap,
				"",
				"Wrong block: %s. Blocks are built in order; the next is %s.",
				req.BlockID,
				nextPending.String(),
			)
		}

		nextNap, err := s.nextNapAt(ctx, ns, total)
		if err != nil {
			return protocol.NapResponse{}, err
		}
		return protocol.NapResponse{
			Status:  protocol.NapStatusAlreadySettled,
			BlockID: blk.String(),
			NextNap: nextNap,
		}, nil
	}

	summary, err := CheckEntry(req.Summary, cfg.EntryChars)
	if err != nil {
		return protocol.NapResponse{}, err
	}

	status, err := s.store.PutSummary(ctx, ns, blk, summary)
	if err != nil {
		return protocol.NapResponse{}, err
	}

	if status == PutWrongOrder {
		return protocol.NapResponse{}, newErr(ErrConflict, "%s was settled or forgotten meanwhile.", blk.String())
	}

	nextNap, err := s.nextNapAt(ctx, ns, total)
	if err != nil {
		return protocol.NapResponse{}, err
	}

	napStatus := protocol.NapStatusSaved
	if status == PutAlreadySettled {
		napStatus = protocol.NapStatusAlreadySettled
	}

	return protocol.NapResponse{Status: napStatus, BlockID: blk.String(), NextNap: nextNap}, nil
}

// Recall searches all memories in a namespace with a case-insensitive RE2 regex.
func (s *Service) Recall(ctx context.Context, req protocol.RecallRequest) (protocol.RecallResponse, error) {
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
	err = s.readNS(ctx, req.Namespace, func(_ string, view ReadView) error {
		cfg, err := view.Config()
		if err != nil {
			return err
		}

		hits, totalBytes := 0, 0
		var matches []string

		err = view.LogScan(func(e protocol.Entry) error {
			line := fmt.Sprintf("#%d %s %s", e.ID, e.Date, e.Text)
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
		if err != nil {
			return err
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
	blk, err := ParseBlock(req.BlockID)
	if err != nil {
		return protocol.ZoomResponse{}, err
	}

	var resp protocol.ZoomResponse
	err = s.readNS(ctx, req.Namespace, func(_ string, view ReadView) error {
		total, err := view.LogLen()
		if err != nil {
			return err
		}

		if blk.Lo >= total {
			return NewHintError(
				ErrInvalid,
				protocol.HintWake,
				"",
				"#%s is beyond the memory: it holds %s.",
				req.BlockID,
				protocol.Plural(total, "memory"),
			)
		}

		mid := (blk.Lo + blk.Hi) / 2
		halves := make([]protocol.ZoomHalf, 0, 2)

		for _, child := range [2]Block{{blk.Lo, mid}, {mid, blk.Hi}} {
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
	if len(req.Updates) == 0 {
		_, cfg, err := s.readConfig(ctx, req.Namespace)
		if err != nil {
			return protocol.ConfigResponse{}, err
		}
		return protocol.ConfigResponse{Knobs: cfg.Views()}, nil
	}

	ns, err := ValidateNamespace(req.Namespace)
	if err != nil {
		return protocol.ConfigResponse{}, err
	}

	normalized := make(map[string]*int, len(req.Updates))
	for rawKey, valPtr := range req.Updates {
		key := strings.ToUpper(strings.TrimSpace(rawKey))
		if !protocol.IsValidKnob(key) {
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
	if len(req.Items) == 0 {
		return protocol.ImportResponse{}, newErr(ErrInvalid, "Import contains no memories.")
	}

	ns, cfg, err := s.readConfig(ctx, req.Namespace)
	if err != nil {
		return protocol.ImportResponse{}, err
	}

	cleaned := make([]protocol.ImportItem, 0, len(req.Items))
	prevDate := "0000-00-00"

	for idx, item := range req.Items {
		lineNum := idx + 1
		if err := protocol.ValidateDate(item.Date); err != nil {
			return protocol.ImportResponse{}, newErr(ErrInvalid, "item %d: %s.", lineNum, err.Error())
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

	return protocol.ImportResponse{BaseID: baseID, Count: len(cleaned), PendingCount: pendingN}, nil
}

// List returns sorted namespaces under req.Prefix that match allowedPrefixes.
func (s *Service) List(
	ctx context.Context,
	req protocol.ListRequest,
	allowedPrefixes []string,
) (protocol.ListResponse, error) {
	prefix := "/"
	if req.Prefix != "" {
		var err error
		prefix, err = ValidatePrefix(req.Prefix)
		if err != nil {
			return protocol.ListResponse{}, err
		}
	}

	all, err := s.store.ListNamespaces(ctx, prefix)
	if err != nil {
		return protocol.ListResponse{}, err
	}

	out := make([]string, 0, len(all))
	for _, ns := range all {
		if !MatchPrefix(ns, prefix) {
			continue
		}
		if AllowsNamespace(allowedPrefixes, ns) {
			out = append(out, ns)
		}
	}

	return protocol.ListResponse{Namespaces: out}, nil
}

// Delete removes one namespace and all of its memories, summaries, and configuration.
func (s *Service) Delete(ctx context.Context, req protocol.DeleteRequest) (protocol.DeleteResponse, error) {
	ns, err := ValidateNamespace(req.Namespace)
	if err != nil {
		return protocol.DeleteResponse{}, err
	}

	if err := s.store.DeleteNamespace(ctx, ns); err != nil {
		return protocol.DeleteResponse{}, err
	}

	return protocol.DeleteResponse{Namespace: ns}, nil
}

func (s *Service) readNS(ctx context.Context, rawNS string, fn func(string, ReadView) error) error {
	ns, err := ValidateNamespace(rawNS)
	if err != nil {
		return err
	}

	return s.store.ReadTx(ctx, ns, func(view ReadView) error {
		if !view.Exists() {
			return NewHintError(ErrNotFound, protocol.HintInit, "", "No memory at %s.", ns)
		}
		return fn(ns, view)
	})
}

func (s *Service) readConfig(ctx context.Context, rawNS string) (string, Config, error) {
	var ns string
	var cfg Config
	err := s.readNS(ctx, rawNS, func(validNS string, view ReadView) error {
		ns = validNS
		var readErr error
		cfg, readErr = view.Config()
		return readErr
	})
	return ns, cfg, err
}

func (s *Service) nextNapAt(ctx context.Context, ns string, total int) (*protocol.NapPrompt, error) {
	var nap *protocol.NapPrompt
	err := s.store.ReadTx(ctx, ns, func(view ReadView) error {
		cfg, err := view.Config()
		if err != nil {
			return err
		}
		nap, err = readNextNap(view, cfg, total)
		return err
	})
	return nap, err
}

func readMeta(view ReadView) (Config, int, error) {
	cfg, err := view.Config()
	if err != nil {
		return Config{}, 0, err
	}
	total, err := view.LogLen()
	return cfg, total, err
}

func resolveSnapshot(snapT *int, now int) (int, error) {
	if snapT == nil {
		return now, nil
	}
	if *snapT < 0 {
		return 0, newErr(ErrInvalid, "T must be non-negative.")
	}
	if *snapT > now {
		return 0, NewHintError(
			ErrInvalid,
			protocol.HintWake,
			"",
			"T=%d, but the log holds %s.",
			*snapT,
			protocol.Plural(now, "memory"),
		)
	}
	return *snapT, nil
}

func buildWakeLines(view ReadView, cfg Config, total int) ([]string, *Block, error) {
	blocks := Cover(total, cfg.WakeLines)
	lines := make([]string, 0, len(blocks))

	for _, b := range blocks {
		if b.Size() == 1 {
			e, err := view.LogGet(b.Lo)
			if err != nil {
				return nil, nil, err
			}
			lines = append(lines, fmt.Sprintf("#%d %s %s", e.ID, e.Date, e.Text))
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

func buildWakeNeedsNap(view ReadView, cfg Config, total int, missing Block) (protocol.WakeResponse, error) {
	counts, err := view.TreeCounts()
	if err != nil {
		return protocol.WakeResponse{}, err
	}

	nap, err := buildNextNap(view, cfg, counts, total)
	if err != nil {
		return protocol.WakeResponse{}, err
	}
	if nap == nil {
		return protocol.WakeResponse{}, NewHintError(
			ErrCorrupt,
			protocol.HintForget,
			missing.String(),
			"The summary of #%s is blank.",
			missing.String(),
		)
	}

	return protocol.WakeResponse{
		Status:       protocol.WakeStatusNeedsNap,
		Total:        total,
		MissingBlock: missing.String(),
		PendingCount: PendingCount(counts, total),
		NextNap:      nap,
	}, nil
}

func readNextNap(view ReadView, cfg Config, total int) (*protocol.NapPrompt, error) {
	counts, err := view.TreeCounts()
	if err != nil {
		return nil, err
	}
	return buildNextNap(view, cfg, counts, total)
}

func buildNextNap(view ReadView, cfg Config, counts map[int]int, total int) (*protocol.NapPrompt, error) {
	todo := Pending(counts, total, 1)
	if len(todo) == 0 {
		return nil, nil
	}

	blk := todo[0]
	prompt := &protocol.NapPrompt{
		BlockID:   blk.String(),
		MaxBytes:  cfg.EntryChars,
		Remaining: PendingCount(counts, total) - 1,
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
	halves := make([]protocol.SummaryLine, 0, 2)

	for _, child := range [2]Block{{blk.Lo, mid}, {mid, blk.Hi}} {
		summary, ok, err := view.TreeGet(child)
		if err != nil {
			return nil, err
		}
		if !ok || strings.TrimSpace(summary) == "" {
			return nil, NewHintError(
				ErrCorrupt,
				protocol.HintForget,
				child.String(),
				"The summary of #%s is blank.",
				child.String(),
			)
		}
		halves = append(halves, protocol.SummaryLine{BlockID: child.String(), Text: summary})
	}

	prompt.Halves = halves
	return prompt, nil
}
