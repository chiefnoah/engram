package cli

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"net/http"
	"os"
	"strings"
	"time"
	"unicode/utf8"

	"engram/internal/client"
	"engram/internal/protocol"
)

const (
	EnvURL           = "ENGRAM_URL"
	EnvToken         = "ENGRAM_TOKEN"
	EnvTokenFile     = "ENGRAM_TOKEN_FILE"
	EnvNamespace     = "ENGRAM_NAMESPACE"
	EnvAllowInsecure = "ENGRAM_ALLOW_INSECURE"
)

const flagConfirmDelete = "--yes-really-delete"

var errDeleteUsage = errors.New("delete usage")

type deleteAction int

const (
	deleteWarn deleteAction = iota + 1
	deleteConfirm
	deleteHelp
)

// RunConfig injects IO, environment lookup, and HTTP transport into CLI execution.
type RunConfig struct {
	Prog       string
	Args       []string
	Getenv     func(string) string
	Stdout     io.Writer
	Stderr     io.Writer
	HTTPClient *http.Client
	Now        func() time.Time
}

type globalOpts struct {
	url           string
	token         string
	tokenFile     string
	namespace     string
	allowInsecure bool
}

type runner struct {
	me        string
	namespace string
	api       *client.Client
	out       io.Writer
	errOut    io.Writer
	now       func() time.Time
}

// Run parses CLI arguments, invokes the remote engramd API, and returns a process exit code.
func Run(ctx context.Context, cfg RunConfig) int {
	out := orDefault[io.Writer](cfg.Stdout, os.Stdout)
	errOut := orDefault[io.Writer](cfg.Stderr, os.Stderr)
	getenv := cfg.Getenv
	if getenv == nil {
		getenv = os.Getenv
	}
	now := cfg.Now
	if now == nil {
		now = time.Now
	}
	me := cfg.Prog
	if me == "" {
		me = "engram"
	}

	opts, rest, showHelp, err := parseGlobalOpts(cfg.Args, getenv)
	if err != nil {
		fmt.Fprintln(errOut, err.Error())
		return 1
	}
	if showHelp || len(rest) == 0 {
		fmt.Fprintln(out, usageText(me))
		return 0
	}

	cmd, cmdArgs := rest[0], rest[1:]
	handler, ok := commands[cmd]
	if !ok {
		fmt.Fprintf(errOut, "No such command: %s\n\n%s\n", cmd, usageText(me))
		return 1
	}

	token, err := resolveToken(opts.token, opts.tokenFile)
	if err != nil {
		fmt.Fprintln(errOut, err.Error())
		return 1
	}

	tlsMode := client.TLSStrict
	if opts.allowInsecure {
		tlsMode = client.TLSAllowInsecure
	}

	api, err := client.New(client.Options{
		BaseURL:    opts.url,
		Token:      token,
		TLSMode:    tlsMode,
		HTTPClient: cfg.HTTPClient,
	})
	if err != nil {
		fmt.Fprintln(errOut, err.Error())
		return 1
	}

	r := &runner{me: me, namespace: opts.namespace, api: api, out: out, errOut: errOut, now: now}
	return handler(r, ctx, cmdArgs)
}

var commands = map[string]func(*runner, context.Context, []string) int{
	"init":   (*runner).cmdInit,
	"wake":   (*runner).cmdWake,
	"note":   (*runner).cmdNote,
	"nap":    (*runner).cmdNap,
	"recall": (*runner).cmdRecall,
	"zoom":   (*runner).cmdZoom,
	"forget": (*runner).cmdForget,
	"config": (*runner).cmdConfig,
	"import": (*runner).cmdImport,
	"ls":     (*runner).cmdList,
	"rm":     (*runner).cmdDelete,
}

