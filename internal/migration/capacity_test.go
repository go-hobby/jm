package migration

import (
	"database/sql"
	"strings"
	"testing"
)

func TestValidateCiphertextColumnCapacity(t *testing.T) {
	if err := validateCiphertextColumnCapacity("varchar", "varchar(64)", sql.NullInt64{Int64: 64, Valid: true}, 100); err == nil ||
		!strings.Contains(err.Error(), "requires 100 characters") {
		t.Fatalf("short varchar error = %v", err)
	}
	if err := validateCiphertextColumnCapacity("varchar", "varchar(4000)", sql.NullInt64{Int64: 4000, Valid: true}, 100); err != nil {
		t.Fatalf("sufficient varchar error = %v", err)
	}
	if err := validateCiphertextColumnCapacity("text", "text", sql.NullInt64{}, 65536); err == nil {
		t.Fatal("text column accepted 65536 bytes")
	}
	if err := validateCiphertextColumnCapacity("mediumtext", "mediumtext", sql.NullInt64{}, 65536); err != nil {
		t.Fatalf("mediumtext error = %v", err)
	}
	if err := validateCiphertextColumnCapacity("int", "int(11)", sql.NullInt64{}, 10); err == nil {
		t.Fatal("integer column accepted encrypted text")
	}
}
