package main

import (
	"encoding/json"
	"net/http"
	"os"
	"strings"
)

// ─────────────────────────────────────────────────────────────
//  Pages — static SPA shells, the integrated panel, and the
//  joke login (the honeypot from the Python version).
// ─────────────────────────────────────────────────────────────

// serveFile is a small helper for template files.
func serveFile(path string) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		http.ServeFile(w, r, path)
	}
}

// handlePanel serves the integrated control panel
// (blog + chat + account management in one app).
func handlePanel(w http.ResponseWriter, r *http.Request) {
	http.ServeFile(w, r, "templates/panel/index.html")
}

// handleJokeLogin is the fake admin panel (honeypot).
func handleJokeLogin(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Password string `json:"password"`
	}
	_ = decodeJSON(r, &body)
	if strings.TrimSpace(body.Password) == "12345678" {
		writeJSON(w, 200, map[string]any{
			"ok":      true,
			"message": "عمر جون خوشگل بچی شدی فکر کردی واقعا پنل ادمینه؟؟",
		})
		return
	}
	writeJSON(w, 200, map[string]any{"ok": false, "error": "رمز اشتباه است"})
}

// readBodySize caps request bodies at 4 MB (images arrive as base64).
func readBodySize(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		r.Body = http.MaxBytesReader(w, r.Body, 4<<20)
		next.ServeHTTP(w, r)
	})
}

// exists reports whether a file exists.
func exists(path string) bool {
	_, err := os.Stat(path)
	return err == nil
}

// writePrettyJSON is used by the startup banner only.
func writePrettyJSON(v any) string {
	b, _ := json.Marshal(v)
	return string(b)
}
