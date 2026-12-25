package cluster

import (
	"context"
	"os"
	"reflect"
	"testing"

	"github.com/go-hobby/jm/internal/backend"
	"github.com/go-hobby/jm/internal/config"
	"github.com/go-mysql-org/go-mysql/client"
)

func TestMetadataCheckLoadsPrimaryKeyAndAutoIncrement(t *testing.T) {
	address := os.Getenv("JM_TEST_BACKEND")
	if address == "" {
		t.Skip("requires disposable backend")
	}
	direct, err := client.Connect(address, "jm", "jm_demo", "physical")
	if err != nil {
		t.Fatal(err)
	}
	defer direct.Close()
	if _, err := direct.Execute("DROP TABLE IF EXISTS jm_primary_metadata"); err != nil {
		t.Fatal(err)
	}
	if _, err := direct.Execute("CREATE TABLE jm_primary_metadata(id BIGINT AUTO_INCREMENT PRIMARY KEY, value VARCHAR(32))"); err != nil {
		t.Fatal(err)
	}
	if _, err := direct.Execute("DROP TABLE IF EXISTS jm_primary_metadata_second"); err != nil {
		t.Fatal(err)
	}
	if _, err := direct.Execute("CREATE TABLE jm_primary_metadata_second(other_id VARCHAR(64) PRIMARY KEY, value VARCHAR(32))"); err != nil {
		t.Fatal(err)
	}
	source := config.Source{
		Address: address, Schema: "physical", Username: "jm", Password: "jm_demo",
		Type: "mysql", Max: 2, Timeout: 5000,
	}
	table := &config.Table{Columns: map[string]*config.Column{}, Physical: map[string]*config.Column{}}
	second := &config.Table{Columns: map[string]*config.Column{}, Physical: map[string]*config.Column{}}
	state := &State{
		Snapshot: &config.Snapshot{DB: map[string]*config.Database{
			"demo": {Name: "demo", Source: source, Tables: map[string]*config.Table{
				"jm_primary_metadata":        table,
				"jm_primary_metadata_second": second,
			}},
		}},
		Pools: map[string]*backend.Pool{"demo": backend.New(source)},
	}
	defer state.close()
	if err := state.check(context.Background()); err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(table.Primary, []string{"id"}) {
		t.Fatalf("primary key metadata: %v", table.Primary)
	}
	if !reflect.DeepEqual(second.Primary, []string{"other_id"}) {
		t.Fatalf("second primary key metadata: %v", second.Primary)
	}
	if state.DB["demo"].AutoIncrement == 0 {
		t.Fatal("auto_increment_increment was not loaded")
	}
}
