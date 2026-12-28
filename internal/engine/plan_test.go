package engine

import (
	"github.com/go-hobby/jm/internal/config"
	"github.com/go-hobby/jm/internal/crypto"
	"strings"
	"testing"
)

func TestMatrix(t *testing.T) {
	s, e := config.Load("../../example")
	if e != nil {
		t.Fatal(e)
	}
	db := s.DB["demo"]
	for _, tc := range []struct {
		sql, contains string
		bindings      int
	}{
		{"insert into jm_people(id,phone,note) values(?, ?, '秘密'),(4,'138',NULL)", "phone_cipher", 1},
		{"select * from jm_people where id=? and phone like ?", "phone_cipher", 1},
		{"update jm_people set note=? where phone in (?,?)", "phone_cipher", 3},
		{"delete from jm_people where phone='138'", "phone_cipher", 0},
		{"create table jm_people(id int, phone varchar(20))", "VARCHAR(4000)", 0},
		{"alter table jm_people add column phone varchar(50)", "phone_cipher", 0},
		{"rename table a to b", "rename table", 0},
		{"select * from information_schema.columns", "information_schema", 0},
		{"select * from demo.jm_people", "physical", 0},
		{"show create table jm_people", "show create", 0},
		{"select length(phone) from jm_people", "", -1},
		{"select * from jm_people where phone like '%138'", "", -1},
		{"select * from jm_people where phone between 1 and 3", "", -1},
		{"select phone_cipher from jm_people", "", -1},
		{"insert into jm_people values (1,2)", "", -1},
		{"alter table jm_people drop column phone", "", -1},
		{"alter table jm_people modify phone varchar(4)", "", -1},
		{"alter table jm_people change phone a text", "", -1},
		{"rename table jm_people to x", "", -1},
		{"select * from other.users", "", -1},
		{"select 1;select 2", "", -1},
	} {
		t.Run(tc.sql, func(t *testing.T) {
			p, e := Build(db, tc.sql)
			if tc.bindings < 0 {
				if e == nil {
					t.Errorf("unexpected success %v", p)
				}
				return
			}
			if e != nil {
				t.Fatal(e)
			}
			if len(p.Bindings) != tc.bindings || !strings.Contains(p.SQL, tc.contains) || strings.Contains(p.SQL, "秘密") || strings.Contains(p.SQL, "@@@") {
				t.Errorf("%+v", p)
			}
		})
	}
}

func TestXAPassThroughStatements(t *testing.T) {
	snapshot, err := config.Load("../../example")
	if err != nil {
		t.Fatal(err)
	}
	db := snapshot.DB["demo"]
	for _, sqlText := range []string{
		"XA START 'xid-1'",
		"xa begin 'xid-2'",
		"XA END 'xid-1'",
		"XA PREPARE 'xid-1'",
		"XA COMMIT 'xid-1'",
		"XA ROLLBACK 'xid-1'",
		"XA COMMIT 'xid-1' ONE PHASE",
		"XA RECOVER",
		"XA RECOVER CONVERT XID",
	} {
		plan, err := Build(db, sqlText)
		if err != nil {
			t.Fatalf("%q: %v", sqlText, err)
		}
		if !plan.XA || plan.Operation != "CONTROL" || plan.SQL != sqlText {
			t.Fatalf("%q plan = %+v", sqlText, plan)
		}
	}
	for _, sqlText := range []string{
		"XA FOO 'xid-1'",
		"XA START 'xid-1'; DROP TABLE users",
	} {
		if _, err := Build(db, sqlText); err == nil {
			t.Fatalf("%q unexpectedly accepted", sqlText)
		}
	}
}

