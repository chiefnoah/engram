package server_test

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"engram/internal/client"
	"engram/internal/core"
	"engram/internal/protocol"
	"engram/internal/server"
	"engram/internal/store"
)

const (
	dohertyThreshold = 400 * time.Millisecond
	capChars         = 30000
	capLines         = 2000
)

type serverTLSMode int

const (
	serverPlainHTTP serverTLSMode = iota + 1
	serverDirectTLS
)

func newTestServer(t *testing.T, tokenSpec string, mode serverTLSMode) (*httptest.Server, *store.SQLiteStore) {
	t.Helper()

	st, err := store.Open(filepath.Join(t.TempDir(), "test.db"))
	if err != nil {
		t.Fatalf("open sqlite: %v", err)
	}
	t.Cleanup(func() { _ = st.Close() })

	rules, err := core.ParseTokenSpec(tokenSpec)
	if err != nil {
		t.Fatalf("parse tokens: %v", err)
	}

	auth, err := core.NewAuthorizer(rules)
	if err != nil {
		t.Fatalf("new authorizer: %v", err)
	}

	svc := core.NewService(st, func() time.Time {
		return time.Date(2026, 6, 15, 12, 0, 0, 0, time.UTC)
	})

	handler := server.New(svc, auth, server.Options{})

	var ts *httptest.Server
	if mode == serverDirectTLS {
		ts = httptest.NewTLSServer(handler)
	} else {
		ts = httptest.NewServer(handler)
	}
	t.Cleanup(ts.Close)

	return ts, st
}

func newClient(t *testing.T, ts *httptest.Server, token string) *client.Client {
	t.Helper()

	c, err := client.New(client.Options{
		BaseURL:    ts.URL,
		Token:      token,
		TLSMode:    client.TLSStrict,
		HTTPClient: ts.Client(),
	})
	if err != nil {
		t.Fatalf("new client: %v", err)
	}

	return c
}

func TestAuthAndTLSAndHealthz(t *testing.T) {
	ts, _ := newTestServer(t, "admin-secret\nwork-secret:/work,/shared/docs\n", serverDirectTLS)
	ctx := context.Background()

	// Health endpoint requires no auth over HTTPS.
	resp, err := ts.Client().Get(ts.URL + protocol.PathHealthz)
	if err != nil {
		t.Fatalf("GET /healthz failed: %v", err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("GET /healthz status = %d, want 200", resp.StatusCode)
	}

	// Unauthenticated request with malformed JSON still returns 401 before body parsing.
	req, err := http.NewRequest(http.MethodPost, ts.URL+protocol.PathInit, bytes.NewBufferString("{bad"))
	if err != nil {
		t.Fatalf("new request: %v", err)
	}
	unauthResp, err := ts.Client().Do(req)
	if err != nil {
		t.Fatalf("unauth request failed: %v", err)
	}
	unauthResp.Body.Close()
	if unauthResp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("unauth status = %d, want 401", unauthResp.StatusCode)
	}

	// Scoped token can access /work and /work/bot, but not /worker or /personal.
	workClient := newClient(t, ts, "work-secret")
	if _, err := workClient.Init(ctx, protocol.InitRequest{Namespace: "/work/bot"}); err != nil {
		t.Fatalf("scoped init /work/bot failed: %v", err)
	}

	for _, denied := range []string{"/worker", "/personal/main"} {
		_, err := workClient.Init(ctx, protocol.InitRequest{Namespace: denied})
		var apiErr *client.APIError
		if !errors.As(err, &apiErr) || apiErr.StatusCode != http.StatusForbidden {
			t.Fatalf("expected 403 for %s, got %v", denied, err)
		}
	}

	// Non-JSON content type is rejected with 415.
	ctReq, _ := http.NewRequest(
		http.MethodPost,
		ts.URL+protocol.PathInit,
		bytes.NewBufferString(`{"namespace":"/work/bot"}`),
	)
	ctReq.Header.Set(protocol.HeaderAuthorization, protocol.BearerPrefix+"admin-secret")
	ctReq.Header.Set(protocol.HeaderContentType, "text/plain")
	ctResp, err := ts.Client().Do(ctReq)
	if err != nil {
		t.Fatalf("non-json content-type request failed: %v", err)
	}
	ctResp.Body.Close()
	if ctResp.StatusCode != http.StatusUnsupportedMediaType {
		t.Fatalf("non-json content-type status = %d, want 415", ctResp.StatusCode)
	}

	// Unknown JSON field is rejected with 400.
	badReq, _ := http.NewRequest(
		http.MethodPost,
		ts.URL+protocol.PathInit,
		bytes.NewBufferString(`{"namespace":"/work/bot","unknown":1}`),
	)
	badReq.Header.Set(protocol.HeaderAuthorization, protocol.BearerPrefix+"admin-secret")
	badReq.Header.Set(protocol.HeaderContentType, protocol.ContentTypeJSON)
	badResp, err := ts.Client().Do(badReq)
	if err != nil {
		t.Fatalf("unknown field request failed: %v", err)
	}
	badResp.Body.Close()
	if badResp.StatusCode != http.StatusBadRequest {
		t.Fatalf("unknown field status = %d, want 400", badResp.StatusCode)
	}
}

