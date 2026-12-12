package client

import (
	"bytes"
	"context"
	"crypto/tls"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"strings"
	"time"

	"engram/internal/protocol"
)

const (
	defaultTimeout   = 30 * time.Second
	maxResponseBytes = 16 << 20
)

// TLSMode controls whether plain HTTP is permitted for non-loopback servers.
type TLSMode int

const (
	TLSStrict TLSMode = iota + 1
	TLSAllowInsecure
)

// Options configures an HTTP API client.
type Options struct {
	BaseURL    string
	Token      string
	TLSMode    TLSMode
	HTTPClient *http.Client
}

// APIError represents an error returned by the engramd HTTP API.
type APIError struct {
	StatusCode int
	Code       protocol.ErrorCode
	Message    string
}

// Error returns the human-readable API error message.
func (e *APIError) Error() string {
	return e.Message
}

// Client sends authenticated JSON requests to engramd.
type Client struct {
	baseURL string
	token   string
	http    *http.Client
}

// New validates options and returns a configured API Client.
func New(opts Options) (*Client, error) {
	if strings.TrimSpace(opts.BaseURL) == "" {
		return nil, errors.New("ENGRAM_URL is required")
	}

	if strings.TrimSpace(opts.Token) == "" {
		return nil, errors.New("ENGRAM_TOKEN is required")
	}

	parsed, err := url.Parse(strings.TrimSpace(opts.BaseURL))
	if err != nil || parsed.Host == "" {
		return nil, fmt.Errorf("invalid ENGRAM_URL: %q", opts.BaseURL)
	}

	mode := opts.TLSMode
	if mode == 0 {
		mode = TLSStrict
	}

	if err := validateScheme(parsed, mode); err != nil {
		return nil, err
	}

	httpClient := opts.HTTPClient
	if httpClient == nil {
		httpClient = defaultHTTPClient()
	}

	base := strings.TrimRight(parsed.String(), "/")
	return &Client{
		baseURL: base,
		token:   opts.Token,
		http:    httpClient,
	}, nil
}

// Init creates or inspects a namespace.
func (c *Client) Init(ctx context.Context, req protocol.InitRequest) (protocol.InitResponse, error) {
	var resp protocol.InitResponse
	err := c.post(ctx, protocol.PathInit, req, &resp)
	return resp, err
}

// Wake reads one paginated slice of a namespace's memory context.
func (c *Client) Wake(ctx context.Context, req protocol.WakeRequest) (protocol.WakeResponse, error) {
	var resp protocol.WakeResponse
	err := c.post(ctx, protocol.PathWake, req, &resp)
	return resp, err
}

// Note appends one memory line to a namespace.
func (c *Client) Note(ctx context.Context, req protocol.NoteRequest) (protocol.NoteResponse, error) {
	var resp protocol.NoteResponse
	err := c.post(ctx, protocol.PathNote, req, &resp)
	return resp, err
}

// Nap fetches the next pending compression or submits one summary.
func (c *Client) Nap(ctx context.Context, req protocol.NapRequest) (protocol.NapResponse, error) {
	var resp protocol.NapResponse
	err := c.post(ctx, protocol.PathNap, req, &resp)
	return resp, err
}

// Recall searches every memory in a namespace by regex.
func (c *Client) Recall(ctx context.Context, req protocol.RecallRequest) (protocol.RecallResponse, error) {
	var resp protocol.RecallResponse
	err := c.post(ctx, protocol.PathRecall, req, &resp)
	return resp, err
}

// Zoom opens one tree block into its child halves.
func (c *Client) Zoom(ctx context.Context, req protocol.ZoomRequest) (protocol.ZoomResponse, error) {
	var resp protocol.ZoomResponse
	err := c.post(ctx, protocol.PathZoom, req, &resp)
	return resp, err
}

// Forget drops a summary block and every dependent ancestor.
func (c *Client) Forget(ctx context.Context, req protocol.ForgetRequest) (protocol.ForgetResponse, error) {
	var resp protocol.ForgetResponse
	err := c.post(ctx, protocol.PathForget, req, &resp)
	return resp, err
}

// Config reads or updates namespace knobs.
func (c *Client) Config(ctx context.Context, req protocol.ConfigRequest) (protocol.ConfigResponse, error) {
	var resp protocol.ConfigResponse
	err := c.post(ctx, protocol.PathConfig, req, &resp)
	return resp, err
}

// Import appends a dated batch of historical memories.
func (c *Client) Import(ctx context.Context, req protocol.ImportRequest) (protocol.ImportResponse, error) {
	var resp protocol.ImportResponse
	err := c.post(ctx, protocol.PathImport, req, &resp)
	return resp, err
}

func (c *Client) post(ctx context.Context, path string, reqBody any, respBody any) error {
	payload, err := json.Marshal(reqBody)
	if err != nil {
		return fmt.Errorf("encode request: %w", err)
	}

	httpReq, err := http.NewRequestWithContext(ctx, http.MethodPost, c.baseURL+path, bytes.NewReader(payload))
	if err != nil {
		return fmt.Errorf("build request: %w", err)
	}

	httpReq.Header.Set(protocol.HeaderContentType, protocol.ContentTypeJSON)
	httpReq.Header.Set(protocol.HeaderAuthorization, protocol.BearerPrefix+c.token)

	httpResp, err := c.http.Do(httpReq)
	if err != nil {
		return fmt.Errorf("request failed: %w", err)
	}
	defer httpResp.Body.Close()

	raw, err := io.ReadAll(io.LimitReader(httpResp.Body, maxResponseBytes+1))
	if err != nil {
		return fmt.Errorf("read response: %w", err)
	}

	if len(raw) > maxResponseBytes {
		return errors.New("server response exceeds size limit")
	}

	if httpResp.StatusCode != http.StatusOK {
		return parseAPIError(httpResp.StatusCode, raw)
	}

	if err := json.Unmarshal(raw, respBody); err != nil {
		return fmt.Errorf("decode response: %w", err)
	}

	return nil
}

func parseAPIError(status int, body []byte) error {
	var errResp protocol.ErrorResponse
	if err := json.Unmarshal(body, &errResp); err == nil && errResp.Message != "" {
		return &APIError{
			StatusCode: status,
			Code:       errResp.Code,
			Message:    errResp.Message,
		}
	}

	return &APIError{
		StatusCode: status,
		Code:       protocol.ErrInternal,
		Message:    fmt.Sprintf("Server returned HTTP %d.", status),
	}
}

func validateScheme(u *url.URL, mode TLSMode) error {
	switch u.Scheme {
	case "https":
		return nil
	case "http":
		if mode == TLSAllowInsecure || isLoopbackHost(u.Hostname()) {
			return nil
		}
		return errors.New("refusing plain HTTP for non-loopback host; use https:// or pass --allow-insecure")
	default:
		return fmt.Errorf("unsupported URL scheme %q; use https:// or http://", u.Scheme)
	}
}

func isLoopbackHost(host string) bool {
	if strings.EqualFold(host, "localhost") {
		return true
	}

	ip := net.ParseIP(host)
	return ip != nil && ip.IsLoopback()
}

func defaultHTTPClient() *http.Client {
	return &http.Client{
		Timeout: defaultTimeout,
		Transport: &http.Transport{
			TLSClientConfig: &tls.Config{
				MinVersion: tls.VersionTLS12,
			},
		},
		CheckRedirect: func(_ *http.Request, _ []*http.Request) error {
			return http.ErrUseLastResponse
		},
	}
}
