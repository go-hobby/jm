package api

import (
	"bytes"
	"data-safe/app/global/variable"
	"data-safe/app/model"
	"data-safe/migrations"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"
	"github.com/glebarez/sqlite"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"
)

type tlsAPIResponse struct {
	Code int             `json:"code"`
	Msg  string          `json:"msg"`
	Data json.RawMessage `json:"data"`
}

func setupTLSAPITest(t *testing.T) {
	t.Helper()
	gin.SetMode(gin.TestMode)
	managedDir := t.TempDir()
	t.Setenv("JM_TLS_MANAGED_DIR", managedDir)
	t.Setenv("JM_TLS_CA_CERT", filepath.Join(managedDir, "missing-ca.crt"))
	t.Setenv("JM_TLS_CA_KEY", filepath.Join(managedDir, "missing-ca.key"))

	db, err := gorm.Open(sqlite.Open(filepath.Join(t.TempDir(), "config.db")), &gorm.Config{
		Logger: logger.Default.LogMode(logger.Silent),
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := migrations.Run(db); err != nil {
		t.Fatal(err)
	}
	previousDB := variable.GormDb
	variable.GormDb = db
	t.Cleanup(func() {
		variable.GormDb = previousDB
		if sqlDB, err := db.DB(); err == nil {
			_ = sqlDB.Close()
		}
	})
}

func callTLSAPI(t *testing.T, method, target string, body any, handler gin.HandlerFunc) (tlsAPIResponse, int) {
	t.Helper()
	recorder := httptest.NewRecorder()
	ctx, _ := gin.CreateTestContext(recorder)
	var reader io.Reader = bytes.NewReader(nil)
	if body == nil {
		reader = nil
	} else {
		encoded, err := json.Marshal(body)
		if err != nil {
			t.Fatal(err)
		}
		reader = bytes.NewReader(encoded)
	}
	ctx.Request = httptest.NewRequest(method, target, reader)
	ctx.Request.Header.Set("Content-Type", "application/json")
	handler(ctx)
	var payload tlsAPIResponse
	if err := json.Unmarshal(recorder.Body.Bytes(), &payload); err != nil {
		t.Fatalf("%s %s returned non-JSON response (%d): %s", method, target, recorder.Code, recorder.Body.String())
	}
	return payload, recorder.Code
}

func TestProxyTLSAPICertificateLifecycle(t *testing.T) {
	setupTLSAPITest(t)
	handler := &TLS{}

	createOne, status := callTLSAPI(t, http.MethodPost, "/admin/tls/certificates", map[string]any{
		"action": "generate", "name": "proxy-one", "common_name": "jm frontend",
		"sans": []string{"192.168.0.34", "127.0.0.1", "localhost"}, "days": 30,
	}, handler.CreateCertificate)
	if status != http.StatusOK || createOne.Code != 200 {
		t.Fatalf("create first certificate = %d %+v %s", status, createOne, createOne.Msg)
	}
	var first struct {
		ID int64 `json:"id"`
	}
	if err := json.Unmarshal(createOne.Data, &first); err != nil || first.ID <= 0 {
		t.Fatalf("parse first certificate id: %v data=%s", err, createOne.Data)
	}

	save, status := callTLSAPI(t, http.MethodPut, "/admin/tls/settings", map[string]any{
		"frontend_certificate_id":  first.ID,
		"frontend_allow_plaintext": false, "frontend_min_version": "1.3",
	}, handler.SaveSettings)
	if status != http.StatusOK || save.Code != 200 {
		t.Fatalf("save TLS settings = %d %+v %s", status, save, save.Msg)
	}
	stored, err := model.LoadTLSSetting()
	if err != nil || stored.FrontendConfigured != 1 || stored.FrontendCertificateID != first.ID ||
		stored.FrontendAllowPlaintext != 0 || stored.FrontendMinVersion != "TLSv1.3" {
		t.Fatalf("stored TLS setting = %+v err=%v", stored, err)
	}

	overview, status := callTLSAPI(t, http.MethodGet, "/admin/tls", nil, handler.Overview)
	if status != http.StatusOK || overview.Code != 200 {
		t.Fatalf("overview = %d %+v", status, overview)
	}
	var overviewData struct {
		List []struct {
			ID              int64  `json:"id"`
			KeyPath         string `json:"key_path"`
			ActiveFrontend  bool   `json:"active_frontend"`
			Fingerprint     string `json:"fingerprint"`
			CertificatePath string `json:"cert_path"`
		} `json:"list"`
		Settings map[string]any `json:"settings"`
	}
	if err := json.Unmarshal(overview.Data, &overviewData); err != nil {
		t.Fatal(err)
	}
	if len(overviewData.List) != 1 || overviewData.List[0].ID != first.ID || !overviewData.List[0].ActiveFrontend {
		t.Fatalf("overview certificate state = %+v", overviewData.List)
	}
	if overviewData.List[0].Fingerprint == "" || overviewData.List[0].CertificatePath == "" {
		t.Fatalf("overview missed certificate metadata: %+v", overviewData.List[0])
	}
	if overviewData.List[0].KeyPath != "" || strings.Contains(string(overview.Data), "key_path") {
		t.Fatalf("overview exposed private key path: %s", overview.Data)
	}
	if len(overviewData.Settings) != 3 {
		t.Fatalf("overview settings should contain only MySQL proxy TLS fields: %#v", overviewData.Settings)
	}
	if strings.Contains(string(overview.Data), `"env"`) ||
		strings.Contains(string(overview.Data), "JM_FRONTEND_TLS") {
		t.Fatalf("overview still exposes environment fallback settings: %s", overview.Data)
	}
	if strings.Contains(strings.ToLower(string(overview.Data)), "management") {
		t.Fatalf("overview contains DataSafe management listener settings: %s", overview.Data)
	}

	detail, status := callTLSAPI(t, http.MethodGet,
		"/admin/tls/certificates/detail?id="+url.QueryEscape(fmt.Sprint(first.ID)), nil, handler.CertificateDetail)
	if status != http.StatusOK || detail.Code != 200 {
		t.Fatalf("detail = %d %+v", status, detail)
	}
	if !bytes.Contains(detail.Data, []byte(`"cert_pem"`)) ||
		bytes.Contains(detail.Data, []byte("PRIVATE KEY")) ||
		bytes.Contains(detail.Data, []byte(`"key_pem"`)) ||
		bytes.Contains(detail.Data, []byte(`"key_path"`)) {
		t.Fatalf("certificate detail leaked private key material: %s", detail.Data)
	}

	deleteActive, status := callTLSAPI(t, http.MethodDelete,
		"/admin/tls/certificates?id="+url.QueryEscape(fmt.Sprint(first.ID)), nil, handler.DeleteCertificate)
	if status != http.StatusBadRequest || deleteActive.Code == 200 {
		t.Fatalf("deleting active certificate should fail: %d %+v", status, deleteActive)
	}

	certOne, err := model.FindTLSCertificate(first.ID)
	if err != nil {
		t.Fatal(err)
	}
	certPEM, err := os.ReadFile(certOne.CertPath)
	if err != nil {
		t.Fatal(err)
	}
	keyPEM, err := os.ReadFile(certOne.KeyPath)
	if err != nil {
		t.Fatal(err)
	}
	upload, status := callTLSAPI(t, http.MethodPost, "/admin/tls/certificates", map[string]any{
		"action": "upload", "name": "proxy-uploaded",
		"cert_pem": string(certPEM), "key_pem": string(keyPEM),
	}, handler.CreateCertificate)
	if status != http.StatusOK || upload.Code != 200 {
		t.Fatalf("upload certificate = %d %+v %s", status, upload, upload.Msg)
	}
	var uploaded struct {
		ID int64 `json:"id"`
	}
	if err := json.Unmarshal(upload.Data, &uploaded); err != nil || uploaded.ID <= 0 {
		t.Fatalf("parse uploaded certificate id: %v data=%s", err, upload.Data)
	}

	existingDir := t.TempDir()
	existingCertPath := filepath.Join(existingDir, "existing.crt")
	existingKeyPath := filepath.Join(existingDir, "existing.key")
	existingCAPath := filepath.Join(existingDir, "existing-ca.crt")
	if err := os.WriteFile(existingCertPath, certPEM, 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(existingKeyPath, keyPEM, 0o600); err != nil {
		t.Fatal(err)
	}
	caPEM, err := os.ReadFile(certOne.CAPath)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(existingCAPath, caPEM, 0o644); err != nil {
		t.Fatal(err)
	}
	pathRef, status := callTLSAPI(t, http.MethodPost, "/admin/tls/certificates", map[string]any{
		"action": "path", "name": "proxy-existing",
		"cert_path": existingCertPath, "key_path": existingKeyPath, "ca_path": existingCAPath,
	}, handler.CreateCertificate)
	if status != http.StatusOK || pathRef.Code != 200 {
		t.Fatalf("reference existing certificate = %d %+v %s", status, pathRef, pathRef.Msg)
	}
	var existing struct {
		ID int64 `json:"id"`
	}
	if err := json.Unmarshal(pathRef.Data, &existing); err != nil || existing.ID <= 0 {
		t.Fatalf("parse existing certificate id: %v data=%s", err, pathRef.Data)
	}

	switchSave, status := callTLSAPI(t, http.MethodPut, "/admin/tls/settings", map[string]any{
		"frontend_certificate_id":  uploaded.ID,
		"frontend_allow_plaintext": true, "frontend_min_version": "TLSv1.2",
	}, handler.SaveSettings)
	if status != http.StatusOK || switchSave.Code != 200 {
		t.Fatalf("switch TLS certificate = %d %+v %s", status, switchSave, switchSave.Msg)
	}

	deleteOld, status := callTLSAPI(t, http.MethodDelete,
		"/admin/tls/certificates?id="+url.QueryEscape(fmt.Sprint(first.ID)), nil, handler.DeleteCertificate)
	if status != http.StatusOK || deleteOld.Code != 200 {
		t.Fatalf("delete inactive managed certificate = %d %+v %s", status, deleteOld, deleteOld.Msg)
	}
	if _, err := os.Stat(certOne.CertPath); !os.IsNotExist(err) {
		t.Fatalf("managed certificate file should be removed, stat error = %v", err)
	}

	deletePathRef, status := callTLSAPI(t, http.MethodDelete,
		"/admin/tls/certificates?id="+url.QueryEscape(fmt.Sprint(existing.ID)), nil, handler.DeleteCertificate)
	if status != http.StatusOK || deletePathRef.Code != 200 {
		t.Fatalf("delete existing-path reference = %d %+v %s", status, deletePathRef, deletePathRef.Msg)
	}
	for _, path := range []string{existingCertPath, existingKeyPath, existingCAPath} {
		if _, err := os.Stat(path); err != nil {
			t.Fatalf("deleting an existing-path reference must preserve %s: %v", path, err)
		}
	}
}

func TestProxyTLSAPIRejectsInvalidInputs(t *testing.T) {
	setupTLSAPITest(t)
	handler := &TLS{}

	badPath, status := callTLSAPI(t, http.MethodPost, "/admin/tls/certificates", map[string]any{
		"action": "path", "name": "relative", "cert_path": "relative.crt", "key_path": "/tmp/key.pem",
	}, handler.CreateCertificate)
	if status != http.StatusBadRequest || badPath.Code == 200 {
		t.Fatalf("relative certificate path should be rejected: %d %+v", status, badPath)
	}

	invalidVersion, status := callTLSAPI(t, http.MethodPut, "/admin/tls/settings", map[string]any{
		"frontend_certificate_id":  0,
		"frontend_allow_plaintext": false, "frontend_min_version": "TLSv1.0",
	}, handler.SaveSettings)
	if status != http.StatusOK || invalidVersion.Code != 200 {
		t.Fatalf("save settings should normalize unsupported versions: %d %+v", status, invalidVersion)
	}
	stored, err := model.LoadTLSSetting()
	if err != nil || stored.FrontendMinVersion != model.DefaultTLSMinVersion || stored.FrontendAllowPlaintext != 1 {
		t.Fatalf("normalized TLS setting = %+v err=%v", stored, err)
	}
}
