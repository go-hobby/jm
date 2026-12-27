package mysql

import (
	"strings"
	"testing"

	"github.com/go-hobby/jm/internal/config"
	"github.com/go-hobby/jm/internal/crypto"
	"github.com/go-hobby/jm/internal/engine"
	"github.com/go-mysql-org/go-mysql/client"
	m "github.com/go-mysql-org/go-mysql/mysql"
	gmstmt "github.com/go-mysql-org/go-mysql/stmt"
)

func testCodec(t *testing.T) *crypto.Codec {
	t.Helper()
	codec, err := crypto.New("AES_LIKE", map[string]string{
		"aes-key-value":         "0123456789abcdef",
		"digest-algorithm-name": "SHA-1",
		"key-id":                "1",
	})
	if err != nil {
		t.Fatal(err)
	}
	return codec
}

func TestRowSkipsAuditScratchAndReusesBuffer(t *testing.T) {
	codec := testCodec(t)
	column := &config.Column{Name: "phone", Physical: "phone_cipher", Codec: codec}
	fields := []field{{kind: m.MYSQL_TYPE_VAR_STRING, col: column}}
	cipher := codec.Encrypt("13800138000")
	wire := appendLengthEncodedString(nil, cipher)
	scratch := make([]byte, 0, 256)
	out, err := row(wire, fields, false, nil, scratch[:0])
	if err != nil {
		t.Fatal(err)
	}
	raw, _, err := split(out, m.MYSQL_TYPE_STRING)
	if err != nil {
		t.Fatal(err)
	}
	if string(raw) != "13800138000" {
		t.Fatalf("decoded value = %q", raw)
	}
	if cap(out) != cap(scratch) {
		t.Fatalf("row scratch was not reused: got cap %d, want %d", cap(out), cap(scratch))
	}
}

func TestRowCapturesAuditPairsWhenRequested(t *testing.T) {
	codec := testCodec(t)
	column := &config.Column{
		Name: "phone", Physical: "phone_cipher", Codec: codec,
		Mask: func(string) string { return "***" },
	}
	fields := []field{{kind: m.MYSQL_TYPE_VAR_STRING, col: column}}
	cipher := codec.Encrypt("13800138000")
	wire := appendLengthEncodedString(nil, cipher)
	pairs := make([]engine.ValuePair, 0, 1)
	out, err := row(wire, fields, false, &pairs, nil)
	if err != nil {
		t.Fatal(err)
	}
	raw, _, err := split(out, m.MYSQL_TYPE_STRING)
	if err != nil {
		t.Fatal(err)
	}
	if string(raw) != "***" {
		t.Fatalf("masked value = %q", raw)
	}
	if len(pairs) != 1 || pairs[0].Plain != "13800138000" || pairs[0].Cipher != cipher {
		t.Fatalf("audit pairs = %+v", pairs)
	}
}

func TestRowHintBypassesDecryptAndMaskIndependently(t *testing.T) {
	codec := testCodec(t)
	column := &config.Column{
		Name: "phone", Physical: "phone_cipher", Codec: codec,
		Mask: func(string) string { return "***" },
	}
	cipher := codec.Encrypt("13800138000")
	wire := appendLengthEncodedString(nil, cipher)

	unmasked, err := row(wire, []field{{kind: m.MYSQL_TYPE_VAR_STRING, col: column, skipMask: true}}, false, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	raw, _, err := split(unmasked, m.MYSQL_TYPE_STRING)
	if err != nil {
		t.Fatal(err)
	}
	if string(raw) != "13800138000" {
		t.Fatalf("mask=false value = %q", raw)
	}

	rawCipher, err := row(wire, []field{{kind: m.MYSQL_TYPE_VAR_STRING, col: column, skipDecrypt: true, skipMask: true}}, false, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	raw, _, err = split(rawCipher, m.MYSQL_TYPE_STRING)
	if err != nil {
		t.Fatal(err)
	}
	if string(raw) != cipher {
		t.Fatalf("encrypt=false value = %q, want cipher %q", raw, cipher)
	}
}

func TestPreparedExecuteBuildsAuditOnlyWhenNeeded(t *testing.T) {
	codec := testCodec(t)
	column := &config.Column{Name: "phone", Physical: "phone_cipher", Codec: codec}
	plan := &engine.Plan{
		Original:  "SELECT note FROM jm_people WHERE phone=?",
		SQL:       "SELECT note FROM jm_people WHERE `phone_cipher`=?",
		Operation: "DECRYPT",
		Params:    1,
		Bindings:  map[int]engine.Binding{0: {Column: column}},
	}
	prepared := &prepared{
		plan: plan,
		stmt: &client.Stmt{PreparedStmt: gmstmt.PreparedStmt{ID: 7}},
	}
	execute := make([]byte, 10)
	execute[0] = m.COM_STMT_EXECUTE
	execute = append(execute, 0)
	execute = append(execute, 1, m.MYSQL_TYPE_VAR_STRING, 0)
	execute = append(execute, m.PutLengthEncodedString([]byte("13800138000"))...)

	out, executedSQL, pairs, err := prepared.execute(execute, false, false)
	if err != nil {
		t.Fatal(err)
	}
	if executedSQL != "" || len(pairs) != 0 {
		t.Fatalf("audit scratch was built without audit: sql=%q pairs=%+v", executedSQL, pairs)
	}
	cipher := codec.Encrypt("13800138000")
	if !strings.Contains(string(out), cipher) || strings.Contains(string(out), "13800138000") {
		t.Fatalf("encrypted parameter missing from wire packet")
	}

	_, executedSQL, pairs, err = prepared.execute(execute, true, false)
	if err != nil {
		t.Fatal(err)
	}
	if executedSQL == "" || !strings.Contains(executedSQL, cipher) || strings.Contains(executedSQL, "13800138000") {
		t.Fatalf("executed SQL audit value = %q", executedSQL)
	}
	if len(pairs) != 0 {
		t.Fatalf("read query generated encryption audit pairs: %+v", pairs)
	}

	plan.Operation = "ENCRYPT"
	_, executedSQL, pairs, err = prepared.execute(execute, false, true)
	if err != nil {
		t.Fatal(err)
	}
	if executedSQL != "" || len(pairs) != 1 || pairs[0].Plain != "13800138000" || pairs[0].Cipher != cipher {
		t.Fatalf("write pairs without SQL audit: sql=%q pairs=%+v", executedSQL, pairs)
	}
}

func TestQuoteSQLAndLengthEncoding(t *testing.T) {
	if got := quoteSQL("a'b\\c\x00"); got != `'a''b\\c\0'` {
		t.Fatalf("quoteSQL = %q", got)
	}
	encoded := appendLengthEncodedString(nil, "abcdef")
	raw, used, err := split(encoded, m.MYSQL_TYPE_STRING)
	if err != nil || used != len(encoded) || string(raw) != "abcdef" {
		t.Fatalf("length-encoded value = %q used=%d err=%v", raw, used, err)
	}
}