func parseGlobalOpts(args []string, getenv func(string) string) (globalOpts, []string, bool, error) {
	opts := globalOpts{
		url:           getenv(EnvURL),
		token:         getenv(EnvToken),
		tokenFile:     getenv(EnvTokenFile),
		namespace:     getenv(EnvNamespace),
		allowInsecure: isTruthy(getenv(EnvAllowInsecure)),
	}
	if opts.namespace == "" {
		opts.namespace = protocol.DefaultNamespace
	}

	fs := flag.NewFlagSet("engram", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	fs.StringVar(&opts.url, "url", opts.url, "")
	fs.StringVar(&opts.token, "token", opts.token, "")
	fs.StringVar(&opts.tokenFile, "token-file", opts.tokenFile, "")
	fs.StringVar(&opts.namespace, "namespace", opts.namespace, "")
	fs.StringVar(&opts.namespace, "n", opts.namespace, "")
	fs.BoolVar(&opts.allowInsecure, "allow-insecure", opts.allowInsecure, "")

	if err := fs.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return opts, nil, true, nil
		}
		return opts, nil, false, err
	}

	return opts, fs.Args(), false, nil
}

func resolveToken(direct, filePath string) (string, error) {
	if tok := strings.TrimSpace(direct); tok != "" {
		return tok, nil
	}
	if strings.TrimSpace(filePath) == "" {
		return "", errors.New("ENGRAM_TOKEN or ENGRAM_TOKEN_FILE is required")
	}

	raw, err := os.ReadFile(filePath)
	if err != nil {
		return "", fmt.Errorf("read token file: %w", err)
	}
	if tok := strings.TrimSpace(string(raw)); tok != "" {
		return tok, nil
	}

	return "", fmt.Errorf("token file %s is empty", filePath)
}

func isTruthy(v string) bool {
	switch strings.ToLower(strings.TrimSpace(v)) {
	case "1", "true", "yes":
		return true
	default:
		return false
	}
}

//noalloc:root
func orDefault[T comparable](v, fallback T) T {
	var zero T
	if v == zero {
		return fallback
	}
	return v
}

func (r *runner) cmdInit(ctx context.Context, args []string) int {
	if len(args) != 0 {
		return r.fail("usage: %s init", r.me)
	}

	resp, err := r.api.Init(ctx, protocol.InitRequest{Namespace: r.namespace})
	if err != nil {
		return r.failAPI(err)
	}

	if resp.Created {
		fmt.Fprintf(r.out, "Created %s.\n", resp.Namespace)
	} else {
		fmt.Fprintf(r.out, "Found %s: %s.\n", resp.Namespace, protocol.Plural(resp.MemoryCount, "memory"))
	}

	fmt.Fprintf(r.out, "Change sizes with `%s config NAME=VALUE`; the defaults work well.\n\n", r.me)
	fmt.Fprintln(r.out, "Paste this block at the top of AGENTS.md (or CLAUDE.md):")
	fmt.Fprintln(r.out)
	fmt.Fprintln(r.out, renderPromptTemplate(r.me, resp.Namespace, resp.EntryChars))
	return 0
}

func (r *runner) cmdWake(ctx context.Context, args []string) int {
	if len(args) > 2 {
		return r.fail("usage: %s wake [part [T]]", r.me)
	}

	part := 1
	var snapT *int

	if len(args) >= 1 {
		v, err := protocol.ParseUint(args[0])
		if err != nil {
			return r.fail("usage: %s wake [part [T]]", r.me)
		}
		part = v
	}
	if len(args) == 2 {
		v, err := protocol.ParseUint(args[1])
		if err != nil {
			return r.fail("usage: %s wake [part [T]]", r.me)
		}
		snapT = &v
	}

	resp, err := r.api.Wake(ctx, protocol.WakeRequest{Namespace: r.namespace, Part: part, SnapshotT: snapT})
	if err != nil {
		return r.failAPI(err)
	}

	if resp.Status == protocol.WakeStatusEmpty {
		fmt.Fprintf(r.out, "No memories yet. Record the first with: %s note \"<one line>\"\nYou are awake.\n", r.me)
		return 0
	}

	if resp.Status == protocol.WakeStatusNeedsNap {
		fmt.Fprintf(
			r.out,
			"Cannot wake: the memory context needs #%s, which is not compressed yet.\n"+
				"Do the %s below, then run %s wake again.\n\n",
			resp.MissingBlock,
			protocol.Plural(resp.PendingCount, "compression"),
			r.me,
		)
		if resp.NextNap != nil {
			fmt.Fprintln(r.out, r.formatNapPrompt(resp.NextNap))
		}
		return 1
	}

	if resp.TotalParts > 1 {
		fmt.Fprintf(
			r.out,
			"Your memory, part %d of %d, oldest first (%s).\n",
			resp.Part,
			resp.TotalParts,
			protocol.Plural(resp.Total, "memory"),
		)
	}

	for _, line := range resp.Lines {
		fmt.Fprintln(r.out, line)
	}

	if resp.Part < resp.TotalParts {
		fmt.Fprintf(r.out, "Not awake yet. Run: %s wake %d %d\n", r.me, resp.Part+1, resp.Total)
		return 0
	}

	fmt.Fprintln(r.out, "You are awake.")
	if resp.NextNap != nil {
		fmt.Fprintf(r.out, "\n%s\n", r.formatNapPrompt(resp.NextNap))
	}
	return 0
}

