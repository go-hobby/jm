package config

import (
	"context"
	"database/sql"
	"os"
	"strings"
	"testing"
	"time"

	_ "github.com/jackc/pgx/v5/stdlib"
)

func TestLoadDataSafeDatabaseFromPostgresControlDB(t *testing.T) {
	dsn := strings.TrimSpace(os.Getenv("JM_TEST_POSTGRES_CONTROL_DSN"))
	if dsn == "" {
		t.Skip("requires JM_TEST_POSTGRES_CONTROL_DSN")
	}
	db, err := sql.Open("pgx", dsn)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	cleanupRows := func() {
		_, _ = db.ExecContext(context.Background(), `DELETE FROM cnf_strategy WHERE "table" = $1`, "pg_control_test")
		_, _ = db.ExecContext(context.Background(), "DELETE FROM cnf_data_source WHERE name = $1", "postgres_control_test")
	}
	cleanupRows()
	t.Cleanup(func() {
		cleanupRows()
		_ = db.Close()
	})
	var sourceID int64
	if err := db.QueryRowContext(ctx, `INSERT INTO cnf_data_source
		(name,type,ip,port,created_at,updated_at,dbname,schema,username,password,ca_path,truststore_path,mysql_tls_version,postgres_ssl_mode,tls_certificate_id)
		VALUES($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,$12,$13,$14,$15) RETURNING id`,
		"postgres_control_test", "postgresql", "192.168.0.68", 55432,
		time.Now().Unix(), time.Now().Unix(), "jm_test", "public", "jm_test", "secret",
		"", "", "", "disable", 0,
	).Scan(&sourceID); err != nil {
		t.Fatal(err)
	}
	if _, err := db.ExecContext(ctx, `INSERT INTO cnf_strategy
		(data_source_id,"table","columns",algo_id,created_at,updated_at,type,number,status,data_count,n,m,special_char,replace_char,algo_type)
		VALUES($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,$12,$13,$14,$15)`,
		sourceID, "pg_control_test", "phone", 1, time.Now().Unix(), time.Now().Unix(),
		"character varying(32)", 32, 1, 0, 0, 0, "", "", 1,
	); err != nil {
		t.Fatal(err)
	}
	snapshot, err := LoadDataSafeDatabase(ctx, dsn, &Cluster{ConfigSource: "datasafe-db"})
	if err != nil {
		t.Fatalf("load PostgreSQL control database: %v", err)
	}
	dbConfig := snapshot.DB["postgres_control_test"]
	if dbConfig == nil || dbConfig.Source.Database != "jm_test" ||
		dbConfig.Source.Type != "postgres" || dbConfig.Tables["pg_control_test"] == nil {
		t.Fatalf("PostgreSQL control snapshot = %+v", dbConfig)
	}
}
