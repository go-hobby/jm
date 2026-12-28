package mysql

import (
	"strings"
	"testing"

	"github.com/go-hobby/jm/internal/cluster"
	"github.com/go-hobby/jm/internal/config"
)

func TestMySQLFrontendOnlyUsesMySQLBackends(t *testing.T) {
	state := &cluster.State{
		Snapshot: &config.Snapshot{
			DB: map[string]*config.Database{
				"mysql_db": {Name: "mysql_db", Source: config.Source{Type: "mysql"}},
				"pg_db":    {Name: "pg_db", Source: config.Source{Type: "postgres"}},
			},
		},
	}
	session := &session{state: state, grants: map[string]bool{"*": true}}

	names := session.names()
	if len(names) != 1 || names[0] != "mysql_db" {
		t.Fatalf("MySQL frontend databases = %v, want [mysql_db]", names)
	}
	err := session.use("pg_db")
	if err == nil || !strings.Contains(err.Error(), "does not use a MySQL backend") {
		t.Fatalf("PostgreSQL logical database error = %v", err)
	}
	if session.db != nil {
		t.Fatalf("PostgreSQL database was selected by MySQL frontend: %+v", session.db)
	}
}
