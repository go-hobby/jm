package mysql

import (
	"bufio"
	"encoding/hex"
	"net"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
)

const (
	maxProcessCommandBytes = 1024
)

type clientProcessInfo struct {
	PID     int
	Name    string
	Exe     string
	Command string
}

var (
	procRoot           = "/proc"
	processEnvironment = []string{
		"password", "passwd", "pwd", "secret", "token", "credential", "api_key", "apikey",
		"api-key", "access_key", "access-key", "private_key", "private-key",
	}
)

type procTCPEndpoint struct {
	localIP    net.IP
	localPort  int
	remoteIP   net.IP
	remotePort int
	state      string
	inode      string
}

func identifyClientProcess(conn net.Conn) clientProcessInfo {
	remote, remoteOK := conn.RemoteAddr().(*net.TCPAddr)
	local, localOK := conn.LocalAddr().(*net.TCPAddr)
	if !remoteOK || !localOK {
		return clientProcessInfo{}
	}
	return identifyClientProcessAddrs(remote, local)
}

func identifyClientProcessAddrs(remote, local *net.TCPAddr) clientProcessInfo {
	inode := findClientSocketInode(remote, local)
	if inode == "" {
		return clientProcessInfo{}
	}
	pid := findPIDBySocketInode(inode)
	if pid <= 0 {
		return clientProcessInfo{}
	}
	info := readClientProcessInfo(pid)
	if info.Name == "" && info.Exe == "" {
		info.Name = "pid-" + strconv.Itoa(pid)
	}
	return info
}

func findClientSocketInode(remote, local *net.TCPAddr) string {
	for _, name := range []string{"tcp", "tcp6"} {
		file, err := os.Open(filepath.Join(procRoot, "net", name))
		if err != nil {
			continue
		}
		scanner := bufio.NewScanner(file)
		first := true
		for scanner.Scan() {
			if first {
				first = false
				continue
			}
			fields := strings.Fields(scanner.Text())
			if len(fields) < 10 || fields[3] != "01" {
				continue
			}
			row, err := parseProcTCPEndpoint(fields)
			if err != nil {
				continue
			}
			// /proc/net/tcp lists the client's socket from its own point of
			// view: the client's ephemeral port is the local endpoint.
			if row.localPort == remote.Port && row.remotePort == local.Port &&
				row.localIP.Equal(remote.IP) && row.remoteIP.Equal(local.IP) {
				_ = file.Close()
				return row.inode
			}
		}
		_ = file.Close()
	}
	return ""
}

func parseProcTCPEndpoint(fields []string) (procTCPEndpoint, error) {
	localIP, localPort, err := parseProcEndpoint(fields[1])
	if err != nil {
		return procTCPEndpoint{}, err
	}
	remoteIP, remotePort, err := parseProcEndpoint(fields[2])
	if err != nil {
		return procTCPEndpoint{}, err
	}
	return procTCPEndpoint{
		localIP: localIP, localPort: localPort,
		remoteIP: remoteIP, remotePort: remotePort,
		state: fields[3], inode: fields[9],
	}, nil
}

func parseProcEndpoint(value string) (net.IP, int, error) {
	addressHex, portHex, ok := strings.Cut(value, ":")
	if !ok {
		return nil, 0, strconv.ErrSyntax
	}
	port, err := strconv.ParseUint(portHex, 16, 16)
	if err != nil {
		return nil, 0, err
	}
	ip, err := parseProcIP(addressHex)
	return ip, int(port), err
}

func parseProcIP(value string) (net.IP, error) {
	raw, err := hex.DecodeString(value)
	if err != nil {
		return nil, err
	}
	switch len(raw) {
	case net.IPv4len:
		return net.IPv4(raw[3], raw[2], raw[1], raw[0]), nil
	case net.IPv6len:
		ip := make(net.IP, net.IPv6len)
		for group := 0; group < 4; group++ {
			offset := group * 4
			ip[offset] = raw[offset+3]
			ip[offset+1] = raw[offset+2]
			ip[offset+2] = raw[offset+1]
			ip[offset+3] = raw[offset]
		}
		return ip, nil
	default:
		return nil, strconv.ErrSyntax
	}
}

