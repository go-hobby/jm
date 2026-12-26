package mysql

import (
	"net"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestIdentifyClientProcessFromProcSocket(t *testing.T) {
	root := t.TempDir()
	previousRoot := procRoot
	procRoot = root
	t.Cleanup(func() {
		procRoot = previousRoot
	})

	if err := os.MkdirAll(filepath.Join(root, "net"), 0o755); err != nil {
		t.Fatal(err)
	}
	// Client local port 40000 (9c40), proxy local port 3307 (0ceb).
	row := " 0: 0100007F:9C40 0100007F:0CEB 01 00000000:00000000 00:00000000 00000000 0 0 4242 1 0 0 10 0\n"
	if err := os.WriteFile(filepath.Join(root, "net", "tcp"), []byte("  sl local_address rem_address st tx_queue rx_queue tr tm->when retrnsmt uid timeout inode\n"+row), 0o644); err != nil {
		t.Fatal(err)
	}
	fdDir := filepath.Join(root, "123", "fd")
	if err := os.MkdirAll(fdDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("socket:[4242]", filepath.Join(fdDir, "7")); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "123", "comm"), []byte("billing-service\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("/opt/srun/billing/bin/server", filepath.Join(root, "123", "exe")); err != nil {
		t.Fatal(err)
	}
	cmdline := strings.Join([]string{"/opt/srun/billing/bin/server", "--port=8080", "--database-password=top-secret", "--mode=worker"}, "\x00")
	if err := os.WriteFile(filepath.Join(root, "123", "cmdline"), []byte(cmdline), 0o644); err != nil {
		t.Fatal(err)
	}

	info := identifyClientProcessAddrs(
		&net.TCPAddr{IP: net.ParseIP("127.0.0.1"), Port: 40000},
		&net.TCPAddr{IP: net.ParseIP("127.0.0.1"), Port: 3307},
	)
	if info.PID != 123 || info.Name != "billing-service" || info.Exe != "/opt/srun/billing/bin/server" {
		t.Fatalf("identified process = %+v", info)
	}
	if strings.Contains(info.Command, "top-secret") || !strings.Contains(info.Command, "--database-password=***") {
		t.Fatalf("command was not redacted: %q", info.Command)
	}
}

func TestParseProcIPv6Loopback(t *testing.T) {
	ip, port, err := parseProcEndpoint("00000000000000000000000001000000:0CEB")
	if err != nil {
		t.Fatal(err)
	}
	if !ip.Equal(net.IPv6loopback) || port != 3307 {
		t.Fatalf("parsed endpoint = %s:%d", ip, port)
	}
}

func TestFindClientSocketInodeIPv6Loopback(t *testing.T) {
	root := t.TempDir()
	previousRoot := procRoot
	procRoot = root
	t.Cleanup(func() { procRoot = previousRoot })
	if err := os.MkdirAll(filepath.Join(root, "net"), 0o755); err != nil {
		t.Fatal(err)
	}
	row := " 0: 00000000000000000000000001000000:9C40 00000000000000000000000001000000:0CEB 01 00000000:00000000 00:00000000 00000000 0 0 4243 1 0 0 10 0\n"
	if err := os.WriteFile(filepath.Join(root, "net", "tcp6"), []byte("  sl local_address rem_address st\n"+row), 0o644); err != nil {
		t.Fatal(err)
	}
	inode := findClientSocketInode(
		&net.TCPAddr{IP: net.IPv6loopback, Port: 40000},
		&net.TCPAddr{IP: net.IPv6loopback, Port: 3307},
	)
	if inode != "4243" {
		t.Fatalf("IPv6 socket inode = %q, want 4243", inode)
	}
}

func TestSanitizeProcessCommandRedactsFollowingSecret(t *testing.T) {
	raw := strings.Join([]string{"service", "--token", "abc123", "--port", "9000", "mysql://app:secret@db.local/app?password=hidden"}, "\x00")
	actual := sanitizeProcessCommand([]byte(raw))
	if actual != "service --token *** --port 9000 mysql://app:***@db.local/app?password=***" {
		t.Fatalf("sanitized command = %q", actual)
	}
}
