package server

import (
	"bytes"
	"context"
	"crypto/tls"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"mime"
	"net/http"
	"strings"
	"time"

	"engram/internal/core"
	"engram/internal/protocol"
)

// Server limits and HTTP timeout constants.
const (
	DefaultMaxBodyBytes   int64 = 1 << 20
	DefaultMaxImportBytes int64 = 16 << 20
	MaxHeaderBytes              = 64 << 10

	ReadHeaderTimeout = 10 * time.Second
	ReadTimeout       = 30 * time.Second
	WriteTimeout      = 30 * time.Second
	IdleTimeout       = 120 * time.Second

	headerContentTypeOptions = "X-Content-Type-Options"
	noSniffValue             = "nosniff"
	healthStatusOK           = "ok"
)

// Options configures the HTTP handler layer.
type Options struct {
	MaxBodyBytes   int64
	MaxImportBytes int64
}

// Server exposes core.Service over authenticated JSON HTTP endpoints.
type Server struct {
	svc            *core.Service
	auth           *core.Authorizer
	maxBodyBytes   int64
	maxImportBytes int64
	mux            *http.ServeMux
}

// New constructs a Server with the given service, authorizer, and limits.
func New(svc *core.Service, auth *core.Authorizer, opts Options) *Server {
	maxBody := opts.MaxBodyBytes
	if maxBody <= 0 {
		maxBody = DefaultMaxBodyBytes
	}

	maxImport := opts.MaxImportBytes
	if maxImport <= 0 {
		maxImport = DefaultMaxImportBytes
	}

	s := &Server{
		svc:            svc,
		auth:           auth,
		maxBodyBytes:   maxBody,
		maxImportBytes: maxImport,
		mux:            http.NewServeMux(),
	}

	s.registerRoutes()
	return s
}

// ServeHTTP dispatches HTTP requests to the configured routes.
func (s *Server) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	s.mux.ServeHTTP(w, r)
}

// NewHTTPServer builds an *http.Server with hardened timeouts and TLS defaults.
func NewHTTPServer(addr string, handler http.Handler) *http.Server {
	return &http.Server{
		Addr:              addr,
		Handler:           handler,
		ReadHeaderTimeout: ReadHeaderTimeout,
		ReadTimeout:       ReadTimeout,
		WriteTimeout:      WriteTimeout,
		IdleTimeout:       IdleTimeout,
		MaxHeaderBytes:    MaxHeaderBytes,
		TLSConfig: &tls.Config{
			MinVersion: tls.VersionTLS12,
		},
	}
}

func (s *Server) registerRoutes() {
	s.mux.HandleFunc(protocol.PathHealthz, s.handleHealth)
	s.mux.HandleFunc(protocol.PathInit, makeRPC(s, s.maxBodyBytes, func(req protocol.InitRequest) string { return req.Namespace }, s.svc.Init))
	s.mux.HandleFunc(protocol.PathWake, makeRPC(s, s.maxBodyBytes, func(req protocol.WakeRequest) string { return req.Namespace }, s.svc.Wake))
	s.mux.HandleFunc(protocol.PathNote, makeRPC(s, s.maxBodyBytes, func(req protocol.NoteRequest) string { return req.Namespace }, s.svc.Note))
	s.mux.HandleFunc(protocol.PathNap, makeRPC(s, s.maxBodyBytes, func(req protocol.NapRequest) string { return req.Namespace }, s.svc.Nap))
	s.mux.HandleFunc(protocol.PathRecall, makeRPC(s, s.maxBodyBytes, func(req protocol.RecallRequest) string { return req.Namespace }, s.svc.Recall))
	s.mux.HandleFunc(protocol.PathZoom, makeRPC(s, s.maxBodyBytes, func(req protocol.ZoomRequest) string { return req.Namespace }, s.svc.Zoom))
	s.mux.HandleFunc(protocol.PathForget, makeRPC(s, s.maxBodyBytes, func(req protocol.ForgetRequest) string { return req.Namespace }, s.svc.Forget))
	s.mux.HandleFunc(protocol.PathConfig, makeRPC(s, s.maxBodyBytes, func(req protocol.ConfigRequest) string { return req.Namespace }, s.svc.Config))
	s.mux.HandleFunc(protocol.PathImport, makeRPC(s, s.maxImportBytes, func(req protocol.ImportRequest) string { return req.Namespace }, s.svc.Import))
	s.mux.HandleFunc(protocol.PathList, s.handleList)
	s.mux.HandleFunc(protocol.PathDelete, makeRPC(s, s.maxBodyBytes, func(req protocol.DeleteRequest) string { return req.Namespace }, s.svc.Delete))
}

func (s *Server) handleHealth(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		writeErr(w, http.StatusMethodNotAllowed, protocol.ErrBadRequest, "Method not allowed.")
		return
	}

	writeJSON(w, http.StatusOK, protocol.HealthResponse{Status: healthStatusOK})
}

func (s *Server) handleList(w http.ResponseWriter, r *http.Request) {
	var req protocol.ListRequest
	prefixes, ok := s.preparePost(w, r, s.maxBodyBytes, &req)
	if !ok {
		return
	}

	prefix := "/"
	if req.Prefix != "" {
		var err error
		prefix, err = core.ValidatePrefix(req.Prefix)
		if err != nil {
			handleDomainErr(w, err)
			return
		}
	}

	if !core.CanListPrefix(prefixes, prefix) {
		writeErr(w, http.StatusForbidden, protocol.ErrForbidden, "Token cannot access prefix %s.", prefix)
		return
	}

	resp, err := s.svc.List(r.Context(), req, prefixes)
	if err != nil {
		handleDomainErr(w, err)
		return
	}

	writeJSON(w, http.StatusOK, resp)
}

