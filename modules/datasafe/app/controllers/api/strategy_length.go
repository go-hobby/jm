package api

import (
	"fmt"
	"strings"
)

const maxEncryptedCharacterLength = 16383

type encryptedLengthEstimate struct {
	Minimum     int
	Recommended int
}

func estimateEncryptedColumnLength(algorithm string, originalLength, charsetMaxBytes int, sampleChars, sampleBytes int64) (encryptedLengthEstimate, error) {
	if originalLength <= 0 {
		originalLength = 64
	}
	if charsetMaxBytes <= 0 {
		charsetMaxBytes = 4
	}
	upper := strings.ToUpper(strings.TrimSpace(algorithm))
	like := strings.HasSuffix(upper, "_LIKE")
	base := strings.TrimSuffix(upper, "_LIKE")
	switch base {
	case "AES", "SM4", "SM4-A", "RC4":
	default:
		return encryptedLengthEstimate{}, fmt.Errorf("unsupported encryption algorithm %q", algorithm)
	}

	chars := sampleChars
	bytes := sampleBytes
	if chars <= 0 || bytes <= 0 {
		chars = int64(originalLength)
		bytes = int64(originalLength * charsetMaxBytes)
	}
	maxChars := int64(originalLength)
	maxBytes := int64(originalLength * charsetMaxBytes)
	if chars > maxChars {
		chars = maxChars
	}
	if bytes > maxBytes {
		bytes = maxBytes
	}

	maskedPrefix := int64(0)
	if like {
		maskedPrefix = chars * 3
		if bytes > maskedPrefix {
			maskedPrefix = bytes
		}
	}
	core := bytes
	if base == "AES" || base == "SM4" || base == "SM4-A" {
		core = ((core + 15) / 16) * 16
		if core == 0 {
			core = 16
		}
	}
	if base == "SM4" || base == "SM4-A" {
		core *= 2
	} else {
		core = ((core + 2) / 3) * 4
	}
	minimum := int(core + 3)
	if like {
		minimum += int(maskedPrefix) + 3
	}
	if minimum > maxEncryptedCharacterLength {
		return encryptedLengthEstimate{}, fmt.Errorf("当前字段加密后至少需要 %d 字符，超过最大允许长度 %d", minimum, maxEncryptedCharacterLength)
	}
	// Keep 50% room for normal growth and align to a 32-character step.
	recommended := minimum + (minimum+1)/2 + 16
	recommended = ((recommended + 31) / 32) * 32
	if recommended < originalLength {
		recommended = originalLength
	}
	if recommended > maxEncryptedCharacterLength {
		recommended = maxEncryptedCharacterLength
	}
	return encryptedLengthEstimate{Minimum: minimum, Recommended: recommended}, nil
}
