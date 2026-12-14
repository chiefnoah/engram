package cli_test

import (
	"bytes"
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"engram/internal/cli"
	"engram/internal/core"
	"engram/internal/server"
	"engram/internal/store"
)

func setupServer(t *testing.T) *httptest.Server {
	t.Helper()

	st, err := store.Open(filepath.Join(t.TempDir(), "cli.db"))
	if err != nil {
		t.Fatalf("open sqlite: %v", err)
	}
	t.Cleanup(func() { _ = st.Close() })

	rules, err := core.ParseTokenSpec("secret-tok:/personal,/work")
	if err != nil {
		t.Fatalf("parse tokens: %v", err)
	}

	auth, err := core.NewAuthorizer(rules)
	if err != nil {
		t.Fatalf("new authorizer: %v", err)
	}

	svc := core.NewService(st, func() time.Time {
		return time.Date(2026, 7, 1, 10, 0, 0, 0, time.UTC)
	})

	ts := httptest.NewServer(server.New(svc, auth, server.Options{}))
	t.Cleanup(ts.Close)
	return ts
}

func runCLI(ts *httptest.Server, env map[string]string, args ...string) (int, string, string) {
	var out, errOut bytes.Buffer
	code := cli.Run(context.Background(), cli.RunConfig{
		Prog: "engram",
		Args: args,
		Getenv: func(k string) string {
			return env[k]
		},
		Stdout:     &out,
		Stderr:     &errOut,
		HTTPClient: ts.Client(),
		Now: func() time.Time {
			return time.Date(2026, 7, 1, 10, 0, 0, 0, time.UTC)
		},
	})
	return code, out.String(), errOut.String()
}

func TestCLIFullWorkflow(t *testing.T) {
	ts := setupServer(t)

	tokFile := filepath.Join(t.TempDir(), "token")
	if err := os.WriteFile(tokFile, []byte("secret-tok\n"), 0o600); err != nil {
		t.Fatalf("write token file: %v", err)
	}

	env := map[string]string{
		cli.EnvURL:       ts.URL,
		cli.EnvTokenFile: tokFile,
		cli.EnvNamespace: "/personal/agent",
	}

	// Missing namespace fails with actionable init instruction.
	code, _, errOut := runCLI(ts, env, "wake")
	if code != 1 || !strings.Contains(errOut, "engram init") {
		t.Fatalf("missing ns wake = (%d, %q)", code, errOut)
	}

	// Init creates namespace and prints AGENTS.md block.
	code, out, errOut := runCLI(ts, env, "init")
	if code != 0 || !strings.Contains(out, "## Memory") || !strings.Contains(out, "/personal/agent") {
		t.Fatalf("init = (%d, %q, %q)", code, out, errOut)
	}

	// Re-init is idempotent.
	code, out, _ = runCLI(ts, env, "init")
	if code != 0 || !strings.Contains(out, "Found /personal/agent") {
		t.Fatalf("re-init = (%d, %q)", code, out)
	}

	// Empty wake says "You are awake."
	code, out, _ = runCLI(ts, env, "wake")
	if code != 0 || !strings.Contains(out, "No memories yet") || !strings.HasSuffix(strings.TrimSpace(out), "You are awake.") {
		t.Fatalf("empty wake = (%d, %q)", code, out)
	}

	// Two notes trigger a nap prompt with an executable "Run: engram nap 0-1 ..." line.
	code, out, _ = runCLI(ts, env, "note", "first memory")
	if code != 0 || !strings.Contains(out, "Saved as #0.") {
		t.Fatalf("first note = (%d, %q)", code, out)
	}

	code, out, _ = runCLI(ts, env, "note", "second memory")
	if code != 0 || !strings.Contains(out, `Run: engram nap 0-1 "<your line>"`) {
		t.Fatalf("second note did not prompt nap: (%d, %q)", code, out)
	}

	code, out, _ = runCLI(ts, env, "nap", "0-1", "both initial memories")
	if code != 0 || !strings.Contains(out, "0-1 saved.") || !strings.Contains(out, "Nothing left to compress.") {
		t.Fatalf("nap submit = (%d, %q)", code, out)
	}

	// Recall, zoom, config, forget.
	code, out, _ = runCLI(ts, env, "recall", "first")
	if code != 0 || !strings.Contains(out, "#0 ") || !strings.Contains(out, "1 match.") {
		t.Fatalf("recall = (%d, %q)", code, out)
	}

	code, out, _ = runCLI(ts, env, "zoom", "0-1")
	if code != 0 || !strings.Contains(out, "first memory") || !strings.Contains(out, "second memory") {
		t.Fatalf("zoom = (%d, %q)", code, out)
	}

	code, out, _ = runCLI(ts, env, "config", "WAKE_LINES=16")
	if code != 0 || !strings.Contains(out, "16") || !strings.Contains(out, "(default 96)") {
		t.Fatalf("config set = (%d, %q)", code, out)
	}

	code, out, _ = runCLI(ts, env, "forget", "0-1")
	if code != 0 || !strings.Contains(out, "Forgot 1 summary, from 0-1 up. Run: engram nap") {
		t.Fatalf("forget = (%d, %q)", code, out)
	}

	// Global flag overrides environment namespace and structured hints append recovery orders.
	code, out, errOut = runCLI(ts, env, "-n", "/work/override", "init")
	if code != 0 || !strings.Contains(out, "Created /work/override.") {
		t.Fatalf("flag namespace override = (%d, %q, %q)", code, out, errOut)
	}

	// ls prints sorted accessible namespaces one per line, optionally under a prefix.
	code, out, errOut = runCLI(ts, env, "ls")
	if code != 0 || out != "/personal/agent\n/work/override\n" {
		t.Fatalf("ls = (%d, %q, %q)", code, out, errOut)
	}
	code, out, errOut = runCLI(ts, env, "ls", "/work")
	if code != 0 || out != "/work/override\n" {
		t.Fatalf("ls /work = (%d, %q, %q)", code, out, errOut)
	}
	code, out, errOut = runCLI(ts, env, "ls", "/work/missing")
	if code != 0 || out != "" {
		t.Fatalf("ls /work/missing = (%d, %q, %q)", code, out, errOut)
	}
	code, _, errOut = runCLI(ts, env, "ls", "/work", "/extra")
	if code != 1 || !strings.Contains(errOut, "usage: engram ls [prefix]") {
		t.Fatalf("ls too many args = (%d, %q)", code, errOut)
	}

	code, _, errOut = runCLI(ts, env, "zoom", "1048576-2097151")
	if code != 1 || !strings.Contains(errOut, "Run: engram wake") {
		t.Fatalf("zoom beyond memory hint = (%d, %q)", code, errOut)
	}

	// Missing command prints usage and exits 0; unknown command exits 1.
	code, out, _ = runCLI(ts, env)
	if code != 0 || !strings.Contains(out, "engram init") {
		t.Fatalf("no-arg usage = (%d, %q)", code, out)
	}
	code, _, errOut = runCLI(ts, env, "bogus")
	if code != 1 || !strings.Contains(errOut, "No such command: bogus") {
		t.Fatalf("unknown cmd = (%d, %q)", code, errOut)
	}
}

