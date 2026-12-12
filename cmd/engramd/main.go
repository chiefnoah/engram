package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"log"
	"net/http"
	"os"
	"os/signal"
	"strconv"
	"strings"
	"syscall"
	"time"

	"engram/internal/core"
	"engram/internal/server"
	"engram/internal/store"
)

const (
	defaultListen   = "127.0.0.1:8420"
	defaultDBPath   = "engram.db"
	shutdownTimeout = 10 * time.Second

	envListen         = "ENGRAM_LISTEN"
	envDB             = "ENGRAM_DB"
	envTokens         = "ENGRAM_TOKENS"
	envTokensFile     = "ENGRAM_TOKENS_FILE"
	envTLSCert        = "ENGRAM_TLS_CERT"
	envTLSKey         = "ENGRAM_TLS_KEY"
	envMaxImportBytes = "ENGRAM_MAX_IMPORT_BYTES"
)

var version = "dev"

type serverConfig struct {
	listen         string
	dbPath         string
	tokens         string
	tokensFile     string
	tlsCert        string
	tlsKey         string
	maxImportBytes int64
	showVersion    bool
}

func main() {
	if err := run(os.Args[1:], os.Getenv, os.Stdout, os.Stderr); err != nil {
		fmt.Fprintln(os.Stderr, err.Error())
		os.Exit(1)
	}
}

func run(args []string, getenv func(string) string, stdout, stderr io.Writer) error {
	cfg, err := parseConfig(args, getenv, stderr)
	if err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return nil
		}
		return err
	}

	if cfg.showVersion {
		fmt.Fprintf(stdout, "engramd %s\n", version)
		return nil
	}

	if (cfg.tlsCert == "") != (cfg.tlsKey == "") {
		return errors.New("both --tls-cert and --tls-key are required for TLS")
	}

	auth, err := loadAuthorizer(cfg.tokens, cfg.tokensFile)
	if err != nil {
		return err
	}

	st, err := store.Open(cfg.dbPath)
	if err != nil {
		return err
	}
	defer st.Close()

	svc := core.NewService(st, time.Now)
	handler := server.New(svc, auth, server.Options{
		MaxImportBytes: cfg.maxImportBytes,
	})

	httpSrv := server.NewHTTPServer(cfg.listen, handler)
	logger := log.New(stderr, "engramd: ", log.LstdFlags)

	errCh := make(chan error, 1)
	go func() {
		if cfg.tlsCert != "" {
			logger.Printf("listen https on %s (db=%s)", cfg.listen, cfg.dbPath)
			errCh <- httpSrv.ListenAndServeTLS(cfg.tlsCert, cfg.tlsKey)
			return
		}

		logger.Printf("listen http on %s (db=%s)", cfg.listen, cfg.dbPath)
		errCh <- httpSrv.ListenAndServe()
	}()

	sigCh := make(chan os.Signal, 1)
	signal.Notify(sigCh, syscall.SIGINT, syscall.SIGTERM)
	defer signal.Stop(sigCh)

	select {
	case err := <-errCh:
		if errors.Is(err, http.ErrServerClosed) {
			return nil
		}
		return err
	case sig := <-sigCh:
		logger.Printf("received %s; shut down server", sig)
		ctx, cancel := context.WithTimeout(context.Background(), shutdownTimeout)
		defer cancel()

		if err := httpSrv.Shutdown(ctx); err != nil {
			return err
		}

		err := <-errCh
		if err != nil && !errors.Is(err, http.ErrServerClosed) {
			return err
		}
		return nil
	}
}

func parseConfig(args []string, getenv func(string) string, stderr io.Writer) (serverConfig, error) {
	cfg := serverConfig{
		listen:         envOrDefault(getenv, envListen, defaultListen),
		dbPath:         envOrDefault(getenv, envDB, defaultDBPath),
		tokens:         getenv(envTokens),
		tokensFile:     getenv(envTokensFile),
		tlsCert:        getenv(envTLSCert),
		tlsKey:         getenv(envTLSKey),
		maxImportBytes: server.DefaultMaxImportBytes,
	}

	if rawMax := strings.TrimSpace(getenv(envMaxImportBytes)); rawMax != "" {
		v, err := strconv.ParseInt(rawMax, 10, 64)
		if err != nil || v <= 0 {
			return serverConfig{}, fmt.Errorf("%s must be a positive integer", envMaxImportBytes)
		}
		cfg.maxImportBytes = v
	}

	fs := flag.NewFlagSet("engramd", flag.ContinueOnError)
	fs.SetOutput(stderr)

	fs.StringVar(&cfg.listen, "listen", cfg.listen, "listen address (env: ENGRAM_LISTEN)")
	fs.StringVar(&cfg.dbPath, "db", cfg.dbPath, "SQLite database path (env: ENGRAM_DB)")
	fs.StringVar(&cfg.tokens, "tokens", cfg.tokens, "inline token rules (env: ENGRAM_TOKENS)")
	fs.StringVar(&cfg.tokensFile, "tokens-file", cfg.tokensFile, "path to token rules file (env: ENGRAM_TOKENS_FILE)")
	fs.StringVar(&cfg.tlsCert, "tls-cert", cfg.tlsCert, "TLS certificate PEM path (env: ENGRAM_TLS_CERT)")
	fs.StringVar(&cfg.tlsKey, "tls-key", cfg.tlsKey, "TLS private key PEM path (env: ENGRAM_TLS_KEY)")
	fs.Int64Var(&cfg.maxImportBytes, "max-import-bytes", cfg.maxImportBytes, "max import request size in bytes (env: ENGRAM_MAX_IMPORT_BYTES)")
	fs.BoolVar(&cfg.showVersion, "version", false, "print server version and exit")

	if err := fs.Parse(args); err != nil {
		return serverConfig{}, err
	}

	if fs.NArg() > 0 {
		return serverConfig{}, fmt.Errorf("unexpected arguments: %s", strings.Join(fs.Args(), " "))
	}

	if cfg.maxImportBytes <= 0 {
		return serverConfig{}, errors.New("--max-import-bytes must be positive")
	}

	return cfg, nil
}

func loadAuthorizer(inlineSpec, filePath string) (*core.Authorizer, error) {
	var allRules []core.TokenRule

	if strings.TrimSpace(inlineSpec) != "" {
		rules, err := core.ParseTokenSpec(inlineSpec)
		if err != nil {
			return nil, fmt.Errorf("parse inline tokens: %w", err)
		}
		allRules = append(allRules, rules...)
	}

	if strings.TrimSpace(filePath) != "" {
		raw, err := os.ReadFile(filePath)
		if err != nil {
			return nil, fmt.Errorf("read tokens file: %w", err)
		}

		rules, err := core.ParseTokenSpec(string(raw))
		if err != nil {
			return nil, fmt.Errorf("parse tokens file %s: %w", filePath, err)
		}
		allRules = append(allRules, rules...)
	}

	return core.NewAuthorizer(allRules)
}

func envOrDefault(getenv func(string) string, key, fallback string) string {
	v := strings.TrimSpace(getenv(key))
	if v == "" {
		return fallback
	}
	return v
}
