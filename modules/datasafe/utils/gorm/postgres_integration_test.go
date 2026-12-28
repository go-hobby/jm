package gorm

import (
	"context"
	"net"
	"os"
	"strings"
	"testing"
)

func TestPostgresDataSourceIntegration(t *testing.T) {
	address := strings.TrimSpace(os.Getenv("JM_TEST_POSTGRES_ADDR"))
	if address == "" {
		t.Skip("requires JM_TEST_POSTGRES_ADDR")
	}
	host, _, err := net.SplitHostPort(address)
	if err != nil {
		t.Fatal(err)
	}
	_, port, _ := net.SplitHostPort(address)
	user := os.Getenv("JM_TEST_POSTGRES_USER")
	if user == "" {
		user = "jm"
	}
	password := os.Getenv("JM_TEST_POSTGRES_PASSWORD")
	if password == "" {
		password = "jm_test"
	}
	database := os.Getenv("JM_TEST_POSTGRES_DATABASE")
	if database == "" {
		database = "jm_test"
	}
	dsn := BuildPostgresDSN(user, password, host, port, database, "public", "10s", "")
	if err := TestSqlDriver("postgresql", dsn); err != nil {
		t.Fatalf("PostgreSQL datasource test: %v", err)
	}
	CloseDataSourceDB(99001)
	db, err := GetDataSourceDB(99001, dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer CloseDataSourceDB(99001)
	var value int
	if err := db.WithContext(context.Background()).Raw("SELECT 1").Scan(&value).Error; err != nil {
		t.Fatal(err)
	}
	if value != 1 {
		t.Fatalf("PostgreSQL query result = %d", value)
	}
}
