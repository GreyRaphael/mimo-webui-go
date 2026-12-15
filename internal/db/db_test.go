package db

import (
	"context"
	"fmt"
	"path/filepath"
	"testing"
)

func TestDBPragmasMessagesCascadeAndPassword(t *testing.T) {
	ctx := context.Background()
	dbPath := filepath.Join(t.TempDir(), "test.db")

	database, err := Open(dbPath)
	if err != nil {
		t.Fatalf("Open(%q): %v", dbPath, err)
	}
	defer database.Close()

	var journalMode string
	if err := database.QueryRowContext(ctx, "PRAGMA journal_mode").Scan(&journalMode); err != nil {
		t.Fatalf("PRAGMA journal_mode: %v", err)
	}
	if journalMode != "wal" {
		t.Fatalf("expected journal_mode=wal, got %q", journalMode)
	}

	var foreignKeys int
	if err := database.QueryRowContext(ctx, "PRAGMA foreign_keys").Scan(&foreignKeys); err != nil {
		t.Fatalf("PRAGMA foreign_keys: %v", err)
	}
	if foreignKeys != 1 {
		t.Fatalf("expected foreign_keys=1, got %d", foreignKeys)
	}

	userID, err := CreateUser(ctx, database, "alice", "old-hash", "user")
	if err != nil {
		t.Fatalf("CreateUser: %v", err)
	}

	if err := UpdateUserPassword(ctx, database, userID, "new-hash"); err != nil {
		t.Fatalf("UpdateUserPassword: %v", err)
	}
	u, err := GetUserByID(ctx, database, userID)
	if err != nil {
		t.Fatalf("GetUserByID: %v", err)
	}
	if u == nil || u.PasswordHash != "new-hash" {
		t.Fatalf("expected updated password hash 'new-hash', got %+v", u)
	}

	sessionID := "sess-1"
	if err := CreateSession(ctx, database, sessionID, userID, nil, "mimo-v2.5"); err != nil {
		t.Fatalf("CreateSession: %v", err)
	}

	for i := 1; i <= 10; i++ {
		role := "user"
		if i%2 == 0 {
			role = "assistant"
		}
		content := fmt.Sprintf("msg-%02d", i)
		if _, err := CreateMessage(ctx, database, sessionID, role, &content, nil, nil, nil); err != nil {
			t.Fatalf("CreateMessage %d: %v", i, err)
		}
	}

	recent, err := ListMessages(ctx, database, sessionID, 5)
	if err != nil {
		t.Fatalf("ListMessages: %v", err)
	}
	if len(recent) != 5 {
		t.Fatalf("expected 5 messages, got %d", len(recent))
	}
	for idx, want := range []string{"msg-06", "msg-07", "msg-08", "msg-09", "msg-10"} {
		if recent[idx].Content == nil || *recent[idx].Content != want {
			t.Fatalf("recent[%d]: expected %q, got %v", idx, want, recent[idx].Content)
		}
		if idx > 0 && recent[idx].ID <= recent[idx-1].ID {
			t.Fatalf("messages not in ascending id order: %d <= %d", recent[idx].ID, recent[idx-1].ID)
		}
	}

	firstMsg, err := GetFirstUserMessage(ctx, database, sessionID)
	if err != nil {
		t.Fatalf("GetFirstUserMessage: %v", err)
	}
	if firstMsg != "msg-01" {
		t.Fatalf("expected first user message 'msg-01', got %q", firstMsg)
	}

	if err := DeleteSession(ctx, database, sessionID, userID); err != nil {
		t.Fatalf("DeleteSession: %v", err)
	}

	var msgCount int
	if err := database.QueryRowContext(ctx, `SELECT COUNT(*) FROM messages WHERE session_id = ?`, sessionID).Scan(&msgCount); err != nil {
		t.Fatalf("count messages: %v", err)
	}
	if msgCount != 0 {
		t.Fatalf("expected cascade delete to remove all messages, got %d remaining", msgCount)
	}
}
