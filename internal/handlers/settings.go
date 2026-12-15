package handlers

import (
	"net/http"
	"net/url"
	"strings"

	"github.com/gin-gonic/gin"
	"mimo-webui/internal/db"
	"mimo-webui/internal/middleware"
)

var allowedSettings = map[string]bool{
	"base_url":      true,
	"api_key":       true,
	"model_version": true,
}

// GetSettings returns all settings for the authenticated user.
func GetSettings(database *db.DB) gin.HandlerFunc {
	return func(c *gin.Context) {
		user := middleware.GetAuthUser(c)
		settings, err := db.GetSettings(c.Request.Context(), database, user.UserID)
		if err != nil {
			c.JSON(http.StatusInternalServerError, gin.H{"error": "failed to get settings"})
			return
		}
		c.JSON(http.StatusOK, settings)
	}
}

// UpdateSettings updates settings for the authenticated user.
func UpdateSettings(database *db.DB) gin.HandlerFunc {
	return func(c *gin.Context) {
		user := middleware.GetAuthUser(c)

		var body map[string]string
		if err := c.ShouldBindJSON(&body); err != nil {
			c.JSON(http.StatusBadRequest, gin.H{"error": "invalid request body"})
			return
		}

		// Validate all entries before persisting any changes
		cleaned := make(map[string]string, len(body))
		for name, value := range body {
			if !allowedSettings[name] {
				c.JSON(http.StatusBadRequest, gin.H{"error": "不支持的配置项: " + name})
				return
			}
			val := strings.TrimSpace(value)
			if name == "base_url" && val != "" {
				u, err := url.ParseRequestURI(val)
				if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
					c.JSON(http.StatusBadRequest, gin.H{"error": "base_url 必须是有效的 http 或 https 地址"})
					return
				}
			}
			cleaned[name] = val
		}

		for name, val := range cleaned {
			if err := db.SetSetting(c.Request.Context(), database, user.UserID, name, val); err != nil {
				c.JSON(http.StatusInternalServerError, gin.H{"error": "failed to save setting: " + name})
				return
			}
		}

		c.JSON(http.StatusOK, gin.H{"ok": true})
	}
}
