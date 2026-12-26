package gorm

import (
	"context"
	"fmt"
	"sort"
	"strings"

	gormdb "gorm.io/gorm"
)

type MetadataQuery struct {
	SQL  string
	Args []any
}

// GetPrimaryKeyColumns 返回表的主键字段，按联合主键中的顺序排列。
func GetPrimaryKeyColumns(ctx context.Context, db *gormdb.DB, schema, table string) ([]string, error) {
	if db == nil {
		return nil, fmt.Errorf("database connection is nil")
	}
	query, err := buildMetadataQuery(db.Dialector.Name(), "primary_keys", schema, table)
	if err != nil {
		return nil, err
	}

	if normalizeDatabaseType(db.Dialector.Name()) == "sqlite" {
		var columns []struct {
			Name    string `gorm:"column:name"`
			Primary int    `gorm:"column:pk"`
		}
		if err := db.WithContext(ctx).Raw(query.SQL).Scan(&columns).Error; err != nil {
			return nil, err
		}
		sort.SliceStable(columns, func(i, j int) bool {
			return columns[i].Primary < columns[j].Primary
		})
		result := make([]string, 0, len(columns))
		for _, column := range columns {
			if column.Primary > 0 {
				result = append(result, column.Name)
			}
		}
		return result, nil
	}

	primaryKeys := make([]string, 0, 1)
	if err := db.WithContext(ctx).Raw(query.SQL, query.Args...).Scan(&primaryKeys).Error; err != nil {
		return nil, err
	}
	return primaryKeys, nil
}

func BuildPrimaryKeyQuery(databaseType, schema, table string) (MetadataQuery, error) {
	return buildMetadataQuery(databaseType, "primary_keys", schema, table)
}

func buildMetadataQuery(databaseType, metadataType, schema, table string) (MetadataQuery, error) {
	table = strings.TrimSpace(table)
	schema = strings.TrimSpace(schema)
	if table == "" {
		return MetadataQuery{}, fmt.Errorf("table name cannot be empty")
	}
	if metadataType != "primary_keys" {
		return MetadataQuery{}, fmt.Errorf("unsupported metadata type: %s", metadataType)
	}

	switch normalizeDatabaseType(databaseType) {
	case "mysql":
		return buildMySQLPrimaryKeyQuery(schema, table), nil
	case "postgresql":
		return buildPostgreSQLPrimaryKeyQuery(schema, table), nil
	case "sqlserver":
		return buildSQLServerPrimaryKeyQuery(schema, table), nil
	case "oracle":
		return buildOraclePrimaryKeyQuery(schema, table), nil
	case "sqlite":
		return buildSQLitePrimaryKeyQuery(schema, table)
	default:
		return MetadataQuery{}, fmt.Errorf("unsupported database type: %s", databaseType)
	}
}

func normalizeDatabaseType(databaseType string) string {
	switch strings.ToLower(strings.TrimSpace(databaseType)) {
	case "mysql", "mariadb":
		return "mysql"
	case "postgres", "postgresql", "pg", "pgx":
		return "postgresql"
	case "sqlserver", "mssql", "sqlserver2019":
		return "sqlserver"
	case "oracle", "ora", "godror":
		return "oracle"
	case "sqlite", "sqlite3":
		return "sqlite"
	default:
		return strings.ToLower(strings.TrimSpace(databaseType))
	}
}

func buildMySQLPrimaryKeyQuery(schema, table string) MetadataQuery {
	if schema == "" {
		return MetadataQuery{
			SQL: `SELECT COLUMN_NAME AS column_name
				FROM INFORMATION_SCHEMA.COLUMNS
				WHERE TABLE_SCHEMA = DATABASE() AND TABLE_NAME = ? AND COLUMN_KEY = 'PRI'
				ORDER BY ORDINAL_POSITION`,
			Args: []any{table},
		}
	}
	return MetadataQuery{
		SQL: `SELECT COLUMN_NAME AS column_name
			FROM INFORMATION_SCHEMA.COLUMNS
			WHERE TABLE_SCHEMA = ? AND TABLE_NAME = ? AND COLUMN_KEY = 'PRI'
			ORDER BY ORDINAL_POSITION`,
		Args: []any{schema, table},
	}
}

func buildPostgreSQLPrimaryKeyQuery(schema, table string) MetadataQuery {
	schemaExpression := "COALESCE(NULLIF(?, ''), current_schema())"
	args := []any{schema, table}
	if schema == "" {
		schemaExpression = "current_schema()"
		args = []any{table}
	}
	return MetadataQuery{
		SQL: fmt.Sprintf(`SELECT a.attname AS column_name
			FROM pg_index i
			JOIN pg_class c ON c.oid = i.indrelid
			JOIN pg_namespace n ON n.oid = c.relnamespace
			JOIN LATERAL unnest(i.indkey) WITH ORDINALITY AS k(attnum, ord) ON TRUE
			JOIN pg_attribute a ON a.attrelid = c.oid AND a.attnum = k.attnum
			WHERE i.indisprimary AND n.nspname = %s AND c.relname = ?
			ORDER BY k.ord`, schemaExpression),
		Args: args,
	}
}

func buildSQLServerPrimaryKeyQuery(schema, table string) MetadataQuery {
	schemaExpression := "COALESCE(NULLIF(?, ''), SCHEMA_NAME())"
	args := []any{schema, table}
	if schema == "" {
		schemaExpression = "SCHEMA_NAME()"
		args = []any{table}
	}
	return MetadataQuery{
		SQL: fmt.Sprintf(`SELECT c.name AS column_name
			FROM sys.indexes i
			JOIN sys.index_columns ic ON i.object_id = ic.object_id AND i.index_id = ic.index_id
			JOIN sys.columns c ON c.object_id = ic.object_id AND c.column_id = ic.column_id
			JOIN sys.tables t ON t.object_id = i.object_id
			JOIN sys.schemas s ON s.schema_id = t.schema_id
			WHERE i.is_primary_key = 1 AND s.name = %s AND t.name = ?
			ORDER BY ic.key_ordinal`, schemaExpression),
		Args: args,
	}
}

func buildOraclePrimaryKeyQuery(schema, table string) MetadataQuery {
	schemaExpression := "COALESCE(NULLIF(UPPER(?), ''), SYS_CONTEXT('USERENV', 'CURRENT_SCHEMA'))"
	args := []any{table}
	if schema == "" {
		schemaExpression = "SYS_CONTEXT('USERENV', 'CURRENT_SCHEMA')"
	} else {
		args = []any{schema, table}
	}
	return MetadataQuery{
		SQL: fmt.Sprintf(`SELECT cols.column_name
			FROM all_constraints cons
			JOIN all_cons_columns cols
			  ON cons.owner = cols.owner AND cons.constraint_name = cols.constraint_name
			WHERE cons.constraint_type = 'P'
			  AND cons.owner = %s
			  AND cons.table_name = UPPER(?)
			ORDER BY cols.position`, schemaExpression),
		Args: args,
	}
}

func buildSQLitePrimaryKeyQuery(schema, table string) (MetadataQuery, error) {
	tableName, err := QuoteIdentifier(table)
	if err != nil {
		return MetadataQuery{}, err
	}
	if schema == "" {
		return MetadataQuery{SQL: fmt.Sprintf("PRAGMA table_info(%s)", tableName)}, nil
	}
	schemaName, err := QuoteIdentifier(schema)
	if err != nil {
		return MetadataQuery{}, err
	}
	return MetadataQuery{SQL: fmt.Sprintf("PRAGMA %s.table_info(%s)", schemaName, tableName)}, nil
}
