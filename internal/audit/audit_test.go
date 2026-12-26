package audit

import (
	"bufio"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/go-hobby/jm/internal/config"
	"github.com/go-hobby/jm/internal/engine"
)

func TestDataSafeBatch(t *testing.T) {
	got := make(chan url.Values, 4)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != "POST" || r.Header.Get("Content-Type") != "application/x-ndjson" {
			t.Error("unexpected format")
		}
		scanner := bufio.NewScanner(r.Body)
		for scanner.Scan() {
			v, err := url.ParseQuery(scanner.Text())
			if err != nil {
				t.Error(err)
			}
			got <- v
		}
		fmt.Fprint(w, `{"code":200}`)
	}))
	defer srv.Close()
	cfg, err := config.Load("../../example")
	if err != nil {
		t.Fatal(err)
	}
	db := cfg.DB["demo"]
	p, err := engine.Build(db, "insert into jm_people (phone,note) values ('138',NULL),('123','张三')")
	if err != nil {
		t.Fatal(err)
	}
	r := New(srv.URL, "test key+")
	table := db.Tables["jm_people"]
	r.Record(db, p, map[*config.Column]int{table.Columns["phone"]: 2, table.Columns["note"]: 1})
	r.Close()
	if len(got) != 2 || r.Dropped.Load() != 0 {
		t.Fatal(len(got))
	}
	for range 2 {
		v := <-got
		if v.Get("signKey") != "test key+" || v.Get("tableName") != "jm_people" || v.Get("databaseName") != "demo" || v.Get("schemaName") != "physical" {
			t.Fatal(v)
		}
		if v.Get("count") != map[string]string{"phone": "2", "note": "1"}[v.Get("logicColumnName")] {
			t.Fatal(v)
		}
	}
}

func TestEncryptedSpoolRoundTrip(t *testing.T) {
	valueCrypt, err := newValueCipher("00112233445566778899aabbccddeeff00112233445566778899aabbccddeeff")
	if err != nil {
		t.Fatal(err)
	}
	directory := t.TempDir()
	writer := &DatabaseWriter{cipher: valueCrypt, spoolDir: directory}
	record := EncryptionRecord{TableName: "users", PlainValue: "13800138000", CipherValue: "cipher-value"}
	if err := writer.writeSpool([]databaseEnvelope{{Encryption: &record}}); err != nil {
		t.Fatal(err)
	}
	paths, _ := filepath.Glob(filepath.Join(directory, "*.spool"))
	if len(paths) != 1 {
		t.Fatal(paths)
	}
	raw, _ := os.ReadFile(paths[0])
	if strings.Contains(string(raw), "13800138000") || !strings.Contains(string(raw), "enc:v1:") {
		t.Fatal("spool is not encrypted")
	}
	envelopes, err := writer.readSpool(paths[0])
	if err != nil || len(envelopes) != 1 || envelopes[0].Encryption.PlainValue != "13800138000" {
		t.Fatalf("spool round trip: %+v %v", envelopes, err)
	}
}

func TestRetriesTransientFailure(t *testing.T) {
	var attempts atomic.Int32
	accepted := make(chan string, 1)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if attempts.Add(1) == 1 {
			http.Error(w, "temporary", http.StatusServiceUnavailable)
			return
		}
		scanner := bufio.NewScanner(r.Body)
		for scanner.Scan() {
			accepted <- scanner.Text()
		}
		fmt.Fprint(w, `{"code":200}`)
	}))
	defer server.Close()
	reporter := newReporter(server.URL, "key", 20*time.Millisecond, 3)
	reporter.queue <- "count=1&databaseName=demo"
	select {
	case line := <-accepted:
		if line == "" {
			t.Fatal("empty accepted line")
		}
	case <-time.After(2 * time.Second):
		t.Fatal("transient audit failure was not retried")
	}
	reporter.Close()
	if reporter.Dropped.Load() != 0 || attempts.Load() < 2 {
		t.Fatalf("attempts=%d dropped=%d", attempts.Load(), reporter.Dropped.Load())
	}
}
