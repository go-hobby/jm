// Package audit batches DataSafe's line-delimited URL-encoded report format.
package audit

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync/atomic"
	"time"

	"github.com/go-hobby/jm/internal/config"
	"github.com/go-hobby/jm/internal/engine"
)

type Reporter struct {
	endpoint, key, escapedKey string
	queue                     chan string
	done                      chan struct{}
	Dropped                   atomic.Uint64
	retryDelay                time.Duration
	maxAttempts               int
}

func New(endpoint, key string) *Reporter {
	return newReporter(endpoint, key, 200*time.Millisecond, 5)
}

func newReporter(endpoint, key string, retryDelay time.Duration, maxAttempts int) *Reporter {
	r := &Reporter{
		endpoint: endpoint, key: key, escapedKey: url.QueryEscape(key),
		queue: make(chan string, 4096), done: make(chan struct{}),
		retryDelay: retryDelay, maxAttempts: maxAttempts,
	}
	go r.run()
	return r
}
func (r *Reporter) Record(db *config.Database, p *engine.Plan, counts map[*config.Column]int) {
	if r == nil {
		return
	}
	for c, n := range counts {
		if n <= 0 {
			continue
		}
		select {
		case r.queue <- buildReportLine(db, p, c, n, r.escapedKey):
		default:
			r.Dropped.Add(1)
		}
	}
}

const upperHex = "0123456789ABCDEF"

// buildReportLine produces the same application/x-www-form-urlencoded fields
// as url.Values.Encode without allocating a map and sorting keys for every
// encrypted column on the write path.
func buildReportLine(db *config.Database, p *engine.Plan, c *config.Column, count int, escapedKey string) string {
	var line strings.Builder
	line.Grow(256)
	line.WriteString("count=")
	line.WriteString(strconv.Itoa(count))
	appendReportField(&line, "databaseName", db.Name)
	appendReportField(&line, "schemaName", db.Source.Schema)
	appendReportField(&line, "tableName", p.Table)
	appendReportField(&line, "logicColumnName", c.Name)
	appendReportField(&line, "type", c.Codec.Type)
	appendReportField(&line, "id", c.Codec.ID)
	line.WriteString("&signKey=")
	line.WriteString(escapedKey)
	return line.String()
}

func appendReportField(line *strings.Builder, key, value string) {
	line.WriteByte('&')
	line.WriteString(key)
	line.WriteByte('=')
	for i := 0; i < len(value); i++ {
		ch := value[i]
		switch {
		case ch >= 'a' && ch <= 'z', ch >= 'A' && ch <= 'Z', ch >= '0' && ch <= '9',
			ch == '-', ch == '_', ch == '.', ch == '~':
			line.WriteByte(ch)
		case ch == ' ':
			line.WriteByte('+')
		default:
			line.WriteByte('%')
			line.WriteByte(upperHex[ch>>4])
			line.WriteByte(upperHex[ch&15])
		}
	}
}
func (r *Reporter) Close() { close(r.queue); <-r.done }
func (r *Reporter) run() {
	defer close(r.done)
	tick := time.NewTicker(200 * time.Millisecond)
	defer tick.Stop()
	client := http.Client{Timeout: 2 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	var lines []string
	attempts := 0
	send := func() bool {
		if len(lines) == 0 {
			return true
		}
		var body bytes.Buffer
		for _, line := range lines {
			body.WriteString(line)
			body.WriteByte('\n')
		}
		resp, err := client.Post(r.endpoint, "application/x-ndjson", &body)
		failed := err != nil
		if err == nil {
			var result struct {
				Code int `json:"code"`
			}
			decodeErr := json.NewDecoder(io.LimitReader(resp.Body, 4096)).Decode(&result)
			failed = resp.StatusCode/100 != 2 || decodeErr != nil || result.Code != 200
			resp.Body.Close()
		}
		if failed {
			attempts++
			if attempts >= r.maxAttempts {
				r.Dropped.Add(uint64(len(lines)))
				lines = nil
				attempts = 0
			}
			return false
		}
		lines = nil
		attempts = 0
		return true
	}
	flush := func(fromTicker bool) {
		if len(lines) == 0 || (attempts > 0 && !fromTicker) {
			return
		}
		_ = send()
	}
	for {
		select {
		case line, ok := <-r.queue:
			if !ok {
				// A final synchronous attempt avoids losing completed requests
				// during a normal DataSafe restart, while still bounding exit.
				_ = send()
				return
			}
			lines = append(lines, line)
			if len(lines) >= 100 && attempts == 0 {
				flush(false)
			}
		case <-tick.C:
			flush(true)
		}
	}
}
