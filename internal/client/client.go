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

// APIError represents a structured error returned by engramd.
type APIError struct {
	StatusCode int
	Code       protocol.ErrorCode
	Message    string
	Hint       protocol.ErrorHint
	HintArg    string
}

// Error returns the human-readable API error message.
//
//noalloc:root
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

	return &Client{
		baseURL: strings.TrimRight(parsed.String(), "/"),
		token:   opts.Token,
		http:    httpClient,
	}, nil
}

func (c *Client) Init(ctx context.Context, req protocol.InitRequest) (protocol.InitResponse, error) {
	return call[protocol.InitResponse](ctx, c, protocol.PathInit, req)
}

func (c *Client) Wake(ctx context.Context, req protocol.WakeRequest) (protocol.WakeResponse, error) {
	return call[protocol.WakeResponse](ctx, c, protocol.PathWake, req)
}

func (c *Client) Note(ctx context.Context, req protocol.NoteRequest) (protocol.NoteResponse, error) {
	return call[protocol.NoteResponse](ctx, c, protocol.PathNote, req)
}

func (c *Client) Nap(ctx context.Context, req protocol.NapRequest) (protocol.NapResponse, error) {
	return call[protocol.NapResponse](ctx, c, protocol.PathNap, req)
}

func (c *Client) Recall(ctx context.Context, req protocol.RecallRequest) (protocol.RecallResponse, error) {
	return call[protocol.RecallResponse](ctx, c, protocol.PathRecall, req)
}

func (c *Client) Zoom(ctx context.Context, req protocol.ZoomRequest) (protocol.ZoomResponse, error) {
	return call[protocol.ZoomResponse](ctx, c, protocol.PathZoom, req)
}

func (c *Client) Forget(ctx context.Context, req protocol.ForgetRequest) (protocol.ForgetResponse, error) {
	return call[protocol.ForgetResponse](ctx, c, protocol.PathForget, req)
}

func (c *Client) Config(ctx context.Context, req protocol.ConfigRequest) (protocol.ConfigResponse, error) {
	return call[protocol.ConfigResponse](ctx, c, protocol.PathConfig, req)
}

func (c *Client) Import(ctx context.Context, req protocol.ImportRequest) (protocol.ImportResponse, error) {
	return call[protocol.ImportResponse](ctx, c, protocol.PathImport, req)
}

func (c *Client) List(ctx context.Context, req protocol.ListRequest) (protocol.ListResponse, error) {
	return call[protocol.ListResponse](ctx, c, protocol.PathList, req)
}

func (c *Client) Delete(ctx context.Context, req protocol.DeleteRequest) (protocol.DeleteResponse, error) {
	return call[protocol.DeleteResponse](ctx, c, protocol.PathDelete, req)
}

func call[Resp any](ctx context.Context, c *Client, path string, reqBody any) (Resp, error) {
	var out Resp

	payload, err := json.Marshal(reqBody)
	if err != nil {
		return out, fmt.Errorf("encode request: %w", err)
	}

	httpReq, err := http.NewRequestWithContext(ctx, http.MethodPost, c.baseURL+path, bytes.NewReader(payload))
	if err != nil {
		return out, fmt.Errorf("build request: %w", err)
	}

	httpReq.Header.Set(protocol.HeaderContentType, protocol.ContentTypeJSON)
	httpReq.Header.Set(protocol.HeaderAuthorization, protocol.BearerPrefix+c.token)

	httpResp, err := c.http.Do(httpReq)
	if err != nil {
		return out, fmt.Errorf("request failed: %w", err)
	}
	defer httpResp.Body.Close()

	raw, err := io.ReadAll(io.LimitReader(httpResp.Body, maxResponseBytes+1))
	if err != nil {
		return out, fmt.Errorf("read response: %w", err)
	}
	if len(raw) > maxResponseBytes {
		return out, errors.New("server response exceeds size limit")
	}

	if httpResp.StatusCode != http.StatusOK {
		return out, parseAPIError(httpResp.StatusCode, raw)
	}

	if err := json.Unmarshal(raw, &out); err != nil {
		return out, fmt.Errorf("decode response: %w", err)
	}

	return out, nil
}

func parseAPIError(status int, body []byte) error {
	var errResp protocol.ErrorResponse
	if err := json.Unmarshal(body, &errResp); err == nil && errResp.Message != "" {
		return &APIError{
			StatusCode: status,
			Code:       errResp.Code,
			Message:    errResp.Message,
			Hint:       errResp.Hint,
			HintArg:    errResp.HintArg,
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
			TLSClientConfig: &tls.Config{MinVersion: tls.VersionTLS12},
		},
		CheckRedirect: func(_ *http.Request, _ []*http.Request) error {
			return http.ErrUseLastResponse
		},
	}
}
