package main

import (
	"bytes"
	"html/template"
	"testing"

	"mimo-webui/internal/middleware"
)

func TestTemplatesRenderAllPages(t *testing.T) {
	tmpl, err := template.ParseFS(templateFS, "templates/partials/*.html", "templates/pages/*.html")
	if err != nil {
		t.Fatalf("ParseFS templates: %v", err)
	}

	user := middleware.AuthUser{
		UserID:   1,
		Username: "admin",
		Role:     "admin",
	}

	cases := []struct {
		name string
		data map[string]any
	}{
		{name: "pages/login.html", data: map[string]any{"Title": "登录", "Username": "admin", "Error": ""}},
		{name: "pages/register.html", data: map[string]any{"Title": "注册", "Username": "", "Error": ""}},
		{name: "pages/chat.html", data: map[string]any{"user": user, "session_id": "test-id"}},
		{name: "pages/image.html", data: map[string]any{"user": user}},
		{name: "pages/audio.html", data: map[string]any{"user": user}},
		{name: "pages/video.html", data: map[string]any{"user": user}},
		{name: "pages/asr.html", data: map[string]any{"user": user}},
		{name: "pages/tts.html", data: map[string]any{"user": user}},
	}

	for _, tc := range cases {
		var buf bytes.Buffer
		if err := tmpl.ExecuteTemplate(&buf, tc.name, tc.data); err != nil {
			t.Errorf("ExecuteTemplate(%s): %v", tc.name, err)
			continue
		}
		if buf.Len() == 0 {
			t.Errorf("ExecuteTemplate(%s) produced empty output", tc.name)
		}
	}
}
