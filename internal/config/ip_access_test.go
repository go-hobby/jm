package config

import (
	"database/sql"
	"testing"
)

func TestNormalizeIPAccessList(t *testing.T) {
	normalized, err := NormalizeIPAccessList("192.168.1.9/24, 10.0.0.8;::ffff:127.0.0.1\n192.168.1.0/24")
	if err != nil {
		t.Fatal(err)
	}
	want := "192.168.1.0/24\n10.0.0.8\n127.0.0.1"
	if normalized != want {
		t.Fatalf("normalized list = %q, want %q", normalized, want)
	}
	for _, invalid := range []string{"not-an-ip", "192.168.1.999", "10.0.0.0/33", "fe80::1%eth0"} {
		if _, err := NormalizeIPAccessList(invalid); err == nil {
			t.Errorf("accepted invalid entry %q", invalid)
		}
	}
}

func TestClientAccessPolicyAllowAndDenyPrecedence(t *testing.T) {
	policy, err := parseClientAccessPolicy("192.168.0.0/24\n10.0.0.8", "192.168.0.34\n10.0.0.0/24")
	if err != nil {
		t.Fatal(err)
	}
	tests := []struct {
		ip   string
		want bool
	}{
		{"192.168.0.35", true},
		{"192.168.0.34", false},
		{"10.0.0.8", false},
		{"127.0.0.1", false},
		{"invalid", false},
	}
	for _, test := range tests {
		if got := policy.Allows(test.ip); got != test.want {
			t.Errorf("Allows(%q) = %v, want %v", test.ip, got, test.want)
		}
	}

	empty, err := parseClientAccessPolicy("", "")
	if err != nil {
		t.Fatal(err)
	}
	if !empty.Allows("203.0.113.10") || !empty.Allows("::1") {
		t.Fatal("empty policy should allow every valid source address")
	}
}

func TestSnapshotAccountAppliesClientAccessPolicy(t *testing.T) {
	rows := dataSafeRows{
		Sources: []dataSafeSource{{ID: 1, Name: "test", Type: "mysql", IP: "127.0.0.1", Port: 3306, DBName: "physical", Username: "backend", Password: "secret"}},
		Apps: []dataSafeApp{{
			ID: 1, Username: "app", Password: "secret", Name: "app", DataSourceID: 1,
			DataSourceIDsJSON: sql.NullString{String: "[1]", Valid: true},
			WhiteList:         sql.NullString{String: "192.168.0.0/24", Valid: true},
			BlackList:         sql.NullString{String: "192.168.0.34", Valid: true},
		}},
	}
	snapshot, err := buildDataSafeSnapshot(rows, nil)
	if err != nil {
		t.Fatal(err)
	}
	if password, grants := snapshot.Account("app", "192.168.0.35"); password != "secret" || !grants["test"] {
		t.Fatalf("allowed peer was rejected: password=%q grants=%v", password, grants)
	}
	if password, grants := snapshot.Account("app", "192.168.0.34"); password != "" || len(grants) != 0 {
		t.Fatalf("denied peer received credentials: password=%q grants=%v", password, grants)
	}
	if password, grants := snapshot.Account("app", "10.0.0.1"); password != "" || len(grants) != 0 {
		t.Fatalf("peer outside allow list received credentials: password=%q grants=%v", password, grants)
	}
}
