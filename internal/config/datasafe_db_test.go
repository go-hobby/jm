package config

import (
	"database/sql"
	"testing"
	"time"
)

func TestBuildDataSafeSnapshotInMemory(t *testing.T) {
	rows := dataSafeRows{
		Sources: []dataSafeSource{{ID: 1, Name: "test", Type: "mysql", IP: "127.0.0.1", Port: 3306, DBName: "physical", Username: "backend", Password: "secret", CAPath: "/etc/ssl/mysql-ca.pem", TLSVersion: "TLSv1.2"}},
		Algorithms: []dataSafeAlgorithm{
			{ID: 1, Name: "AES LIKE", Value: "AES_LIKE", Keys: "0123456789abcdef", Type: 1, Achieve: 1},
			{ID: 2, Name: "MD5", Value: "MD5", Type: 2, Achieve: 1},
		},
		Strategies: []dataSafeStrategy{
			{ID: 10, DataSourceID: 1, Table: "users", Columns: "phone", AlgoID: 1, Status: 1, AlgoType: 1},
			{ID: 11, DataSourceID: 1, Table: "users", Columns: "email", AlgoID: 2, Status: 1, AlgoType: 2, ReplaceChar: "salt"},
		},
		Apps:     []dataSafeApp{{ID: 1, Username: "root1", Password: "root", Name: "app", DataSourceID: 1, DataSourceIDsJSON: sql.NullString{String: "[1]", Valid: true}}},
		Settings: dataSafeSettings{Port: 3308, Version: "8.0.33", Suffix: "jm 2.0.0"},
	}
	cluster := Cluster{NodeID: "node-1", ConfigSource: "datasafe-db"}
	snapshot, err := buildDataSafeSnapshot(rows, &cluster)
	if err != nil {
		t.Fatal(err)
	}
	if snapshot.DB["test"] == nil || snapshot.Global.Cluster.ConfigSource != "datasafe-db" {
		t.Fatalf("unexpected snapshot: %+v", snapshot)
	}
	if snapshot.Global.Props["proxy-server-version"] != "8.0.33" ||
		snapshot.Global.Props["proxy-server-version-suffix"] != "jm 2.0.0" ||
		snapshot.Global.Props["proxy-port"] != "3308" {
		t.Fatalf("proxy version settings were not preserved: %+v", snapshot.Global.Props)
	}
	if !snapshot.DB["test"].Source.TLS || snapshot.DB["test"].Source.CAPath != "/etc/ssl/mysql-ca.pem" || snapshot.DB["test"].Source.TLSVersion != "TLSv1.2" {
		t.Fatalf("data source TLS settings were not preserved: %+v", snapshot.DB["test"].Source)
	}
	table := snapshot.DB["test"].Tables["users"]
	jump := table.Columns["phone"]
	if jump == nil || jump.Codec == nil || !jump.Like || jump.Codec.Type != "AES_LIKE" {
		t.Fatalf("phone encryption rule: %+v", jump)
	}
	cipher := jump.Codec.Encrypt("13800138000")
	plain, err := jump.Codec.Decrypt(cipher)
	if err != nil || plain != "13800138000" {
		t.Fatalf("round trip: %q %v", plain, err)
	}
	email := table.Columns["email"]
	if email == nil || email.Mask == nil || email.MaskType != "MD5" || email.Mask("a@b.com") != "b26571aa1966cd8b95576fb3ff89bd0e" {
		t.Fatalf("mask rule: %+v", email)
	}
	password, grants := snapshot.Account("root1", "172.24.0.1")
	if password != "root" || !grants["test"] || grants["physical"] {
		t.Fatalf("application account: %q %+v", password, grants)
	}
	again, err := buildDataSafeSnapshot(rows, &cluster)
	if err != nil || again.Version != snapshot.Version {
		t.Fatalf("non-deterministic version: %q %q %v", snapshot.Version, again.Version, err)
	}
}

