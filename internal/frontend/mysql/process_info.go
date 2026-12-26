package mysql

import (
	"bytes"
	"encoding/hex"
	"net"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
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
	socketPIDCache = struct {
		mu        sync.Mutex
		root      string
		refreshed time.Time
		pids      map[string]int
	}{}
	inodeLookupState = struct {
		mu      sync.Mutex
		pending map[string][]chan int
		running bool
	}{}
	socketInodeLookupState = struct {
		mu      sync.Mutex
		pending []socketInodeLookupRequest
		running bool
	}{}
)

type socketInodeLookupRequest struct {
	remote *net.TCPAddr
	local  *net.TCPAddr
	result chan string
}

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
	if remote == nil || local == nil {
		return ""
	}
	result := make(chan string, 1)
	socketInodeLookupState.mu.Lock()
	socketInodeLookupState.pending = append(socketInodeLookupState.pending, socketInodeLookupRequest{
		remote: remote, local: local, result: result,
	})
	if !socketInodeLookupState.running {
		socketInodeLookupState.running = true
		go drainSocketInodeLookups(procRoot)
	}
	socketInodeLookupState.mu.Unlock()
	return <-result
}

func drainSocketInodeLookups(root string) {
	for {
		// Connection bursts share one /proc/net/tcp* snapshot.
		time.Sleep(2 * time.Millisecond)
		socketInodeLookupState.mu.Lock()
		pending := socketInodeLookupState.pending
		socketInodeLookupState.pending = nil
		if len(pending) == 0 {
			socketInodeLookupState.running = false
			socketInodeLookupState.mu.Unlock()
			return
		}
		socketInodeLookupState.mu.Unlock()
		resolveSocketInodeBatch(root, pending)
	}
}

type socketInodeCandidate struct {
	requestIndex int
	remoteIP     []byte
	localIP      []byte
}

func resolveSocketInodeBatch(root string, pending []socketInodeLookupRequest) {
	resolved := make([]string, len(pending))
	for _, table := range []struct {
		name string
		ipv6 bool
	}{{"tcp", false}, {"tcp6", true}} {
		lookup := make(map[uint32][]socketInodeCandidate)
		for index, request := range pending {
			if resolved[index] != "" {
				continue
			}
			remoteIP, remoteOK := procWireIP(request.remote.IP, table.ipv6)
			localIP, localOK := procWireIP(request.local.IP, table.ipv6)
			if !remoteOK || !localOK {
				continue
			}
			key := uint32(request.remote.Port)<<16 | uint32(request.local.Port)
			candidate := socketInodeCandidate{requestIndex: index, remoteIP: remoteIP, localIP: localIP}
			lookup[key] = append(lookup[key], candidate)
		}
		if len(lookup) == 0 {
			continue
		}
		data, err := os.ReadFile(filepath.Join(root, "net", table.name))
		if err != nil {
			continue
		}
		first := true
		for start := 0; start < len(data); {
			end := bytes.IndexByte(data[start:], '\n')
			if end < 0 {
				end = len(data) - start
			}
			line := data[start : start+end]
			start += end + 1
			if first {
				first = false
				continue
			}
			var fields [10][]byte
			if splitProcFields(line, fields[:]) < 10 || len(fields[3]) != 2 || fields[3][0] != '0' || fields[3][1] != '1' {
				continue
			}
			localHexIP, localHexPort := cutProcColon(fields[1])
			remoteHexIP, remoteHexPort := cutProcColon(fields[2])
			localPort, localPortOK := parseProcHexPort(localHexPort)
			remotePort, remotePortOK := parseProcHexPort(remoteHexPort)
			if !localPortOK || !remotePortOK {
				continue
			}
			// /proc/net/tcp lists the client's socket from its own point of
			// view: the client's ephemeral port is the local endpoint.
			candidates := lookup[uint32(localPort)<<16|uint32(remotePort)]
			if len(candidates) == 0 {
				continue
			}
			for _, candidate := range candidates {
				if resolved[candidate.requestIndex] != "" {
					continue
				}
				if bytes.EqualFold(localHexIP, candidate.remoteIP) && bytes.EqualFold(remoteHexIP, candidate.localIP) {
					resolved[candidate.requestIndex] = string(fields[9])
				}
			}
		}
	}
	for index, request := range pending {
		request.result <- resolved[index]
	}
}

const upperHexDigits = "0123456789ABCDEF"

