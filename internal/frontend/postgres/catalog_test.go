package postgres

import (
	"strings"
	"testing"

	"github.com/go-hobby/jm/internal/cluster"
	"github.com/go-hobby/jm/internal/config"
	"github.com/jackc/pgx/v5/pgconn"
)

func TestIsDatabaseCatalogQuery(t *testing.T) {
	if !isDatabaseCatalogQuery(
		"SELECT datname FROM pg_database WHERE datallowconn AND NOT datistemplate ORDER BY datname",
	) {
		t.Fatal("pg_database list query was not detected")
	}
	if !isDatabaseCatalogQuery(`SELECT "datname" FROM "pg_catalog"."pg_database"`) {
		t.Fatal("quoted pg_database list query was not detected")
	}
	for _, query := range []string{
		"SELECT current_database()",
		"SELECT 'pg_database datname'",
		"DELETE FROM pg_database WHERE datname = 'x'",
	} {
		if isDatabaseCatalogQuery(query) {
			t.Fatalf("query was misclassified as pg_database listing: %s", query)
		}
	}
}

func TestRewriteCurrentDatabase(t *testing.T) {
	session := &session{db: &config.Database{Name: "postgres_demo"}}
	got := session.rewriteCurrentDatabase(
		"SELECT current_database(), pg_catalog.current_database (), version()",
	)
	want := "SELECT 'postgres_demo', 'postgres_demo', version()"
	if got != want {
		t.Fatalf("rewritten SQL = %q, want %q", got, want)
	}
	catalog := "SELECT datname FROM pg_database WHERE datname = current_database()"
	if session.rewriteCurrentDatabase(catalog) != catalog {
		t.Fatal("pg_database query was rewritten instead of result-mapped")
	}
}

func TestLogicalDatabaseMappingFiltersBackendAndGrants(t *testing.T) {
	state := &cluster.State{
		Snapshot: &config.Snapshot{
			DB: map[string]*config.Database{
				"postgres_demo": {
					Name: "postgres_demo",
					Source: config.Source{
						Type: "postgres", Database: "jm_test",
					},
				},
				"hidden_pg": {
					Name: "hidden_pg",
					Source: config.Source{
						Type: "postgres", Database: "jm_test",
					},
				},
				"mysql_demo": {
					Name: "mysql_demo",
					Source: config.Source{
						Type: "mysql", Database: "srun4k",
					},
				},
			},
		},
	}
	session := &session{state: state, grants: map[string]bool{"postgres_demo": true}}
	mapping := session.logicalDatabaseMapping()
	if len(mapping) != 1 || len(mapping["jm_test"]) != 1 ||
		mapping["jm_test"][0] != "postgres_demo" {
		t.Fatalf("logical database mapping = %#v", mapping)
	}
}

func TestDatabaseNameColumnIndexSupportsAlias(t *testing.T) {
	descriptions := []pgconn.FieldDescription{
		{Name: "catalog_name", TableOID: pgDatabaseRelationOID, TableAttributeNumber: 1},
	}
	if got := databaseNameColumnIndex(descriptions); got != 0 {
		t.Fatalf("datname column index = %d", got)
	}
}

func TestDatabaseNameProjectionIndexSupportsAlias(t *testing.T) {
	for query, want := range map[string]int{
		"SELECT datname FROM pg_database":                                0,
		"SELECT oid, datname AS catalog_name FROM pg_database":           1,
		"SELECT datname::text, oid FROM pg_catalog.pg_database":          0,
		"SELECT pg_database.datname FROM pg_database":                    0,
		"SELECT oid FROM pg_database WHERE datname = current_database()": -1,
	} {
		if got := databaseNameProjectionIndex(query); got != want {
			t.Errorf("%s: projection index = %d, want %d", query, got, want)
		}
	}
}

func TestPostgresSQLForPlannerNormalizesQuotedIdentifiers(t *testing.T) {
	input := `SELECT * FROM "public"."pg_demo_users" WHERE id = $1 LIMIT 0`
	want := "SELECT * FROM `public`.`pg_demo_users` WHERE id = ? LIMIT 0"
	if got := postgresSQLForPlanner(input); got != want {
		t.Fatalf("planner SQL = %q, want %q", got, want)
	}
}

func TestPlanQueryIgnoresConfiguredTableNameInLiteral(t *testing.T) {
	db := &config.Database{
		Name: "postgres_demo",
		Source: config.Source{
			Type: "postgres", Schema: "public",
		},
		Tables: map[string]*config.Table{
			"pg_demo_users": {},
		},
	}
	session := &session{db: db}
	query := "SELECT c.relname FROM pg_class c WHERE c.relname = 'pg_demo_users'"
	plan, err := session.planQuery(query)
	if err != nil {
		t.Fatal(err)
	}
	if plan.SQL != query || !plan.SkipEncrypt || !plan.SkipMask {
		t.Fatalf("catalog query was not passed through: %+v", plan)
	}
}

func TestPlanQueryAcceptsSchemaQualifiedQuotedTable(t *testing.T) {
	db := &config.Database{
		Name: "postgres_demo",
		Source: config.Source{
			Type: "postgres", Schema: "public",
		},
		Tables: map[string]*config.Table{
			"pg_demo_users": {},
		},
	}
	session := &session{db: db}
	plan, err := session.planQuery(`SELECT * FROM "public"."pg_demo_users" LIMIT 0`)
	if err != nil {
		t.Fatal(err)
	}
	if plan.Table != "pg_demo_users" ||
		!strings.Contains(plan.SQL, `"public"."pg_demo_users"`) {
		t.Fatalf("schema-qualified table plan = %+v", plan)
	}
}
