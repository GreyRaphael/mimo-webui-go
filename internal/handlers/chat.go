package handlers

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"io"
	"log"
	"net/http"
	"strings"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/google/uuid"

	"mimo-webui/internal/db"
	"mimo-webui/internal/middleware"
	"mimo-webui/internal/mimo"
)

// CreateSession creates a new chat session.
func CreateSession(database *db.DB) gin.HandlerFunc {
	return func(c *gin.Context) {
		var req struct {
			Title string `json:"title"`
			Model string `json:"model"`
		}
		if err := c.ShouldBindJSON(&req); err != nil {
			c.JSON(http.StatusBadRequest, gin.H{"error": "invalid request body"})
			return
		}

		if req.Model == "" {
			req.Model = "mimo-v2.5"
		}

		user := middleware.GetAuthUser(c)
		id := uuid.New().String()

		var title *string
		if req.Title != "" {
			title = &req.Title
		}

		if err := db.CreateSession(c.Request.Context(), database, id, user.UserID, title, req.Model); err != nil {
			c.JSON(http.StatusInternalServerError, gin.H{"error": "failed to create session"})
			return
		}

		c.JSON(http.StatusOK, gin.H{
			"id":    id,
			"title": title,
			"model": req.Model,
		})
	}
}

// ListSessions returns all sessions for the authenticated user.
func ListSessions(database *db.DB) gin.HandlerFunc {
	return func(c *gin.Context) {
		user := middleware.GetAuthUser(c)

		sessions, err := db.ListSessions(c.Request.Context(), database, user.UserID)
		if err != nil {
			c.JSON(http.StatusInternalServerError, gin.H{"error": "failed to list sessions"})
			return
		}

		c.JSON(http.StatusOK, sessions)
	}
}

// DeleteSession deletes a session owned by the authenticated user.
func DeleteSession(database *db.DB) gin.HandlerFunc {
	return func(c *gin.Context) {
		sessionID := c.Param("session_id")
		user := middleware.GetAuthUser(c)

		if err := db.DeleteSession(c.Request.Context(), database, sessionID, user.UserID); err != nil {
			if errors.Is(err, sql.ErrNoRows) {
				c.JSON(http.StatusNotFound, gin.H{"error": "session not found"})
			} else {
				c.JSON(http.StatusInternalServerError, gin.H{"error": "failed to delete session"})
			}
			return
		}

		c.Status(http.StatusNoContent)
	}
}

// GenerateTitle calls MiMo API to generate a concise session title based on
// the first user message, then updates the session in DB.
func GenerateTitle(database *db.DB) gin.HandlerFunc {
	return func(c *gin.Context) {
		sessionID := c.Param("session_id")
		user := middleware.GetAuthUser(c)
		sess, err := getMiMoSession(database, user.UserID)
		if err != nil {
			c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
			return
		}

		session, err := db.GetSession(c.Request.Context(), database, sessionID)
		if err != nil || session == nil || session.UserID != user.UserID {
			c.JSON(http.StatusNotFound, gin.H{"error": "session not found"})
			return
		}

		// Get the first user message
		firstUserMsg, err := db.GetFirstUserMessage(c.Request.Context(), database, sessionID)
		if err != nil {
			c.JSON(http.StatusInternalServerError, gin.H{"error": "failed to load messages"})
			return
		}
		if firstUserMsg == "" {
			c.JSON(http.StatusBadRequest, gin.H{"error": "no user message found"})
			return
		}

		// Truncate long message before generating title
		msgForTitle := firstUserMsg
		if runes := []rune(msgForTitle); len(runes) > 500 {
			msgForTitle = string(runes[:500])
		}

		// Call MiMo API to generate title
		prompt := "请根据以下对话内容生成一个简短的标题（不超过15个字），只输出标题本身，不要任何标点符号或额外文字：\n\n" + msgForTitle
		messages := []mimo.Message{
			{Role: "user", Content: mimo.TextContent(prompt)},
		}

		titleCtx, cancel := context.WithTimeout(c.Request.Context(), 30*time.Second)
		defer cancel()
		resp, err := sess.Client.ChatCompletion(titleCtx, sess.ModelVersion, messages, false, nil)
		if err != nil {
			c.JSON(http.StatusInternalServerError, gin.H{"error": "failed to generate title"})
			return
		}
		defer resp.Body.Close()

		var chatResp mimo.ChatResponse
		if err := json.NewDecoder(resp.Body).Decode(&chatResp); err != nil {
			c.JSON(http.StatusInternalServerError, gin.H{"error": "failed to parse response"})
			return
		}

		title := ""
		if len(chatResp.Choices) > 0 && chatResp.Choices[0].Message != nil && chatResp.Choices[0].Message.Content != nil {
			title = strings.TrimSpace(*chatResp.Choices[0].Message.Content)
			// Remove surrounding quotes if any
			title = strings.Trim(title, "\"'「」\u201c\u201d\u2018\u2019")
		}

		if title == "" {
			// Fallback: use first 15 chars of user message
			runes := []rune(firstUserMsg)
			if len(runes) > 15 {
				title = string(runes[:15]) + "..."
			} else {
				title = firstUserMsg
			}
		}

		titlePtr := &title
		if err := db.UpdateSessionTitle(c.Request.Context(), database, sessionID, titlePtr); err != nil {
			c.JSON(http.StatusInternalServerError, gin.H{"error": "failed to update title"})
			return
		}

		c.JSON(http.StatusOK, gin.H{"title": title})
	}
}

