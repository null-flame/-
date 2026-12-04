package main

import (
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"net"
	"net/http"
	"strings"
)

// writeJSON sends any value as a JSON HTTP response.
// SetEscapeHTML(false) keeps Persian text and symbols exactly as they are
// (the old Python server used json.dumps with ensure_ascii=False).
func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	enc := json.NewEncoder(w)
	enc.SetEscapeHTML(false)
	_ = enc.Encode(v)
}

// jsonError is the standard {"ok": false, "error": "..."} reply.
func jsonError(w http.ResponseWriter, status int, msg string) {
	writeJSON(w, status, map[string]any{"ok": false, "error": msg})
}

// decodeJSON reads the request body into dst. Returns false on malformed JSON.
func decodeJSON(r *http.Request, dst any) bool {
	return json.NewDecoder(r.Body).Decode(dst) == nil
}

// newToken returns a URL-safe random string, like Python's secrets.token_urlsafe.
func newToken(nBytes int) string {
	b := make([]byte, nBytes)
	_, _ = rand.Read(b)
	return base64.RawURLEncoding.EncodeToString(b)
}

// hashPassword is salted SHA-256. It takes microseconds — practically zero
// CPU cost per login, which is exactly what we want on a tiny VPS.
func hashPassword(password string) string {
	salt := newToken(12)
	sum := sha256.Sum256([]byte(salt + ":" + password))
	return salt + "$" + hex.EncodeToString(sum[:])
}

// checkPassword verifies a password against a stored "salt$hash" value.
func checkPassword(password, stored string) bool {
	salt, hash, ok := strings.Cut(stored, "$")
	if !ok {
		return false
	}
	sum := sha256.Sum256([]byte(salt + ":" + password))
	expected := hex.EncodeToString(sum[:])
	return subtle.ConstantTimeCompare([]byte(expected), []byte(hash)) == 1
}

// clientIP resolves the real visitor IP from proxy headers, in the exact
// priority order the Python version used.
func clientIP(r *http.Request) string {
	for _, h := range []string{"cf-connecting-ip", "x-real-ip", "x-forwarded-for", "x-client-ip"} {
		v := r.Header.Get(h)
		if v != "" {
			return strings.TrimSpace(strings.Split(v, ",")[0])
		}
	}
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		return r.RemoteAddr
	}
	return host
}

// userAgent returns a shortened User-Agent header.
func userAgent(r *http.Request) string {
	ua := r.Header.Get("user-agent")
	if len(ua) > 160 {
		return ua[:160]
	}
	return ua
}

// truncate cuts a string to at most n runes (Python's s[:800] on Unicode text).
func truncate(s string, n int) string {
	r := []rune(s)
	if len(r) > n {
		return string(r[:n])
	}
	return s
}

// hasAnyPrefix reports whether s starts with any of the prefixes.
func hasAnyPrefix(s string, prefixes ...string) bool {
	for _, p := range prefixes {
		if strings.HasPrefix(s, p) {
			return true
		}
	}
	return false
}

// stripMarkdownChars removes markdown noise when no excerpt exists.
func stripMarkdownChars(s string) string {
	replacer := strings.NewReplacer(
		"#", "", "*", "", "`", "", ">", "",
		"[", "", "]", "", "(", "", ")", "", "!", "", "_", "", "-", "",
	)
	return replacer.Replace(s)
}
