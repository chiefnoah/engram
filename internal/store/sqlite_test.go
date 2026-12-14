package store

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"sync"
	"testing"

	"engram/internal/core"
	"engram/internal/protocol"
)

func TestSQLiteNamespaceIsolationAndPersistence(t *testing.T) {
	ctx := context.Background()
	dbPath := filepath.Join(t.TempDir(), "sub", "engram.db")

	st, err := Open(dbPath)
	if err != nil {
		t.Fatalf("Open failed: %v", err)
	}

	resA, err := st.InitNamespace(ctx, "/alpha")
	if err != nil || !resA.Created || resA.MemoryCount != 0 {
		t.Fatalf("InitNamespace(/alpha) = (%+v, %v)", resA, err)
	}

	resA2, err := st.InitNamespace(ctx, "/alpha")
	if err != nil || resA2.Created {
		t.Fatalf("second InitNamespace(/alpha) = (%+v, %v)", resA2, err)
	}

	if _, err := st.InitNamespace(ctx, "/beta"); err != nil {
		t.Fatalf("InitNamespace(/beta) failed: %v", err)
	}

	idA, _, err := st.AppendMemories(ctx, "/alpha", []protocol.ImportItem{
		{Date: "2026-01-01", Text: "alpha zero"},
		{Date: "2026-01-02", Text: "alpha one"},
	}, core.DateCheckMonotonic)
	if err != nil || idA != 0 {
		t.Fatalf("AppendMemories(/alpha) = (%d, %v)", idA, err)
	}

	idB, _, err := st.AppendMemories(ctx, "/beta", []protocol.ImportItem{
		{Date: "2026-01-01", Text: "beta zero"},
	}, core.DateCheckMonotonic)
	if err != nil || idB != 0 {
		t.Fatalf("AppendMemories(/beta) = (%d, %v)", idB, err)
	}

	// Backward date must fail monotonically.
	if _, _, err := st.AppendMemories(ctx, "/alpha", []protocol.ImportItem{
		{Date: "2025-12-31", Text: "back in time"},
	}, core.DateCheckMonotonic); err == nil {
		t.Fatal("monotonic import accepted backwards date")
	}

	status, err := st.PutSummary(ctx, "/alpha", core.Block{Lo: 0, Hi: 2}, "alpha summary")
	if err != nil || status != core.PutSaved {
		t.Fatalf("PutSummary = (%v, %v)", status, err)
	}

	status2, err := st.PutSummary(ctx, "/alpha", core.Block{Lo: 0, Hi: 2}, "duplicate")
	if err != nil || status2 != core.PutAlreadySettled {
		t.Fatalf("duplicate PutSummary = (%v, %v)", status2, err)
	}

	if err := st.Close(); err != nil {
		t.Fatalf("Close failed: %v", err)
	}

	// Reopen database and verify persistence.
	st2, err := Open(dbPath)
	if err != nil {
		t.Fatalf("reopen failed: %v", err)
	}
	defer st2.Close()

	err = st2.ReadTx(ctx, "/alpha", func(v core.ReadView) error {
		n, err := v.LogLen()
		if err != nil || n != 2 {
			t.Fatalf("reopened /alpha len = (%d, %v)", n, err)
		}
		sum, ok, err := v.TreeGet(core.Block{Lo: 0, Hi: 2})
		if err != nil || !ok || sum != "alpha summary" {
			t.Fatalf("reopened summary = (%q, %v, %v)", sum, ok, err)
		}
		return nil
	})
	if err != nil {
		t.Fatalf("ReadTx(/alpha) failed: %v", err)
	}

	err = st2.ReadTx(ctx, "/beta", func(v core.ReadView) error {
		n, err := v.LogLen()
		if err != nil || n != 1 {
			t.Fatalf("reopened /beta len = (%d, %v)", n, err)
		}
		if _, ok, err := v.TreeGet(core.Block{Lo: 0, Hi: 2}); err != nil || ok {
			t.Fatalf("/beta leaked /alpha summary")
		}
		return nil
	})
	if err != nil {
		t.Fatalf("ReadTx(/beta) failed: %v", err)
	}
}

func TestSQLiteConcurrentAppends(t *testing.T) {
	ctx := context.Background()
	st, err := Open(filepath.Join(t.TempDir(), "race.db"))
	if err != nil {
		t.Fatalf("Open failed: %v", err)
	}
	defer st.Close()

	if _, err := st.InitNamespace(ctx, "/race"); err != nil {
		t.Fatalf("InitNamespace failed: %v", err)
	}

	const workers = 24
	var wg sync.WaitGroup
	ids := make(chan int, workers)
	errs := make(chan error, workers)

	for i := 0; i < workers; i++ {
		wg.Add(1)
		go func(idx int) {
			defer wg.Done()
			id, _, err := st.AppendMemories(ctx, "/race", []protocol.ImportItem{
				{Date: "2026-06-01", Text: fmt.Sprintf("parallel note %d", idx)},
			}, core.DateCheckNone)
			if err != nil {
				errs <- err
				return
			}
			ids <- id
		}(i)
	}

	wg.Wait()
	close(ids)
	close(errs)

	for err := range errs {
		t.Fatalf("concurrent AppendMemories error: %v", err)
	}

	seen := make(map[int]bool, workers)
	for id := range ids {
		if seen[id] {
			t.Fatalf("duplicate ID assigned: %d", id)
		}
		seen[id] = true
	}

	if len(seen) != workers {
		t.Fatalf("got %d IDs, want %d", len(seen), workers)
	}
	for i := 0; i < workers; i++ {
		if !seen[i] {
			t.Fatalf("missing ID %d", i)
		}
	}
}