func TestSyntheticLifeAndDohertyLatency(t *testing.T) {
	ts, _ := newTestServer(t, "root-secret", serverPlainHTTP)
	api := newClient(t, ts, "root-secret")
	ctx := context.Background()
	ns := "/personal/main"

	// Missing namespace fails with 404.
	if _, err := api.Wake(ctx, protocol.WakeRequest{Namespace: ns}); err == nil {
		t.Fatal("wake on missing namespace succeeded")
	}

	// Init is idempotent.
	initResp, err := api.Init(ctx, protocol.InitRequest{Namespace: ns})
	if err != nil || !initResp.Created || initResp.MemoryCount != 0 {
		t.Fatalf("init failed: %+v, %v", initResp, err)
	}

	// Empty wake succeeds with WakeStatusEmpty.
	emptyWake, err := api.Wake(ctx, protocol.WakeRequest{Namespace: ns})
	if err != nil || emptyWake.Status != protocol.WakeStatusEmpty {
		t.Fatalf("empty wake = %+v, %v", emptyWake, err)
	}

	// Bulk import 2000 synthetic memories.
	const totalMemories = 2000
	items := make([]protocol.ImportItem, totalMemories)
	startDay := time.Date(2020, 1, 1, 0, 0, 0, 0, time.UTC)
	for i := 0; i < totalMemories; i++ {
		day := startDay.AddDate(0, 0, i/5).Format("2006-01-02")
		items[i] = protocol.ImportItem{
			Date: day,
			Text: fmt.Sprintf(
				"memory number %d, a thing that happened, was weighed against the rest of the week, turned out to matter more than anyone guessed at the time, and left a mark on every plan that followed it",
				i,
			),
		}
	}

	impResp, err := api.Import(ctx, protocol.ImportRequest{Namespace: ns, Items: items})
	if err != nil || impResp.Count != totalMemories || impResp.BaseID != 0 {
		t.Fatalf("import failed: %+v, %v", impResp, err)
	}

	// Wake refuses until required summaries exist.
	refused, err := api.Wake(ctx, protocol.WakeRequest{Namespace: ns})
	if err != nil || refused.Status != protocol.WakeStatusNeedsNap || refused.NextNap == nil {
		t.Fatalf("wake did not refuse while pending: %+v, %v", refused, err)
	}

	// Drain every pending nap with deterministic fake summaries.
	naps := 0
	napResp, err := api.Nap(ctx, protocol.NapRequest{Namespace: ns})
	if err != nil || napResp.Status != protocol.NapStatusPrompt {
		t.Fatalf("initial nap prompt failed: %+v, %v", napResp, err)
	}

	for napResp.NextNap != nil {
		p := napResp.NextNap
		summary := fakeCompress(p)
		napResp, err = api.Nap(ctx, protocol.NapRequest{
			Namespace: ns,
			BlockID:   p.BlockID,
			Summary:   summary,
		})
		if err != nil || napResp.Status != protocol.NapStatusSaved {
			t.Fatalf("nap %s failed: %+v, %v", p.BlockID, napResp, err)
		}
		naps++
	}

	expectedNaps := 0
	for size := 2; size <= totalMemories; size *= 2 {
		expectedNaps += totalMemories / size
	}
	if naps != expectedNaps {
		t.Fatalf("did %d naps, want %d", naps, expectedNaps)
	}

	// Wake paginates across multiple parts within harness caps.
	var allLines []string
	var totalParts int
	for part := 1; ; part++ {
		w, err := api.Wake(ctx, protocol.WakeRequest{Namespace: ns, Part: part})
		if err != nil {
			t.Fatalf("wake part %d failed: %v", part, err)
		}
		if w.Status != protocol.WakeStatusOK {
			t.Fatalf("wake part %d status = %s", part, w.Status)
		}
		totalParts = w.TotalParts
		joined := strings.Join(w.Lines, "\n")
		if len(joined) >= capChars || len(w.Lines) >= capLines {
			t.Fatalf("part %d exceeded harness cap: %d chars, %d lines", part, len(joined), len(w.Lines))
		}
		allLines = append(allLines, w.Lines...)
		if part >= w.TotalParts {
			break
		}
	}

	if totalParts <= 1 {
		t.Fatalf("expected > 1 part, got %d", totalParts)
	}
	if len(allLines) != core.DefaultWakeLines {
		t.Fatalf("woke with %d lines, want %d", len(allLines), core.DefaultWakeLines)
	}
	if !strings.HasPrefix(allLines[0], "#0-") {
		t.Fatalf("oldest wake line is not a summary block: %s", allLines[0])
	}
	if !strings.HasPrefix(allLines[len(allLines)-1], fmt.Sprintf("#%d ", totalMemories-1)) {
		t.Fatalf("newest wake line is not raw memory #%d: %s", totalMemories-1, allLines[len(allLines)-1])
	}

	// Snapshot stability: a note + nap mid-wake must not alter part 1 at snapshot T0.
	t0 := totalMemories
	snapBefore, err := api.Wake(ctx, protocol.WakeRequest{Namespace: ns, Part: 1, SnapshotT: &t0})
	if err != nil {
		t.Fatalf("snapshot wake before note failed: %v", err)
	}

	noteResp, err := api.Note(ctx, protocol.NoteRequest{Namespace: ns, Text: "reunião com João: ação aprovada"})
	if err != nil || noteResp.ID != totalMemories {
		t.Fatalf("UTF-8 note failed: %+v, %v", noteResp, err)
	}

	snapAfter, err := api.Wake(ctx, protocol.WakeRequest{Namespace: ns, Part: 1, SnapshotT: &t0})
	if err != nil || strings.Join(snapAfter.Lines, "\n") != strings.Join(snapBefore.Lines, "\n") {
		t.Fatalf("snapshot wake changed after concurrent note")
	}

	// Zoom binary descent from 0-1023 to #777 takes 10 steps.
	lo, hi, steps := 0, 1024, 0
	for hi-lo > 1 {
		z, err := api.Zoom(ctx, protocol.ZoomRequest{
			Namespace: ns,
			BlockID:   fmt.Sprintf("%d-%d", lo, hi-1),
		})
		if err != nil || len(z.Halves) != 2 {
			t.Fatalf("zoom %d-%d failed: %+v, %v", lo, hi-1, z, err)
		}
		mid := (lo + hi) / 2
		if 777 >= mid {
			lo = mid
		} else {
			hi = mid
		}
		steps++
	}
	if lo != 777 || steps != 10 {
		t.Fatalf("zoom landed on %d in %d steps", lo, steps)
	}

	// Recall finds UTF-8 memory and caps broad matches.
	recUTF8, err := api.Recall(ctx, protocol.RecallRequest{Namespace: ns, Pattern: "João"})
	if err != nil || recUTF8.TotalHits != 1 {
		t.Fatalf("recall UTF-8 = %+v, %v", recUTF8, err)
	}
	recBroad, err := api.Recall(ctx, protocol.RecallRequest{Namespace: ns, Pattern: "memory number"})
	if err != nil || !recBroad.Truncated || recBroad.TotalHits != totalMemories {
		t.Fatalf("broad recall = %+v, %v", recBroad, err)
	}

	// Forget drops summary + ancestors, rejects out-of-order nap, accepts settled resubmit, rebuilds cleanly.
	fResp, err := api.Forget(ctx, protocol.ForgetRequest{Namespace: ns, BlockID: "16-31"})
	if err != nil || fResp.DroppedCount == 0 || fResp.FirstBlock != "16-31" {
		t.Fatalf("forget 16-31 failed: %+v, %v", fResp, err)
	}

	settledResp, err := api.Nap(ctx, protocol.NapRequest{Namespace: ns, BlockID: "0-1", Summary: "overwrite"})
	if err != nil || settledResp.Status != protocol.NapStatusAlreadySettled {
		t.Fatalf("resubmit settled block = %+v, %v", settledResp, err)
	}

	if _, err := api.Nap(ctx, protocol.NapRequest{Namespace: ns, BlockID: "0-31", Summary: "too early"}); err == nil {
		t.Fatal("out-of-order nap succeeded")
	}

	// Rebuild dropped summaries.
	for {
		pResp, err := api.Nap(ctx, protocol.NapRequest{Namespace: ns})
		if err != nil {
			t.Fatalf("nap rebuild query failed: %v", err)
		}
		if pResp.NextNap == nil {
			break
		}
		if _, err := api.Nap(ctx, protocol.NapRequest{
			Namespace: ns,
			BlockID:   pResp.NextNap.BlockID,
			Summary:   "rebuilt after forget",
		}); err != nil {
			t.Fatalf("nap rebuild submit failed: %v", err)
		}
	}

	// Config set and reset.
	w12 := 12
	cfgResp, err := api.Config(ctx, protocol.ConfigRequest{
		Namespace: ns,
		Updates:   map[string]*int{"WAKE_LINES": &w12},
	})
	if err != nil || cfgResp.Knobs[0].Value != 12 || !cfgResp.Knobs[0].Overridden {
		t.Fatalf("config update failed: %+v, %v", cfgResp, err)
	}

	cfgReset, err := api.Config(ctx, protocol.ConfigRequest{
		Namespace: ns,
		Updates:   map[string]*int{"WAKE_LINES": nil},
	})
	if err != nil || cfgReset.Knobs[0].Value != core.DefaultWakeLines || cfgReset.Knobs[0].Overridden {
		t.Fatalf("config reset failed: %+v, %v", cfgReset, err)
	}

	// Doherty Threshold (< 400ms) latency assertions on the populated 2000-memory store.
	assertUnderDoherty(t, "init", func() error {
		_, err := api.Init(ctx, protocol.InitRequest{Namespace: ns})
		return err
	})
	assertUnderDoherty(t, "wake", func() error {
		_, err := api.Wake(ctx, protocol.WakeRequest{Namespace: ns, Part: 1})
		return err
	})
	assertUnderDoherty(t, "note", func() error {
		_, err := api.Note(ctx, protocol.NoteRequest{Namespace: ns, Text: "latency probe memory"})
		return err
	})
	assertUnderDoherty(t, "nap", func() error {
		_, err := api.Nap(ctx, protocol.NapRequest{Namespace: ns})
		return err
	})
	assertUnderDoherty(t, "recall", func() error {
		_, err := api.Recall(ctx, protocol.RecallRequest{Namespace: ns, Pattern: "memory number 777,"})
		return err
	})
	assertUnderDoherty(t, "zoom", func() error {
		_, err := api.Zoom(ctx, protocol.ZoomRequest{Namespace: ns, BlockID: "0-1023"})
		return err
	})
	assertUnderDoherty(t, "config", func() error {
		_, err := api.Config(ctx, protocol.ConfigRequest{Namespace: ns})
		return err
	})
	assertUnderDoherty(t, "ls", func() error {
		_, err := api.List(ctx, protocol.ListRequest{})
		return err
	})
	assertUnderDoherty(t, "rm", func() error {
		_, err := api.Delete(ctx, protocol.DeleteRequest{Namespace: ns})
		return err
	})
}