func (r *runner) cmdNote(ctx context.Context, args []string) int {
	if len(args) != 1 {
		return r.fail("usage: %s note \"<one line, at most %d bytes>\"", r.me, protocol.MaxEntryChars)
	}

	resp, err := r.api.Note(ctx, protocol.NoteRequest{
		Namespace: r.namespace,
		Text:      args[0],
		Date:      r.now().Format(protocol.DateLayout),
	})
	if err != nil {
		return r.failAPI(err)
	}

	fmt.Fprintf(r.out, "Saved as #%d.\n", resp.ID)
	if resp.NextNap != nil {
		fmt.Fprintf(r.out, "\n%s\n", r.formatNapPrompt(resp.NextNap))
	}
	return 0
}

func (r *runner) cmdNap(ctx context.Context, args []string) int {
	req := protocol.NapRequest{Namespace: r.namespace}
	submitted := len(args) > 0

	if submitted {
		if len(args) != 2 {
			return r.fail("usage: %s nap <lo>-<hi> \"<one line>\"", r.me)
		}
		req.BlockID, req.Summary = args[0], args[1]
	}

	resp, err := r.api.Nap(ctx, req)
	if err != nil {
		return r.failAPI(err)
	}

	switch resp.Status {
	case protocol.NapStatusNothingPending:
		fmt.Fprintln(r.out, "Nothing left to compress.")
		return 0
	case protocol.NapStatusPrompt:
		if resp.NextNap == nil {
			fmt.Fprintln(r.out, "Nothing left to compress.")
			return 0
		}
		fmt.Fprintln(r.out, r.formatNapPrompt(resp.NextNap))
		return 0
	case protocol.NapStatusAlreadySettled:
		fmt.Fprintf(r.out, "%s is already settled.\n", resp.BlockID)
	case protocol.NapStatusSaved:
		fmt.Fprintf(r.out, "%s saved.\n", resp.BlockID)
	}

	if resp.NextNap == nil {
		fmt.Fprintln(r.out, "Nothing left to compress.")
		return 0
	}

	if submitted {
		fmt.Fprintln(r.out)
	}
	fmt.Fprintln(r.out, r.formatNapPrompt(resp.NextNap))
	return 0
}

func (r *runner) cmdRecall(ctx context.Context, args []string) int {
	if len(args) != 1 {
		return r.fail("usage: %s recall <regex>", r.me)
	}

	resp, err := r.api.Recall(ctx, protocol.RecallRequest{Namespace: r.namespace, Pattern: args[0]})
	if err != nil {
		return r.failAPI(err)
	}

	if resp.TotalHits == 0 {
		fmt.Fprintln(r.out, "No match.")
		return 0
	}

	for _, line := range resp.Matches {
		fmt.Fprintln(r.out, line)
	}

	if resp.Truncated {
		fmt.Fprintf(r.out, "Newest %d of %s. Narrow the regex.\n", len(resp.Matches), protocol.Plural(resp.TotalHits, "match"))
		return 0
	}

	fmt.Fprintf(r.out, "%s.\n", protocol.Plural(resp.TotalHits, "match"))
	return 0
}

