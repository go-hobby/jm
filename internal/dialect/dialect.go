package dialect

import (
	"fmt"
	"strings"
	"sync"

	"github.com/pingcap/tidb/pkg/parser"
	"github.com/pingcap/tidb/pkg/parser/ast"
	"github.com/pingcap/tidb/pkg/parser/format"
	"github.com/pingcap/tidb/pkg/parser/mysql"
	_ "github.com/pingcap/tidb/pkg/parser/test_driver"
	"github.com/pingcap/tidb/pkg/parser/types"
)

type Dialect interface {
	Parse(string) (ast.StmtNode, error)
	Restore(ast.Node) (string, error)
	CipherType() *types.FieldType
}
type MySQL struct{}

// Postgres uses the shared planner parser to validate and transform native
// PostgreSQL statements after frontend parameters are normalized. Engine
// planning rewrites protected columns and values first, then TranslatePostgres
// renders the result for the PostgreSQL backend.
type Postgres struct{}

func (Postgres) Parse(q string) (ast.StmtNode, error) { return (MySQL{}).Parse(q) }
func (Postgres) Restore(n ast.Node) (string, error)   { return (MySQL{}).Restore(n) }
func (Postgres) CipherType() *types.FieldType         { return (MySQL{}).CipherType() }

var parsers = sync.Pool{New: func() any { return parser.New() }}

func (MySQL) Parse(q string) (ast.StmtNode, error) {
	p := parsers.Get().(*parser.Parser)
	defer parsers.Put(p)
	return p.ParseOneStmt(q, "utf8mb4", "utf8mb4_bin")
}
func (MySQL) Restore(n ast.Node) (string, error) {
	var b strings.Builder
	err := n.Restore(format.NewRestoreCtx(format.DefaultRestoreFlags|format.RestoreStringEscapeBackslash|format.RestoreStringWithoutCharset, &b))
	return b.String(), err
}
func (MySQL) CipherType() *types.FieldType {
	t := types.NewFieldType(mysql.TypeVarchar)
	t.SetFlen(4000)
	return t
}
func For(name string) (Dialect, error) {
	switch strings.ToLower(strings.TrimSpace(name)) {
	case "mysql", "mariadb":
		return MySQL{}, nil
	case "postgres", "postgresql", "pg", "pgx":
		return Postgres{}, nil
	}
	return nil, fmt.Errorf("unsupported dialect %q", name)
}
