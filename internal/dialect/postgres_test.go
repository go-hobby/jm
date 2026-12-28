package dialect

import (
	"strings"
	"testing"
)

func TestTranslatePostgres(t *testing.T) {
	translated, err := TranslatePostgres(
		"SELECT `id`, `phone_cipher` FROM `jm_people` WHERE `phone_cipher`=? LIMIT ?, ?",
	)
	if err != nil {
		t.Fatal(err)
	}
	want := `SELECT "id", "phone_cipher" FROM "jm_people" WHERE "phone_cipher"=$1 LIMIT $3 OFFSET $2`
	if translated != want {
		t.Fatalf("translation = %q, want %q", translated, want)
	}
}

func TestTranslatePostgresPreservesLiteralsAndComments(t *testing.T) {
	input := "SELECT '?', '`literal`', $$?`literal`$$ /* ? `comment` */ FROM `t` WHERE x=?"
	translated, err := TranslatePostgres(input)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(translated, "'?'") || !strings.Contains(translated, "'`literal`'") ||
		!strings.Contains(translated, "$$?`literal`$$") || !strings.Contains(translated, "/* ? `comment` */") ||
		!strings.Contains(translated, `FROM "t" WHERE x=$1`) {
		t.Fatalf("literal/comment translation = %q", translated)
	}
}

func TestTranslatePostgresTransactionAndLimit(t *testing.T) {
	translated, err := TranslatePostgres("START TRANSACTION; SELECT * FROM `t` LIMIT 10, 20")
	if err != nil {
		t.Fatal(err)
	}
	if translated != `BEGIN; SELECT * FROM "t" LIMIT 20 OFFSET 10` {
		t.Fatalf("transaction/limit translation = %q", translated)
	}
	if _, err := TranslatePostgres("SELECT 'unterminated"); err == nil {
		t.Fatal("unterminated literal was accepted")
	}
}

func TestTranslatePostgresUppercaseInformationSchema(t *testing.T) {
	translated, err := TranslatePostgres(
		"SELECT `TABLE_NAME` FROM `INFORMATION_SCHEMA`.`COLUMNS` WHERE `TABLE_SCHEMA`=?",
	)
	if err != nil {
		t.Fatal(err)
	}
	want := `SELECT "table_name" FROM "information_schema"."columns" WHERE "table_schema"=$1`
	if translated != want {
		t.Fatalf("information_schema translation = %q, want %q", translated, want)
	}
}
