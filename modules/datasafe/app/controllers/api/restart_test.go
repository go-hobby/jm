package api

import (
	"data-safe/app/model"
	"fmt"
	"strings"
	"testing"
)

func TestAddEncryptorAlgorithmCreatesVirtualLikeEncryptor(t *testing.T) {
	tests := []struct {
		value    string
		wantName string
	}{
		{value: "AES_LIKE", wantName: "aes_encryptor_5"},
		{value: "SM4_LIKE", wantName: "sm4_encryptor_6"},
		{value: "RC4_LIKE", wantName: "rc4_encryptor_7"},
	}
	for _, tt := range tests {
		t.Run(tt.value, func(t *testing.T) {
			id := int64(0)
			switch tt.value {
			case "AES_LIKE":
				id = 5
			case "SM4_LIKE":
				id = 6
			case "RC4_LIKE":
				id = 7
			}
			encryptors := make(map[string]any)
			addEncryptorAlgorithm(encryptors, &model.CnfAlgoModel{ID: id, Value: tt.value, Keys: "0123456789abcdef"})

			if _, exists := encryptors["like_encryptor_"+fmt.Sprint(id)]; !exists {
				t.Fatalf("%s should declare a virtual LIKE query encryptor", tt.value)
			}
			if _, exists := encryptors[tt.wantName]; !exists {
				t.Fatalf("missing encryptor %q", tt.wantName)
			}
		})
	}
}

func TestBuildProxyUsersMapsOneAccountToMultipleDataSources(t *testing.T) {
	sphereData := []*model.ShardingSphereList{
		{Username: "icc_multi", Password: "secret", DataSourceIds: []int64{1, 2}},
	}
	dataSourceMap := map[int64]*model.CnfDataSourceModel{
		1: {Name: "srun4k"},
		2: {Name: "ssconfig"},
	}
	users, mappings := buildProxyUsers(sphereData, dataSourceMap)
	if len(users) != 1 || users[0].User != "icc_multi" || users[0].Password != "secret" {
		t.Fatalf("proxy users = %#v", users)
	}
	for _, expected := range []string{
		"icc_multi@%=information_schema",
		"icc_multi@%=mysql",
		"icc_multi@%=srun4k",
		"icc_multi@%=ssconfig",
	} {
		if !strings.Contains(mappings, expected) {
			t.Fatalf("user database mappings %q do not contain %q", mappings, expected)
		}
	}
}