func TestListNamespacesAuthAndScoping(t *testing.T) {
	ts, _ := newTestServer(t, "admin-tok\nwork-tok:/work\nbot-tok:/work/bot\n", serverPlainHTTP)
	ctx := context.Background()

	admin := newClient(t, ts, "admin-tok")
	for _, ns := range []string{"/personal/main", "/work", "/work/bot", "/work/bot/sub", "/work/other", "/worker"} {
		if _, err := admin.Init(ctx, protocol.InitRequest{Namespace: ns}); err != nil {
			t.Fatalf("init %s: %v", ns, err)
		}
	}

	// Unauthenticated /v1/ls with malformed JSON returns 401 before body decode.
	unauthReq, err := http.NewRequest(http.MethodPost, ts.URL+protocol.PathList, bytes.NewBufferString("{bad"))
	if err != nil {
		t.Fatalf("new unauth ls request: %v", err)
	}
	unauthResp, err := ts.Client().Do(unauthReq)
	if err != nil {
		t.Fatalf("unauth ls request failed: %v", err)
	}
	unauthResp.Body.Close()
	if unauthResp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("unauth ls status = %d, want 401", unauthResp.StatusCode)
	}

	// Admin lists all namespaces sorted.
	all, err := admin.List(ctx, protocol.ListRequest{})
	if err != nil || len(all.Namespaces) != 6 {
		t.Fatalf("admin ls / = (%+v, %v)", all, err)
	}

	// Empty subtree returns 200 OK with no namespaces.
	none, err := admin.List(ctx, protocol.ListRequest{Prefix: "/missing"})
	if err != nil || len(none.Namespaces) != 0 {
		t.Fatalf("admin ls /missing = (%+v, %v)", none, err)
	}

	// Scoped token sees only namespaces inside its prefix when it queries /.
	work := newClient(t, ts, "work-tok")
	workAll, err := work.List(ctx, protocol.ListRequest{})
	if err != nil || fmt.Sprint(workAll.Namespaces) != "[/work /work/bot /work/bot/sub /work/other]" {
		t.Fatalf("work ls / = (%+v, %v)", workAll, err)
	}

	// Child-scoped token sees only its own subtree under a parent prefix.
	bot := newClient(t, ts, "bot-tok")
	botParent, err := bot.List(ctx, protocol.ListRequest{Prefix: "/work/"})
	if err != nil || fmt.Sprint(botParent.Namespaces) != "[/work/bot /work/bot/sub]" {
		t.Fatalf("bot ls /work/ = (%+v, %v)", botParent, err)
	}

	// Disjoint prefix returns 403 Forbidden.
	for _, denied := range []string{"/personal", "/worker"} {
		_, err := work.List(ctx, protocol.ListRequest{Prefix: denied})
		var apiErr *client.APIError
		if !errors.As(err, &apiErr) || apiErr.StatusCode != http.StatusForbidden {
			t.Fatalf("expected 403 for ls %s, got %v", denied, err)
		}
	}

	// Invalid prefix returns 400 Bad Request.
	for _, bad := range []string{"no-slash", "//", "/work//sub"} {
		_, err := admin.List(ctx, protocol.ListRequest{Prefix: bad})
		var apiErr *client.APIError
		if !errors.As(err, &apiErr) || apiErr.StatusCode != http.StatusBadRequest {
			t.Fatalf("expected 400 for ls %q, got %v", bad, err)
		}
	}
}