func TestPostgresPlanning(t *testing.T) {
	snapshot, err := config.Load("../../example")
	if err != nil {
		t.Fatal(err)
	}
	db := snapshot.DB["demo"]
	db.Source.Type = "postgres"
	db.Source.Schema = "public"

	plan, err := Build(db, "INSERT INTO jm_people(id,phone,note) VALUES(1,'13800138000','秘密')")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(plan.SQL, `"phone_cipher"`) ||
		!strings.Contains(plan.SQL, `"jm_people"`) ||
		strings.Contains(plan.SQL, "13800138000") || strings.Contains(plan.SQL, "秘密") {
		t.Fatalf("PostgreSQL encrypted INSERT = %s", plan.SQL)
	}

	plan, err = Build(db, "SELECT phone FROM jm_people WHERE id=? AND phone=? LIMIT ?,?")
	if err != nil {
		t.Fatal(err)
	}
	if plan.Params != 4 || len(plan.Bindings) != 1 ||
		!strings.Contains(plan.SQL, `"phone_cipher"=$2`) ||
		!strings.Contains(plan.SQL, "LIMIT $4 OFFSET $3") {
		t.Fatalf("PostgreSQL parameter plan = %+v", plan)
	}
	if _, ok := plan.Bindings[1]; !ok {
		t.Fatalf("phone parameter was not bound: %+v", plan.Bindings)
	}
	plan, err = Build(db, "SELECT * FROM `public`.`jm_people` LIMIT 0")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(plan.SQL, `"public"."jm_people"`) {
		t.Fatalf("PostgreSQL schema-qualified plan = %s", plan.SQL)
	}
	join, err := Build(db, "SELECT p.phone,d.name FROM jm_people p JOIN jm_departments d ON d.id=p.id WHERE p.phone='13800138000'")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(join.SQL, `"p"."phone_cipher"`) || strings.Contains(join.SQL, "13800138000") {
		t.Fatalf("PostgreSQL join plan = %s", join.SQL)
	}

	show, err := Build(db, "SHOW FULL TABLES LIKE 'jm_%'")
	if err != nil || !show.ShowTables || !show.ShowFull || show.ShowPattern != "jm_%" {
		t.Fatalf("PostgreSQL SHOW TABLES plan = %+v, %v", show, err)
	}
	for _, query := range []string{
		"XA START 'xid'",
		"REPLACE INTO jm_people(id,phone) VALUES(1,'138')",
		"INSERT INTO jm_people(id,phone) VALUES(1,'138') ON DUPLICATE KEY UPDATE phone='139'",
	} {
		if _, err := Build(db, query); err == nil {
			t.Fatalf("unsupported PostgreSQL statement accepted: %s", query)
		}
	}
}

func TestUserVariableSetPassesThrough(t *testing.T) {
	snapshot, err := config.Load("../../example")
	if err != nil {
		t.Fatal(err)
	}
	for _, sqlText := range []string{
		"SET @jm_compat_value = 7",
		"SET @a = 1, @b = 'two'",
	} {
		plan, err := Build(snapshot.DB["demo"], sqlText)
		if err != nil {
			t.Fatalf("%q: %v", sqlText, err)
		}
		if !strings.Contains(plan.SQL, "@") {
			t.Fatalf("%q was rewritten unexpectedly: %q", sqlText, plan.SQL)
		}
	}
}

