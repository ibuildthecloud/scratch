// Package discobox keeps a tree.Tree in sync with every server behind
// `discobox admin api serve`: the servers it lists, each server's projects,
// and each project's sandboxes, from its event stream and from listing them.
package discobox

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"net/url"
	"os"
	"strings"
	"time"

	"github.com/coder/websocket"
)

// debug logs every request Do sends (DBX9P_DEBUG=1).
var debug = os.Getenv("DBX9P_DEBUG") != ""

// Client speaks HTTP to `discobox admin api serve`.
type Client struct {
	base string
	http *http.Client
	// stream has no overall timeout: an event stream is read for as long as
	// it lasts.
	stream *http.Client
}

// NewClient reaches the API at addr: unix:///PATH or http://127.0.0.1:PORT.
func NewClient(addr string) (*Client, error) {
	tr := &http.Transport{MaxIdleConnsPerHost: 16, IdleConnTimeout: time.Minute}
	base := addr
	if path, ok := strings.CutPrefix(addr, "unix://"); ok {
		tr.DialContext = func(ctx context.Context, _, _ string) (net.Conn, error) {
			var d net.Dialer
			return d.DialContext(ctx, "unix", path)
		}
		base = "http://discobox"
	} else if u, err := url.Parse(addr); err != nil || u.Scheme != "http" {
		return nil, fmt.Errorf("API address %q: use unix:///PATH or http://127.0.0.1:PORT", addr)
	}
	return &Client{
		base:   strings.TrimSuffix(base, "/"),
		http:   &http.Client{Transport: tr, Timeout: 30 * time.Second},
		stream: &http.Client{Transport: tr},
	}, nil
}

// Problem is the API's refusal (RFC 9457), whoever answered.
type Problem struct {
	Status int    `json:"status"`
	Title  string `json:"title"`
	Detail string `json:"detail"`
	// Err is the sandbox agent's ErrorResponse: {"error": "…"}.
	Err string `json:"error"`
}

func (p *Problem) Error() string {
	switch {
	case p.Title != "" && p.Detail != "":
		return p.Title + ": " + p.Detail
	case p.Title != "":
		return p.Title
	case p.Detail != "":
		return p.Detail
	case p.Err != "":
		return p.Err
	}
	return fmt.Sprintf("HTTP %d", p.Status)
}

func (c *Client) do(ctx context.Context, hc *http.Client, method, path string, body any) (*http.Response, error) {
	var r io.Reader
	if body != nil {
		b, err := json.Marshal(body)
		if err != nil {
			return nil, err
		}
		r = strings.NewReader(string(b))
	}
	req, err := http.NewRequestWithContext(ctx, method, c.base+path, r)
	if err != nil {
		return nil, err
	}
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	resp, err := hc.Do(req)
	if err != nil {
		return nil, err
	}
	if resp.StatusCode >= 300 {
		defer resp.Body.Close()
		p := &Problem{Status: resp.StatusCode}
		b, _ := io.ReadAll(io.LimitReader(resp.Body, 64<<10))
		if json.Unmarshal(b, p) != nil || p.Title == "" && p.Detail == "" && p.Err == "" {
			p.Detail = strings.TrimSpace(string(b))
		}
		p.Status = resp.StatusCode
		return nil, p
	}
	return resp, nil
}

// Request is one HTTP request, as Do sends it.
type Request struct {
	Method      string
	Path        string // from the API's root: /v1/servers/NAME/api/…
	Query       url.Values
	Header      http.Header
	Body        io.Reader
	ContentType string
	// Stream has no overall timeout: the response is read for as long as
	// it lasts (an event stream, a log follow).
	Stream bool
}

// Do sends r. A refusal (status 300 or more) is a *Problem; otherwise the
// caller reads and closes the body.
func (c *Client) Do(ctx context.Context, r Request) (*http.Response, error) {
	u := c.base + r.Path
	if len(r.Query) > 0 {
		u += "?" + r.Query.Encode()
	}
	req, err := http.NewRequestWithContext(ctx, r.Method, u, r.Body)
	if err != nil {
		return nil, err
	}
	for k, vs := range r.Header {
		req.Header[k] = vs
	}
	if r.ContentType != "" {
		req.Header.Set("Content-Type", r.ContentType)
	}
	if debug {
		log.Printf("%s %s", r.Method, u)
	}
	hc := c.http
	if r.Stream {
		hc = c.stream
	}
	resp, err := hc.Do(req)
	if err != nil {
		return nil, err
	}
	if resp.StatusCode >= 300 {
		defer resp.Body.Close()
		p := &Problem{Status: resp.StatusCode}
		b, _ := io.ReadAll(io.LimitReader(resp.Body, 64<<10))
		if json.Unmarshal(b, p) != nil || p.Title == "" && p.Detail == "" && p.Err == "" {
			p.Detail = strings.TrimSpace(string(b))
		}
		p.Status = resp.StatusCode
		return nil, p
	}
	return resp, nil
}

