package mediamtx

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"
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

// PathItem is a subset of GET /v3/paths/list items used by Phase 1.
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

// Health checks that the Control API answers (GET /v3/paths/list).
func (c *Client) Health(ctx context.Context) error {
	_, err := c.GetPaths(ctx)
	return err
}

// GetPaths returns currently known paths from MediaMTX.
func (c *Client) GetPaths(ctx context.Context) ([]PathItem, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, c.baseURL+"/v3/paths/list", nil)
	if err != nil {
		return nil, fmt.Errorf("build request: %w", err)
	}
	resp, err := c.httpClient.Do(req)
	if err != nil {
		return nil, fmt.Errorf("mediamtx api: %w", err)
	}
	defer func() { _ = resp.Body.Close() }()
	body, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if err != nil {
		return nil, fmt.Errorf("read body: %w", err)
	}
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("mediamtx api status %d: %s", resp.StatusCode, truncate(string(body), 200))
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

func truncate(s string, n int) string {
	if len(s) <= n {
		return s
	}
	return s[:n] + "…"
}