func TestDataSourceMaxPoolSize(t *testing.T) {
	t.Setenv("JM_DATASOURCE_MAX_POOL_SIZE", "")
	if got := dataSourceMaxPoolSize(0); got != 64 {
		t.Fatalf("default pool size = %d, want 64", got)
	}
	if got := dataSourceMaxPoolSize(96); got != 96 {
		t.Fatalf("datasource configured pool size = %d, want 96", got)
	}
	t.Setenv("JM_DATASOURCE_MAX_POOL_SIZE", "128")
	if got := dataSourceMaxPoolSize(96); got != 128 {
		t.Fatalf("configured pool size = %d, want 128", got)
	}
	t.Setenv("JM_DATASOURCE_MAX_POOL_SIZE", "invalid")
	if got := dataSourceMaxPoolSize(96); got != 96 {
		t.Fatalf("invalid env pool size fallback = %d, want configured 96", got)
	}
}

func TestBuildDataSafeSnapshotAllowsEmptySourceForFirstRun(t *testing.T) {
	rows := dataSafeRows{Settings: dataSafeSettings{Port: 3307}}
	snapshot, err := buildDataSafeSnapshot(rows, &Cluster{ConfigSource: "datasafe-db"})
	if err != nil {
		t.Fatal(err)
	}
	if len(snapshot.DB) != 0 || snapshot.Global.Props["proxy-port"] != "3307" {
		t.Fatalf("unexpected first-run snapshot: %+v", snapshot)
	}
	password, grants := snapshot.Account("root", "127.0.0.1")
	if password == "" || !grants["*"] {
		t.Fatalf("bootstrap root account is missing: password=%q grants=%v", password, grants)
	}
}

func TestBuildDataSafeSnapshotSupportsPostgres(t *testing.T) {
	rows := dataSafeRows{
		Sources: []dataSafeSource{{
			ID: 7, Name: "orders", Type: "postgresql", IP: "pg.internal", Port: 5432,
			DBName: "orders_db", Schema: "tenant_a", Username: "jm_backend", Password: "secret",
			CAPath: "/etc/ssl/pg-ca.pem", PostgresSSLMode: "verify-ca", TLSCertificateID: 9,
		}},
		Certificates: []dataSafeTLSCertificate{{
			ID: 9, CertPath: "/etc/jm/tls/managed/client.crt", KeyPath: "/etc/jm/tls/managed/client.key",
			CAPath: "/etc/jm/tls/managed/ca.crt", NotAfter: time.Now().Add(time.Hour).Unix(),
		}},
		Algorithms: []dataSafeAlgorithm{{ID: 3, Name: "AES", Value: "AES", Keys: "0123456789abcdef", Type: 1, Achieve: 1}},
		Strategies: []dataSafeStrategy{{ID: 12, DataSourceID: 7, Table: "customers", Columns: "phone", AlgoID: 3, Status: 1, AlgoType: 1}},
		Settings:   dataSafeSettings{Port: 3307},
	}
	snapshot, err := buildDataSafeSnapshot(rows, &Cluster{ConfigSource: "datasafe-db"})
	if err != nil {
		t.Fatal(err)
	}
	source := snapshot.DB["orders"].Source
	if source.Type != "postgres" || source.Database != "orders_db" || source.Schema != "tenant_a" ||
		source.Address != "pg.internal:5432" || source.SSLMode != "verify-ca" ||
		source.CAPath != "/etc/ssl/pg-ca.pem" ||
		source.CertPath != "/etc/jm/tls/managed/client.crt" ||
		source.KeyPath != "/etc/jm/tls/managed/client.key" || !source.TLS {
		t.Fatalf("PostgreSQL snapshot source = %+v", source)
	}
	column := snapshot.DB["orders"].Tables["customers"].Columns["phone"]
	if column == nil || column.Codec == nil {
		t.Fatalf("PostgreSQL encrypted column = %+v", column)
	}
}
