package scm

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"regexp"
	"strings"
)

// HTTPError is a non-2xx answer from a code host.
type HTTPError struct {
	Host   string
	Status int
	Body   string
}

func (e *HTTPError) Error() string {
	switch e.Status {
	case http.StatusUnauthorized:
		return fmt.Sprintf("%s: authentication failed (check the token)", e.Host)
	case http.StatusForbidden:
		return fmt.Sprintf("%s: token lacks permission: %s", e.Host, e.Body)
	case http.StatusNotFound:
		return fmt.Sprintf("%s: not found (or the token cannot see this repository)", e.Host)
	}
	return fmt.Sprintf("%s: HTTP %d: %s", e.Host, e.Status, e.Body)
}

// Client is a tiny JSON-over-HTTP helper shared by adapters.
type Client struct {
	HTTP    *http.Client
	Host    string // for error messages
	Headers map[string]string
}

func (c Client) request(ctx context.Context, method, url string, in any) (*http.Response, error) {
	var body io.Reader
	if in != nil {
		raw, err := json.Marshal(in)
		if err != nil {
			return nil, err
		}
		body = bytes.NewReader(raw)
	}
	req, err := http.NewRequestWithContext(ctx, method, url, body)
	if err != nil {
		return nil, err
	}
	for k, v := range c.Headers {
		req.Header.Set(k, v)
	}
	if in != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	resp, err := c.HTTP.Do(req)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", c.Host, err)
	}
	if resp.StatusCode >= 300 {
		raw, _ := io.ReadAll(io.LimitReader(resp.Body, 2048))
		resp.Body.Close()
		return nil, &HTTPError{Host: c.Host, Status: resp.StatusCode, Body: strings.TrimSpace(string(raw))}
	}
	return resp, nil
}

// JSON sends in (if not nil) and decodes the answer into out (if not nil).
func (c Client) JSON(ctx context.Context, method, url string, in, out any) error {
	resp, err := c.request(ctx, method, url, in)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if out == nil {
		return nil
	}
	return json.NewDecoder(resp.Body).Decode(out)
}

// Text fetches a text body, keeping at most the last max bytes.
func (c Client) Text(ctx context.Context, url string, max int64) (string, error) {
	resp, err := c.request(ctx, "GET", url, nil)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()
	raw, err := io.ReadAll(io.LimitReader(resp.Body, 20<<20))
	if err != nil {
		return "", err
	}
	if int64(len(raw)) > max {
		raw = raw[int64(len(raw))-max:]
	}
	return string(raw), nil
}

var ansi = regexp.MustCompile(`\x1b\[[0-9;?]*[A-Za-z]|section_(start|end):\d+:[A-Za-z0-9_.-]+(\[[^\]]*\])?`)

// CleanLog strips terminal colour codes and CI section markers.
func CleanLog(s string) string {
	s = ansi.ReplaceAllString(s, "")
	s = strings.ReplaceAll(s, "\r\n", "\n")
	var out []string
	for _, line := range strings.Split(s, "\n") {
		if i := strings.LastIndex(line, "\r"); i >= 0 {
			line = line[i+1:]
		}
		out = append(out, strings.TrimRight(line, " \t"))
	}
	return strings.Join(out, "\n")
}
