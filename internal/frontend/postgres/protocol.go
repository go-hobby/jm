package postgres

import (
	"bufio"
	"bytes"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"crypto/tls"
	"encoding/base64"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"net"
	"strings"
)

const (
	protocol30        = 196608
	sslRequestCode    = 80877103
	cancelRequestCode = 80877102
)

type wireConn struct {
	net.Conn
	reader *bufio.Reader
}

func newWireConn(conn net.Conn) *wireConn {
	return &wireConn{Conn: conn, reader: bufio.NewReaderSize(conn, 64<<10)}
}

func (c *wireConn) readStartup() ([]byte, error) {
	header := make([]byte, 4)
	if _, err := io.ReadFull(c.reader, header); err != nil {
		return nil, err
	}
	length := int(binary.BigEndian.Uint32(header))
	if length < 8 || length > 1<<20 {
		return nil, errors.New("invalid PostgreSQL startup packet length")
	}
	body := make([]byte, length-4)
	if _, err := io.ReadFull(c.reader, body); err != nil {
		return nil, err
	}
	return body, nil
}

func (c *wireConn) readMessage() (byte, []byte, error) {
	kind, err := c.reader.ReadByte()
	if err != nil {
		return 0, nil, err
	}
	header := make([]byte, 4)
	if _, err := io.ReadFull(c.reader, header); err != nil {
		return 0, nil, err
	}
	length := int(binary.BigEndian.Uint32(header))
	if length < 4 || length > 64<<20 {
		return 0, nil, errors.New("invalid PostgreSQL message length")
	}
	body := make([]byte, length-4)
	if _, err := io.ReadFull(c.reader, body); err != nil {
		return 0, nil, err
	}
	return kind, body, nil
}

func (c *wireConn) writeRaw(data []byte) error {
	_, err := c.Conn.Write(data)
	return err
}

func (c *wireConn) writeMessage(kind byte, body []byte) error {
	packet := make([]byte, 5+len(body))
	packet[0] = kind
	binary.BigEndian.PutUint32(packet[1:5], uint32(len(body)+4))
	copy(packet[5:], body)
	_, err := c.Conn.Write(packet)
	return err
}

func (c *wireConn) upgradeTLS(config *tls.Config) error {
	if err := c.writeRaw([]byte{'S'}); err != nil {
		return err
	}
	tlsConn := tls.Server(c.Conn, config)
	if err := tlsConn.Handshake(); err != nil {
		return err
	}
	c.Conn = tlsConn
	c.reader = bufio.NewReaderSize(tlsConn, 64<<10)
	return nil
}

func appendCString(dst []byte, value string) []byte {
	dst = append(dst, value...)
	return append(dst, 0)
}

func readCString(body []byte, offset *int) (string, bool) {
	if *offset < 0 || *offset >= len(body) {
		return "", false
	}
	end := bytes.IndexByte(body[*offset:], 0)
	if end < 0 {
		return "", false
	}
	value := string(body[*offset : *offset+end])
	*offset += end + 1
	return value, true
}

func errorResponse(code, message, detail string) []byte {
	body := []byte{'S'}
	body = appendCString(body, "ERROR")
	body = append(body, 'V')
	body = appendCString(body, "ERROR")
	body = append(body, 'C')
	body = appendCString(body, code)
	body = append(body, 'M')
	body = appendCString(body, message)
	if detail != "" {
		body = append(body, 'D')
		body = appendCString(body, detail)
	}
	return append(body, 0)
}

func authSASL() []byte {
	body := make([]byte, 4)
	binary.BigEndian.PutUint32(body, 10)
	body = appendCString(body, "SCRAM-SHA-256")
	return append(body, 0)
}

func authRequest(code uint32) []byte {
	body := make([]byte, 4)
	binary.BigEndian.PutUint32(body, code)
	return body
}

type scramServer struct {
	password        string
	clientFirstBare string
	gs2Header       string
	serverFirst     string
	salt            []byte
	rounds          int
}