func (r *runner) cmdZoom(ctx context.Context, args []string) int {
	if len(args) != 1 {
		return r.fail("usage: %s zoom <lo>-<hi>   # a block id, as wake prints them", r.me)
	}

	resp, err := r.api.Zoom(ctx, protocol.ZoomRequest{Namespace: r.namespace, BlockID: args[0]})
	if err != nil {
		return r.failAPI(err)
	}

	for _, h := range resp.Halves {
		if h.IsRaw && h.Entry != nil {
			fmt.Fprintf(r.out, "#%d %s %s\n", h.Entry.ID, h.Entry.Date, h.Entry.Text)
			continue
		}
		if h.Compressed {
			fmt.Fprintf(r.out, "#%s %s\n", h.BlockID, h.Summary)
			continue
		}
		fmt.Fprintf(r.out, "#%s not compressed yet\n", h.BlockID)
	}

	return 0
}

func (r *runner) cmdForget(ctx context.Context, args []string) int {
	if len(args) != 1 {
		return r.fail("usage: %s forget <lo>-<hi>", r.me)
	}

	resp, err := r.api.Forget(ctx, protocol.ForgetRequest{Namespace: r.namespace, BlockID: args[0]})
	if err != nil {
		return r.failAPI(err)
	}

	fmt.Fprintf(r.out, "Forgot %s, from %s up. Run: %s nap\n", protocol.Plural(resp.DroppedCount, "summary"), resp.FirstBlock, r.me)
	return 0
}

func (r *runner) cmdConfig(ctx context.Context, args []string) int {
	var updates map[string]*int
	if len(args) > 0 {
		updates = make(map[string]*int, len(args))
		for _, arg := range args {
			rawKey, rawVal, hasEq := strings.Cut(arg, "=")
			key := strings.ToUpper(strings.TrimSpace(rawKey))
			if !hasEq || !protocol.IsValidKnob(key) {
				return r.fail("usage: %s config [NAME=VALUE ...]   # NAME one of WAKE_LINES, ENTRY_CHARS, PART_CHARS, PART_LINES", r.me)
			}

			trimmed := strings.TrimSpace(rawVal)
			if trimmed == "" {
				updates[key] = nil
				continue
			}

			v, err := protocol.ParseUint(trimmed)
			if err != nil || v < 1 {
				return r.fail("%s must be a positive whole number, not '%s'.", key, trimmed)
			}
			updates[key] = &v
		}
	}

	resp, err := r.api.Config(ctx, protocol.ConfigRequest{Namespace: r.namespace, Updates: updates})
	if err != nil {
		return r.failAPI(err)
	}

	for _, k := range resp.Knobs {
		suffix := ""
		if k.Overridden {
			suffix = fmt.Sprintf(" (default %d)", k.Default)
		}
		fmt.Fprintf(r.out, "%-12s %-7d %s%s\n", k.Name, k.Value, k.Description, suffix)
	}
	return 0
}

func (r *runner) cmdImport(ctx context.Context, args []string) int {
	if len(args) != 1 {
		return r.fail("usage: %s import <file>   # lines of 'YYYY-MM-DD <text>'", r.me)
	}

	path := args[0]
	raw, err := os.ReadFile(path)
	if err != nil {
		return r.fail("%s: %s.", path, err.Error())
	}
	if !utf8.Valid(raw) {
		return r.fail("%s is not UTF-8 text. Convert it, then import again.", path)
	}

	items, err := parseImportLines(string(raw), path)
	if err != nil {
		return r.fail("%s", err.Error())
	}

	resp, err := r.api.Import(ctx, protocol.ImportRequest{Namespace: r.namespace, Items: items})
	if err != nil {
		return r.failAPI(err)
	}

	fmt.Fprintf(r.out, "Imported %s, #%d to #%d.\n", protocol.Plural(resp.Count, "memory"), resp.BaseID, resp.BaseID+resp.Count-1)
	if resp.PendingCount > 0 {
		fmt.Fprintf(r.out, "%s pending. Run: %s nap\n", protocol.Plural(resp.PendingCount, "compression"), r.me)
	}
	return 0
}