func TestSQLHintControlsStatementTransforms(t *testing.T) {
	snapshot, err := config.Load("../../example")
	if err != nil {
		t.Fatal(err)
	}
	db := snapshot.DB["demo"]

	plan, err := Build(db, "/* SHARDINGSPHERE_HINT: ENCRYPT=false, MASK=false */ SELECT phone, email FROM jm_people WHERE phone='13800138000'")
	if err != nil {
		t.Fatal(err)
	}
	if !plan.SkipEncrypt || !plan.SkipMask || len(plan.Bindings) != 0 {
		t.Fatalf("encrypt=false plan = %+v", plan)
	}
	if strings.Contains(plan.SQL, "SHARDINGSPHERE_HINT") ||
		strings.Contains(plan.SQL, "phone_cipher") ||
		!strings.Contains(plan.SQL, "'13800138000'") {
		t.Fatalf("encrypt=false SQL was rewritten or kept hint: %s", plan.SQL)
	}

	plan, err = Build(db, "/* ShardingSphere hint: mask=false, encrypt=true */ SELECT phone FROM jm_people WHERE phone='13800138000'")
	if err != nil {
		t.Fatal(err)
	}
	if plan.SkipEncrypt || !plan.SkipMask ||
		!strings.Contains(plan.SQL, "phone_cipher") || strings.Contains(plan.SQL, "13800138000") ||
		strings.Contains(plan.SQL, "ShardingSphere hint") {
		t.Fatalf("mask=false plan = %+v", plan)
	}

	plan, err = Build(db, "SELECT '/* SHARDINGSPHERE_HINT: ENCRYPT=false */' AS note FROM jm_people")
	if err != nil {
		t.Fatal(err)
	}
	if plan.SkipEncrypt || plan.SkipMask || !strings.Contains(plan.SQL, "SHARDINGSPHERE_HINT") {
		t.Fatalf("hint inside a string literal was removed: %+v", plan)
	}

	if _, err := Build(db, "/* SHARDINGSPHERE_HINT: ENCRYPT=maybe */ SELECT 1"); err == nil {
		t.Fatal("invalid boolean hint was accepted")
	}
}

func TestInsertEncryptedAndMaskedColumns(t *testing.T) {
	snapshot, err := config.Load("../../example")
	if err != nil {
		t.Fatal(err)
	}
	plan, err := Build(snapshot.DB["demo"],
		"INSERT INTO jm_people(id,phone,note,email) VALUES(1,'13800138000','张三','alice@example.org')")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(plan.SQL, "phone_cipher") || strings.Contains(plan.SQL, "13800138000") {
		t.Fatalf("encrypted insert was not rewritten: %s", plan.SQL)
	}
}

func TestSessionSQLModeCompatibility(t *testing.T) {
	snapshot, err := config.Load("../../example")
	if err != nil {
		t.Fatal(err)
	}
	db := snapshot.DB["demo"]
	for _, query := range []string{
		"SET SESSION sql_mode='STRICT_TRANS_TABLES,NO_ENGINE_SUBSTITUTION'",
		"SET sql_mode='STRICT_TRANS_TABLES'",
	} {
		if _, err := Build(db, query); err != nil {
			t.Fatalf("session sql_mode rejected %q: %v", query, err)
		}
	}
	if _, err := Build(db, "SET GLOBAL sql_mode='STRICT_TRANS_TABLES'"); err == nil {
		t.Fatal("global sql_mode modification was allowed")
	}
}

func TestParameterizedInformationSchemaMapping(t *testing.T) {
	snapshot, err := config.Load("../../example")
	if err != nil {
		t.Fatal(err)
	}
	plan, err := Build(snapshot.DB["demo"], "SELECT COUNT(*) FROM information_schema.TABLES WHERE TABLE_SCHEMA=? AND TABLE_NAME=?")
	if err != nil {
		t.Fatal(err)
	}
	binding, ok := plan.Bindings[0]
	if !ok {
		t.Fatalf("logical schema parameter was not bound: %+v", plan)
	}
	rewritten, err := binding.Apply("demo")
	if err != nil || rewritten != "physical" {
		t.Fatalf("schema parameter rewrite: %q, %v", rewritten, err)
	}
	if _, ok := plan.Bindings[1]; ok {
		t.Fatal("table name parameter must remain unchanged")
	}
}

