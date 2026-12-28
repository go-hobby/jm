package postgres

import (
	"crypto/sha256"
	"encoding/base64"
	"fmt"
	"strings"
	"testing"
)

func TestSCRAMServerAcceptsSupportedGS2Headers(t *testing.T) {
	for _, test := range []struct {
		name      string
		gs2Header string
		binding   string
	}{
		{name: "no client support", gs2Header: "n,,", binding: "biws"},
		{name: "client supports channel binding", gs2Header: "y,,", binding: "eSws"},
	} {
		t.Run(test.name, func(t *testing.T) {
			server, err := newSCRAMServer("secret")
			if err != nil {
				t.Fatal(err)
			}
			clientFirstBare := "n=demo,r=client-nonce"
			serverFirst, err := server.first(test.gs2Header + clientFirstBare)
			if err != nil {
				t.Fatal(err)
			}
			salt, rounds := parseSCRAMServerFirst(t, serverFirst)
			withoutProof := "c=" + test.binding + ",r=" + scramFields(t, serverFirst)["r"]
			proof := testSCRAMClientProof("secret", salt, rounds, clientFirstBare, serverFirst, withoutProof)
			serverFinal, err := server.final(withoutProof + ",p=" + proof)
			if err != nil {
				t.Fatal(err)
			}
			if !strings.HasPrefix(serverFinal, "v=") {
				t.Fatalf("server final = %q", serverFinal)
			}
			expected := testSCRAMServerSignature("secret", salt, rounds, clientFirstBare, serverFirst, withoutProof)
			if serverFinal != "v="+expected {
				t.Fatalf("server signature = %q, want %q", serverFinal, "v="+expected)
			}
		})
	}
}

func TestSCRAMServerRejectsChannelBindingMismatch(t *testing.T) {
	server, err := newSCRAMServer("secret")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := server.first("n,,n=demo,r=client-nonce"); err != nil {
		t.Fatal(err)
	}
	if _, err := server.final("c=eSws,r=client-nonce-server,p=AAAA"); err == nil ||
		!strings.Contains(err.Error(), "channel binding mismatch") {
		t.Fatalf("channel binding mismatch error = %v", err)
	}
}

func parseSCRAMServerFirst(t *testing.T, message string) ([]byte, int) {
	t.Helper()
	fields := scramFields(t, message)
	salt, err := base64.StdEncoding.DecodeString(fields["s"])
	if err != nil {
		t.Fatal(err)
	}
	var rounds int
	if _, err := fmt.Sscanf(fields["i"], "%d", &rounds); err != nil {
		t.Fatal(err)
	}
	return salt, rounds
}

func scramFields(t *testing.T, message string) map[string]string {
	t.Helper()
	fields := map[string]string{}
	for _, field := range strings.Split(message, ",") {
		if len(field) >= 2 && field[1] == '=' {
			fields[field[:1]] = field[2:]
		}
	}
	return fields
}

func testSCRAMClientProof(password string, salt []byte, rounds int, clientFirstBare, serverFirst, withoutProof string) string {
	salted := pbkdf2SHA256([]byte(password), salt, rounds, 32)
	clientKey := hmacSHA256(salted, []byte("Client Key"))
	storedKey := sha256.Sum256(clientKey)
	signature := hmacSHA256(storedKey[:], []byte(clientFirstBare+","+serverFirst+","+withoutProof))
	proof := make([]byte, len(clientKey))
	for i := range clientKey {
		proof[i] = clientKey[i] ^ signature[i]
	}
	return base64.StdEncoding.EncodeToString(proof)
}

func testSCRAMServerSignature(password string, salt []byte, rounds int, clientFirstBare, serverFirst, withoutProof string) string {
	salted := pbkdf2SHA256([]byte(password), salt, rounds, 32)
	serverKey := hmacSHA256(salted, []byte("Server Key"))
	signature := hmacSHA256(serverKey, []byte(clientFirstBare+","+serverFirst+","+withoutProof))
	return base64.StdEncoding.EncodeToString(signature)
}
