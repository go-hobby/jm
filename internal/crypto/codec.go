// Package crypto implements the existing DataSafe storage format. These
// deterministic algorithms are for interoperability with legacy databases.
package crypto

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/md5"
	"crypto/rc4"
	"crypto/sha1"
	"crypto/sha256"
	"encoding/base64"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"fmt"
	"strings"
	"unicode/utf8"

	"github.com/emmansun/gmsm/sm4"
)

const sep = "|^|"

type Codec struct {
	Type, ID  string
	block     cipher.Block
	key, iv   []byte
	hex, Like bool
	masks     [6]rune
	compat    [32]byte
}

func New(kind string, p map[string]string) (*Codec, error) {
	c := &Codec{Type: kind, ID: p["key-id"], Like: strings.HasSuffix(kind, "_LIKE")}
	var key string
	var err error
	switch strings.TrimSuffix(kind, "_LIKE") {
	case "AES":
		key = p["aes-key-value"]
		var digest []byte
		switch strings.ToUpper(p["digest-algorithm-name"]) {
		case "", "SHA-1", "SHA1":
			d := sha1.Sum([]byte(key))
			digest = d[:]
		case "SHA-256", "SHA256":
			d := sha256.Sum256([]byte(key))
			digest = d[:]
		case "MD5":
			d := md5.Sum([]byte(key))
			digest = d[:]
		default:
			return nil, errors.New("unsupported AES digest")
		}
		c.block, err = aes.NewCipher(digest[:16])
	case "SM4", "SM4-A":
		key = p["sm4-key"]
		c.hex = true
		switch strings.ToUpper(p["sm4-mode"]) {
		case "CBC":
			c.iv = []byte(p["sm4-iv"])
			if len(c.iv) != 16 {
				return nil, errors.New("SM4 CBC needs a 16-byte IV")
			}
		case "ECB":
		default:
			return nil, errors.New("invalid SM4 mode")
		}
		switch strings.ToUpper(p["sm4-padding"]) {
		case "PKCS5PADDING", "PKCS7PADDING":
		default:
			return nil, errors.New("invalid SM4 padding")
		}
		c.block, err = sm4.NewCipher([]byte(key))
	case "RC4":
		key = p["rc4-key-value"]
		c.key = []byte(key)
		if len(key) < 5 || len(key) > 255 {
			return nil, errors.New("invalid RC4 key length")
		}
	default:
		return nil, fmt.Errorf("unsupported encryptor %q", kind)
	}
	if err != nil {
		return nil, err
	}
	if key == "" {
		return nil, errors.New("missing key")
	}
	var compatibility strings.Builder
	fmt.Fprintf(&compatibility, "%s\x00%s\x00%s\x00%s\x00%s\x00%s", kind, key, p["digest-algorithm-name"], p["sm4-mode"], p["sm4-padding"], p["sm4-iv"])
	c.compat = sha256.Sum256([]byte(compatibility.String()))
	for i, g := range []string{"ASCII", "LATIN", "CJK", "ARABIC", "CYRILLIC", "OTHER"} {
		d := sha256.Sum256([]byte(key + g + "LIKE_ENCRYPT_V2"))
		c.masks[i] = rune(binary.BigEndian.Uint16(d[:2]))
	}
	return c, nil
}

// Compatible reports whether two deterministic encryptors produce comparable
// ciphertext for equality joins.
func (c *Codec) Compatible(other *Codec) bool {
	return c != nil && other != nil && c.Type == other.Type && c.compat == other.compat
}

func (c *Codec) mask(s string) string {
	out := c.appendMask(make([]byte, 0, len(s)*3), s)
	return string(out)
}

func (c *Codec) appendMask(dst []byte, s string) []byte {
	const alphabet = "ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwxyz0123456789-_"
	for _, r := range s {
		var group int
		switch {
		case r < 128:
		case r <= 0x24f:
			group = 1
		case r >= 0x4e00 && r <= 0x9fff:
			group = 2
		case r >= 0x600 && r <= 0x6ff:
			group = 3
		case r >= 0x400 && r <= 0x4ff:
			group = 4
		case r > 0xffff:
			dst = utf8.AppendRune(dst, r)
			continue
		default:
			group = 5
		}
		x := r ^ c.masks[group]
		dst = append(dst, alphabet[x>>12], alphabet[(x>>6)&63], alphabet[x&63])
	}
	return dst
}

