package backupcrypto

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/binary"
	"encoding/hex"
	"fmt"
	"io"
	"os"
	"strings"
)

const (
	fileMagic      = "JMBACK01"
	headerSize     = len(fileMagic) + 8 + 12 + 32 + 16
	chunkSize      = 1 << 20
	maxWrappedSize = 64
)

type StreamHeader struct {
	KeyID      [8]byte
	Nonce      [12]byte
	WrappedKey []byte
}

func LoadMasterKey(path string) ([]byte, error) {
	raw, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	return ParseMasterKey(string(raw))
}

func ParseMasterKey(value string) ([]byte, error) {
	value = strings.TrimSpace(value)
	if value == "" {
		return nil, fmt.Errorf("backup master key is empty")
	}
	if decoded, err := hex.DecodeString(value); err == nil && len(decoded) == 32 {
		return decoded, nil
	}
	if decoded, err := base64.StdEncoding.DecodeString(value); err == nil && len(decoded) == 32 {
		return decoded, nil
	}
	// Existing installations may use an arbitrary high-entropy passphrase.
	// Hashing preserves compatibility without storing the original key text.
	sum := sha256.Sum256([]byte(value))
	return sum[:], nil
}

func Encrypt(dst io.Writer, src io.Reader, masterKey []byte) error {
	if len(masterKey) != 32 {
		return fmt.Errorf("backup master key must be 32 bytes")
	}
	dataKey := make([]byte, 32)
	if _, err := rand.Read(dataKey); err != nil {
		return err
	}
	block, err := aes.NewCipher(dataKey)
	if err != nil {
		return err
	}
	stream, err := cipher.NewGCM(block)
	if err != nil {
		return err
	}
	header, err := sealHeader(dataKey, masterKey)
	if err != nil {
		return err
	}
	if _, err := dst.Write(header); err != nil {
		return err
	}
	headerAAD := append([]byte(nil), header...)
	buffer := make([]byte, chunkSize)
	sequence := uint64(0)
	for {
		count, readErr := src.Read(buffer)
		if count > 0 {
			if err := writeChunk(dst, stream, buffer[:count], headerAAD, sequence); err != nil {
				return err
			}
			sequence++
		}
		if readErr != nil {
			if readErr == io.EOF {
				return writeChunk(dst, stream, nil, headerAAD, sequence)
			}
			return readErr
		}
	}
}

func Decrypt(dst io.Writer, src io.Reader, masterKeys [][]byte) error {
	header := make([]byte, headerSize)
	if _, err := io.ReadFull(src, header); err != nil {
		return fmt.Errorf("read backup header: %w", err)
	}
	if string(header[:len(fileMagic)]) != fileMagic {
		return fmt.Errorf("unsupported backup encryption format")
	}
	dataKey, err := openHeader(header, masterKeys)
	if err != nil {
		return err
	}
	block, err := aes.NewCipher(dataKey)
	if err != nil {
		return err
	}
	stream, err := cipher.NewGCM(block)
	if err != nil {
		return err
	}
	headerAAD := append([]byte(nil), header...)
	sequence := uint64(0)
	for {
		lengthBytes := make([]byte, 4)
		if _, err := io.ReadFull(src, lengthBytes); err != nil {
			return fmt.Errorf("read backup chunk length: %w", err)
		}
		length := int(binary.BigEndian.Uint32(lengthBytes))
		if length < 0 || length > chunkSize {
			return fmt.Errorf("invalid backup chunk length %d", length)
		}
		nonce := make([]byte, stream.NonceSize())
		if _, err := io.ReadFull(src, nonce); err != nil {
			return fmt.Errorf("read backup chunk nonce: %w", err)
		}
		ciphertext := make([]byte, length+stream.Overhead())
		if _, err := io.ReadFull(src, ciphertext); err != nil {
			return fmt.Errorf("read backup chunk: %w", err)
		}
		plain, err := stream.Open(nil, nonce, ciphertext, chunkAAD(headerAAD, sequence, length))
		if err != nil {
			return fmt.Errorf("authenticate backup chunk %d: %w", sequence, err)
		}
		if length == 0 {
			var extra [1]byte
			if count, err := src.Read(extra[:]); err != io.EOF || count != 0 {
				return fmt.Errorf("unexpected data after backup terminator")
			}
			return nil
		}
		if _, err := dst.Write(plain); err != nil {
			return err
		}
		sequence++
	}
}