// SendMessage sends a message to a chat session and returns the assistant's response.
func SendMessage(database *db.DB, uploadDir string) gin.HandlerFunc {
	return func(c *gin.Context) {
		sessionID := c.Param("session_id")

		var req struct {
			Content   string `json:"content"`
			MediaURL  string `json:"media_url"`
			MediaType string `json:"media_type"`
			Stream    bool   `json:"stream"`
		}
		if err := c.ShouldBindJSON(&req); err != nil {
			c.JSON(http.StatusBadRequest, gin.H{"error": "invalid request body"})
			return
		}
		if strings.TrimSpace(req.Content) == "" && req.MediaURL == "" {
			c.JSON(http.StatusBadRequest, gin.H{"error": "消息内容不能为空"})
			return
		}

		user := middleware.GetAuthUser(c)
		sess, err := getMiMoSession(database, user.UserID)
		if err != nil {
			c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
			return
		}

		// Verify session ownership.
		session, err := db.GetSession(c.Request.Context(), database, sessionID)
		if err != nil || session == nil || session.UserID != user.UserID {
			c.JSON(http.StatusNotFound, gin.H{"error": "session not found"})
			return
		}

		// Save user message to DB.
		var contentPtr, mediaTypePtr, mediaURLPtr *string
		if req.Content != "" {
			contentPtr = &req.Content
		}
		if req.MediaType != "" {
			mediaTypePtr = &req.MediaType
		}
		// The frontend sends media_url = file_id (UUID).
		// Save web-accessible URL for display, and resolve actual path for API.
		if req.MediaURL != "" {
			apiPath := "/api/media/" + req.MediaURL
			mediaURLPtr = &apiPath
		}

		if _, err := db.CreateMessage(c.Request.Context(), database, sessionID, "user", contentPtr, mediaTypePtr, mediaURLPtr, nil); err != nil {
			c.JSON(http.StatusInternalServerError, gin.H{"error": "failed to save message"})
			return
		}

		// Load recent messages from DB to build conversation context.
		recentMsgs, err := db.ListMessages(c.Request.Context(), database, sessionID, 20)
		if err != nil {
			c.JSON(http.StatusInternalServerError, gin.H{"error": "failed to load messages"})
			return
		}

		// Build mimo.Message slice with system prompt.
		systemMsg := mimo.Message{
			Role:    "system",
			Content: mimo.TextContent("You are MiMo, an AI assistant developed by Xiaomi."),
		}
		messages := []mimo.Message{systemMsg}

		for _, m := range recentMsgs {
			msg := mimo.Message{Role: m.Role}
			if m.MediaURL != nil && *m.MediaURL != "" {
				// Build multimodal content parts.
				var parts []mimo.ContentPart
				if m.Content != nil && *m.Content != "" {
					parts = append(parts, mimo.ContentPart{Type: "text", Text: *m.Content})
				}

				mediaType := ""
				if m.MediaType != nil {
					mediaType = *m.MediaType
				}

				mediaURL := *m.MediaURL
				mediaResolved := false
				if strings.HasPrefix(mediaURL, "http://") || strings.HasPrefix(mediaURL, "https://") || strings.HasPrefix(mediaURL, "data:") {
					mediaResolved = true
				} else {
					localPath := mediaURL
					if strings.HasPrefix(mediaURL, "/api/media/") {
						fileID := strings.TrimPrefix(mediaURL, "/api/media/")
						localPath = findUploadPath(uploadDir, fileID)
					}
					if localPath != "" {
						if dataURI, err := mimo.FileToBase64DataURI(localPath); err == nil {
							mediaURL = dataURI
							mediaResolved = true
						}
					}
				}

				if mediaResolved {
					switch mediaType {
					case "image":
						parts = append(parts, mimo.ContentPart{
							Type:     "image_url",
							ImageURL: &mimo.ImageURLObj{URL: mediaURL},
						})
					case "audio":
						parts = append(parts, mimo.ContentPart{
							Type:       "input_audio",
							InputAudio: &mimo.InputAudioObj{Data: mediaURL},
						})
					case "video":
						parts = append(parts, mimo.ContentPart{
							Type:     "video_url",
							VideoURL: &mimo.VideoURLObj{URL: mediaURL},
						})
					}
				}

				if len(parts) == 0 {
					continue
				}
				msg.Content = mimo.MultiContent(parts)
			} else if m.Content != nil {
				msg.Content = mimo.TextContent(*m.Content)
			} else {
				continue
			}
			messages = append(messages, msg)
		}

		// If the current request has media but wasn't in the last DB message (edge case), handle inline.
		// The user message was already saved above, so it's already in recentMsgs.

		// Call MiMo API with bounded background context (detached from browser connection).
		// If browser navigates away mid-stream, the API continues and message is saved to DB.
		streamCtx, cancel := context.WithTimeout(context.Background(), 10*time.Minute)
		defer cancel()
		resp, err := sess.Client.ChatCompletion(streamCtx, sess.ModelVersion, messages, req.Stream, nil)
		if err != nil {
			c.JSON(http.StatusInternalServerError, gin.H{"error": "failed to call AI API"})
			return
		}
		defer resp.Body.Close()

		if req.Stream {
			flusher, ok := setupSSE(c)
			if !ok {
				return
			}

			var fullContent strings.Builder
			var fullReasoning strings.Builder

			relaySSEStream(c.Writer, flusher, resp.Body,
				func(content string) { fullContent.WriteString(content) },
				func(reasoning string) { fullReasoning.WriteString(reasoning) },
			)

			// Save assistant message after stream completes
			if fullContent.Len() > 0 {
				assistantContent := fullContent.String()
				var reasoningPtr *string
				if fullReasoning.Len() > 0 {
					r := fullReasoning.String()
					reasoningPtr = &r
				}
				if _, err := db.CreateMessage(context.Background(), database, sessionID, "assistant", &assistantContent, nil, nil, reasoningPtr); err != nil {
					log.Printf("[chat] save assistant message: %v", err)
				}
			}
		} else {
			// Non-streaming response.
			bodyBytes, err := io.ReadAll(resp.Body)
			if err != nil {
				c.JSON(http.StatusInternalServerError, gin.H{"error": "failed to read response"})
				return
			}

			var chatResp mimo.ChatResponse
			if err := json.Unmarshal(bodyBytes, &chatResp); err != nil {
				c.JSON(http.StatusInternalServerError, gin.H{"error": "failed to parse response"})
				return
			}

			var assistantContent string
			if len(chatResp.Choices) > 0 && chatResp.Choices[0].Message != nil && chatResp.Choices[0].Message.Content != nil {
				assistantContent = *chatResp.Choices[0].Message.Content
			}

			if assistantContent != "" {
				if _, err := db.CreateMessage(c.Request.Context(), database, sessionID, "assistant", &assistantContent, nil, nil, nil); err != nil {
					log.Printf("[chat] save assistant message: %v", err)
				}
			}

			c.JSON(http.StatusOK, chatResp)
		}
	}
}

// ListMessages returns all messages for a session.
func ListMessages(database *db.DB) gin.HandlerFunc {
	return func(c *gin.Context) {
		sessionID := c.Param("session_id")
		user := middleware.GetAuthUser(c)

		// Verify session ownership before returning messages
		session, err := db.GetSession(c.Request.Context(), database, sessionID)
		if err != nil || session == nil || session.UserID != user.UserID {
			c.JSON(http.StatusNotFound, gin.H{"error": "session not found"})
			return
		}

		msgs, err := db.ListMessages(c.Request.Context(), database, sessionID, 100)
		if err != nil {
			c.JSON(http.StatusInternalServerError, gin.H{"error": "failed to list messages"})
			return
		}

		c.JSON(http.StatusOK, msgs)
	}
}
