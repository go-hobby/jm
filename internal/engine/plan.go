// Package engine binds SQL identifiers and values before a command reaches the backend.
package engine

import (
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/go-hobby/jm/internal/config"
	"github.com/go-hobby/jm/internal/dialect"
	"github.com/pingcap/tidb/pkg/parser/ast"
	"github.com/pingcap/tidb/pkg/parser/opcode"
	driver "github.com/pingcap/tidb/pkg/parser/test_driver"
)

var unsupported = errors.New("unsupported SQL for this proxy or protected column")

type Binding struct {
	Column  *config.Column
	Like    bool
	Row     int
	Literal string
}

type ValuePair struct {
	Column     *config.Column
	Plain      string
	Cipher     string
	PrimaryKey string
	Row        int
}

func (b Binding) Apply(s string) (string, error) {
	if b.Column == nil {
		return b.Literal, nil
	}
	if b.Like {
		return b.Column.Codec.Pattern(s)
	}
	return b.Column.Codec.Encrypt(s), nil
}

type Plan struct {
	Original, SQL, Operation, Use, Table, PhysicalTable string
	TableDef                                            *config.Table
	DDL, Noop, ShowDB, ShowCreate, ShowColumns, Info    bool
	ShowTables, ShowFull                                bool
	ShowPattern                                         string
	Insert                                              bool
	XA                                                  bool
	MultiResult                                         bool
	SkipEncrypt                                         bool
	SkipMask                                            bool
	Params                                              int
	Bindings                                            map[int]Binding
	PrimaryParams                                       map[int]int
	PrimaryLiterals                                     map[int]string
	Pairs                                               []ValuePair
}

type walk func(ast.Node) error
type visitor struct {
	enter walk
	err   error
}

func (v *visitor) Enter(n ast.Node) (ast.Node, bool) {
	if v.err == nil {
		v.err = v.enter(n)
	}
	return n, v.err != nil
}
func (v *visitor) Leave(n ast.Node) (ast.Node, bool) { return n, v.err == nil }
func scan(n ast.Node, f walk) error                  { v := visitor{enter: f}; n.Accept(&v); return v.err }

// multiTableSafe admits joins and subqueries only when they do not project,
// filter or join on a protected column of a configured table. This keeps
// plain reporting joins available without guessing alias semantics for
// encrypted expressions.
func multiTableSafe(db *config.Database, stmt ast.StmtNode) bool {
	aliases := make(map[string]*config.Table)
	protected := make(map[string]bool)
	for _, table := range db.Tables {
		for name, column := range table.Columns {
			if column.Codec != nil || column.Mask != nil {
				protected[name] = true
			}
		}
	}
	_ = scan(stmt, func(node ast.Node) error {
		source, ok := node.(*ast.TableSource)
		if !ok {
			return nil
		}
		tableName, ok := source.Source.(*ast.TableName)
		if !ok {
			return nil
		}
		table := db.Tables[tableName.Name.L]
		if table == nil {
			return nil
		}
		alias := source.AsName.L
		if alias == "" {
			alias = tableName.Name.L
		}
		aliases[alias] = table
		return nil
	})
	err := scan(stmt, func(node ast.Node) error {
		switch value := node.(type) {
		case *ast.SelectField:
			if value.WildCard != nil {
				if value.WildCard.Table.L == "" || aliases[value.WildCard.Table.L] != nil {
					return unsupported
				}
			}
		case *ast.WildCardField:
			if value.Table.L == "" {
				return unsupported
			}
			if aliases[value.Table.L] != nil {
				return unsupported
			}
		case *ast.ColumnName:
			if value.Table.L != "" {
				if table := aliases[value.Table.L]; table != nil {
					if column := table.Columns[value.Name.L]; column != nil && (column.Codec != nil || column.Mask != nil) {
						return unsupported
					}
					if table.Physical[value.Name.L] != nil {
						return unsupported
					}
				}
			} else if protected[value.Name.L] {
				return unsupported
			}
		}
		return nil
	})
	return err == nil
}

type planner struct {
	*Plan
	dialect    dialect.Dialect
	table      *config.Table
	database   *config.Database
	sources    map[string]*config.Table
	allowed    map[*ast.ColumnName]bool
	offsets    []int
	changed    bool
	currentPK  string
	currentRow int
}

func Build(db *config.Database, q string) (*Plan, error) { return PlanSQL(db, q, nil) }