func MasterKeyID(masterKey []byte) [8]byte {
	sum := sha256.Sum256(masterKey)
	var id [8]byte
	copy(id[:], sum[:8])
	return id
}

func sealHeader(dataKey, masterKey []byte) ([]byte, error) {
	keyID := MasterKeyID(masterKey)
	nonce := make([]byte, 12)
	if _, err := rand.Read(nonce); err != nil {
		return nil, err
	}
	wrapBlock, err := aes.NewCipher(masterKey)
	if err != nil {
		return nil, err
	}
	wrap, err := cipher.NewGCM(wrapBlock)
	if err != nil {
		return nil, err
	}
	prefix := make([]byte, 0, len(fileMagic)+8+12)
	prefix = append(prefix, []byte(fileMagic)...)
	prefix = append(prefix, keyID[:]...)
	prefix = append(prefix, nonce...)
	wrapped := wrap.Seal(nil, nonce, dataKey, append(append([]byte(nil), prefix...), []byte("key-wrap")...))
	header := make([]byte, 0, len(prefix)+len(wrapped))
	header = append(header, prefix...)
	header = append(header, wrapped...)
	return header, nil
}

func openHeader(header []byte, masterKeys [][]byte) ([]byte, error) {
	offset := len(fileMagic)
	var wantID [8]byte
	copy(wantID[:], header[offset:offset+8])
	offset += 8
	nonce := header[offset : offset+12]
	offset += 12
	wrapped := header[offset:]
	if len(wrapped) == 0 || len(wrapped) > maxWrappedSize {
		return nil, fmt.Errorf("invalid wrapped backup key")
	}
	prefix := append(append([]byte(nil), header[:offset]...), []byte("key-wrap")...)
	for _, masterKey := range masterKeys {
		if len(masterKey) != 32 || MasterKeyID(masterKey) != wantID {
			continue
		}
		block, err := aes.NewCipher(masterKey)
		if err != nil {
			return nil, err
		}
		wrap, err := cipher.NewGCM(block)
		if err != nil {
			return nil, err
		}
		dataKey, err := wrap.Open(nil, nonce, wrapped, prefix)
		if err != nil {
			return nil, fmt.Errorf("unwrap backup data key: %w", err)
		}
		if len(dataKey) != 32 {
			return nil, fmt.Errorf("invalid unwrapped backup data key")
		}
		return dataKey, nil
	}
	return nil, fmt.Errorf("no configured backup master key matches key id %x", wantID)
}

func writeChunk(dst io.Writer, stream cipher.AEAD, plain, header []byte, sequence uint64) error {
	lengthBytes := make([]byte, 4)
	binary.BigEndian.PutUint32(lengthBytes, uint32(len(plain)))
	nonce := make([]byte, stream.NonceSize())
	if _, err := rand.Read(nonce); err != nil {
		return err
	}
	ciphertext := stream.Seal(nil, nonce, plain, chunkAAD(header, sequence, len(plain)))
	record := make([]byte, 0, len(lengthBytes)+len(nonce)+len(ciphertext))
	record = append(record, lengthBytes...)
	record = append(record, nonce...)
	record = append(record, ciphertext...)
	_, err := dst.Write(record)
	return err
}

func chunkAAD(header []byte, sequence uint64, length int) []byte {
	aad := make([]byte, 0, len(header)+8+4+8)
	aad = append(aad, header...)
	aad = append(aad, []byte("chunk")...)
	sequenceBytes := make([]byte, 8)
	binary.BigEndian.PutUint64(sequenceBytes, sequence)
	aad = append(aad, sequenceBytes...)
	lengthBytes := make([]byte, 4)
	binary.BigEndian.PutUint32(lengthBytes, uint32(length))
	aad = append(aad, lengthBytes...)
	return aad
}
