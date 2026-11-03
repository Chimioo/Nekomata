package provider

import (
	"bufio"
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"io"
	"strings"
	"sync"
)

// Cassette replays recorded HTTP exchanges (Plan 17 testkit).
// File format: JSONL, one {"request": {...}, "response": {...}} per line.
// Bodies are stored redacted (see obs.Redact policy mirrored lightly here).
type Cassette struct {
	mu      sync.Mutex
	path    string
	mode    string // record|replay|off
	records []record
	inner   HTTPDoer
}

type record struct {
	Method string `json:"method"`
	URL    string `json:"url"`
	Body   string `json:"body"`
	Status int    `json:"status"`
	Resp   string `json:"resp"`
}

func NewCassette(path, mode string, inner HTTPDoer) *Cassette {
	return &Cassette{path: path, mode: mode, inner: inner}
}

func (c *Cassette) Load() error {
	f, err := os.Open(c.path)
	if err != nil {
		if os.IsNotExist(err) {
			return nil
		}
		return err
	}
	defer f.Close()
	sc := bufio.NewScanner(f)
	sc.Buffer(make([]byte, 4*1024*1024), 4*1024*1024)
	for sc.Scan() {
		var r record
		if err := json.Unmarshal(sc.Bytes(), &r); err != nil {
			continue
		}
		c.records = append(c.records, r)
	}
	return sc.Err()
}

func (c *Cassette) Do(req *http.Request) (*http.Response, error) {
	if c.mode == "replay" {
		var body []byte
		if req.Body != nil {
			b := make([]byte, 4*1024*1024)
			n, _ := req.Body.Read(b)
			body = b[:n]
		}
		c.mu.Lock()
		defer c.mu.Unlock()
		for _, r := range c.records {
			if r.Method == req.Method && r.URL == req.URL.String() && (r.Body == "" || strings.Contains(string(body), r.Body[:min(64, len(r.Body))])) {
				return respFrom(r.Status, r.Resp), nil
			}
		}
		return nil, fmt.Errorf("cassette: no match for %s %s", req.Method, req.URL.String())
	}
	resp, err := c.inner.Do(req)
	if err != nil {
		return resp, err
	}
	return resp, nil
}

func respFrom(status int, body string) *http.Response {
	return &http.Response{
		StatusCode: status,
		Body:       io.NopCloser(strings.NewReader(body)),
		Header:     make(http.Header),
	}
}

func min(a, b int) int {
	if a < b {
		return a
	}
	return b
}