// PlanSQL requests physical column order only for positional protected inserts.
// The resulting SQL always contains an explicit list, even if the caller omitted it.
func PlanSQL(db *config.Database, q string, columns func(string) ([]string, error)) (*Plan, error) {
	d, err := dialect.For(db.Source.Type)
	if err != nil {
		return nil, err
	}
	cleanSQL, hint, err := extractSQLHint(q)
	if err != nil {
		return nil, err
	}
	if strings.Contains(cleanSQL, "/*!") || strings.Contains(strings.ToLower(cleanSQL), "/*m!") {
		return nil, unsupported
	}
	if isXAStatement(cleanSQL) {
		if db.Source.Type == "postgres" {
			return nil, errors.New("XA transactions are not supported for PostgreSQL backends")
		}
		return &Plan{
			Original: q, SQL: cleanSQL, Operation: "CONTROL", XA: true,
			SkipEncrypt: hint.SkipEncrypt, SkipMask: hint.SkipMask,
		}, nil
	}
	stmt, err := d.Parse(cleanSQL)
	if err != nil {
		return nil, errors.New("invalid or unsupported SQL")
	}
	p := &planner{
		Plan: &Plan{
			Original: q, SQL: cleanSQL,
			SkipEncrypt: hint.SkipEncrypt, SkipMask: hint.SkipMask,
			Bindings: map[int]Binding{}, PrimaryParams: map[int]int{}, PrimaryLiterals: map[int]string{},
		},
		dialect: d, allowed: map[*ast.ColumnName]bool{}, database: db, sources: map[string]*config.Table{},
	}
	tables := 0
	var tableName string
	schema := func(s *ast.CIStr) error {
		if s.O == "" {
			return nil
		}
		if s.L == "information_schema" {
			p.Info = true
			return nil
		}
		physicalPostgresSchema := db.Source.Type == "postgres" &&
			strings.EqualFold(s.O, db.Source.Schema)
		if s.O != db.Name && !physicalPostgresSchema {
			return errors.New("cross-database statement denied")
		}
		*s = ast.NewCIStr(db.Source.Schema)
		p.changed = true
		return nil
	}
	err = scan(stmt, func(n ast.Node) error {
		switch x := n.(type) {
		case *ast.TableSource:
			if tableNameNode, ok := x.Source.(*ast.TableName); ok {
				if tab := db.Tables[tableNameNode.Name.L]; tab != nil {
					alias := x.AsName.L
					if alias == "" {
						alias = tableNameNode.Name.L
					}
					p.sources[alias] = tab
					p.sources[tableNameNode.Name.L] = tab
				}
			}
		case *ast.TableName:
			tables++
			if err := schema(&x.Schema); err != nil {
				return err
			}
			if tab := db.Tables[x.Name.L]; tab != nil && x.Schema.L != "information_schema" {
				p.table = tab
				p.Table = x.Name.L
				p.PhysicalTable = x.Name.O
				p.TableDef = tab
				tableName = x.Name.O
			}
		case *ast.ColumnName:
			return schema(&x.Schema)
		case *ast.WildCardField:
			return schema(&x.Schema)
		case *driver.ParamMarkerExpr:
			p.offsets = append(p.offsets, x.Offset)
		case *ast.SelectStmt:
			if x.SelectIntoOpt != nil {
				return unsupported
			}
		case *ast.SelectField:
			if fn, ok := x.Expr.(*ast.FuncCallExpr); ok && fn.Schema.O == "" && (fn.FnName.L == "database" || fn.FnName.L == "schema") && len(fn.Args) == 0 {
				if x.AsName.O == "" {
					x.AsName = ast.NewCIStr(strings.ToUpper(fn.FnName.O) + "()")
				}
				x.Expr = ast.NewValueExpr(db.Name, "utf8mb4", "utf8mb4_bin")
				p.changed = true
			}
		case *ast.VariableExpr:
			if db.MariaDB && x.IsSystem {
				switch strings.ToLower(x.Name) {
				case "transaction_isolation":
					x.Name = "tx_isolation"
					p.changed = true
				case "transaction_read_only":
					x.Name = "tx_read_only"
					p.changed = true
				}
			}
		case *ast.FuncCallExpr:
			if x.Schema.O != "" || x.FnName.L == "load_file" {
				return unsupported
			}
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	slices.Sort(p.offsets)
	p.Params = len(p.offsets)
	multipleTables := p.table != nil && tables > 1
	if multipleTables && p.Info {
		return nil, unsupported
	}
	if multipleTables {
		if _, isSelect := stmt.(*ast.SelectStmt); !isSelect {
			return nil, unsupported
		}
	}
	if p.Info {
		switch stmt.(type) {
		case *ast.SelectStmt, *ast.ShowStmt:
		default:
			return nil, unsupported
		}
		p.rewriteInfoSchema(stmt, db)
	}
	switch s := stmt.(type) {
	case *ast.UseStmt:
		p.Use = s.DBName
	case *ast.SetStmt:
		for _, v := range s.Variables {
			if !v.IsSystem {
				continue
			}
			if v.IsGlobal || v.IsInstance {
				return nil, unsupported
			}
			switch strings.ToLower(v.Name) {
			case "autocommit", "time_zone", "transaction_isolation", "tx_isolation", "transaction_read_only", "tx_read_only", "sql_select_limit", "net_write_timeout", "sql_mode":
			case "setnames", "setcharset", "character_set_results":
				if v.Value != nil {
					val, ok := v.Value.(ast.ValueExpr)
					if !ok {
						return nil, unsupported
					}
					switch strings.ToLower(fmt.Sprint(val.GetValue())) {
					case "utf8", "utf8mb4", "utf8mb3", "<nil>":
					default:
						return nil, unsupported
					}
				}
			default:
				return nil, unsupported
			}
		}
	case *ast.BeginStmt, *ast.CommitStmt, *ast.RollbackStmt, *ast.SavepointStmt, *ast.ReleaseSavepointStmt:
	case *ast.ShowStmt:
		if s.DBName != "" {
			if strings.EqualFold(s.DBName, "information_schema") {
				p.Info = true
			} else if s.DBName != db.Name {
				return nil, unsupported
			} else {
				s.DBName = db.Source.Schema
				p.changed = true
			}
		}
		switch s.Tp {
		case ast.ShowDatabases:
			p.ShowDB = true
			if s.Pattern != nil || s.Where != nil {
				return nil, unsupported
			}
		case ast.ShowCreateTable:
			p.ShowCreate = true
		case ast.ShowColumns:
			p.ShowColumns = true
		case ast.ShowTables, ast.ShowTableStatus:
			if s.Where != nil {
				return nil, unsupported
			}
			p.ShowTables = true
			p.ShowFull = s.Full || s.Tp == ast.ShowTableStatus
			if s.Pattern != nil {
				if value, ok := s.Pattern.Pattern.(ast.ValueExpr); ok {
					p.ShowPattern, _ = value.GetValue().(string)
				}
			}
		case ast.ShowWarnings, ast.ShowErrors, ast.ShowVariables, ast.ShowStatus, ast.ShowCharset, ast.ShowCollation, ast.ShowEngines, ast.ShowIndex:
		default:
			return nil, unsupported
		}
	case *ast.CallStmt:
		p.MultiResult = true
	case *ast.InsertStmt, *ast.UpdateStmt, *ast.DeleteStmt, *ast.SelectStmt:
		if db.Source.Type == "postgres" {
			if insert, ok := stmt.(*ast.InsertStmt); ok && (insert.IsReplace || insert.IgnoreErr || len(insert.OnDuplicate) != 0) {
				return nil, errors.New("REPLACE, INSERT IGNORE and ON DUPLICATE KEY are not supported for PostgreSQL backends")
			}
		}
		if _, selectStmt := stmt.(*ast.SelectStmt); selectStmt {
			p.Operation = "DECRYPT"
		} else {
			p.Operation = "ENCRYPT"
		}
		if !p.SkipEncrypt {
			if p.table != nil && multipleTables {
				err = p.dmlSelect(stmt)
			} else if p.table != nil {
				if ins, ok := stmt.(*ast.InsertStmt); ok && ins.Select == nil && len(ins.Columns) == 0 && columns != nil {
					names, err := columns(tableName)
					if err != nil {
						return nil, err
					}
					for _, name := range names {
						key := strings.ToLower(name)
						if c := p.table.Physical[key]; c != nil {
							name = c.Name
						} else if p.table.Columns[key] != nil {
							return nil, unsupported
						}
						ins.Columns = append(ins.Columns, &ast.ColumnName{Name: ast.NewCIStr(name)})
					}
					p.changed = true
				}
				err = p.dml(stmt)
			}
		}
	case *ast.CreateTableStmt, *ast.AlterTableStmt, *ast.RenameTableStmt, *ast.DropTableStmt, *ast.TruncateTableStmt, *ast.CreateIndexStmt, *ast.DropIndexStmt:
		p.DDL = true
		if p.table != nil && !p.SkipEncrypt {
			err = p.ddl(stmt)
		}
	default:
		return nil, unsupported
	}
	if err != nil {
		return nil, err
	}
	if p.changed || db.Source.Type == "postgres" {
		p.SQL, err = d.Restore(stmt)
	}
	if err == nil && db.Source.Type == "postgres" {
		p.SQL, err = dialect.TranslatePostgres(p.SQL)
	}
	return p.Plan, err
}

// isXAStatement admits MySQL/MariaDB XA transaction control without passing
// it through the TiDB parser, which does not model XA syntax. The statement is
// forwarded to the single backend connection after a strict verb check.
func isXAStatement(sqlText string) bool {
	trimmed := strings.TrimSpace(sqlText)
	if !strings.EqualFold(firstSQLWord(trimmed), "XA") || !singleSQLStatement(trimmed) {
		return false
	}
	rest := strings.TrimSpace(trimmed[len("xa"):])
	verb := firstSQLWord(rest)
	switch strings.ToUpper(verb) {
	case "START", "BEGIN", "END", "PREPARE", "COMMIT", "ROLLBACK", "RECOVER":
		return true
	default:
		return false
	}
}

func firstSQLWord(value string) string {
	value = strings.TrimLeft(value, " \t\r\n\f\v")
	end := 0
	for end < len(value) {
		ch := value[end]
		if ch >= 'a' && ch <= 'z' || ch >= 'A' && ch <= 'Z' || ch == '_' {
			end++
			continue
		}
		break
	}
	return value[:end]
}

func singleSQLStatement(value string) bool {
	value = strings.TrimSpace(value)
	value = strings.TrimSpace(strings.TrimSuffix(value, ";"))
	var quote byte
	for index := 0; index < len(value); index++ {
		ch := value[index]
		if quote != 0 {
			if ch == '\\' {
				index++
				continue
			}
			if ch == quote {
				if index+1 < len(value) && value[index+1] == quote {
					index++
					continue
				}
				quote = 0
			}
			continue
		}
		if ch == '\'' || ch == '"' || ch == '`' {
			quote = ch
			continue
		}
		if ch == ';' {
			return false
		}
	}
	return true
}

// Navicat and other clients discover databases through information_schema.
// The backend only knows the physical schema, so translate schema predicates
// without exposing other physical schema names or encrypted column names.
func (p *planner) rewriteInfoSchema(stmt ast.StmtNode, db *config.Database) {
	isColumn := func(expr ast.ExprNode, expected string) bool {
		col, ok := expr.(*ast.ColumnNameExpr)
		return ok && col.Name.Name.L == expected
	}
	isSchemaColumn := func(expr ast.ExprNode) bool {
		col, ok := expr.(*ast.ColumnNameExpr)
		return ok && (col.Name.Name.L == "schema_name" || strings.HasSuffix(col.Name.Name.L, "_schema"))
	}
	rewrite := func(expr ast.ExprNode) ast.ExprNode {
		switch value := expr.(type) {
		case *driver.ParamMarkerExpr:
			if index, found := slices.BinarySearch(p.offsets, value.Offset); found {
				p.Bindings[index] = Binding{Literal: db.Source.Schema}
			}
		case ast.ValueExpr:
			if name, ok := value.GetValue().(string); ok && name == db.Name {
				value.SetValue(db.Source.Schema)
				p.changed = true
			}
		case *ast.FuncCallExpr:
			if value.Schema.O == "" && len(value.Args) == 0 && (value.FnName.L == "database" || value.FnName.L == "schema") {
				p.changed = true
				return ast.NewValueExpr(db.Source.Schema, "utf8mb4", "utf8mb4_bin")
			}
		}
		return expr
	}
	tables := map[string]bool{}
	_ = scan(stmt, func(node ast.Node) error {
		collect := func(expr ast.ExprNode) {
			if value, ok := expr.(ast.ValueExpr); ok {
				if name, ok := value.GetValue().(string); ok {
					tables[strings.ToLower(name)] = true
				}
			}
		}
		switch value := node.(type) {
		case *ast.BinaryOperationExpr:
			if isColumn(value.L, "table_name") {
				collect(value.R)
			} else if isColumn(value.R, "table_name") {
				collect(value.L)
			}
		case *ast.PatternInExpr:
			if isColumn(value.Expr, "table_name") {
				for _, expr := range value.List {
					collect(expr)
				}
			}
		}
		return nil
	})
	rewriteColumn := func(expr ast.ExprNode) ast.ExprNode {
		value, ok := expr.(ast.ValueExpr)
		if !ok {
			return expr
		}
		name, ok := value.GetValue().(string)
		if !ok {
			return expr
		}
		physical := ""
		mapColumn := func(table *config.Table) bool {
			if table == nil {
				return true
			}
			col := table.Columns[strings.ToLower(name)]
			if col == nil || col.Codec == nil || col.Physical == col.Name {
				return true
			}
			if physical != "" && !strings.EqualFold(physical, col.Physical) {
				return false
			}
			physical = col.Physical
			return true
		}
		if len(tables) != 0 {
			for table := range tables {
				if !mapColumn(db.Tables[table]) {
					return expr
				}
			}
		} else {
			for _, table := range db.Tables {
				if !mapColumn(table) {
					return expr
				}
			}
		}
		if physical != "" && physical != name {
			value.SetValue(physical)
			p.changed = true
		}
		return expr
	}
	_ = scan(stmt, func(node ast.Node) error {
		switch value := node.(type) {
		case *ast.BinaryOperationExpr:
			if isSchemaColumn(value.L) {
				value.R = rewrite(value.R)
			} else if isSchemaColumn(value.R) {
				value.L = rewrite(value.L)
			} else if isColumn(value.L, "column_name") {
				value.R = rewriteColumn(value.R)
			} else if isColumn(value.R, "column_name") {
				value.L = rewriteColumn(value.L)
			}
		case *ast.PatternInExpr:
			if isSchemaColumn(value.Expr) {
				for i := range value.List {
					value.List[i] = rewrite(value.List[i])
				}
			} else if isColumn(value.Expr, "column_name") {
				for i := range value.List {
					value.List[i] = rewriteColumn(value.List[i])
				}
			}
		}
		return nil
	})
}

func (p *planner) column(n *ast.ColumnName) *config.Column {
	if n == nil {
		return nil
	}
	return p.table.Columns[n.Name.L]
}
func (p *planner) allow(n *ast.ColumnName) {
	p.allowed[n] = true
}
func (p *planner) value(c *config.Column, v ast.ExprNode, like, record bool) error {
	if c == nil || c.Codec == nil {
		return nil
	}
	if like && !c.Like {
		return unsupported
	}
	b := Binding{Column: c, Like: like, Row: p.currentRow}
	switch x := v.(type) {
	case *driver.ParamMarkerExpr:
		idx, ok := slices.BinarySearch(p.offsets, x.Offset)
		if !ok {
			return unsupported
		}
		p.Bindings[idx] = b
	case ast.ValueExpr:
		if x.GetValue() == nil {
			return nil
		}
		var raw string
		switch a := x.GetValue().(type) {
		case string:
			raw = a
		case int64, uint64:
			raw = fmt.Sprint(a)
		default:
			return unsupported
		}
		s, err := b.Apply(raw)
		if err != nil {
			return err
		}
		if record && !like {
			p.Pairs = append(p.Pairs, ValuePair{Column: c, Plain: raw, Cipher: s, PrimaryKey: p.currentPK, Row: p.currentRow})
		}
		x.SetValue(s)
		p.changed = true
	default:
		return unsupported
	}
	return nil
}

func (p *planner) assign(list []*ast.Assignment) error {
	for _, a := range list {
		p.allow(a.Column)
		if value, ok := a.Expr.(*ast.ValuesExpr); ok && value.Column.Name.Name.L == a.Column.Name.L {
			p.allow(value.Column.Name)
			continue
		}
		if err := p.value(p.column(a.Column), a.Expr, false, true); err != nil {
			return err
		}
	}
	return nil
}

func (p *planner) primaryPosition(name ast.CIStr) int {
	if p.table == nil {
		return -1
	}
	logical := p.table.Columns[strings.ToLower(name.L)]
	target := name.L
	if logical != nil {
		target = strings.ToLower(logical.Name)
	}
	for index, primary := range p.table.Primary {
		if strings.EqualFold(primary, target) || strings.EqualFold(primary, name.L) {
			return index
		}
	}
	return -1
}

func (p *planner) bindPrimaryExpression(position int, expression ast.ExprNode) bool {
	if position < 0 {
		return false
	}
	switch value := expression.(type) {
	case *driver.ParamMarkerExpr:
		if index, found := slices.BinarySearch(p.offsets, value.Offset); found {
			p.PrimaryParams[index] = position
		}
		return false
	case ast.ValueExpr:
		switch raw := value.GetValue().(type) {
		case string:
			p.PrimaryLiterals[position] = raw
			return true
		case int64:
			p.PrimaryLiterals[position] = fmt.Sprint(raw)
			return true
		case uint64:
			p.PrimaryLiterals[position] = fmt.Sprint(raw)
			return true
		}
	}
	return false
}

func (p *planner) preparePrimaryFromInsert(columns []*ast.ColumnName, values []ast.ExprNode) {
	if p.table == nil {
		return
	}
	p.PrimaryLiterals = map[int]string{}
	for index, column := range columns {
		position := p.primaryPosition(column.Name)
		p.bindPrimaryExpression(position, values[index])
	}
	if len(p.table.Primary) == 0 {
		return
	}
	parts := make([]string, len(p.table.Primary))
	for index := range parts {
		value, exists := p.PrimaryLiterals[index]
		if !exists {
			return
		}
		parts[index] = value
	}
	p.currentPK = EncodePrimaryParts(parts)
}

func (p *planner) preparePrimaryFromWhere(where ast.ExprNode) {
	if where == nil || p.table == nil || len(p.table.Primary) == 0 {
		return
	}
	var bind func(ast.ExprNode)
	bind = func(node ast.ExprNode) {
		switch expression := node.(type) {
		case *ast.ParenthesesExpr:
			bind(expression.Expr)
		case *ast.BinaryOperationExpr:
			switch expression.Op {
			case opcode.LogicAnd:
				bind(expression.L)
				bind(expression.R)
			case opcode.EQ:
				col, ok := expression.L.(*ast.ColumnNameExpr)
				value := expression.R
				if !ok {
					col, ok = expression.R.(*ast.ColumnNameExpr)
					value = expression.L
				}
				if ok {
					p.bindPrimaryExpression(p.primaryPosition(col.Name.Name), value)
				}
			}
		}
	}
	bind(where)
	parts := make([]string, len(p.table.Primary))
	for index := range parts {
		value, exists := p.PrimaryLiterals[index]
		if !exists {
			return
		}
		parts[index] = value
	}
	p.currentPK = EncodePrimaryParts(parts)
}

// EncodePrimaryParts produces a stable representation for audit grouping.
func EncodePrimaryParts(parts []string) string {
	encoded, _ := json.Marshal(parts)
	return string(encoded)
}

func (p *planner) resolveColumn(name *ast.ColumnName) (*config.Column, error) {
	if name == nil {
		return nil, nil
	}
	if name.Table.L != "" {
		table := p.sources[name.Table.L]
		if table == nil {
			return nil, nil
		}
		if column := table.Columns[name.Name.L]; column != nil && (column.Codec != nil || column.Mask != nil) {
			return column, nil
		}
		if table.Physical[name.Name.L] != nil || strings.HasSuffix(name.Name.O, "@@@") {
			return nil, unsupported
		}
		return nil, nil
	}
	var resolved *config.Column
	for _, table := range p.sources {
		if column := table.Columns[name.Name.L]; column != nil && (column.Codec != nil || column.Mask != nil) {
			if resolved != nil && resolved != column {
				return nil, unsupported
			}
			resolved = column
		}
	}
	if resolved == nil {
		for _, table := range p.sources {
			if table.Physical[name.Name.L] != nil || strings.HasSuffix(name.Name.O, "@@@") {
				return nil, unsupported
			}
		}
	}
	return resolved, nil
}

func (p *planner) multiColumn(expression ast.ExprNode) (*ast.ColumnNameExpr, *config.Column, error) {
	columnExpr, ok := expression.(*ast.ColumnNameExpr)
	if !ok {
		return nil, nil, nil
	}
	column, err := p.resolveColumn(columnExpr.Name)
	return columnExpr, column, err
}

// dmlSelect handles protected columns in joins and subqueries. Cipher columns
// can be joined only when their deterministic formats and key material match.
func (p *planner) dmlSelect(stmt ast.StmtNode) error {
	allow := func(expression ast.ExprNode) (*ast.ColumnNameExpr, *config.Column, error) {
		columnExpr, column, err := p.multiColumn(expression)
		if err != nil {
			return nil, nil, err
		}
		if columnExpr != nil && column != nil {
			p.allow(columnExpr.Name)
		}
		return columnExpr, column, nil
	}
	compareColumns := func(left, right ast.ExprNode) (bool, error) {
		leftExpr, leftColumn, err := allow(left)
		if err != nil {
			return false, err
		}
		rightExpr, rightColumn, err := allow(right)
		if err != nil {
			return false, err
		}
		if leftColumn == nil && rightColumn == nil {
			return leftExpr != nil && rightExpr != nil, nil
		}
		if leftExpr == nil || rightExpr == nil {
			return false, nil
		}
		if leftColumn != nil && rightColumn != nil {
			if leftColumn.Codec != nil || rightColumn.Codec != nil {
				if !leftColumn.Codec.Compatible(rightColumn.Codec) {
					return false, unsupported
				}
			}
			return true, nil
		}
		protected := leftColumn
		if protected == nil {
			protected = rightColumn
		}
		if protected.Codec != nil {
			return false, unsupported
		}
		return true, nil
	}
	err := scan(stmt, func(node ast.Node) error {
		switch value := node.(type) {
		case *ast.SelectField:
			if value.Expr != nil {
				_, _, err := allow(value.Expr)
				return err
			}
		case *ast.IsNullExpr:
			_, _, err := allow(value.Expr)
			return err
		case *ast.BinaryOperationExpr:
			if value.Op != opcode.EQ && value.Op != opcode.NE && value.Op != opcode.NullEQ {
				return nil
			}
			compared, err := compareColumns(value.L, value.R)
			if err != nil || compared {
				return err
			}
			// Exactly one side is a protected column and the other must be a
			// literal or parameter that can be encrypted with its codec.
			if _, column, _ := p.multiColumn(value.L); column != nil {
				p.allow(value.L.(*ast.ColumnNameExpr).Name)
				return p.value(column, value.R, false, false)
			}
			if _, column, _ := p.multiColumn(value.R); column != nil {
				p.allow(value.R.(*ast.ColumnNameExpr).Name)
				return p.value(column, value.L, false, false)
			}
		case *ast.PatternInExpr:
			if columnExpr, column, err := allow(value.Expr); err != nil || column == nil || value.Sel != nil {
				return err
			} else if column != nil {
				for _, item := range value.List {
					if _, otherColumn, _ := p.multiColumn(item); otherColumn != nil {
						if column.Codec != nil || otherColumn.Codec != nil {
							return unsupported
						}
						continue
					}
					if err := p.value(column, item, false, false); err != nil {
						return err
					}
				}
				_ = columnExpr
			}
		case *ast.PatternLikeOrIlikeExpr:
			_, column, err := allow(value.Expr)
			if err != nil {
				return err
			}
			if column != nil {
				if value.EscapeExplicit {
					return unsupported
				}
				return p.value(column, value.Pattern, true, false)
			}
		case *ast.ColumnName:
			column, err := p.resolveColumn(value)
			if err != nil {
				return err
			}
			if column != nil {
				if !p.allowed[value] {
					return unsupported
				}
				if column.Physical != column.Name {
					value.Name = ast.NewCIStr(column.Physical)
					p.changed = true
				}
			}
		}
		return nil
	})
	p.currentPK = ""
	return err
}

func (p *planner) dml(stmt ast.StmtNode) error {
	switch s := stmt.(type) {
	case *ast.InsertStmt:
		p.Insert = true
		if s.Select != nil || len(s.Columns) == 0 {
			return unsupported
		}
		for _, c := range s.Columns {
			p.allow(c)
		}
		for rowIndex, row := range s.Lists {
			if len(row) != len(s.Columns) {
				return unsupported
			}
			p.currentRow = rowIndex
			p.preparePrimaryFromInsert(s.Columns, row)
			for i, v := range row {
				if err := p.value(p.column(s.Columns[i]), v, false, true); err != nil {
					return err
				}
			}
		}
		if err := p.assign(s.OnDuplicate); err != nil {
			return err
		}
		p.currentPK = ""
		p.currentRow = 0
	case *ast.UpdateStmt:
		p.preparePrimaryFromWhere(s.Where)
		if err := p.assign(s.List); err != nil {
			return err
		}
	}
	// Only allow protected references at sites with defined semantics. A
	// function, range, or nested expression cannot silently run on ciphertext.
	err := scan(stmt, func(n ast.Node) error {
		switch x := n.(type) {
		case *ast.SelectField:
			if v, ok := x.Expr.(*ast.ColumnNameExpr); ok {
				p.allow(v.Name)
			}
		case *ast.IsNullExpr:
			if v, ok := x.Expr.(*ast.ColumnNameExpr); ok {
				p.allow(v.Name)
			}
		case *ast.BinaryOperationExpr:
			if x.Op != opcode.EQ && x.Op != opcode.NE && x.Op != opcode.NullEQ {
				break
			}
			col, ok := x.L.(*ast.ColumnNameExpr)
			v := x.R
			if !ok {
				col, ok = x.R.(*ast.ColumnNameExpr)
				v = x.L
			}
			if ok {
				p.allow(col.Name)
				return p.value(p.column(col.Name), v, false, false)
			}
		case *ast.PatternInExpr:
			if col, ok := x.Expr.(*ast.ColumnNameExpr); ok && x.Sel == nil {
				p.allow(col.Name)
				for _, v := range x.List {
					if err := p.value(p.column(col.Name), v, false, false); err != nil {
						return err
					}
				}
			}
		case *ast.PatternLikeOrIlikeExpr:
			if col, ok := x.Expr.(*ast.ColumnNameExpr); ok && !x.EscapeExplicit {
				p.allow(col.Name)
				return p.value(p.column(col.Name), x.Pattern, true, false)
			}
		case *ast.ColumnName:
			if c := p.column(x); c != nil {
				if !p.allowed[x] {
					return unsupported
				}
				if c.Physical != c.Name {
					x.Name = ast.NewCIStr(c.Physical)
					p.changed = true
				}
			} else if p.table.Physical[x.Name.L] != nil || strings.HasSuffix(x.Name.O, "@@@") {
				return unsupported
			}
		}
		return nil
	})
	p.currentPK = ""
	return err
}

func (p *planner) ddl(stmt ast.StmtNode) error {
	isVirtual := func(name *ast.ColumnName) bool {
		if name == nil {
			return false
		}
		for _, col := range p.table.Columns {
			if col.Like && strings.EqualFold(name.Name.O, col.Name+"@@@") {
				return true
			}
		}
		return false
	}
	def := func(cols []*ast.ColumnDef) ([]*ast.ColumnDef, error) {
		kept := cols[:0]
		for _, col := range cols {
			if isVirtual(col.Name) {
				p.changed = true
				continue
			}
			c := p.column(col.Name)
			if c == nil || c.Codec == nil {
				kept = append(kept, col)
				continue
			}
			col.Tp = p.dialect.CipherType()
			p.changed = true
			for _, opt := range col.Options {
				switch opt.Tp {
				case ast.ColumnOptionDefaultValue:
					if err := p.value(c, opt.Expr, false, false); err != nil {
						return nil, err
					}
				case ast.ColumnOptionNotNull, ast.ColumnOptionNull, ast.ColumnOptionComment, ast.ColumnOptionCollate:
				default:
					return nil, unsupported
				}
			}
			kept = append(kept, col)
		}
		return kept, nil
	}
	switch s := stmt.(type) {
	case *ast.RenameTableStmt:
		return unsupported
	case *ast.CreateTableStmt:
		if s.Select != nil || s.ReferTable != nil {
			return unsupported
		}
		var err error
		if s.Cols, err = def(s.Cols); err != nil {
			return err
		}
	case *ast.AlterTableStmt:
		kept := s.Specs[:0]
		for _, spec := range s.Specs {
			if isVirtual(spec.OldColumnName) {
				p.changed = true
				continue
			}
			if isVirtual(spec.NewColumnName) {
				return unsupported
			}
			if spec.Tp == ast.AlterTableModifyColumn && len(spec.NewColumns) == 1 {
				currentName := spec.OldColumnName
				if currentName == nil {
					currentName = spec.NewColumns[0].Name
				}
				if protected := p.column(currentName); protected != nil &&
					strings.EqualFold(spec.NewColumns[0].Name.Name.L, protected.Name) {
					hasComment := false
					for _, option := range spec.NewColumns[0].Options {
						if option.Tp == ast.ColumnOptionComment {
							hasComment = true
						}
					}
					if hasComment {
						// GORM AutoMigrate emits MODIFY ... COMMENT on every
						// startup. Keep the configured encrypted physical
						// storage intact instead of shrinking or renaming it.
						p.changed = true
						continue
					}
				}
			}
			if spec.Tp == ast.AlterTableRenameTable || p.column(spec.OldColumnName) != nil || p.column(spec.NewColumnName) != nil {
				return unsupported
			}
			if spec.Tp == ast.AlterTableAddColumns {
				var err error
				if spec.NewColumns, err = def(spec.NewColumns); err != nil {
					return err
				}
				if len(spec.NewColumns) == 0 {
					continue
				}
			} else {
				for _, c := range spec.NewColumns {
					if p.column(c.Name) != nil {
						return unsupported
					}
				}
			}
			kept = append(kept, spec)
		}
		s.Specs = kept
		if len(s.Specs) == 0 {
			p.Noop = true
		}
	}
	return scan(stmt, func(n ast.Node) error {
		if x, ok := n.(*ast.ColumnName); ok {
			if c := p.column(x); c != nil {
				x.Name = ast.NewCIStr(c.Physical)
				p.changed = true
			} else if p.table.Physical[x.Name.L] != nil || strings.HasSuffix(x.Name.O, "@@@") {
				return unsupported
			}
		}
		return nil
	})
}
