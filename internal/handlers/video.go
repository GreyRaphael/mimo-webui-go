package handlers

import (
	"encoding/json"
	"net/http"

	"github.com/gin-gonic/gin"
	"mimo-webui/internal/db"
	"mimo-webui/internal/middleware"
	"mimo-webui/internal/mimo"
)

// videoRequest is the JSON body for the video understanding endpoint.
type videoRequest struct {
	FileID          string   `json:"file_id"`
	URL             string   `json:"url"`
	Prompt          string   `json:"prompt"`
	Stream          bool     `json:"stream"`
	FPS             *float32 `json:"fps"`
	MediaResolution *string  `json:"media_resolution"`
}

// VideoUnderstandingHandler returns a handler that sends a video to the MiMo
// API for understanding, optionally streaming the response via SSE.
func VideoUnderstandingHandler(database *db.DB, uploadDir string) gin.HandlerFunc {
	return func(c *gin.Context) {
		user := middleware.GetAuthUser(c)
		sess, err := getMiMoSession(database, user.UserID)
		if err != nil {
			c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
			return
		}
		var req videoRequest
		if err := c.ShouldBindJSON(&req); err != nil {
			c.JSON(http.StatusBadRequest, gin.H{"error": "invalid request body: " + err.Error()})
			return
		}

		url := req.URL
		if req.FileID != "" {
			path := findUploadPath(uploadDir, req.FileID)
			if path == "" {
				c.JSON(http.StatusBadRequest, gin.H{"error": "file not found for id: " + req.FileID})
				return
			}
			dataURI, err := mimo.FileToBase64DataURI(path)
			if err != nil {
				c.JSON(http.StatusInternalServerError, gin.H{"error": "read file: " + err.Error()})
				return
			}
			url = dataURI
		}
		if url == "" {
			c.JSON(http.StatusBadRequest, gin.H{"error": "either file_id or url is required"})
			return
		}

		mediaPart := mimo.ContentPart{
			Type:     "video_url",
			VideoURL: &mimo.VideoURLObj{URL: url},
		}
		if req.FPS != nil {
			fps64 := float64(*req.FPS)
			mediaPart.FPS = &fps64
		}
		if req.MediaResolution != nil {
			mediaPart.MediaRes = req.MediaResolution
		}

		textPart := mimo.ContentPart{Type: "text", Text: req.Prompt}

		systemMsg := mimo.Message{Role: "system", Content: mimo.TextContent("You are a helpful assistant that can understand videos.")}
		userMsg := mimo.Message{Role: "user", Content: mimo.MultiContent([]mimo.ContentPart{mediaPart, textPart})}
		messages := []mimo.Message{systemMsg, userMsg}

		resp, err := sess.Client.ChatCompletion(c.Request.Context(), sess.ModelVersion, messages, req.Stream, nil)
		if err != nil {
			c.JSON(http.StatusInternalServerError, gin.H{"error": "chat completion: " + err.Error()})
			return
		}
		defer resp.Body.Close()

		if req.Stream {
			flusher, ok := setupSSE(c)
			if !ok {
				return
			}
			relaySSEStream(c.Writer, flusher, resp.Body, nil, nil)
			return
		}

		var chatResp mimo.ChatResponse
		if err := json.NewDecoder(resp.Body).Decode(&chatResp); err != nil {
			c.JSON(http.StatusInternalServerError, gin.H{"error": "decode response: " + err.Error()})
			return
		}
		c.JSON(http.StatusOK, chatResp)
	}
}
