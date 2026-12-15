package main

import (
	"context"
	"embed"
	"errors"
	"flag"
	"fmt"
	"html/template"
	"io/fs"
	"log"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/gin-contrib/cors"
	"github.com/gin-gonic/gin"

	"mimo-webui/internal/auth"
	"mimo-webui/internal/config"
	"mimo-webui/internal/db"
	"mimo-webui/internal/handlers"
	"mimo-webui/internal/middleware"
)

//go:embed templates/*
var templateFS embed.FS

//go:embed static/*
var staticFS embed.FS

func main() {
	cfgPath := flag.String("config", "config.toml", "配置文件路径")
	flag.Parse()

	if v := os.Getenv("CONFIG_PATH"); v != "" {
		*cfgPath = v
	}

	cfg, err := config.Load(*cfgPath)
	if err != nil {
		log.Fatalf("load config: %v", err)
	}

	database, err := db.Open(cfg.Database.Path)
	if err != nil {
		log.Fatalf("open database: %v", err)
	}
	defer database.Close()

	// Create default admin if no users exist
	if err := ensureDefaultAdmin(database, cfg.Auth.AdminPassword); err != nil {
		log.Fatalf("ensure default admin: %v", err)
	}

	if cfg.Auth.JWTSecret == "" || cfg.Auth.JWTSecret == "change-me-to-random-string" || cfg.Auth.JWTSecret == "change-me" {
		log.Println("[security] ⚠️  jwt_secret 未修改或为空，请在 config.toml 中配置随机密钥！")
	}

	// Ensure upload dir exists
	if err := os.MkdirAll(cfg.Upload.TempDir, 0o755); err != nil {
		log.Fatalf("create upload dir: %v", err)
	}

	rootCtx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()

	// Start background cleanup
	middleware.StartCleanup(rootCtx, cfg.Upload.TempDir, cfg.Upload.CleanupIntervalMin, cfg.Upload.FileExpiryMin)

	r := gin.Default()

	// Load templates from embed FS
	tmpl := template.Must(template.ParseFS(templateFS, "templates/partials/*.html", "templates/pages/*.html"))
	r.SetHTMLTemplate(tmpl)

	// Static files
	staticSub, err := fs.Sub(staticFS, "static")
	if err != nil {
		log.Fatalf("sub static fs: %v", err)
	}
	r.StaticFS("/static", http.FS(staticSub))

	// CORS
	// NOTE: AllowOrigins ["*"] is incompatible with AllowCredentials per the CORS
	// spec. This app is same-origin (templates + static files served by the backend),
	// so we allow all origins without credentials. If you need credentialed
	// cross-origin access, replace AllowOrigins with an explicit whitelist and set
	// AllowCredentials: true.
	r.Use(cors.New(cors.Config{
		AllowOrigins:     []string{"*"},
		AllowMethods:     []string{"GET", "POST", "PUT", "DELETE", "OPTIONS"},
		AllowHeaders:     []string{"Origin", "Content-Type", "Authorization"},
		AllowCredentials: false,
	}))

	setupRoutes(r, database, cfg)

	addr := fmt.Sprintf("%s:%d", cfg.Server.Host, cfg.Server.Port)
	srv := &http.Server{
		Addr:              addr,
		Handler:           r,
		ReadHeaderTimeout: 10 * time.Second,
	}
	go func() {
		log.Printf("MiMo WebUI starting on %s", addr)
		if err := srv.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
			log.Fatalf("server: %v", err)
		}
	}()

	<-rootCtx.Done()
	log.Println("Shutting down server...")
	shutdownCtx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	if err := srv.Shutdown(shutdownCtx); err != nil {
		log.Printf("server shutdown error: %v", err)
	}
}

func setupRoutes(r *gin.Engine, database *db.DB, cfg *config.Config) {
	// Public routes
	r.GET("/login", handlers.LoginPage())
	r.GET("/register", handlers.RegisterPage())
	r.POST("/api/login", handlers.LoginHandler(database, cfg.Auth))
	r.POST("/api/register", handlers.RegisterHandler(database, cfg.Auth))
	r.POST("/api/logout", handlers.LogoutHandler())

	// Redirect root to /chat
	r.GET("/", func(c *gin.Context) {
		c.Redirect(http.StatusFound, "/chat")
	})

	// Authenticated page routes
	authMw := middleware.AuthMiddleware(cfg.Auth.JWTSecret)
	auth := r.Group("/", authMw)
	{
		auth.GET("/chat", handlers.ChatPage())
		auth.GET("/chat/:session_id", handlers.ChatSessionPage())
		auth.GET("/image", handlers.ImagePage())
		auth.GET("/audio", handlers.AudioPage())
		auth.GET("/video", handlers.VideoPage())
		auth.GET("/asr", handlers.ASRPage())
		auth.GET("/tts", handlers.TTSPage())
	}

	// Authenticated API routes
	api := r.Group("/api", authMw)
	{
		// Upload
		api.POST("/upload", handlers.UploadHandler(
			cfg.Upload.TempDir,
			cfg.Upload.MaxImageMB,
			cfg.Upload.MaxAudioMB,
			cfg.Upload.MaxVideoMB,
		))
		api.GET("/media/:file_id", handlers.MediaServeHandler(cfg.Upload.TempDir))

		// Multimodal understanding
		api.POST("/image", handlers.ImageUnderstandingHandler(database, cfg.Upload.TempDir))
		api.POST("/audio", handlers.AudioUnderstandingHandler(database, cfg.Upload.TempDir))
		api.POST("/video", handlers.VideoUnderstandingHandler(database, cfg.Upload.TempDir))
		api.POST("/asr", handlers.ASRHandler(database, cfg.Upload.TempDir))
		api.POST("/tts", handlers.TTSHandler(database, cfg.Upload.TempDir))

		// Chat sessions
		api.POST("/sessions", handlers.CreateSession(database))
		api.GET("/sessions", handlers.ListSessions(database))
		api.DELETE("/sessions/:session_id", handlers.DeleteSession(database))
		api.POST("/sessions/:session_id/messages", handlers.SendMessage(database, cfg.Upload.TempDir))
		api.GET("/sessions/:session_id/messages", handlers.ListMessages(database))
		api.POST("/sessions/:session_id/generate-title", handlers.GenerateTitle(database))

		// User info
		api.GET("/me", func(c *gin.Context) {
			user := middleware.GetAuthUser(c)
			c.JSON(http.StatusOK, gin.H{
				"user_id":  user.UserID,
				"username": user.Username,
				"role":     user.Role,
			})
		})

		// User settings (per-user API key, base_url, etc.)
		api.GET("/settings", handlers.GetSettings(database))
		api.PUT("/settings", handlers.UpdateSettings(database))
		api.POST("/password", handlers.ChangePasswordHandler(database))
	}
}

func ensureDefaultAdmin(database *db.DB, adminPassword string) error {
	ctx := context.Background()
	count, err := db.CountUsers(ctx, database)
	if err != nil {
		return err
	}
	if count > 0 {
		return nil
	}

	if adminPassword == "" {
		adminPassword = "admin123"
		log.Println("[init] ⚠️  未配置 admin_password，使用默认密码 admin123")
	}

	hash, err := auth.HashPassword(adminPassword)
	if err != nil {
		return err
	}
	if _, err := db.CreateUser(ctx, database, "admin", hash, "admin"); err != nil {
		return err
	}
	log.Println("[init] Created default admin user: admin")
	if adminPassword == "admin123" {
		log.Println("[init] ⚠️  请登录后立即修改密码！")
	}
	return nil
}