func TestInformationSchema(t *testing.T) {
	s, err := config.Load("../../example")
	if err != nil {
		t.Fatal(err)
	}
	db := s.DB["demo"]
	for _, test := range []struct {
		sql, want string
	}{
		{"SELECT SCHEMA_NAME FROM information_schema.SCHEMATA WHERE SCHEMA_NAME='demo'", "'physical'"},
		{"SELECT TABLE_NAME FROM information_schema.TABLES WHERE TABLE_SCHEMA=DATABASE()", "'physical'"},
		{"SELECT COLUMN_NAME FROM information_schema.COLUMNS WHERE TABLE_SCHEMA IN ('demo','information_schema')", "'physical'"},
		{"SELECT TABLE_NAME FROM information_schema.TABLES WHERE TABLE_SCHEMA='demo'", "'physical'"},
		{"SELECT COLUMN_NAME FROM information_schema.COLUMNS WHERE TABLE_SCHEMA='demo' AND TABLE_NAME='jm_people' AND COLUMN_NAME='phone'", "'phone_cipher'"},
	} {
		plan, err := Build(db, test.sql)
		if err != nil || !plan.Info || !strings.Contains(plan.SQL, test.want) {
			t.Errorf("%s: %+v, %v", test.sql, plan, err)
		}
	}
	show, err := Build(db, "SHOW FULL TABLES FROM information_schema")
	if err != nil || !show.Info || !strings.Contains(show.SQL, "information_schema") {
		t.Fatalf("system schema SHOW failed: %+v, %v", show, err)
	}
}

func TestVirtualLikeDDL(t *testing.T) {
	s, err := config.Load("../../example")
	if err != nil {
		t.Fatal(err)
	}
	db := s.DB["demo"]
	create, err := Build(db, "CREATE TABLE `jm_people`(id INT, phone VARCHAR(32), `phone@@@` VARCHAR(64))")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(create.SQL, "phone_cipher") || strings.Contains(create.SQL, "@@@") || !strings.Contains(create.SQL, "VARCHAR(4000)") {
		t.Fatal(create.SQL)
	}
	add, err := Build(db, "ALTER TABLE jm_people ADD COLUMN note VARCHAR(50), ADD COLUMN `phone@@@` VARCHAR(64)")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(add.SQL, "`note`") || strings.Contains(add.SQL, "@@@") || add.Noop {
		t.Fatal(add.SQL)
	}
	drop, err := Build(db, "ALTER TABLE jm_people DROP COLUMN `phone@@@`")
	if err != nil || !drop.Noop {
		t.Fatalf("virtual drop: %+v, %v", drop, err)
	}
	noop, err := Build(db, "ALTER TABLE jm_people ADD COLUMN `phone@@@` VARCHAR(64)")
	if err != nil || !noop.Noop {
		t.Fatalf("virtual add: %+v, %v", noop, err)
	}
	sync, err := Build(db, "ALTER TABLE jm_people MODIFY COLUMN phone VARCHAR(64) COMMENT '手机号'")
	if err != nil || !sync.Noop {
		t.Fatalf("protected ORM metadata sync: %+v, %v", sync, err)
	}
}

