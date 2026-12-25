package cluster

import (
	"bufio"
	"net/http"
	"net/http/httptest"
	"net/url"
	"testing"

	"github.com/go-hobby/jm/internal/audit"
	"github.com/go-hobby/jm/internal/config"
	"github.com/go-hobby/jm/internal/crypto"
	"github.com/go-hobby/jm/internal/engine"
)

func TestStatisticsReporterUsesEncryptedWritesOnly(t *testing.T) {
	reported := make(chan url.Values, 8)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Content-Type") != "application/x-ndjson" {
			t.Error("unexpected report content type")
		}
		scanner := bufio.NewScanner(r.Body)
		for scanner.Scan() {
			values, err := url.ParseQuery(scanner.Text())
			if err != nil {
				t.Error(err)
				continue
			}
			reported <- values
		}
		if err := scanner.Err(); err != nil {
			t.Error(err)
		}
		_, _ = w.Write([]byte(`{"code":200}`))
	}))
	defer server.Close()
	codec, err := crypto.New("AES", map[string]string{
		"aes-key-value":         "0123456789abcdef",
		"digest-algorithm-name": "SHA-1",
		"key-id":                "7",
	})
	if err != nil {
		t.Fatal(err)
	}
	phone := &config.Column{Name: "phone", Physical: "phone_cipher", Codec: codec}
	note := &config.Column{Name: "note", Physical: "note", Codec: codec}
	predicate := &config.Column{Name: "predicate", Physical: "predicate", Codec: codec}
	runner := &Runtime{Audit: audit.New(server.URL, "report-key")}
	database := &config.Database{Name: "demo", Source: config.Source{Schema: "physical"}}
	plan := &engine.Plan{Table: "jm_people", Operation: "ENCRYPT"}
	// counts may include query predicates. Dashboard statistics must be based
	// on encrypted write pairs, so only phone=2 and note=1 are reported.
	runner.RecordEncryption("app", "127.0.0.1", database, plan, map[*config.Column]int{phone: 99, note: 88, predicate: 77}, []engine.ValuePair{
		{Column: phone, Plain: "138", Cipher: "cipher-1"},
		{Column: phone, Plain: "139", Cipher: "cipher-2"},
		{Column: note, Plain: "name", Cipher: "cipher-3"},
	})
	runner.RecordEncryption("app", "127.0.0.1", database, &engine.Plan{Table: "jm_people", Operation: "DECRYPT"}, map[*config.Column]int{phone: 1}, []engine.ValuePair{
		{Column: phone, Plain: "138", Cipher: "cipher-1"},
	})
	runner.Audit.Close()
	close(reported)
	counts := map[string]string{}
	for values := range reported {
		if values.Get("signKey") != "report-key" || values.Get("databaseName") != "demo" ||
			values.Get("schemaName") != "physical" || values.Get("tableName") != "jm_people" ||
			values.Get("id") != "7" {
			t.Fatalf("unexpected report values: %v", values)
		}
		counts[values.Get("logicColumnName")] = values.Get("count")
	}
	if len(counts) != 2 || counts["phone"] != "2" || counts["note"] != "1" {
		t.Fatalf("reported write counts: %v", counts)
	}
}