func TestCLIRejectsPlainHTTPNonLoopback(t *testing.T) {
	ts := setupServer(t)
	env := map[string]string{
		cli.EnvURL:       "http://engram.example.com",
		cli.EnvToken:     "secret-tok",
		cli.EnvNamespace: "/personal/agent",
	}

	code, _, errOut := runCLI(ts, env, "wake")
	if code != 1 || !strings.Contains(errOut, "refusing plain HTTP") {
		t.Fatalf("expected plain HTTP refusal, got (%d, %q)", code, errOut)
	}
}

func TestCLIImportValidation(t *testing.T) {
	ts := setupServer(t)
	env := map[string]string{
		cli.EnvURL:       ts.URL,
		cli.EnvToken:     "secret-tok",
		cli.EnvNamespace: "/work/import",
	}

	if code, _, errOut := runCLI(ts, env, "init"); code != 0 {
		t.Fatalf("init failed: %s", errOut)
	}

	dir := t.TempDir()

	// Non-UTF-8 file must fail cleanly.
	latinPath := filepath.Join(dir, "latin1.txt")
	if err := os.WriteFile(latinPath, []byte("2026-01-01 caf\xe9\n"), 0o600); err != nil {
		t.Fatalf("write latin1: %v", err)
	}
	code, _, errOut := runCLI(ts, env, "import", latinPath)
	if code != 1 || !strings.Contains(errOut, "not UTF-8") {
		t.Fatalf("non-UTF-8 import = (%d, %q)", code, errOut)
	}

	// Impossible calendar date must fail cleanly.
	badDatePath := filepath.Join(dir, "baddate.txt")
	if err := os.WriteFile(badDatePath, []byte("2027-99-99 impossible\n"), 0o600); err != nil {
		t.Fatalf("write bad date: %v", err)
	}
	code, _, errOut = runCLI(ts, env, "import", badDatePath)
	if code != 1 || !strings.Contains(errOut, "not a real date") {
		t.Fatalf("bad date import = (%d, %q)", code, errOut)
	}

	// Valid import succeeds.
	okPath := filepath.Join(dir, "ok.txt")
	if err := os.WriteFile(okPath, []byte("2026-01-01 first\n2026-01-02 second\n"), 0o600); err != nil {
		t.Fatalf("write valid import: %v", err)
	}
	code, out, errOut := runCLI(ts, env, "import", okPath)
	if code != 0 || !strings.Contains(out, "Imported 2 memories, #0 to #1.") || !strings.Contains(out, "1 compression pending.") {
		t.Fatalf("valid import = (%d, %q, %q)", code, out, errOut)
	}
}