func (c *Codec) Pattern(s string) (string, error) {
	if !c.Like {
		return "", errors.New("column does not support LIKE")
	}
	if s == "" || s == "%" {
		return s, nil
	}
	left, right := strings.HasPrefix(s, "%"), strings.HasSuffix(s, "%")
	s = strings.TrimSuffix(strings.TrimPrefix(s, "%"), "%")
	if (left && !right) || strings.ContainsAny(s, "%_\\") {
		return "", errors.New("unsupported encrypted LIKE pattern")
	}
	pattern := strings.ReplaceAll(c.mask(s), "_", "\\_")
	if left {
		pattern = "%" + pattern
	}
	return pattern + "%", nil
}

func (c *Codec) crypt(b []byte, enc bool) {
	if c.block == nil {
		stream, _ := rc4.NewCipher(c.key)
		stream.XORKeyStream(b, b)
		return
	}
	if c.iv != nil {
		blockSize := c.block.BlockSize()
		if blockSize == 16 {
			var previous, input, output [16]byte
			copy(previous[:], c.iv)
			for offset := 0; offset < len(b); offset += blockSize {
				copy(input[:], b[offset:offset+blockSize])
				if enc {
					for i := range input {
						input[i] ^= previous[i]
					}
					c.block.Encrypt(output[:], input[:])
					copy(previous[:], output[:])
				} else {
					c.block.Decrypt(output[:], input[:])
					for i := range output {
						output[i] ^= previous[i]
					}
					previous = input
				}
				copy(b[offset:offset+blockSize], output[:])
			}
		} else {
			var mode cipher.BlockMode
			if enc {
				mode = cipher.NewCBCEncrypter(c.block, c.iv)
			} else {
				mode = cipher.NewCBCDecrypter(c.block, c.iv)
			}
			mode.CryptBlocks(b, b)
		}
		return
	}
	for len(b) > 0 {
		if enc {
			c.block.Encrypt(b, b)
		} else {
			c.block.Decrypt(b, b)
		}
		b = b[16:]
	}
}

func (c *Codec) Encrypt(s string) string {
	if s == "" && c.Type != "AES" {
		return ""
	}
	var inputStack [64]byte
	capacity := len(s)
	if c.block != nil {
		capacity += c.block.BlockSize()
	}
	var b []byte
	if capacity <= len(inputStack) {
		b = inputStack[:len(s)]
	} else {
		b = make([]byte, len(s), capacity)
	}
	copy(b, s)
	if c.block != nil {
		n := c.block.BlockSize() - len(b)%c.block.BlockSize()
		for range n {
			b = append(b, byte(n))
		}
	}
	c.crypt(b, true)
	var outputStack [256]byte
	out := outputStack[:0]
	if c.Like {
		out = c.appendMask(out, s)
		out = append(out, sep...)
	}
	if c.hex {
		out = hex.AppendEncode(out, b)
	} else {
		out = base64.StdEncoding.AppendEncode(out, b)
	}
	out = append(out, sep...)
	return string(out)
}

var invalid = errors.New("invalid stored ciphertext")

func (c *Codec) Decrypt(s string) (string, error) {
	if s == "" || !strings.HasSuffix(s, sep) {
		return s, nil
	}
	s = strings.TrimSuffix(s, sep)
	if c.Like {
		_, v, ok := strings.Cut(s, sep)
		if !ok {
			return "", invalid
		}
		s = v
	}
	var b []byte
	var err error
	if c.hex {
		b, err = hex.DecodeString(s)
	} else {
		b, err = base64.StdEncoding.DecodeString(s)
	}
	if err != nil || len(b) == 0 || (c.block != nil && len(b)%16 != 0) {
		return "", invalid
	}
	c.crypt(b, false)
	if c.block != nil {
		n := int(b[len(b)-1])
		if n < 1 || n > c.block.BlockSize() || n > len(b) {
			return "", invalid
		}
		for _, value := range b[len(b)-n:] {
			if int(value) != n {
				return "", invalid
			}
		}
		b = b[:len(b)-n]
	}
	if !utf8.Valid(b) {
		return "", invalid
	}
	return string(b), nil
}
