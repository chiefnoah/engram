package main

import (
	"bytes"
	"os"
	"path/filepath"
	"testing"
)

func TestParseConfigPrecedence(t *testing.T) {
	env := map[string]string{
		envListen:         "0.0.0.0:9000",
		envDB:             "/tmp/env.db",
		envTokens:         "env-tok",
		envMaxImportBytes: "4096",
	}

	var stderr bytes.Buffer
	cfg, err := parseConfig(
		[]string{"--listen", "127.0.0.1:9111", "--db", "/tmp/flag.db"},
		func(k string) string { return env[k] },
		&stderr,
	)
	if err != nil {
		t.Fatalf("parseConfig failed: %v", err)
	}

	if cfg.listen != "127.0.0.1:9111" {
		t.Fatalf("listen = %q, want flag override", cfg.listen)
	}
	if cfg.dbPath != "/tmp/flag.db" {
		t.Fatalf("dbPath = %q, want flag override", cfg.dbPath)
	}
	if cfg.tokens != "env-tok" {
		t.Fatalf("tokens = %q, want env value", cfg.tokens)
	}
	if cfg.maxImportBytes != 4096 {
		t.Fatalf("maxImportBytes = %d, want 4096", cfg.maxImportBytes)
	}
}

func TestLoadAuthorizerFromEnvAndFile(t *testing.T) {
	tokFile := filepath.Join(t.TempDir(), "tokens")
	if err := os.WriteFile(tokFile, []byte("# comment\nfile-tok:/work\n"), 0o600); err != nil {
		t.Fatalf("write tokens file: %v", err)
	}

	auth, err := loadAuthorizer("inline-tok:/personal", tokFile)
	if err != nil {
		t.Fatalf("loadAuthorizer failed: %v", err)
	}

	if auth.Authorize("inline-tok", "/personal/a") == 0 {
		t.Fatal("inline token failed")
	}

	if _, err := loadAuthorizer("", ""); err == nil {
		t.Fatal("empty token sources must fail closed")
	}
}

func TestRunRejectsHalfTLSConfig(t *testing.T) {
	var out, errOut bytes.Buffer
	err := run(
		[]string{"--tokens", "tok", "--tls-cert", "/tmp/cert.pem"},
		func(string) string { return "" },
		&out,
		&errOut,
	)
	if err == nil {
		t.Fatal("expected error when only --tls-cert is provided")
	}
}