func findPIDBySocketInode(inode string) int {
	entries, err := os.ReadDir(procRoot)
	if err != nil {
		return 0
	}
	pids := make([]int, 0, len(entries))
	for _, entry := range entries {
		if !entry.IsDir() {
			continue
		}
		pid, err := strconv.Atoi(entry.Name())
		if err == nil && pid > 0 {
			pids = append(pids, pid)
		}
	}
	sort.Ints(pids)
	socketLink := "socket:[" + inode + "]"
	for _, pid := range pids {
		fdDir := filepath.Join(procRoot, strconv.Itoa(pid), "fd")
		fds, err := os.ReadDir(fdDir)
		if err != nil {
			continue
		}
		for _, fd := range fds {
			target, err := os.Readlink(filepath.Join(fdDir, fd.Name()))
			if err == nil && target == socketLink {
				return pid
			}
		}
	}
	return 0
}

func readClientProcessInfo(pid int) clientProcessInfo {
	pidDir := filepath.Join(procRoot, strconv.Itoa(pid))
	info := clientProcessInfo{PID: pid}
	if data, err := os.ReadFile(filepath.Join(pidDir, "comm")); err == nil {
		info.Name = strings.TrimSpace(string(data))
	}
	if exe, err := os.Readlink(filepath.Join(pidDir, "exe")); err == nil {
		info.Exe = exe
	}
	if data, err := os.ReadFile(filepath.Join(pidDir, "cmdline")); err == nil && len(data) > 0 {
		info.Command = sanitizeProcessCommand(data)
	}
	return info
}

func sanitizeProcessCommand(raw []byte) string {
	parts := strings.Split(strings.TrimRight(string(raw), "\x00"), "\x00")
	redactNext := false
	result := make([]string, 0, len(parts))
	for _, part := range parts {
		if part == "" {
			continue
		}
		if redactNext {
			result = append(result, "***")
			redactNext = false
			continue
		}
		lower := strings.ToLower(part)
		if sanitized := redactInlineCredentials(part); sanitized != part {
			result = append(result, sanitized)
			continue
		}
		if key, _, hasValue := strings.Cut(part, "="); hasValue && isSensitiveProcessKey(strings.ToLower(key)) {
			result = append(result, key+"=***")
			continue
		}
		if isSensitiveProcessKey(lower) {
			result = append(result, part)
			redactNext = true
			continue
		}
		result = append(result, part)
	}
	command := strings.Join(result, " ")
	if len(command) > maxProcessCommandBytes {
		command = command[:maxProcessCommandBytes]
	}
	return command
}

func isSensitiveProcessKey(key string) bool {
	key = strings.TrimLeft(key, "-")
	for _, marker := range processEnvironment {
		if strings.Contains(key, marker) {
			return true
		}
	}
	return false
}

func redactInlineCredentials(value string) string {
	result := value
	if scheme := strings.Index(result, "://"); scheme >= 0 {
		authorityStart := scheme + 3
		if atOffset := strings.Index(result[authorityStart:], "@"); atOffset >= 0 {
			authority := result[authorityStart : authorityStart+atOffset]
			if colon := strings.LastIndex(authority, ":"); colon >= 0 {
				result = result[:authorityStart+colon+1] + "***" + result[authorityStart+atOffset:]
			}
		}
	}
	for _, marker := range processEnvironment {
		needle := marker + "="
		searchFrom := 0
		for {
			lower := strings.ToLower(result[searchFrom:])
			offset := strings.Index(lower, needle)
			if offset < 0 {
				break
			}
			valueStart := searchFrom + offset + len(needle)
			valueEnd := valueStart
			for valueEnd < len(result) && result[valueEnd] != '&' && result[valueEnd] != '#' && result[valueEnd] != ' ' && result[valueEnd] != ';' {
				valueEnd++
			}
			if valueEnd > valueStart {
				result = result[:valueStart] + "***" + result[valueEnd:]
			}
			searchFrom = valueStart + len("***")
		}
	}
	return result
}