// Bytes sends r and reads the whole answer.
func (c *Client) Bytes(ctx context.Context, r Request) ([]byte, http.Header, error) {
	resp, err := c.Do(ctx, r)
	if err != nil {
		return nil, nil, err
	}
	defer resp.Body.Close()
	b, err := io.ReadAll(resp.Body)
	return b, resp.Header, err
}

// Get decodes path's JSON into out.
func (c *Client) Get(ctx context.Context, path string, out any) error {
	resp, err := c.do(ctx, c.http, http.MethodGet, path, nil)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	return json.NewDecoder(resp.Body).Decode(out)
}

// Post sends body to path and drops the answer.
func (c *Client) Post(ctx context.Context, path string, body any) error {
	resp, err := c.do(ctx, c.http, http.MethodPost, path, body)
	if err != nil {
		return err
	}
	_, _ = io.Copy(io.Discard, resp.Body)
	return resp.Body.Close()
}

// Dial opens the websocket at path. Its refusal is a Problem, as Get's is.
func (c *Client) Dial(ctx context.Context, path string) (*websocket.Conn, error) {
	ws, resp, err := websocket.Dial(ctx, c.base+path, &websocket.DialOptions{HTTPClient: c.stream})
	if err != nil && resp != nil && resp.StatusCode >= 300 {
		p := &Problem{Status: resp.StatusCode}
		if resp.Body != nil {
			b, _ := io.ReadAll(io.LimitReader(resp.Body, 64<<10))
			if json.Unmarshal(b, p) != nil || p.Title == "" && p.Detail == "" && p.Err == "" {
				p.Detail = strings.TrimSpace(string(b))
			}
			p.Status = resp.StatusCode
		}
		return nil, p
	}
	return ws, err
}

// SSE is one server-sent event. An event with only an ID is the stream
// saying where it stands.
type SSE struct {
	ID    string
	Event string
	Data  string
}

// Stream reads path's server-sent events, after lastID when it is set,
// calling fn for each until the stream or ctx ends.
func (c *Client) Stream(ctx context.Context, path, lastID string, fn func(SSE)) error {
	return c.StreamQuery(ctx, path, nil, lastID, fn)
}

// StreamQuery is Stream with query parameters.
func (c *Client) StreamQuery(ctx context.Context, path string, q url.Values, lastID string, fn func(SSE)) error {
	return c.StreamOpen(ctx, path, q, lastID, nil, fn)
}

// StreamOpen is StreamQuery that also calls open, if not nil, once the
// server has answered, before any event: a stream resumed from a cursor
// may send nothing until something happens, and it is up all the same.
func (c *Client) StreamOpen(ctx context.Context, path string, q url.Values, lastID string, open func(), fn func(SSE)) error {
	h := http.Header{"Accept": {"text/event-stream"}}
	if lastID != "" {
		h.Set("Last-Event-ID", lastID)
	}
	resp, err := c.Do(ctx, Request{Method: http.MethodGet, Path: path, Query: q, Header: h, Stream: true})
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if open != nil {
		open()
	}
	return ReadSSE(resp.Body, fn)
}

// ReadSSE reads server-sent events from r, calling fn for each, until r
// ends (io.ErrUnexpectedEOF: a stream never ends by itself) or fails.
func ReadSSE(r io.Reader, fn func(SSE)) error {
	sc := bufio.NewScanner(r)
	sc.Buffer(make([]byte, 64<<10), 4<<20)
	var ev SSE
	var data []string
	seen := false
	for sc.Scan() {
		line := sc.Text()
		if line == "" {
			if seen {
				ev.Data = strings.Join(data, "\n")
				fn(ev)
			}
			ev, data, seen = SSE{}, nil, false
			continue
		}
		if strings.HasPrefix(line, ":") {
			continue
		}
		field, value, _ := strings.Cut(line, ":")
		value = strings.TrimPrefix(value, " ")
		switch field {
		case "id":
			ev.ID, seen = value, true
		case "event":
			ev.Event, seen = value, true
		case "data":
			data, seen = append(data, value), true
		}
	}
	if err := sc.Err(); err != nil {
		return err
	}
	return io.ErrUnexpectedEOF
}
