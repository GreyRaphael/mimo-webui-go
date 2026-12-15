package handlers

import (
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

type failingFlusherWriter struct {
	header      http.Header
	writes      int
	failAfter   int
	flushCalled int
}

func (f *failingFlusherWriter) Header() http.Header {
	if f.header == nil {
		f.header = make(http.Header)
	}
	return f.header
}

func (f *failingFlusherWriter) Write(p []byte) (int, error) {
	f.writes++
	if f.writes > f.failAfter {
		return 0, errors.New("broken pipe")
	}
	return len(p), nil
}

func (f *failingFlusherWriter) WriteHeader(statusCode int) {}

func (f *failingFlusherWriter) Flush() {
	f.flushCalled++
}

func TestRelaySSEStreamNormal(t *testing.T) {
	input := strings.Join([]string{
		": keepalive",
		"",
		`data: {"choices":[{"delta":{"reasoning_content":"think "}}]}`,
		`data: {"choices":[{"delta":{"content":"hello "}}]}`,
		`data: {"choices":[{"delta":{"content":"world"}}]}`,
		`data: [DONE]`,
		`data: {"choices":[{"delta":{"content":"ignored"}}]}`,
	}, "\n") + "\n"

	rec := httptest.NewRecorder()
	var content strings.Builder
	var reasoning strings.Builder

	relaySSEStream(rec, rec, strings.NewReader(input),
		func(s string) { content.WriteString(s) },
		func(s string) { reasoning.WriteString(s) },
	)

	if content.String() != "hello world" {
		t.Fatalf("expected content 'hello world', got %q", content.String())
	}
	if reasoning.String() != "think " {
		t.Fatalf("expected reasoning 'think ', got %q", reasoning.String())
	}
	body := rec.Body.String()
	if !strings.Contains(body, "data:[DONE]\n\n") || strings.Contains(body, "ignored") {
		t.Fatalf("unexpected relayed SSE body: %q", body)
	}
}

func TestRelaySSEStreamContinuesAfterClientDisconnect(t *testing.T) {
	input := strings.Join([]string{
		`data: {"choices":[{"delta":{"reasoning_content":"step1 "}}]}`,
		`data: {"choices":[{"delta":{"content":"part1 "}}]}`,
		`data: {"choices":[{"delta":{"content":"part2"}}]}`,
		`data: [DONE]`,
	}, "\n") + "\n"

	fw := &failingFlusherWriter{failAfter: 1}
	var content strings.Builder
	var reasoning strings.Builder

	relaySSEStream(fw, fw, strings.NewReader(input),
		func(s string) { content.WriteString(s) },
		func(s string) { reasoning.WriteString(s) },
	)

	if reasoning.String() != "step1 " {
		t.Fatalf("expected full reasoning after disconnect, got %q", reasoning.String())
	}
	if content.String() != "part1 part2" {
		t.Fatalf("expected full content after disconnect, got %q", content.String())
	}
	if fw.writes != 2 {
		t.Fatalf("expected writer to stop after first failed write (2 writes total), got %d", fw.writes)
	}
}
