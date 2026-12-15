package handlers

import (
	"net/http"

	"github.com/gin-gonic/gin"

	"mimo-webui/internal/auth"
	"mimo-webui/internal/config"
	"mimo-webui/internal/db"
	"mimo-webui/internal/middleware"
)

// LoginPage renders the login page.
func LoginPage() gin.HandlerFunc {
	return func(c *gin.Context) {
		c.HTML(http.StatusOK, "pages/login.html", gin.H{
			"Title": "登录",
		})
	}
}

// RegisterPage renders the registration page.
func RegisterPage() gin.HandlerFunc {
	return func(c *gin.Context) {
		c.HTML(http.StatusOK, "pages/register.html", gin.H{
			"Title": "注册",
		})
	}
}

// LoginHandler authenticates the user and sets a JWT cookie.
func LoginHandler(database *db.DB, cfg config.AuthConfig) gin.HandlerFunc {
	return func(c *gin.Context) {
		username := c.PostForm("username")
		password := c.PostForm("password")

		if username == "" || password == "" {
			c.HTML(http.StatusOK, "pages/login.html", gin.H{
				"Title": "登录",
				"Error": "用户名和密码不能为空",
			})
			return
		}

		user, err := db.GetUserByUsername(c.Request.Context(), database, username)
		if err != nil || user == nil {
			c.HTML(http.StatusOK, "pages/login.html", gin.H{
				"Title":    "登录",
				"Error":    "用户名或密码错误",
				"Username": username,
			})
			return
		}

		if err := auth.CheckPassword(user.PasswordHash, password); err != nil {
			c.HTML(http.StatusOK, "pages/login.html", gin.H{
				"Title":    "登录",
				"Error":    "用户名或密码错误",
				"Username": username,
			})
			return
		}

		token, err := auth.GenerateToken(cfg.JWTSecret, user.ID, user.Username, user.Role, cfg.JWTExpiryHours)
		if err != nil {
			c.HTML(http.StatusOK, "pages/login.html", gin.H{
				"Title":    "登录",
				"Error":    "登录失败，请稍后重试",
				"Username": username,
			})
			return
		}

		_ = db.UpdateLastLogin(c.Request.Context(), database, user.ID)

		// Set Secure flag when the request is HTTPS (direct TLS or behind a
		// reverse proxy that forwards X-Forwarded-Proto), so the cookie is only
		// sent over encrypted channels in production.
		secure := c.Request.TLS != nil || c.GetHeader("X-Forwarded-Proto") == "https"
		c.SetSameSite(http.SameSiteLaxMode)
		c.SetCookie("token", token, cfg.JWTExpiryHours*3600, "/", "", secure, true)
		c.Redirect(http.StatusFound, "/")
	}
}

// LogoutHandler clears the authentication cookie.
func LogoutHandler() gin.HandlerFunc {
	return func(c *gin.Context) {
		secure := c.Request.TLS != nil || c.GetHeader("X-Forwarded-Proto") == "https"
		c.SetSameSite(http.SameSiteLaxMode)
		c.SetCookie("token", "", -1, "/", "", secure, true)
		c.JSON(http.StatusOK, gin.H{"ok": true})
	}
}

// ChangePasswordHandler updates the authenticated user's password.
func ChangePasswordHandler(database *db.DB) gin.HandlerFunc {
	return func(c *gin.Context) {
		var req struct {
			OldPassword string `json:"old_password"`
			NewPassword string `json:"new_password"`
		}
		if err := c.ShouldBindJSON(&req); err != nil {
			c.JSON(http.StatusBadRequest, gin.H{"error": "请求格式错误"})
			return
		}
		if req.OldPassword == "" || req.NewPassword == "" {
			c.JSON(http.StatusBadRequest, gin.H{"error": "原密码和新密码不能为空"})
			return
		}
		if len(req.NewPassword) < 6 {
			c.JSON(http.StatusBadRequest, gin.H{"error": "新密码至少需要 6 位"})
			return
		}
		if len([]byte(req.NewPassword)) > 72 {
			c.JSON(http.StatusBadRequest, gin.H{"error": "新密码长度不能超过 72 字节"})
			return
		}

		authUser := middleware.GetAuthUser(c)
		user, err := db.GetUserByID(c.Request.Context(), database, authUser.UserID)
		if err != nil {
			c.JSON(http.StatusInternalServerError, gin.H{"error": "查询用户失败"})
			return
		}
		if user == nil {
			c.JSON(http.StatusNotFound, gin.H{"error": "用户不存在"})
			return
		}

		if err := auth.CheckPassword(user.PasswordHash, req.OldPassword); err != nil {
			c.JSON(http.StatusBadRequest, gin.H{"error": "原密码错误"})
			return
		}

		hash, err := auth.HashPassword(req.NewPassword)
		if err != nil {
			c.JSON(http.StatusInternalServerError, gin.H{"error": "密码加密失败"})
			return
		}
		if err := db.UpdateUserPassword(c.Request.Context(), database, user.ID, hash); err != nil {
			c.JSON(http.StatusInternalServerError, gin.H{"error": "修改密码失败"})
			return
		}

		c.JSON(http.StatusOK, gin.H{"ok": true})
	}
}

// RegisterHandler creates a new user account.
func RegisterHandler(database *db.DB, cfg config.AuthConfig) gin.HandlerFunc {
	return func(c *gin.Context) {
		if !cfg.OpenRegistration {
			c.HTML(http.StatusForbidden, "pages/register.html", gin.H{
				"Title": "注册",
				"Error": "注册功能已关闭",
			})
			return
		}

		username := c.PostForm("username")
		password := c.PostForm("password")

		if username == "" || password == "" {
			c.HTML(http.StatusOK, "pages/register.html", gin.H{
				"Title":    "注册",
				"Error":    "用户名和密码不能为空",
				"Username": username,
			})
			return
		}
		if len(password) < 6 {
			c.HTML(http.StatusOK, "pages/register.html", gin.H{
				"Title":    "注册",
				"Error":    "密码至少需要 6 位",
				"Username": username,
			})
			return
		}
		if len([]byte(password)) > 72 {
			c.HTML(http.StatusOK, "pages/register.html", gin.H{
				"Title":    "注册",
				"Error":    "密码长度不能超过 72 字节",
				"Username": username,
			})
			return
		}

		count, err := db.CountUsers(c.Request.Context(), database)
		if err != nil {
			c.HTML(http.StatusInternalServerError, "pages/register.html", gin.H{
				"Title":    "注册",
				"Error":    "服务器错误，请稍后重试",
				"Username": username,
			})
			return
		}
		if count >= cfg.MaxUsers {
			c.HTML(http.StatusForbidden, "pages/register.html", gin.H{
				"Title":    "注册",
				"Error":    "已达到最大用户数，无法注册",
				"Username": username,
			})
			return
		}

		hash, err := auth.HashPassword(password)
		if err != nil {
			c.HTML(http.StatusInternalServerError, "pages/register.html", gin.H{
				"Title":    "注册",
				"Error":    "服务器错误，请稍后重试",
				"Username": username,
			})
			return
		}

		role := "user"
		_, err = db.CreateUser(c.Request.Context(), database, username, hash, role)
		if err != nil {
			c.HTML(http.StatusOK, "pages/register.html", gin.H{
				"Title":    "注册",
				"Error":    "用户名已存在或注册失败",
				"Username": username,
			})
			return
		}

		c.Redirect(http.StatusFound, "/login")
	}
}