func TestDeleteNamespaceAuthAndScoping(t *testing.T) {
	ts, _ := newTestServer(t, "admin-tok\nwork-tok:/work\n", serverPlainHTTP)
	ctx := context.Background()

	admin := newClient(t, ts, "admin-tok")
	for _, ns := range []string{"/personal/main", "/work", "/work/bot", "/worker"} {
		if _, err := admin.Init(ctx, protocol.InitRequest{Namespace: ns}); err != nil {
			t.Fatalf("init %s: %v", ns, err)
		}
	}

	if _, err := admin.Note(ctx, protocol.NoteRequest{Namespace: "/work", Text: "work memory"}); err != nil {
		t.Fatalf("note /work: %v", err)
	}
	if _, err := admin.Note(ctx, protocol.NoteRequest{Namespace: "/work/bot", Text: "bot memory"}); err != nil {
		t.Fatalf("note /work/bot: %v", err)
	}

	// Unauthenticated /v1/rm with malformed JSON returns 401 before body decode.
	unauthReq, err := http.NewRequest(http.MethodPost, ts.URL+protocol.PathDelete, bytes.NewBufferString("{bad"))
	if err != nil {
		t.Fatalf("new unauth rm request: %v", err)
	}
	unauthResp, err := ts.Client().Do(unauthReq)
	if err != nil {
		t.Fatalf("unauth rm request failed: %v", err)
	}
	unauthResp.Body.Close()
	if unauthResp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("unauth rm status = %d, want 401", unauthResp.StatusCode)
	}

	// Unknown JSON field returns 400 Bad Request.
	badReq, err := http.NewRequest(
		http.MethodPost,
		ts.URL+protocol.PathDelete,
		bytes.NewBufferString(`{"namespace":"/work","extra":true}`),
	)
	if err != nil {
		t.Fatalf("new unknown field rm request: %v", err)
	}
	badReq.Header.Set(protocol.HeaderAuthorization, protocol.BearerPrefix+"admin-tok")
	badReq.Header.Set(protocol.HeaderContentType, protocol.ContentTypeJSON)
	badResp, err := ts.Client().Do(badReq)
	if err != nil {
		t.Fatalf("unknown field rm request failed: %v", err)
	}
	badResp.Body.Close()
	if badResp.StatusCode != http.StatusBadRequest {
		t.Fatalf("unknown field rm status = %d, want 400", badResp.StatusCode)
	}

	// Invalid namespaces return 400 Bad Request.
	for _, bad := range []string{"", "/", "no-slash", "/work/", "/a/../b"} {
		_, err := admin.Delete(ctx, protocol.DeleteRequest{Namespace: bad})
		var apiErr *client.APIError
		if !errors.As(err, &apiErr) || apiErr.StatusCode != http.StatusBadRequest {
			t.Fatalf("expected 400 for rm %q, got %v", bad, err)
		}
	}

	// Out-of-scope namespaces return 403 whether they exist or not.
	work := newClient(t, ts, "work-tok")
	for _, denied := range []string{"/personal/main", "/worker", "/worker/missing"} {
		_, err := work.Delete(ctx, protocol.DeleteRequest{Namespace: denied})
		var apiErr *client.APIError
		if !errors.As(err, &apiErr) || apiErr.StatusCode != http.StatusForbidden {
			t.Fatalf("expected 403 for rm %s, got %v", denied, err)
		}
	}

	// Exact delete removes /work and leaves /work/bot and /worker intact.
	delResp, err := work.Delete(ctx, protocol.DeleteRequest{Namespace: "/work"})
	if err != nil || delResp.Namespace != "/work" {
		t.Fatalf("work rm /work = (%+v, %v)", delResp, err)
	}

	all, err := admin.List(ctx, protocol.ListRequest{})
	if err != nil || fmt.Sprint(all.Namespaces) != "[/personal/main /work/bot /worker]" {
		t.Fatalf("namespaces after rm /work = (%+v, %v)", all, err)
	}

	botWake, err := work.Wake(ctx, protocol.WakeRequest{Namespace: "/work/bot"})
	if err != nil || len(botWake.Lines) != 1 {
		t.Fatalf("wake /work/bot after rm /work = (%+v, %v)", botWake, err)
	}

	// Missing namespace inside scope returns 404 with no init hint.
	_, err = work.Delete(ctx, protocol.DeleteRequest{Namespace: "/work"})
	var apiErr *client.APIError
	if !errors.As(err, &apiErr) || apiErr.StatusCode != http.StatusNotFound || apiErr.Hint != protocol.HintNone {
		t.Fatalf("expected 404 with no hint for missing /work, got %v", err)
	}

	// Init after delete creates a clean empty namespace.
	reinit, err := work.Init(ctx, protocol.InitRequest{Namespace: "/work"})
	if err != nil || !reinit.Created || reinit.MemoryCount != 0 {
		t.Fatalf("re-init /work = (%+v, %v)", reinit, err)
	}
}

