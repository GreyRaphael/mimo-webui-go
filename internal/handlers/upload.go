package handlers

import (
	"errors"
	"fmt"
	"io"
	"mime/multipart"
	"net/http"
	"os"
	"path/filepath"
	"strings"

	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
)

var allowedExtMIME = map[string]string{
	".mp3":  "audio/mpeg",
	".wav":  "audio/wav",
	".ogg":  "audio/ogg",
	".flac": "audio/flac",
	".m4a":  "audio/mp4",
	".aac":  "audio/aac",
	".wma":  "audio/x-ms-wma",
	".mp4":  "video/mp4",
	".webm": "video/webm",
	".mov":  "video/quicktime",
	".avi":  "video/x-msvideo",
	".mkv":  "video/x-matroska",
	".wmv":  "video/x-ms-wmv",
	".flv":  "video/x-flv",
	".jpg":  "image/jpeg",
	".jpeg": "image/jpeg",
	".png":  "image/png",
	".gif":  "image/gif",
	".webp": "image/webp",
	".bmp":  "image/bmp",
}

// UploadHandler returns a gin.HandlerFunc that handles file uploads.
func UploadHandler(uploadDir string, maxImageMB, maxAudioMB, maxVideoMB int) gin.HandlerFunc {
	maxOverallMB := maxImageMB
	if maxAudioMB > maxOverallMB {
		maxOverallMB = maxAudioMB
	}
	if maxVideoMB > maxOverallMB {
		maxOverallMB = maxVideoMB
	}
	if maxOverallMB < 1 {
		maxOverallMB = 1
	}
	maxBodyBytes := int64(maxOverallMB)*1024*1024 + 1024*1024

	return func(c *gin.Context) {
		c.Request.Body = http.MaxBytesReader(c.Writer, c.Request.Body, maxBodyBytes)

		file, header, err := c.Request.FormFile("file")
		if err != nil {
			var maxBytesErr *http.MaxBytesError
			if errors.As(err, &maxBytesErr) {
				c.JSON(http.StatusRequestEntityTooLarge, gin.H{"error": "文件大小超过允许上限"})
				return
			}
			c.JSON(http.StatusBadRequest, gin.H{"error": "缺少文件"})
			return
		}
		defer file.Close()

		// Detect MIME type via whitelist extension first, then sniff file header
		mimeType := detectMIME(header, file)

		// Seek back to start
		if _, err := file.Seek(0, io.SeekStart); err != nil {
			c.JSON(http.StatusInternalServerError, gin.H{"error": "读取文件失败"})
			return
		}

		// Explicitly reject SVG regardless of detection path
		if strings.Contains(strings.ToLower(mimeType), "svg") {
			c.JSON(http.StatusBadRequest, gin.H{"error": fmt.Sprintf("不支持的文件类型: %s", mimeType)})
			return
		}

		// Determine size limit
		var maxBytes int64
		switch {
		case strings.HasPrefix(mimeType, "image/"):
			maxBytes = int64(maxImageMB) * 1024 * 1024
		case strings.HasPrefix(mimeType, "audio/"):
			maxBytes = int64(maxAudioMB) * 1024 * 1024
		case strings.HasPrefix(mimeType, "video/"):
			maxBytes = int64(maxVideoMB) * 1024 * 1024
		default:
			c.JSON(http.StatusBadRequest, gin.H{"error": fmt.Sprintf("不支持的文件类型: %s", mimeType)})
			return
		}

		if header.Size > maxBytes {
			c.JSON(http.StatusRequestEntityTooLarge, gin.H{
				"error": fmt.Sprintf("文件大小 %d MB 超过限制 %d MB", header.Size/(1024*1024), maxBytes/(1024*1024)),
			})
			return
		}

		// Generate UUID and save with validated extension
		fileID := uuid.New().String()
		ext := safeExtension(header.Filename, mimeType)
		savePath := filepath.Join(uploadDir, fileID+ext)

		if err := c.SaveUploadedFile(header, savePath); err != nil {
			c.JSON(http.StatusInternalServerError, gin.H{"error": "保存文件失败"})
			return
		}

		c.JSON(http.StatusOK, gin.H{
			"file_id":    fileID,
			"mime_type":  mimeType,
			"size_bytes": header.Size,
		})
	}
}

// detectMIME detects MIME type from whitelisted extension or file content header.
func detectMIME(header *multipart.FileHeader, file multipart.File) string {
	ext := strings.ToLower(filepath.Ext(header.Filename))
	if mimeType, ok := allowedExtMIME[ext]; ok {
		return mimeType
	}

	// Fallback: content-based sniffing
	buf := make([]byte, 512)
	n, _ := io.ReadFull(file, buf)
	if n > 0 {
		return http.DetectContentType(buf[:n])
	}
	return "application/octet-stream"
}

func safeExtension(filename, mimeType string) string {
	ext := strings.ToLower(filepath.Ext(filename))
	if _, ok := allowedExtMIME[ext]; ok {
		return ext
	}
	return extensionFromMime(mimeType)
}

// extensionFromMime returns a default file extension for a given MIME type.
func extensionFromMime(mime string) string {
	switch {
	case strings.HasPrefix(mime, "image/jpeg"):
		return ".jpg"
	case strings.HasPrefix(mime, "image/png"):
		return ".png"
	case strings.HasPrefix(mime, "image/gif"):
		return ".gif"
	case strings.HasPrefix(mime, "image/webp"):
		return ".webp"
	case strings.HasPrefix(mime, "image/bmp"):
		return ".bmp"
	case strings.HasPrefix(mime, "audio/mpeg"):
		return ".mp3"
	case strings.HasPrefix(mime, "audio/wav"), strings.HasPrefix(mime, "audio/wave"):
		return ".wav"
	case strings.HasPrefix(mime, "audio/ogg"):
		return ".ogg"
	case strings.HasPrefix(mime, "audio/mp4"):
		return ".m4a"
	case strings.HasPrefix(mime, "video/mp4"):
		return ".mp4"
	case strings.HasPrefix(mime, "video/webm"):
		return ".webm"
	case strings.HasPrefix(mime, "video/quicktime"):
		return ".mov"
	case strings.HasPrefix(mime, "video/avi"), strings.HasPrefix(mime, "video/x-msvideo"):
		return ".avi"
	default:
		return ""
	}
}

// findUploadPath validates fileID as a UUID and looks up the exact file in uploadDir.
func findUploadPath(uploadDir, fileID string) string {
	if _, err := uuid.Parse(fileID); err != nil {
		return ""
	}
	entries, err := os.ReadDir(uploadDir)
	if err != nil {
		return ""
	}
	prefix := fileID + "."
	for _, e := range entries {
		if e.IsDir() {
			continue
		}
		name := e.Name()
		if name == fileID || strings.HasPrefix(name, prefix) {
			return filepath.Join(uploadDir, name)
		}
	}
	return ""
}

// MediaServeHandler returns a handler that serves uploaded files by file_id.
func MediaServeHandler(uploadDir string) gin.HandlerFunc {
	return func(c *gin.Context) {
		fileID := c.Param("file_id")
		if _, err := uuid.Parse(fileID); err != nil {
			c.JSON(http.StatusBadRequest, gin.H{"error": "invalid file_id"})
			return
		}
		path := findUploadPath(uploadDir, fileID)
		if path == "" {
			c.JSON(http.StatusNotFound, gin.H{"error": "file not found"})
			return
		}
		c.Header("X-Content-Type-Options", "nosniff")
		c.File(path)
	}
}