func TestSQLiteListNamespaces(t *testing.T) {
	ctx := context.Background()
	st, err := Open(filepath.Join(t.TempDir(), "list.db"))
	if err != nil {
		t.Fatalf("Open failed: %v", err)
	}
	defer st.Close()

	for _, ns := range []string{"/work/b", "/work", "/worker", "/work/a", "/my_team/bot", "/myXteam/bot"} {
		if _, err := st.InitNamespace(ctx, ns); err != nil {
			t.Fatalf("InitNamespace(%s) failed: %v", ns, err)
		}
	}

	all, err := st.ListNamespaces(ctx, "/")
	if err != nil || len(all) != 6 {
		t.Fatalf("ListNamespaces(/) = (%v, %v)", all, err)
	}

	work, err := st.ListNamespaces(ctx, "/work")
	if err != nil || fmt.Sprint(work) != "[/work /work/a /work/b]" {
		t.Fatalf("ListNamespaces(/work) = (%v, %v)", work, err)
	}

	// Underscore must match literally, never as an SQL LIKE wildcard.
	under, err := st.ListNamespaces(ctx, "/my_team")
	if err != nil || fmt.Sprint(under) != "[/my_team/bot]" {
		t.Fatalf("ListNamespaces(/my_team) = (%v, %v)", under, err)
	}
}

func TestSQLiteDeleteNamespace(t *testing.T) {
	ctx := context.Background()
	dbPath := filepath.Join(t.TempDir(), "delete.db")

	st, err := Open(dbPath)
	if err != nil {
		t.Fatalf("Open failed: %v", err)
	}

	for _, ns := range []string{"/work", "/work/bot", "/worker"} {
		if _, err := st.InitNamespace(ctx, ns); err != nil {
			t.Fatalf("InitNamespace(%s) failed: %v", ns, err)
		}
	}

	if _, _, err := st.AppendMemories(ctx, "/work", []protocol.ImportItem{
		{Date: "2026-01-01", Text: "work zero"},
		{Date: "2026-01-02", Text: "work one"},
	}, core.DateCheckMonotonic); err != nil {
		t.Fatalf("AppendMemories(/work) failed: %v", err)
	}

	if status, err := st.PutSummary(ctx, "/work", core.Block{Lo: 0, Hi: 2}, "work summary"); err != nil || status != core.PutSaved {
		t.Fatalf("PutSummary(/work) = (%v, %v)", status, err)
	}

	wake16 := 16
	if _, err := st.UpdateConfig(ctx, "/work", map[string]*int{protocol.KnobWakeLines: &wake16}); err != nil {
		t.Fatalf("UpdateConfig(/work) failed: %v", err)
	}

	for _, ns := range []string{"/work/bot", "/worker"} {
		if _, _, err := st.AppendMemories(ctx, ns, []protocol.ImportItem{
			{Date: "2026-01-01", Text: ns + " zero"},
		}, core.DateCheckMonotonic); err != nil {
			t.Fatalf("AppendMemories(%s) failed: %v", ns, err)
		}
	}

	if err := st.DeleteNamespace(ctx, "/work"); err != nil {
		t.Fatalf("DeleteNamespace(/work) failed: %v", err)
	}

	// A second delete on a missing namespace returns ErrNotFound with no init hint.
	err = st.DeleteNamespace(ctx, "/work")
	var domErr *core.Error
	if !errors.As(err, &domErr) || domErr.Kind != core.ErrNotFound || domErr.Hint != protocol.HintNone {
		t.Fatalf("second DeleteNamespace(/work) = %v, want ErrNotFound with no hint", err)
	}

	if err := st.Close(); err != nil {
		t.Fatalf("Close failed: %v", err)
	}

	st2, err := Open(dbPath)
	if err != nil {
		t.Fatalf("reopen failed: %v", err)
	}
	defer st2.Close()

	// Child and sibling namespaces stay intact after exact deletion.
	remaining, err := st2.ListNamespaces(ctx, "/")
	if err != nil || fmt.Sprint(remaining) != "[/work/bot /worker]" {
		t.Fatalf("ListNamespaces(/) = (%v, %v)", remaining, err)
	}

	for _, ns := range []string{"/work/bot", "/worker"} {
		err = st2.ReadTx(ctx, ns, func(v core.ReadView) error {
			n, err := v.LogLen()
			if err != nil || !v.Exists() || n != 1 {
				t.Fatalf("ReadTx(%s) = (exists=%v, len=%d, err=%v)", ns, v.Exists(), n, err)
			}
			return nil
		})
		if err != nil {
			t.Fatalf("ReadTx(%s) failed: %v", ns, err)
		}
	}

	// Init on the deleted namespace creates an empty namespace with default configuration.
	reinit, err := st2.InitNamespace(ctx, "/work")
	if err != nil || !reinit.Created || reinit.MemoryCount != 0 || reinit.Config.WakeLines != core.DefaultWakeLines {
		t.Fatalf("re-init /work = (%+v, %v)", reinit, err)
	}

	err = st2.ReadTx(ctx, "/work", func(v core.ReadView) error {
		counts, err := v.TreeCounts()
		if err != nil || len(counts) != 0 {
			t.Fatalf("re-init /work tree counts = (%v, %v)", counts, err)
		}
		return nil
	})
	if err != nil {
		t.Fatalf("ReadTx(/work) failed: %v", err)
	}
}
