package handlers

import (
	"bytes"
	"encoding/json"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"

	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
)

func buildMultipartRequest(t *testing.T, url, fieldName, fileName string, content []byte) *http.Request {
	t.Helper()
	var buf bytes.Buffer
	mw := multipart.NewWriter(&buf)
	fw, err := mw.CreateFormFile(fieldName, fileName)
	if err != nil {
		t.Fatalf("CreateFormFile: %v", err)
	}
	if _, err := fw.Write(content); err != nil {
		t.Fatalf("Write form file: %v", err)
	}
	if err := mw.Close(); err != nil {
		t.Fatalf("Close multipart writer: %v", err)
	}
	req := httptest.NewRequest(http.MethodPost, url, &buf)
	req.Header.Set("Content-Type", mw.FormDataContentType())
	return req
}

func TestUploadHandlerAndMediaServe(t *testing.T) {
	gin.SetMode(gin.TestMode)
	uploadDir := t.TempDir()

	r := gin.New()
	r.POST("/api/upload", UploadHandler(uploadDir, 1, 1, 1))
	r.GET("/api/media/:file_id", MediaServeHandler(uploadDir))

	// 1. Valid PNG upload
	pngBytes := []byte("\x89PNG\r\n\x1a\n\x00\x00\x00\rIHDR")
	req := buildMultipartRequest(t, "/api/upload", "file", "test.png", pngBytes)
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)

	if w.Code != http.StatusOK {
		t.Fatalf("expected 200 for PNG upload, got %d: %s", w.Code, w.Body.String())
	}
	var uploadResp map[string]any
	if err := json.Unmarshal(w.Body.Bytes(), &uploadResp); err != nil {
		t.Fatalf("unmarshal upload response: %v", err)
	}
	if _, exists := uploadResp["temp_path"]; exists {
		t.Fatalf("response must not expose temp_path")
	}
	fileID, _ := uploadResp["file_id"].(string)
	if _, err := uuid.Parse(fileID); err != nil {
		t.Fatalf("expected valid UUID file_id, got %q", fileID)
	}

	// 2. Reject SVG upload
	svgReq := buildMultipartRequest(t, "/api/upload", "file", "xss.svg", []byte(`<svg xmlns="http://www.w3.org/2000/svg"></svg>`))
	svgW := httptest.NewRecorder()
	r.ServeHTTP(svgW, svgReq)
	if svgW.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 for SVG upload, got %d: %s", svgW.Code, svgW.Body.String())
	}

	// 3. Reject oversized upload (> 1MB image + 1MB overhead) with 413
	bigBytes := make([]byte, 3*1024*1024)
	bigReq := buildMultipartRequest(t, "/api/upload", "file", "huge.png", bigBytes)
	bigW := httptest.NewRecorder()
	r.ServeHTTP(bigW, bigReq)
	if bigW.Code != http.StatusRequestEntityTooLarge {
		t.Fatalf("expected 413 for oversized upload, got %d: %s", bigW.Code, bigW.Body.String())
	}

	// 4. MediaServeHandler exact UUID returns 200 with nosniff
	serveReq := httptest.NewRequest(http.MethodGet, "/api/media/"+fileID, nil)
	serveW := httptest.NewRecorder()
	r.ServeHTTP(serveW, serveReq)
	if serveW.Code != http.StatusOK {
		t.Fatalf("expected 200 for valid media serve, got %d", serveW.Code)
	}
	if got := serveW.Header().Get("X-Content-Type-Options"); got != "nosniff" {
		t.Fatalf("expected X-Content-Type-Options=nosniff, got %q", got)
	}

	// 5. Reject prefix / traversal / invalid UUID
	for _, badID := range []string{fileID[:4], "a", "..x", "not-a-uuid"} {
		badReq := httptest.NewRequest(http.MethodGet, "/api/media/"+badID, nil)
		badW := httptest.NewRecorder()
		r.ServeHTTP(badW, badReq)
		if badW.Code != http.StatusBadRequest {
			t.Fatalf("expected 400 for bad file_id %q, got %d", badID, badW.Code)
		}
	}
	traversalReq := httptest.NewRequest(http.MethodGet, "/api/media/..%2Fx", nil)
	traversalW := httptest.NewRecorder()
	r.ServeHTTP(traversalW, traversalReq)
	if traversalW.Code != http.StatusBadRequest && traversalW.Code != http.StatusNotFound {
		t.Fatalf("expected 400 or 404 for traversal file_id, got %d", traversalW.Code)
	}

	// 6. Valid but missing UUID returns 404
	missingReq := httptest.NewRequest(http.MethodGet, "/api/media/"+uuid.New().String(), nil)
	missingW := httptest.NewRecorder()
	r.ServeHTTP(missingW, missingReq)
	if missingW.Code != http.StatusNotFound {
		t.Fatalf("expected 404 for missing UUID, got %d", missingW.Code)
	}

	// 7. Direct findUploadPath rejects prefix even if passed directly
	if p := findUploadPath(uploadDir, fileID[:8]); p != "" {
		t.Fatalf("expected empty path for prefix, got %q", p)
	}
	if p := findUploadPath(uploadDir, fileID); p != filepath.Join(uploadDir, fileID+".png") {
		t.Fatalf("expected %q for exact UUID, got %q", filepath.Join(uploadDir, fileID+".png"), p)
	} else if _, err := os.Stat(p); err != nil {
		t.Fatalf("expected uploaded file to exist at %q: %v", p, err)
	}
}