func TestMultiTablePlainColumnPaths(t *testing.T) {
	snapshot, err := config.Load("../../example")
	if err != nil {
		t.Fatal(err)
	}
	db := snapshot.DB["demo"]
	for _, query := range []string{
		"SELECT u.id FROM jm_people u JOIN users p ON u.id=p.id",
		"SELECT id FROM jm_people WHERE id IN (SELECT user_id FROM users)",
		"SELECT p.name FROM users p JOIN jm_people u ON p.id=u.id",
		"SELECT u.phone, p.name FROM jm_people u JOIN users p ON u.id=p.id",
		"SELECT u.* FROM jm_people u JOIN users p ON u.id=p.id",
	} {
		if _, err := Build(db, query); err != nil {
			t.Errorf("safe query rejected %q: %v", query, err)
		}
	}
	for _, query := range []string{
		"SELECT u.phone FROM jm_people u JOIN users p ON u.phone=p.phone",
		"SELECT COUNT(u.phone) FROM jm_people u JOIN users p ON u.id=p.id",
		"SELECT u.phone FROM jm_people u JOIN users p ON u.id=p.id ORDER BY u.phone",
	} {
		if _, err := Build(db, query); err == nil {
			t.Errorf("protected multi-table query allowed: %q", query)
		}
	}
	same := db.Tables["jm_people"].Columns["phone"]
	other, err := crypto.New("AES_LIKE", map[string]string{"aes-key-value": "different-key-123", "digest-algorithm-name": "SHA-1"})
	if err != nil {
		t.Fatal(err)
	}
	db.Tables["jm_alias"] = &config.Table{
		Columns: map[string]*config.Column{
			"id":    {Name: "id", Physical: "id"},
			"phone": {Name: "phone", Physical: "phone_cipher", Codec: same.Codec, Like: true},
		},
		Physical: map[string]*config.Column{"phone_cipher": {Name: "phone", Physical: "phone_cipher", Codec: same.Codec, Like: true}},
	}
	joined, err := Build(db, "SELECT a.phone,b.phone FROM jm_people a JOIN jm_alias b ON a.phone=b.phone")
	if err != nil || strings.Count(joined.SQL, "`phone_cipher`") != 4 {
		t.Fatalf("compatible encrypted join: %+v %v", joined, err)
	}
	db.Tables["jm_alias"].Columns["phone"].Codec = other
	db.Tables["jm_alias"].Physical["phone_cipher"].Codec = other
	if _, err := Build(db, "SELECT a.phone FROM jm_people a JOIN jm_alias b ON a.phone=b.phone"); err == nil {
		t.Fatal("incompatible encrypted join allowed")
	}
}

func TestPrimaryKeyAuditMetadata(t *testing.T) {
	snapshot, err := config.Load("../../example")
	if err != nil {
		t.Fatal(err)
	}
	db := snapshot.DB["demo"]
	db.Tables["jm_people"].Primary = []string{"id"}

	update, err := Build(db, "UPDATE jm_people SET phone='13800138000' WHERE id=42042")
	if err != nil {
		t.Fatal(err)
	}
	if len(update.Pairs) != 1 || update.Pairs[0].PrimaryKey != `["42042"]` || update.Pairs[0].Row != 0 {
		t.Fatalf("update audit metadata: %+v", update.Pairs)
	}
	conjunction, err := Build(db, "UPDATE jm_people SET phone='13800138000' WHERE (id=42042 AND note='x') AND 1=1")
	if err != nil || len(conjunction.Pairs) != 1 || conjunction.Pairs[0].PrimaryKey != `["42042"]` {
		t.Fatalf("conjunctive update audit metadata: %+v, %v", conjunction, err)
	}
	disjunction, err := Build(db, "UPDATE jm_people SET phone='13800138000' WHERE id=42042 OR id=42043")
	if err != nil {
		t.Fatal(err)
	}
	if len(disjunction.Pairs) != 1 || disjunction.Pairs[0].PrimaryKey != "" {
		t.Fatalf("disjunction must not select one primary key: %+v", disjunction.Pairs)
	}
	filtered, err := Build(db, "UPDATE jm_people SET phone='13800138000' WHERE phone='13900139000'")
	if err != nil || len(filtered.Pairs) != 1 || filtered.Pairs[0].Plain != "13800138000" {
		t.Fatalf("query filters must not create field records: %+v, %v", filtered, err)
	}
	deleted, err := Build(db, "DELETE FROM jm_people WHERE phone='13900139000'")
	if err != nil || len(deleted.Pairs) != 0 {
		t.Fatalf("delete filters must not create field records: %+v, %v", deleted, err)
	}

	insert, err := Build(db, "INSERT INTO jm_people(phone) VALUES('13800138000'),('13900139000')")
	if err != nil {
		t.Fatal(err)
	}
	if !insert.Insert || len(insert.Pairs) != 2 {
		t.Fatalf("auto-increment insert plan: %+v", insert)
	}
	for row, pair := range insert.Pairs {
		if pair.Row != row || pair.PrimaryKey != "" {
			t.Fatalf("auto-increment insert row %d: %+v", row, pair)
		}
	}
}