func newSCRAMServer(password string) (*scramServer, error) {
	salt := make([]byte, 16)
	if _, err := rand.Read(salt); err != nil {
		return nil, err
	}
	return &scramServer{password: password, salt: salt, rounds: 4096}, nil
}

func (s *scramServer) first(clientFirst string) (string, error) {
	switch {
	case strings.HasPrefix(clientFirst, "n,,"), strings.HasPrefix(clientFirst, "y,,"):
		// n,, means the client does not support channel binding. y,, means it
		// supports channel binding but the server did not advertise PLUS.
		s.gs2Header = clientFirst[:3]
	default:
		return "", errors.New("unsupported SCRAM channel binding")
	}
	s.clientFirstBare = clientFirst[3:]
	nonce := ""
	for _, field := range bytes.Split([]byte(s.clientFirstBare), []byte(",")) {
		if bytes.HasPrefix(field, []byte("r=")) {
			nonce = string(field[2:])
		}
	}
	if nonce == "" {
		return "", errors.New("SCRAM client nonce is missing")
	}
	serverNonce := make([]byte, 18)
	if _, err := rand.Read(serverNonce); err != nil {
		return "", err
	}
	s.serverFirst = fmt.Sprintf("r=%s%s,s=%s,i=%d", nonce,
		base64.RawStdEncoding.EncodeToString(serverNonce),
		base64.StdEncoding.EncodeToString(s.salt), s.rounds)
	return s.serverFirst, nil
}

func (s *scramServer) final(clientFinal string) (string, error) {
	proofIndex := bytes.LastIndex([]byte(clientFinal), []byte(",p="))
	if proofIndex < 0 {
		return "", errors.New("SCRAM proof is missing")
	}
	withoutProof := clientFinal[:proofIndex]
	channelBinding := ""
	for _, field := range strings.Split(withoutProof, ",") {
		if strings.HasPrefix(field, "c=") {
			channelBinding = field[2:]
			break
		}
	}
	expectedBinding := base64.StdEncoding.EncodeToString([]byte(s.gs2Header))
	if channelBinding != expectedBinding {
		return "", errors.New("SCRAM channel binding mismatch")
	}
	proof, err := base64.StdEncoding.DecodeString(clientFinal[proofIndex+3:])
	if err != nil {
		return "", errors.New("invalid SCRAM proof")
	}
	salted := pbkdf2SHA256([]byte(s.password), s.salt, s.rounds, 32)
	clientKey := hmacSHA256(salted, []byte("Client Key"))
	storedKey := sha256.Sum256(clientKey)
	authMessage := s.clientFirstBare + "," + s.serverFirst + "," + withoutProof
	clientSignature := hmacSHA256(storedKey[:], []byte(authMessage))
	recovered := make([]byte, len(clientKey))
	for i := range clientKey {
		recovered[i] = clientKey[i] ^ clientSignature[i]
	}
	if !hmac.Equal(recovered, proof) {
		return "", errors.New("SCRAM password authentication failed")
	}
	serverKey := hmacSHA256(salted, []byte("Server Key"))
	serverSignature := hmacSHA256(serverKey, []byte(authMessage))
	return "v=" + base64.StdEncoding.EncodeToString(serverSignature), nil
}

func hmacSHA256(key, data []byte) []byte {
	mac := hmac.New(sha256.New, key)
	_, _ = mac.Write(data)
	return mac.Sum(nil)
}

// pbkdf2SHA256 computes one PBKDF2-HMAC-SHA256 block. SCRAM uses a 32-byte
// derived key, so one block is sufficient.
func pbkdf2SHA256(password, salt []byte, iterations, keyLength int) []byte {
	block := make([]byte, len(salt)+4)
	copy(block, salt)
	binary.BigEndian.PutUint32(block[len(salt):], 1)
	u := hmacSHA256(password, block)
	result := append([]byte(nil), u...)
	for i := 1; i < iterations; i++ {
		u = hmacSHA256(password, u)
		for j := 0; j < len(result); j++ {
			result[j] ^= u[j]
		}
	}
	if len(result) > keyLength {
		result = result[:keyLength]
	}
	return result
}
