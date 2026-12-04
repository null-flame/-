package main

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"os"
	"testing"
)

// TestRouterBoots checks that the app builds and basic routes answer.
func TestRouterBoots(t *testing.T) {
	os.Setenv("GHOST_ROOT_PASSWORD", "test-password")
	openStore()
	r := buildRouter()

	get := func(path string, want int) {
		req, _ := http.NewRequest("GET", path, nil)
		rec := &statusRecorder{ResponseWriter: httptest.NewRecorder(), status: 0}
		r.ServeHTTP(rec, req)
		if rec.status != want {
			t.Errorf("%s: got status %d, want %d", path, rec.status, want)
		}
	}
	get("/api/blog/site", 200)
	get("/api/blog/posts", 200)
	get("/api/blog/posts/does-not-exist", 404)
	get("/api/blog/posts/does-not-exist/comments", 200)
}

// TestMarkdownRenderer checks the core markdown rules.
func TestMarkdownRenderer(t *testing.T) {
	html := renderMarkdown("## Hello\n\n**bold** and *italic* and `code`\n\n- a\n- b\n")
	for _, want := range []string{"<h2>", "<strong>bold</strong>", "<em>italic</em>", "<code>code</code>", "<ul><li>a</li><li>b</li></ul>"} {
		if !strings.Contains(html, want) {
			t.Errorf("markdown output missing %q in %q", want, html)
		}
	}
}

// TestPasswordHash checks hash + verify round trip.
func TestPasswordHash(t *testing.T) {
	stored := hashPassword("s3cret")
	if !checkPassword("s3cret", stored) {
		t.Error("correct password rejected")
	}
	if checkPassword("wrong", stored) {
		t.Error("wrong password accepted")
	}
}
