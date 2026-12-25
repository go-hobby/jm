package gorm

import (
	"strings"
	"testing"
)

func TestQuoteIdentifier(t *testing.T) {
	quoted, err := QuoteIdentifier("user`data")
	if err != nil {
		t.Fatalf("QuoteIdentifier returned an error: %v", err)
	}
	if quoted != "`user``data`" {
		t.Fatalf("unexpected quoted identifier: %s", quoted)
	}

	if _, err := QuoteIdentifier(""); err == nil {
		t.Fatal("expected an empty identifier to be rejected")
	}
	if _, err := QuoteIdentifier(strings.Repeat("a", 65)); err == nil {
		t.Fatal("expected an oversized identifier to be rejected")
	}
}

func TestQuoteMySQLString(t *testing.T) {
	actual := QuoteMySQLString("a'b\\c\nd")
	expected := "'a''b\\\\c\\nd'"
	if actual != expected {
		t.Fatalf("unexpected quoted string: got %q, want %q", actual, expected)
	}
}
