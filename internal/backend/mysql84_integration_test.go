package backend

import (
	"context"
	"os"
	"testing"
	"time"

	"github.com/go-hobby/jm/internal/config"
)

// TestMySQL84CachingSHA2Backend is an opt-in integration check for a MySQL
// 8.4 server using caching_sha2_password over verified TLS. Set
// JM_TEST_MYSQL84_ADDR, JM_TEST_MYSQL84_CA, JM_TEST_MYSQL84_USER and
// JM_TEST_MYSQL84_PASSWORD to run it.
func TestMySQL84CachingSHA2Backend(t *testing.T) {
	addr := os.Getenv("JM_TEST_MYSQL84_ADDR")
	if addr == "" {
		t.Skip("requires JM_TEST_MYSQL84_ADDR")
	}
	source := config.Source{
		Address: addr, Username: os.Getenv("JM_TEST_MYSQL84_USER"),
		Password: os.Getenv("JM_TEST_MYSQL84_PASSWORD"), Schema: "srun4k",
		TLS: true, CAPath: os.Getenv("JM_TEST_MYSQL84_CA"), Max: 2, Timeout: 5000,
	}
	pool := New(source)
	defer pool.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	connection, err := pool.Acquire(ctx)
	if err != nil {
		t.Fatal(err)
	}
	result, err := connection.Execute("SELECT 1")
	if err != nil {
		t.Fatal(err)
	}
	defer result.Close()
	if len(result.Values) != 1 || len(result.Values[0]) != 1 || result.Values[0][0].AsInt64() != 1 {
		t.Fatalf("unexpected SELECT result: %+v", result.Values)
	}
	pool.Release(connection, true)
}
