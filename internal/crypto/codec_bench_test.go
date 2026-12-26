package crypto

import "testing"

func BenchmarkCodecEncrypt(b *testing.B) {
	for _, tc := range []struct {
		name, kind, value string
	}{
		{"AESLike", "AES_LIKE", "13800138000"},
		{"SM4CBC", "SM4", "张三测试备注"},
	} {
		b.Run(tc.name, func(b *testing.B) {
			codec, err := New(tc.kind, map[string]string{
				"aes-key-value": "0123456789abcdef", "digest-algorithm-name": "SHA-1",
				"sm4-key": "0123456789abcdef", "sm4-iv": "0123456789abcdef",
				"sm4-mode": "CBC", "sm4-padding": "PKCS5Padding",
			})
			if err != nil {
				b.Fatal(err)
			}
			b.ReportAllocs()
			for b.Loop() {
				_ = codec.Encrypt(tc.value)
			}
		})
	}
}

func BenchmarkCodecDecrypt(b *testing.B) {
	for _, tc := range []struct {
		name, kind, value string
	}{
		{"AESLike", "AES_LIKE", "13800138000"},
		{"SM4CBC", "SM4", "张三测试备注"},
	} {
		b.Run(tc.name, func(b *testing.B) {
			codec, err := New(tc.kind, map[string]string{
				"aes-key-value": "0123456789abcdef", "digest-algorithm-name": "SHA-1",
				"sm4-key": "0123456789abcdef", "sm4-iv": "0123456789abcdef",
				"sm4-mode": "CBC", "sm4-padding": "PKCS5Padding",
			})
			if err != nil {
				b.Fatal(err)
			}
			cipher := codec.Encrypt(tc.value)
			b.ReportAllocs()
			for b.Loop() {
				if _, err := codec.Decrypt(cipher); err != nil {
					b.Fatal(err)
				}
			}
		})
	}
}
