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

func TestPostgresJDBCConfiguration(t *testing.T) {
	data, err := os.ReadFile("../../example/database-encrypt-demo.yaml")
	if err != nil {
		t.Fatal(err)
	}
	configured := strings.Replace(
		string(data),
		"jdbc:mysql://127.0.0.1:3306/physical?useSSL=false",
		"jdbc:postgresql://db.example:5433/srun4k?currentSchema=tenant_a&sslmode=verify-full&sslrootcert=/etc/ssl/pg-ca.pem",
		1,
	)
	db, err := parseDatabase([]byte(configured))
	if err != nil {
		t.Fatal(err)
	}
	source := db.Source
	if source.Type != "postgres" || source.Address != "db.example:5433" ||
		source.Database != "srun4k" || source.Schema != "tenant_a" ||
		source.SSLMode != "verify-full" || !source.TLS ||
		source.CAPath != "/etc/ssl/pg-ca.pem" {
		t.Fatalf("PostgreSQL source = %+v", source)
	}

	defaults := strings.Replace(
		string(data),
		"jdbc:mysql://127.0.0.1:3306/physical?useSSL=false",
		"jdbc:postgres://pg.internal/srun4k",
		1,
	)
	db, err = parseDatabase([]byte(defaults))
	if err != nil {
		t.Fatal(err)
	}
	source = db.Source
	if source.Type != "postgres" || source.Address != "pg.internal:5432" ||
		source.Database != "srun4k" || source.Schema != "public" || source.TLS {
		t.Fatalf("PostgreSQL defaults = %+v", source)
	}
	withSchema := strings.Replace(defaults, "maxPoolSize: 20", "maxPoolSize: 20\n    schema: tenant_b", 1)
	db, err = parseDatabase([]byte(withSchema))
	if err != nil {
		t.Fatal(err)
	}
	if db.Source.Schema != "tenant_b" {
		t.Fatalf("YAML PostgreSQL schema = %q", db.Source.Schema)
	}

	invalid := strings.Replace(string(data), "databaseName: demo", "databaseName: demo\ndatabaseType: oracle", 1)
	if _, err := parseDatabase([]byte(invalid)); err == nil {
		t.Fatal("unsupported database type was accepted")
	}
	conflicting := strings.Replace(
		strings.Replace(string(data), "databaseName: demo", "databaseName: demo\ndatabaseType: mysql", 1),
		"jdbc:mysql://127.0.0.1:3306/physical?useSSL=false",
		"jdbc:postgresql://db.example/srun4k",
		1,
	)
	if _, err := parseDatabase([]byte(conflicting)); err == nil {
		t.Fatal("conflicting databaseType and JDBC scheme were accepted")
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