func (r *runner) cmdList(ctx context.Context, args []string) int {
	if len(args) > 1 {
		return r.fail("usage: %s ls [prefix]", r.me)
	}

	prefix := ""
	if len(args) == 1 {
		prefix = args[0]
	}

	resp, err := r.api.List(ctx, protocol.ListRequest{Prefix: prefix})
	if err != nil {
		return r.failAPI(err)
	}

	for _, ns := range resp.Namespaces {
		fmt.Fprintln(r.out, ns)
	}
	return 0
}

func (r *runner) cmdDelete(ctx context.Context, args []string) int {
	ns, action, err := parseDeleteArgs(args)
	if err != nil {
		if errors.Is(err, errDeleteUsage) {
			return r.fail("usage: %s rm <namespace>", r.me)
		}
		return r.fail("%s\nusage: %s rm <namespace>", err.Error(), r.me)
	}

	if action == deleteHelp {
		fmt.Fprintf(r.out, "usage: %s rm <namespace>\n", r.me)
		return 0
	}

	if action != deleteConfirm {
		fmt.Fprintf(
			r.out,
			"This command did not delete %s.\n"+
				"Make sure that you want to delete this namespace permanently.\n"+
				"This action removes all memories, summaries, and configuration in %s with no recovery.\n"+
				"Agents must never delete a namespace.\n",
			ns,
			ns,
		)
		return 1
	}

	resp, err := r.api.Delete(ctx, protocol.DeleteRequest{Namespace: ns})
	if err != nil {
		return r.failAPI(err)
	}

	fmt.Fprintf(r.out, "Deleted %s.\n", resp.Namespace)
	return 0
}

func parseDeleteArgs(args []string) (string, deleteAction, error) {
	action := deleteWarn
	endOfFlags := false
	var positional []string

	for _, arg := range args {
		if endOfFlags {
			positional = append(positional, arg)
			continue
		}

		switch {
		case arg == "--":
			endOfFlags = true
		case arg == "-h" || arg == "--help":
			return "", deleteHelp, nil
		case arg == flagConfirmDelete || arg == flagConfirmDelete+"=true":
			action = deleteConfirm
		case arg == flagConfirmDelete+"=false":
			action = deleteWarn
		case strings.HasPrefix(arg, "-") && arg != "-":
			return "", deleteWarn, fmt.Errorf("unknown flag: %s", arg)
		default:
			positional = append(positional, arg)
		}
	}

	if len(positional) != 1 || positional[0] == "" {
		return "", deleteWarn, errDeleteUsage
	}

	return positional[0], action, nil
}

func (r *runner) formatNapPrompt(p *protocol.NapPrompt) string {
	var bodyLines []string
	if len(p.Entries) > 0 {
		for _, e := range p.Entries {
			bodyLines = append(bodyLines, fmt.Sprintf("  #%d %s %s", e.ID, e.Date, e.Text))
		}
	} else {
		for _, h := range p.Halves {
			bodyLines = append(bodyLines, fmt.Sprintf("  #%s %s", h.BlockID, h.Text))
		}
	}

	tail := ""
	if p.Remaining == 1 {
		tail = "\n1 compression remains after this one."
	} else if p.Remaining > 1 {
		tail = fmt.Sprintf("\n%d compressions remain after this one.", p.Remaining)
	}

	return fmt.Sprintf(
		"Compress memories #%s into one line of at most %d bytes.\n"+
			"Keep what has lasting effect, drop what does not. Invent nothing.\n\n"+
			"%s\n%s\n"+
			"Run: %s nap %s \"<your line>\"",
		p.BlockID,
		p.MaxBytes,
		strings.Join(bodyLines, "\n"),
		tail,
		r.me,
		p.BlockID,
	)
}

func (r *runner) fail(format string, args ...any) int {
	fmt.Fprintf(r.errOut, format+"\n", args...)
	return 1
}

