package mediamtx

import (
	"bytes"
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

// PathRecords returns, for every path configuration MediaMTX has (from its
// file or added through the API), whether it records. Keys are configuration
// names: a path name, or a rule starting with "~".
func (c *Client) PathRecords(ctx context.Context) (map[string]bool, error) {
	out := make(map[string]bool)
	for page := 0; page < maxListPages; page++ {
		q := fmt.Sprintf("/v3/config/paths/list?page=%d&itemsPerPage=%d", page, listPageSize)
		body, status, err := c.do(ctx, http.MethodGet, q)
		if err != nil {
			return nil, err
		}
		if status != http.StatusOK {
			return nil, fmt.Errorf("mediamtx api status %d: %s", status, truncate(string(body), 200))
		}
		var pg struct {
			PageCount int `json:"pageCount"`
			Items     []struct {
				Name   string `json:"name"`
				Record bool   `json:"record"`
			} `json:"items"`
		}
		if err := json.Unmarshal(body, &pg); err != nil {
			return nil, fmt.Errorf("decode path configurations: %w", err)
		}
		if pg.PageCount > maxListPages {
			return nil, fmt.Errorf("mediamtx path configurations: too many pages")
		}
		for _, it := range pg.Items {
			out[it.Name] = it.Record
		}
		if pg.PageCount <= page+1 {
			break
		}
	}
	return out, nil
}

// DefaultRecordPath returns where MediaMTX writes the recording of a path
// that has no recordPath of its own (pathDefaults.recordPath).
func (c *Client) DefaultRecordPath(ctx context.Context) (string, error) {
	body, status, err := c.do(ctx, http.MethodGet, "/v3/config/pathdefaults/get")
	if err != nil {
		return "", err
	}
	if status != http.StatusOK {
		return "", fmt.Errorf("mediamtx api status %d: %s", status, truncate(string(body), 200))
	}
	var d struct {
		RecordPath string `json:"recordPath"`
	}
	if err := json.Unmarshal(body, &d); err != nil {
		return "", fmt.Errorf("decode path defaults: %w", err)
	}
	return d.RecordPath, nil
}

// SetPathRecord switches recording for one path configuration. A stream that
// is being published is not interrupted by it. When the configuration does
// not exist yet (a single path that so far fell under a rule), it is added;
// everything but record then comes from MediaMTX's pathDefaults.
func (c *Client) SetPathRecord(ctx context.Context, name string, record bool) error {
	if name == "" {
		return fmt.Errorf("mediamtx: empty path configuration name")
	}
	escaped := url.PathEscape(name)
	patch, _ := json.Marshal(map[string]any{"record": record})
	body, status, err := c.doBody(ctx, http.MethodPatch, "/v3/config/paths/patch/"+escaped, patch)
	if err != nil {
		return err
	}
	if status == http.StatusNotFound {
		add, _ := json.Marshal(map[string]any{"source": "publisher", "record": record})
		body, status, err = c.doBody(ctx, http.MethodPost, "/v3/config/paths/add/"+escaped, add)
		if err != nil {
			return err
		}
	}
	if status < 200 || status >= 300 {
		return fmt.Errorf("mediamtx set record on %s: status %d: %s", name, status, truncate(string(body), 200))
	}
	return nil
}

func (c *Client) do(ctx context.Context, method, path string) ([]byte, int, error) {
	return c.doBody(ctx, method, path, nil)
}

func (c *Client) doBody(ctx context.Context, method, path string, payload []byte) ([]byte, int, error) {
	var reader io.Reader
	if payload != nil {
		reader = bytes.NewReader(payload)
	}
	req, err := http.NewRequestWithContext(ctx, method, c.baseURL+path, reader)
	if err != nil {
		return nil, 0, fmt.Errorf("build request: %w", err)
	}
	if method == http.MethodPost || payload != nil {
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
