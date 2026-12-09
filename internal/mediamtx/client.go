package mediamtx

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"
)

const (
	maxListPages = 20
	listPageSize = 100
)

// Client talks to the MediaMTX Control API (v3).
type Client struct {
	baseURL    string
	httpClient *http.Client
}

// NewClient builds a Control API client. baseURL is e.g. http://mediamtx:9997 (no trailing slash).
func NewClient(baseURL string, timeout time.Duration) *Client {
	return &Client{
		baseURL: strings.TrimRight(baseURL, "/"),
		httpClient: &http.Client{
			Timeout: timeout,
		},
	}
}

// PathItem is a subset of GET /v3/paths/list items.
type PathItem struct {
	Name          string   `json:"name"`
	Ready         bool     `json:"ready"`
	Tracks        []string `json:"tracks"`
	BytesReceived uint64   `json:"bytesReceived"`
	Readers       []any    `json:"readers"`
}

type pathsListResponse struct {
	Items []PathItem `json:"items"`
}

// Conn is one SRT connection or WebRTC session.
type Conn struct {
	ID    string `json:"id"`
	State string `json:"state"`
	Path  string `json:"path"`
}

type connList struct {
	PageCount int    `json:"pageCount"`
	Items     []Conn `json:"items"`
}

// Health checks that the Control API answers (GET /v3/paths/list).
func (c *Client) Health(ctx context.Context) error {
	_, err := c.GetPaths(ctx)
	return err
}

// GetPaths returns currently known paths from MediaMTX.
func (c *Client) GetPaths(ctx context.Context) ([]PathItem, error) {
	body, status, err := c.do(ctx, http.MethodGet, "/v3/paths/list")
	if err != nil {
		return nil, err
	}
	if status != http.StatusOK {
		return nil, fmt.Errorf("mediamtx api status %d: %s", status, truncate(string(body), 200))
	}
	var out pathsListResponse
	if err := json.Unmarshal(body, &out); err != nil {
		return nil, fmt.Errorf("decode paths list: %w", err)
	}
	if out.Items == nil {
		out.Items = []PathItem{}
	}
	return out.Items, nil
}

// ListSRTConns returns SRT connections from GET /v3/srtconns/list.
func (c *Client) ListSRTConns(ctx context.Context) ([]Conn, error) {
	return c.listConns(ctx, "/v3/srtconns/list")
}

// ListWebRTCSessions returns WebRTC sessions from GET /v3/webrtcsessions/list.
func (c *Client) ListWebRTCSessions(ctx context.Context) ([]Conn, error) {
	return c.listConns(ctx, "/v3/webrtcsessions/list")
}

// KickSRT disconnects one SRT connection. A missing id is success.
func (c *Client) KickSRT(ctx context.Context, id string) error {
	return c.kick(ctx, "/v3/srtconns/kick/", id)
}

// KickWebRTC disconnects one WebRTC session. A missing id is success.
func (c *Client) KickWebRTC(ctx context.Context, id string) error {
	return c.kick(ctx, "/v3/webrtcsessions/kick/", id)
}

func (c *Client) listConns(ctx context.Context, path string) ([]Conn, error) {
	var all []Conn
	for page := 0; page < maxListPages; page++ {
		q := fmt.Sprintf("%s?page=%d&itemsPerPage=%d", path, page, listPageSize)
		body, status, err := c.do(ctx, http.MethodGet, q)
		if err != nil {
			return nil, err
		}
		if status != http.StatusOK {
			return nil, fmt.Errorf("mediamtx api status %d: %s", status, truncate(string(body), 200))
		}
		var pg connList
		if err := json.Unmarshal(body, &pg); err != nil {
			return nil, fmt.Errorf("decode %s: %w", path, err)
		}
		if pg.PageCount > maxListPages {
			return nil, fmt.Errorf("mediamtx %s: too many pages", path)
		}
		all = append(all, pg.Items...)
		if pg.PageCount <= page+1 {
			break
		}
	}
	if all == nil {
		all = []Conn{}
	}
	return all, nil
}

func (c *Client) kick(ctx context.Context, prefix, id string) error {
	if id == "" || strings.Contains(id, "/") {
		return fmt.Errorf("mediamtx kick: invalid id")
	}
	body, status, err := c.do(ctx, http.MethodPost, prefix+url.PathEscape(id))
	if err != nil {
		return err
	}
	if status == http.StatusNotFound {
		return nil
	}
	if status < 200 || status >= 300 {
		return fmt.Errorf("mediamtx kick status %d: %s", status, truncate(string(body), 200))
	}
	return nil
}

func (c *Client) do(ctx context.Context, method, path string) ([]byte, int, error) {
	req, err := http.NewRequestWithContext(ctx, method, c.baseURL+path, nil)
	if err != nil {
		return nil, 0, fmt.Errorf("build request: %w", err)
	}
	if method == http.MethodPost {
		req.Header.Set("Content-Type", "application/json")
	}
	resp, err := c.httpClient.Do(req)
	if err != nil {
		return nil, 0, fmt.Errorf("mediamtx api: %w", err)
	}
	defer func() { _ = resp.Body.Close() }()
	body, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if err != nil {
		return nil, resp.StatusCode, fmt.Errorf("read body: %w", err)
	}
	return body, resp.StatusCode, nil
}

func truncate(s string, n int) string {
	if len(s) <= n {
		return s
	}
	return s[:n] + "…"
}
