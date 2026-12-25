package config

import (
	"os"
	"strings"
	"testing"
)

func TestInvalidRule(t *testing.T) {
	data, e := os.ReadFile("../../example/database-encrypt-demo.yaml")
	if e != nil {
		t.Fatal(e)
	}
	for _, pair := range [][2]string{{"mysql:", "oracle:"}, {"AES_LIKE", "unknown"}, {"phone@@@", "like_col"}, {"!ENCRYPT", "!OTHER"}, {"note_sm4}", "missing}"}, {"sm4-mode: CBC", "sm4-mode: GCM"}, {"type: MASK_BEFORE_SPECIAL_CHARS", "type: UNSUPPORTED"}} {
		if _, e := parseDatabase([]byte(strings.ReplaceAll(string(data), pair[0], pair[1]))); e == nil {
			t.Errorf("accepted %s", pair[1])
		}
	}
}

func TestCAPathEnablesTLS(t *testing.T) {
	data, err := os.ReadFile("../../example/database-encrypt-demo.yaml")
	if err != nil {
		t.Fatal(err)
	}
	configured := strings.Replace(string(data), "maxPoolSize: 20",
		"maxPoolSize: 20\n    caPath: /etc/ssl/mysql-ca.pem\n    mysqlTLSVersion: TLSv1.2", 1)
	db, err := parseDatabase([]byte(configured))
	if err != nil {
		t.Fatal(err)
	}
	if !db.Source.TLS || db.Source.CAPath != "/etc/ssl/mysql-ca.pem" || db.Source.TLSVersion != "TLSv1.2" {
		t.Fatalf("YAML CA settings were not applied: %+v", db.Source)
	}
}
func TestGrants(t *testing.T) {
	s, e := Load("../../example")
	if e != nil {
		t.Fatal(e)
	}
	if _, g := s.Account("demo", "127.0.0.1"); !g["demo"] || g["*"] || g["physical"] {
		t.Fatal(g)
	}
	if pw, g := s.Account("unknown", "127.0.0.1"); pw != "" || len(g) > 0 {
		t.Fatal("unknown account")
	}
}
func TestMasks(t *testing.T) {
	for typ, want := range map[string]string{
		"MASK_FROM_X_TO_Y": "张**cd", "KEEP_FROM_X_TO_Y": "*a@**", "MASK_FIRST_N_LAST_M": "*a@c*", "KEEP_FIRST_N_LAST_M": "张***d", "MASK_BEFORE_SPECIAL_CHARS": "**@cd", "MASK_AFTER_SPECIAL_CHARS": "张a@**"} {
		m, e := mask(algorithm{typ, map[string]string{"first-n": "1", "last-m": "1", "from-x": "2", "to-y": "3", "replace-char": "*", "special-chars": "@"}})
		if e != nil || m("张a@cd") != want {
			t.Error(typ, e)
		}
	}
}
