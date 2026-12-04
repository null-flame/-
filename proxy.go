package main

import (
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"
)

// ─────────────────────────────────────────────────────────────
//  Same-origin download proxy + stream proxy with Range support.
// ─────────────────────────────────────────────────────────────

// privateHosts are hosts the proxy refuses to fetch (SSRF guard).
var privateHosts = []string{
	"10.", "127.", "169.254.", "192.168.",
	"172.16.", "172.17.", "172.18.", "172.19.", "172.20.",
	"172.21.", "172.22.", "172.23.", "172.24.", "172.25.",
	"172.26.", "172.27.", "172.28.", "172.29.", "172.30.", "172.31.",
}

var proxyClient = &http.Client{Timeout: 60 * time.Second}

// handleDownload streams a remote file to the browser with a nice filename.
func handleDownload(w http.ResponseWriter, r *http.Request) {
	raw := r.URL.Query().Get("url")
	if raw == "" {
		jsonError(w, 400, "Missing url")
		return
	}
	parsed, err := url.Parse(raw)
	if err != nil || (parsed.Scheme != "http" && parsed.Scheme != "https") {
		jsonError(w, 400, "Invalid scheme")
		return
	}
	host := strings.ToLower(parsed.Hostname())
	if host == "" || host == "localhost" || host == "0.0.0.0" || host == "::1" || hasAnyPrefix(host, privateHosts...) {
		jsonError(w, 403, "Forbidden host")
		return
	}

	name := r.URL.Query().Get("name")
	if name == "" {
		name = lastPathSegment(raw)
	}
	safe := keepSafeChars(name)
	if !strings.Contains(safe, ".") {
		safe += guessExtension(raw)
	}

	req, _ := http.NewRequest("GET", raw, nil)
	req.Header.Set("User-Agent", "Mozilla/5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36 Chrome/124 Safari/537.36")
	req.Header.Set("Accept", "*/*")
	req.Header.Set("Referer", parsed.Scheme+"://"+host+"/")

	resp, err := proxyClient.Do(req)
	if err != nil {
		jsonError(w, 502, "Download error")
		return
	}
	defer resp.Body.Close()

	w.Header().Set("Content-Disposition", "attachment; filename=\""+safe+"\"")
	w.Header().Set("Content-Type", "application/octet-stream")
	w.Header().Set("Cache-Control", "public, max-age=3600")
	w.WriteHeader(resp.StatusCode)
	io.Copy(w, resp.Body)
}

// handleProxyDL streams media with Range support (used by players).
// Protected by the PROXY_TOKEN environment variable.
func handleProxyDL(w http.ResponseWriter, r *http.Request) {
	token := envOr("PROXY_TOKEN", "")
	if token != "" && r.URL.Query().Get("t") != token {
		http.Error(w, "forbidden", 403)
		return
	}
	raw := r.URL.Query().Get("u")
	if !strings.HasPrefix(raw, "http://") && !strings.HasPrefix(raw, "https://") {
		http.Error(w, "bad url", 400)
		return
	}

	req, _ := http.NewRequest("GET", raw, nil)
	if rng := r.Header.Get("Range"); rng != "" {
		req.Header.Set("Range", rng)
	}
	resp, err := proxyClient.Do(req)
	if err != nil {
		http.Error(w, "upstream error", 502)
		return
	}
	defer resp.Body.Close()
	if resp.StatusCode >= 400 {
		http.Error(w, "upstream status", 502)
		return
	}

	w.Header().Set("Accept-Ranges", "bytes")
	if v := resp.Header.Get("Content-Length"); v != "" {
		w.Header().Set("Content-Length", v)
	}
	if v := resp.Header.Get("Content-Disposition"); v != "" {
		w.Header().Set("Content-Disposition", v)
	}
	w.Header().Set("Content-Type", orDefault(resp.Header.Get("Content-Type"), "application/octet-stream"))
	w.WriteHeader(resp.StatusCode)
	io.Copy(w, resp.Body)
}

// lastPathSegment returns the filename part of a URL.
func lastPathSegment(raw string) string {
	name := raw
	if i := strings.LastIndex(name, "/"); i >= 0 {
		name = name[i+1:]
	}
	if i := strings.Index(name, "?"); i >= 0 {
		name = name[:i]
	}
	return name
}

// keepSafeChars strips everything but letters, digits and ._-
func keepSafeChars(name string) string {
	var b strings.Builder
	for _, c := range name {
		if (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || (c >= '0' && c <= '9') || c == '.' || c == '_' || c == '-' {
			b.WriteRune(c)
		}
	}
	s := truncate(b.String(), 120)
	if s == "" {
		return "download"
	}
	return s
}

// guessExtension adds a media extension when the filename has none.
func guessExtension(raw string) string {
	low := strings.ToLower(raw)
	for _, ext := range []string{".ogg", ".oga", ".opus", ".mp3", ".wav", ".m4a", ".aac", ".flac",
		".weba", ".mp4", ".webm", ".mov", ".jpg", ".jpeg", ".png", ".gif", ".webp"} {
		if strings.Contains(low, ext) {
			return ext
		}
	}
	return ".bin"
}

// orDefault returns fallback when s is empty.
func orDefault(s, fallback string) string {
	if s == "" {
		return fallback
	}
	return s
}