func TestConcurrentHTTPNotes(t *testing.T) {
	ts, _ := newTestServer(t, "race-secret", serverPlainHTTP)
	api := newClient(t, ts, "race-secret")
	ctx := context.Background()
	ns := "/concurrent/test"

	if _, err := api.Init(ctx, protocol.InitRequest{Namespace: ns}); err != nil {
		t.Fatalf("init failed: %v", err)
	}

	const clients = 16
	var wg sync.WaitGroup
	ids := make(chan int, clients)
	errs := make(chan error, clients)

	for i := 0; i < clients; i++ {
		wg.Add(1)
		go func(idx int) {
			defer wg.Done()
			c := newClient(t, ts, "race-secret")
			resp, err := c.Note(ctx, protocol.NoteRequest{
				Namespace: ns,
				Text:      fmt.Sprintf("concurrent http note %d", idx),
			})
			if err != nil {
				errs <- err
				return
			}
			ids <- resp.ID
		}(i)
	}

	wg.Wait()
	close(ids)
	close(errs)

	for err := range errs {
		t.Fatalf("concurrent HTTP note failed: %v", err)
	}

	seen := make(map[int]bool, clients)
	for id := range ids {
		seen[id] = true
	}
	if len(seen) != clients {
		t.Fatalf("got %d unique IDs, want %d", len(seen), clients)
	}
}

func assertUnderDoherty(t *testing.T, name string, op func() error) {
	t.Helper()

	start := time.Now()
	err := op()
	elapsed := time.Since(start)

	if err != nil {
		t.Fatalf("latency op %s failed: %v", name, err)
	}

	if elapsed >= dohertyThreshold {
		t.Fatalf("latency op %s took %v, exceeds Doherty threshold %v", name, elapsed, dohertyThreshold)
	}
}

func fakeCompress(p *protocol.NapPrompt) string {
	var parts []string
	for _, e := range p.Entries {
		parts = append(parts, fmt.Sprintf("#%d %s", e.ID, e.Text))
	}
	for _, h := range p.Halves {
		parts = append(parts, fmt.Sprintf("#%s %s", h.BlockID, h.Text))
	}
	joined := strings.Join(parts, " ")
	if len(joined) > p.MaxBytes {
		joined = joined[:p.MaxBytes]
	}
	return strings.TrimSpace(joined)
}
