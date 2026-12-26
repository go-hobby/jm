package api

import (
	"strings"
	"testing"
)

func TestBuildEncryptRuleStatements(t *testing.T) {
	target := proxyApplyTarget{
		EncryptTables: map[string]any{
			"users": map[string]any{
				"columns": map[string]map[string]any{
					"email": {
						"cipher": map[string]string{
							"encryptorName": "aes_encryptor_5",
							"name":          "email",
						},
						"likeQuery": map[string]string{
							"encryptorName": "like_encryptor_5",
							"name":          "email@@@",
						},
					},
				},
			},
		},
		Encryptors: map[string]any{
			"aes_encryptor_5": map[string]any{
				"type": "AES_LIKE",
				"props": map[string]any{
					"aes-key-value": "secret",
					"key-id":        int64(5),
				},
			},
			"like_encryptor_5": map[string]any{
				"type": "AES.ENCRYPT.LIKE.FIXTURE",
				"props": map[string]any{
					"aes-key-value": "secret",
				},
			},
		},
	}

	statements, err := buildEncryptRuleStatements(target)
	if err != nil {
		t.Fatalf("buildEncryptRuleStatements returned an error: %v", err)
	}
	statement := statements["users"]
	expectedParts := []string{
		"{ACTION} ENCRYPT RULE `users`",
		"NAME=`email`",
		"CIPHER=`email`",
		"LIKE_QUERY_COLUMN=`email@@@`",
		"ENCRYPT_ALGORITHM(TYPE(NAME='AES_LIKE', PROPERTIES('aes-key-value'='secret', 'key-id'=5)))",
		"LIKE_QUERY_ALGORITHM(TYPE(NAME='AES.ENCRYPT.LIKE.FIXTURE', PROPERTIES('aes-key-value'='secret')))",
	}
	for _, part := range expectedParts {
		if !strings.Contains(statement, part) {
			t.Fatalf("statement %q does not contain %q", statement, part)
		}
	}
}

func TestBuildMaskRuleStatements(t *testing.T) {
	target := proxyApplyTarget{
		MaskTables: map[string]any{
			"users": map[string]any{
				"columns": map[string]map[string]any{
					"phone": {
						"maskAlgorithm": "mask_1",
					},
				},
			},
		},
		MaskAlgorithms: map[string]any{
			"mask_1": map[string]any{
				"type": "MASK_FIRST_N_LAST_M",
				"props": map[string]any{
					"first-n":      int64(3),
					"last-m":       int64(4),
					"replace-char": "*",
				},
			},
		},
	}

	statements, err := buildMaskRuleStatements(target)
	if err != nil {
		t.Fatalf("buildMaskRuleStatements returned an error: %v", err)
	}
	statement := statements["users"]
	expectedParts := []string{
		"{ACTION} MASK RULE `users`",
		"NAME=`phone`",
		"TYPE(NAME='MASK_FIRST_N_LAST_M'",
		"'first-n'=3",
		"'last-m'=4",
		"'replace-char'='*'",
	}
	for _, part := range expectedParts {
		if !strings.Contains(statement, part) {
			t.Fatalf("statement %q does not contain %q", statement, part)
		}
	}
}

func TestBuildEncryptRuleStatementsRejectsMissingAlgorithm(t *testing.T) {
	target := proxyApplyTarget{
		EncryptTables: map[string]any{
			"users": map[string]any{
				"columns": map[string]map[string]any{
					"email": {
						"cipher": map[string]string{
							"encryptorName": "missing",
							"name":          "email",
						},
					},
				},
			},
		},
		Encryptors: map[string]any{},
	}
	if _, err := buildEncryptRuleStatements(target); err == nil {
		t.Fatal("expected missing algorithm to return an error")
	}
}