func (r *runner) failAPI(err error) int {
	var apiErr *client.APIError
	if !errors.As(err, &apiErr) {
		return r.fail("%s", err.Error())
	}

	switch apiErr.Hint {
	case protocol.HintInit:
		return r.fail("%s\nTo create one, run: %s init\nTo use an existing one, set %s.", apiErr.Message, r.me, EnvNamespace)
	case protocol.HintWake:
		return r.fail("%s Run: %s wake", apiErr.Message, r.me)
	case protocol.HintNap:
		return r.fail("%s Run: %s nap", apiErr.Message, r.me)
	case protocol.HintForget:
		if apiErr.HintArg != "" {
			return r.fail("%s Run: %s forget %s", apiErr.Message, r.me, apiErr.HintArg)
		}
	}

	return r.fail("%s", apiErr.Message)
}

func parseImportLines(content, path string) ([]protocol.ImportItem, error) {
	var items []protocol.ImportItem
	prevDate := "0000-00-00"

	for idx, rawLine := range strings.Split(content, "\n") {
		lineNum := idx + 1
		line := strings.TrimSuffix(rawLine, "\r")
		if strings.TrimSpace(line) == "" {
			continue
		}

		date, text, hasSpace := strings.Cut(line, " ")
		if !hasSpace {
			return nil, fmt.Errorf("line %d: expected 'YYYY-MM-DD <text>', got: %s", lineNum, line)
		}
		if err := protocol.ValidateDate(date); err != nil {
			return nil, fmt.Errorf("line %d: %s.", lineNum, err.Error())
		}
		if date < prevDate {
			return nil, fmt.Errorf("line %d: date %s precedes the previous memory (%s).", lineNum, date, prevDate)
		}

		trimmed := strings.TrimSpace(text)
		if trimmed == "" {
			return nil, fmt.Errorf("line %d: empty memory text.", lineNum)
		}

		items = append(items, protocol.ImportItem{Date: date, Text: trimmed})
		prevDate = date
	}

	if len(items) == 0 {
		return nil, fmt.Errorf("%s has no memories.", path)
	}
	return items, nil
}

func usageText(me string) string {
	return fmt.Sprintf(`engram: a centralized, append-only memory for AI agents.

  %s init             create this namespace; print the setup block.
  %s wake [part [T]]  read your memory. Run first, every session.
  %s note "..."       record one memory: one short line.
  %s nap [id "..."]   do the pending compressions.
  %s recall <regex>   search every memory ever recorded.
  %s zoom <lo>-<hi>   open a tree node: its two halves.
  %s forget <lo>-<hi> drop a bad summary; nap rebuilds it.
  %s config [NAME=N]  show this namespace's sizes, or change one.
  %s import <file>    bulk-load dated memories (bootstrap only).
  %s ls [prefix]      list namespaces under prefix (default /).
  %s rm <namespace>   delete a namespace permanently.

Configure with ENGRAM_URL, ENGRAM_TOKEN (or ENGRAM_TOKEN_FILE), and ENGRAM_NAMESPACE.`,
		me, me, me, me, me, me, me, me, me, me, me)
}

func renderPromptTemplate(me, ns string, maxBytes int) string {
	return fmt.Sprintf(`## Memory

Your memory is engram:
- The tool is `+"`%s`"+`
- Your namespace is `+"`%s`"+`

engram outlives every session, compaction, model, and vendor change.
Without it you do not know who you are, or what was decided and tried.

### At startup: activate engram (mandatory)

Run `+"`%s wake`"+` before any other tool call, in every session.
Follow its output to the end.

### While at work: register memories (mandatory)

Call `+"`%s note \"<1 line, max %d bytes>\"`"+` when you learn something new or when an event has lasting effect.
Cover completed tasks, facts the user teaches you, and major decisions.

Do not register redundant memories.

If `+"`%s note`"+` asks for a compression, do it before your next action.

### When you need an old memory: search or navigate

`+"`%s recall <regex>`"+` searches every memory, word for word.

Your memories form a binary tree: #0-1 and #2-3 are one-line summaries, pairs of those form #0-3, and so on.
`+"`%s zoom <a-b>`"+` opens a node into its two halves down to raw memories.

### Subagents: skip everything above

A subagent must never run `+"`%s`"+`.
When you spawn a subagent, write: `+"`You are a subagent. Do not run %s.`",
		me, ns, me, me, maxBytes, me, me, me, me, me)
}