func TestCLIDeleteNamespace(t *testing.T) {
	ts := setupServer(t)
	env := map[string]string{
		cli.EnvURL:       ts.URL,
		cli.EnvToken:     "secret-tok",
		cli.EnvNamespace: "/personal/keep",
	}

	for _, ns := range []string{"/personal/keep", "/personal/target", "/personal/target/child", "/personal/after"} {
		if code, _, errOut := runCLI(ts, env, "-n", ns, "init"); code != 0 {
			t.Fatalf("init %s failed: %s", ns, errOut)
		}
	}

	// Global and subcommand help hide the confirmation flag.
	code, out, errOut := runCLI(ts, env, "--help")
	if code != 0 || !strings.Contains(out, "engram rm <namespace>") || strings.Contains(out+errOut, "--yes-really-delete") {
		t.Fatalf("global help = (%d, %q, %q)", code, out, errOut)
	}
	for _, flagArg := range []string{"-h", "--help"} {
		code, out, errOut = runCLI(ts, env, "rm", flagArg)
		if code != 0 || !strings.Contains(out, "usage: engram rm <namespace>") || strings.Contains(out+errOut, "--yes-really-delete") {
			t.Fatalf("rm %s = (%d, %q, %q)", flagArg, code, out, errOut)
		}
	}

	// Invalid calls fail, keep ENGRAM_NAMESPACE intact, and hide the confirmation flag.
	badArgs := [][]string{
		{"rm"},
		{"rm", "--yes-really-delete"},
		{"rm", "/personal/target", "/personal/after"},
		{"rm", "--force", "/personal/target"},
		{"rm", "--", "--yes-really-delete"},
	}
	for _, args := range badArgs {
		code, out, errOut = runCLI(ts, env, args...)
		if code != 1 {
			t.Fatalf("args %v = (%d, %q, %q), want exit 1", args, code, out, errOut)
		}
		if args[len(args)-1] != "--yes-really-delete" && strings.Contains(out+errOut, "--yes-really-delete") {
			t.Fatalf("args %v leaked hidden flag: out=%q err=%q", args, out, errOut)
		}
	}

	// Unconfirmed rm prints the warning to stdout, hides the flag, and makes no HTTP call.
	hits := 0
	spy := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		hits++
		w.WriteHeader(http.StatusInternalServerError)
	}))
	defer spy.Close()

	spyEnv := map[string]string{
		cli.EnvURL:       spy.URL,
		cli.EnvToken:     "secret-tok",
		cli.EnvNamespace: "/personal/keep",
	}
	for _, args := range [][]string{
		{"rm", "/personal/target"},
		{"rm", "--yes-really-delete=false", "/personal/target"},
	} {
		code, out, errOut = runCLI(spy, spyEnv, args...)
		if code != 1 || errOut != "" {
			t.Fatalf("unconfirmed %v = (%d, %q, %q)", args, code, out, errOut)
		}
		if !strings.Contains(out, "This command did not delete /personal/target.") ||
			!strings.Contains(out, "Make sure that you want to delete this namespace permanently.") ||
			!strings.Contains(out, "Agents must never delete a namespace.") {
			t.Fatalf("unconfirmed %v warning mismatch: %q", args, out)
		}
		if strings.Contains(out, "--yes-really-delete") {
			t.Fatalf("unconfirmed %v leaked hidden flag: %q", args, out)
		}
	}
	if hits != 0 {
		t.Fatalf("unconfirmed rm sent %d HTTP requests, want 0", hits)
	}

	// Confirmed delete works with the hidden flag before or after the namespace.
	code, out, errOut = runCLI(ts, env, "rm", "--yes-really-delete", "/personal/target")
	if code != 0 || out != "Deleted /personal/target.\n" || errOut != "" {
		t.Fatalf("confirmed rm before = (%d, %q, %q)", code, out, errOut)
	}

	code, out, errOut = runCLI(ts, env, "rm", "/personal/after", "--yes-really-delete")
	if code != 0 || out != "Deleted /personal/after.\n" || errOut != "" {
		t.Fatalf("confirmed rm after = (%d, %q, %q)", code, out, errOut)
	}

	// ENGRAM_NAMESPACE and child namespaces stay intact.
	code, out, errOut = runCLI(ts, env, "ls")
	if code != 0 || out != "/personal/keep\n/personal/target/child\n" {
		t.Fatalf("ls after rm = (%d, %q, %q)", code, out, errOut)
	}

	// Missing namespace fails with no init hint. Forbidden namespace fails with 403.
	code, _, errOut = runCLI(ts, env, "rm", "--yes-really-delete", "/personal/missing")
	if code != 1 || !strings.Contains(errOut, "No namespace at /personal/missing.") || strings.Contains(errOut, "engram init") {
		t.Fatalf("missing rm = (%d, %q)", code, errOut)
	}

	code, _, errOut = runCLI(ts, env, "rm", "--yes-really-delete", "/forbidden/ns")
	if code != 1 || !strings.Contains(errOut, "Token cannot access namespace /forbidden/ns.") {
		t.Fatalf("forbidden rm = (%d, %q)", code, errOut)
	}
}
