package api

import (
	"data-safe/app/global/variable"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"
)

func TestQrcodeReturnsSameOriginStaticURL(t *testing.T) {
	gin.SetMode(gin.TestMode)
	recorder := httptest.NewRecorder()
	context, _ := gin.CreateTestContext(recorder)
	context.Request = httptest.NewRequest(http.MethodGet, "https://192.168.0.34:8089/admin/qrcode", nil)
	(&Machine{}).Qrcode(context)
	if recorder.Code != http.StatusOK {
		t.Fatalf("status = %d, body = %s", recorder.Code, recorder.Body.String())
	}
	var payload struct {
		Data struct {
			URL string `json:"url"`
		} `json:"data"`
	}
	if err := json.Unmarshal(recorder.Body.Bytes(), &payload); err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(payload.Data.URL, "/static/"+variable.Project+"_qrcode.png?v=") {
		t.Fatalf("unexpected QR URL: %q", payload.Data.URL)
	}
	if strings.HasPrefix(payload.Data.URL, "http://") || strings.Contains(payload.Data.URL, "192.168.0.34") {
		t.Fatalf("QR URL must stay same-origin: %q", payload.Data.URL)
	}
	if _, err := os.Stat(filepath.Join("/tmp", variable.Project+"_qrcode.png")); err != nil {
		t.Fatalf("QR file was not generated: %v", err)
	}
	t.Cleanup(func() { _ = os.Remove(filepath.Join("/tmp", variable.Project+"_qrcode.png")) })
}