func (s *Server) preparePost(w http.ResponseWriter, r *http.Request, limit int64, dst any) ([]string, bool) {
	if r.Method != http.MethodPost {
		writeErr(w, http.StatusMethodNotAllowed, protocol.ErrBadRequest, "Method not allowed.")
		return nil, false
	}

	token, ok := bearerToken(r)
	prefixes, valid := s.auth.PrefixesFor(token)
	if !ok || !valid {
		writeErr(w, http.StatusUnauthorized, protocol.ErrUnauthorized, "Unauthorized.")
		return nil, false
	}

	if !hasJSONContentType(r) {
		writeErr(w, http.StatusUnsupportedMediaType, protocol.ErrBadRequest, "Content-Type must be application/json.")
		return nil, false
	}

	if err := decodeJSON(w, r, limit, dst); err != nil {
		handleDecodeErr(w, err)
		return nil, false
	}

	return prefixes, true
}

func makeRPC[Req any, Resp any](
	s *Server,
	limit int64,
	getNS func(Req) string,
	fn func(context.Context, Req) (Resp, error),
) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		var req Req
		prefixes, ok := s.preparePost(w, r, limit, &req)
		if !ok {
			return
		}

		ns, err := core.ValidateNamespace(getNS(req))
		if err != nil {
			handleDomainErr(w, err)
			return
		}

		if !core.AllowsNamespace(prefixes, ns) {
			writeErr(w, http.StatusForbidden, protocol.ErrForbidden, "Token cannot access namespace %s.", ns)
			return
		}

		resp, err := fn(r.Context(), req)
		if err != nil {
			handleDomainErr(w, err)
			return
		}

		writeJSON(w, http.StatusOK, resp)
	}
}

func bearerToken(r *http.Request) (string, bool) {
	raw := r.Header.Get(protocol.HeaderAuthorization)
	if !strings.HasPrefix(raw, protocol.BearerPrefix) {
		return "", false
	}

	token := raw[len(protocol.BearerPrefix):]
	if token == "" || strings.ContainsAny(token, " \t\r\n") {
		return "", false
	}

	return token, true
}

func decodeJSON(w http.ResponseWriter, r *http.Request, limit int64, dst any) error {
	r.Body = http.MaxBytesReader(w, r.Body, limit)
	body, err := io.ReadAll(r.Body)
	if err != nil {
		return err
	}

	dec := json.NewDecoder(bytes.NewReader(body))
	dec.DisallowUnknownFields()

	if err := dec.Decode(dst); err != nil {
		return err
	}

	var trailing any
	if err := dec.Decode(&trailing); err != io.EOF {
		return errors.New("unexpected trailing JSON data")
	}

	return nil
}

func handleDecodeErr(w http.ResponseWriter, err error) {
	var maxErr *http.MaxBytesError
	if errors.As(err, &maxErr) {
		writeErr(w, http.StatusRequestEntityTooLarge, protocol.ErrPayloadTooLarge, "Request body exceeds limit.")
		return
	}

	writeErr(w, http.StatusBadRequest, protocol.ErrBadRequest, "Invalid JSON request body.")
}

func handleDomainErr(w http.ResponseWriter, err error) {
	var domErr *core.Error
	if !errors.As(err, &domErr) {
		writeErr(w, http.StatusInternalServerError, protocol.ErrInternal, "Internal server error.")
		return
	}

	status, code := http.StatusInternalServerError, protocol.ErrInternal
	msg := "Internal server error."

	switch domErr.Kind {
	case core.ErrInvalid:
		status, code, msg = http.StatusBadRequest, protocol.ErrBadRequest, domErr.Message
	case core.ErrNotFound:
		status, code, msg = http.StatusNotFound, protocol.ErrNotFound, domErr.Message
	case core.ErrConflict:
		status, code, msg = http.StatusConflict, protocol.ErrConflict, domErr.Message
	case core.ErrCorrupt:
		status, code, msg = http.StatusInternalServerError, protocol.ErrInternal, domErr.Message
	}

	writeJSON(w, status, protocol.ErrorResponse{
		Code:    code,
		Message: msg,
		Hint:    domErr.Hint,
		HintArg: domErr.HintArg,
	})
}

func writeErr(w http.ResponseWriter, status int, code protocol.ErrorCode, format string, args ...any) {
	msg := format
	if len(args) > 0 {
		msg = fmt.Sprintf(format, args...)
	}

	writeJSON(w, status, protocol.ErrorResponse{
		Code:    code,
		Message: msg,
	})
}

func hasJSONContentType(r *http.Request) bool {
	ct := r.Header.Get(protocol.HeaderContentType)
	if ct == "" {
		return false
	}

	mediaType, _, err := mime.ParseMediaType(ct)
	if err != nil {
		return false
	}

	return mediaType == protocol.ContentTypeJSON
}

func writeJSON(w http.ResponseWriter, status int, payload any) {
	w.Header().Set(headerContentTypeOptions, noSniffValue)
	w.Header().Set(protocol.HeaderContentType, protocol.ContentTypeJSON)
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(payload)
}