func procWireIP(ip net.IP, ipv6 bool) ([]byte, bool) {
	if !ipv6 {
		v4 := ip.To4()
		if v4 == nil {
			return nil, false
		}
		return []byte{
			upperHexDigits[v4[3]>>4], upperHexDigits[v4[3]&15],
			upperHexDigits[v4[2]>>4], upperHexDigits[v4[2]&15],
			upperHexDigits[v4[1]>>4], upperHexDigits[v4[1]&15],
			upperHexDigits[v4[0]>>4], upperHexDigits[v4[0]&15],
		}, true
	}
	v6 := ip.To16()
	if v6 == nil {
		return nil, false
	}
	out := make([]byte, 0, 32)
	for group := 0; group < 4; group++ {
		offset := group * 4
		for index := 3; index >= 0; index-- {
			b := v6[offset+index]
			out = append(out, upperHexDigits[b>>4], upperHexDigits[b&15])
		}
	}
	return out, true
}

func splitProcFields(line []byte, fields [][]byte) int {
	count := 0
	for index := 0; index < len(line) && count < len(fields); {
		for index < len(line) && (line[index] == ' ' || line[index] == '\t' || line[index] == '\r') {
			index++
		}
		if index >= len(line) {
			break
		}
		start := index
		for index < len(line) && line[index] != ' ' && line[index] != '\t' && line[index] != '\r' {
			index++
		}
		fields[count] = line[start:index]
		count++
	}
	return count
}

func cutProcColon(value []byte) ([]byte, []byte) {
	for index := len(value) - 1; index >= 0; index-- {
		if value[index] == ':' {
			return value[:index], value[index+1:]
		}
	}
	return nil, nil
}

func parseProcHexPort(value []byte) (int, bool) {
	if len(value) == 0 || len(value) > 4 {
		return 0, false
	}
	port := 0
	for _, ch := range value {
		port <<= 4
		switch {
		case ch >= '0' && ch <= '9':
			port |= int(ch - '0')
		case ch >= 'a' && ch <= 'f':
			port |= int(ch-'a') + 10
		case ch >= 'A' && ch <= 'F':
			port |= int(ch-'A') + 10
		default:
			return 0, false
		}
	}
	return port, true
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
	if inode == "" {
		return 0
	}
	socketKey := "socket:[" + inode + "]"
	socketPIDCache.mu.Lock()
	if socketPIDCache.root == procRoot && socketPIDCache.pids != nil &&
		time.Since(socketPIDCache.refreshed) < 2*time.Second {
		pid := socketPIDCache.pids[socketKey]
		socketPIDCache.mu.Unlock()
		if pid > 0 {
			return pid
		}
	} else {
		socketPIDCache.mu.Unlock()
	}
	result := make(chan int, 1)
	root := procRoot
	inodeLookupState.mu.Lock()
	if inodeLookupState.pending == nil {
		inodeLookupState.pending = make(map[string][]chan int)
	}
	inodeLookupState.pending[socketKey] = append(inodeLookupState.pending[socketKey], result)
	if !inodeLookupState.running {
		inodeLookupState.running = true
		go drainInodeLookups(root)
	}
	inodeLookupState.mu.Unlock()
	return <-result
}

func drainInodeLookups(root string) {
	for {
		// Coalesce a short burst of new connections into one /proc scan.
		time.Sleep(2 * time.Millisecond)
		inodeLookupState.mu.Lock()
		pending := inodeLookupState.pending
		inodeLookupState.pending = nil
		if len(pending) == 0 {
			inodeLookupState.running = false
			inodeLookupState.mu.Unlock()
			return
		}
		inodeLookupState.mu.Unlock()
		pids, err := scanSocketPIDs(root)
		if err == nil {
			socketPIDCache.mu.Lock()
			socketPIDCache.root = root
			socketPIDCache.pids = pids
			socketPIDCache.refreshed = time.Now()
			socketPIDCache.mu.Unlock()
		}
		for key, waiters := range pending {
			pid := 0
			if err == nil {
				pid = pids[key]
			}
			for _, waiter := range waiters {
				waiter <- pid
			}
		}
	}
}

func scanSocketPIDs(root string) (map[string]int, error) {
	entries, err := os.ReadDir(root)
	if err != nil {
		return nil, err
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
	sockets := make(map[string]int)
	for _, pid := range pids {
		fdDir := filepath.Join(root, strconv.Itoa(pid), "fd")
		fds, err := os.ReadDir(fdDir)
		if err != nil {
			continue
		}
		for _, fd := range fds {
			target, err := os.Readlink(filepath.Join(fdDir, fd.Name()))
			if err == nil && strings.HasPrefix(target, "socket:[") {
				if _, exists := sockets[target]; !exists {
					sockets[target] = pid
				}
			}
		}
	}
	return sockets, nil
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
