package main

import (
	"bufio"
	"errors"
	"log"
	"net"
	"net/http"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"
)

// ─────────────────────────────────────────────────────────────
//  main — wires everything together. Boot order matters:
//  1. open the database      3. build the router
//  2. start background jobs  4. listen
// ─────────────────────────────────────────────────────────────

func main() {
	log.Println("👻 Booting Ghost Union (Go)...")

	openStore()
	go cleanupStaleSessions()
	log.Println("💬 Chat ready · monitor for " + MonitorUser)

	r := buildRouter()
	log.Println("👻 Ready · /  /chat  /panel  /admin")

	addr := ":" + port()
	log.Println("listening on", addr)
	if err := http.ListenAndServe(addr, r); err != nil {
		log.Fatal(err)
	}
}

// buildRouter assembles all middlewares and routes.
func buildRouter() http.Handler {
	r := chi.NewRouter()

	// Middlewares — same order as main.py:
	// IP-block first (outermost), then the visitor tracker.
	r.Use(readBodySize)
	r.Use(monitorMiddleware)
	r.Use(visitorMiddleware)
	r.Use(corsMiddleware)

	// Blog API (posts now come from SQLite, not a.json).
	r.Get("/api/blog/site", handleBlogSite)
	r.Get("/api/blog/posts", handleBlogPosts)
	r.Get("/api/blog/posts/{slug}", handleBlogPost)
	r.Get("/api/blog/posts/{slug}/comments", handleGetComments)
	r.Post("/api/blog/posts/{slug}/comments", handlePostComment)

	// Integrated panel: posts (delegated can_post), accounts (delegated
	// can_manage), and chat rooms (admins).
	r.Get("/panel", handlePanel)
	r.Get("/api/admin/posts", handleAdminPostsList)
	r.Post("/api/admin/posts", handleAdminPostCreate)
	r.Put("/api/admin/posts", handleAdminPostUpdate)
	r.Post("/api/admin/posts/delete", handleAdminPostDelete)
	r.Get("/api/admin/users", handlePanelUsersList)
	r.Post("/api/admin/users", handlePanelUserCreate)
	r.Put("/api/admin/users", handlePanelUserUpdate)
	r.Post("/api/admin/users/delete", handlePanelUserDelete)
	r.Get("/api/admin/rooms", handlePanelRoomsList)
	r.Post("/api/admin/rooms", handlePanelRoomCreate)
	r.Post("/api/admin/rooms/delete", handlePanelRoomDelete)

	// Chat REST API.
	r.Post("/api/login", handleLogin)
	r.Post("/api/logout", handleLogout)
	r.Post("/api/verify", handleVerify)
	r.Post("/api/set_profile", handleSetProfile)
	r.Post("/api/upload", handleUpload)
	r.Get("/api/image/{image_id}", handleGetImage)

	// Chat WebSocket.
	r.Get("/ws", handleWS)

	// Download + stream proxies.
	r.Get("/download", handleDownload)
	r.Get("/proxy/dl", handleProxyDL)

	// Pages.
	r.Get("/", serveFile("templates/blog/index.html"))
	r.Get("/post/{name}", serveFile("templates/blog/index.html"))
	r.Get("/chat", serveFile("templates/chat/index.html"))
	r.Get("/admin", serveFile("templates/joke/index.html"))
	r.Post("/api/joke-login", handleJokeLogin)

	// Static files (with sensible cache headers).
	staticFileServer(r)

	// Everything else → 404 JSON, like FastAPI's default.
	r.NotFound(func(w http.ResponseWriter, r *http.Request) {
		jsonError(w, 404, "Not Found")
	})
	return r
}

// staticFileServer mounts /assets (uploads) and /static (CSS/JS).
func staticFileServer(r *chi.Mux) {
	for _, sub := range []string{"avatars", "groups", "stickers"} {
		_ = sub
	}
	fileServer := http.StripPrefix("/static/", http.FileServer(http.Dir("static")))
	r.Handle("/static/*", fileServer)
	assetsServer := http.StripPrefix("/assets/", http.FileServer(http.Dir("assets")))
	r.Handle("/assets/*", assetsServer)
}

// ─────────────────────────────────────────────────────────────
//  Middlewares
// ─────────────────────────────────────────────────────────────

// corsMiddleware allows every origin (same as CORSMiddleware in main.py).
func corsMiddleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Access-Control-Allow-Origin", "*")
		w.Header().Set("Access-Control-Allow-Methods", "GET, POST, PUT, DELETE, OPTIONS")
		w.Header().Set("Access-Control-Allow-Headers", "*")
		if r.Method == http.MethodOptions {
			w.WriteHeader(200)
			return
		}
		next.ServeHTTP(w, r)
	})
}

// monitorMiddleware logs every request and blocks banned IPs first.
func monitorMiddleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		ip := clientIP(r)
		if monitor.isBlocked(ip) {
			monitor.logHTTP(ip, r.Method, r.URL.Path, 403, userAgent(r), r.Header.Get("Referer"))
			w.Header().Set("Content-Type", "application/json; charset=utf-8")
			w.WriteHeader(403)
			w.Write([]byte(`{"ok":false,"error":"⛔ IP blocked"}`))
			return
		}
		rec := &statusRecorder{ResponseWriter: w, status: 500}
		next.ServeHTTP(rec, r)
		monitor.logHTTP(ip, r.Method, r.URL.Path, rec.status, userAgent(r), r.Header.Get("Referer"))
	})
}

// statusRecorder remembers the status code a handler wrote.
type statusRecorder struct {
	http.ResponseWriter
	status int
}

func (rec *statusRecorder) WriteHeader(code int) {
	rec.status = code
	rec.ResponseWriter.WriteHeader(code)
}

// Hijack lets the websocket upgrader take over the raw connection.
func (rec *statusRecorder) Hijack() (net.Conn, *bufio.ReadWriter, error) {
	hijacker, ok := rec.ResponseWriter.(http.Hijacker)
	if !ok {
		return nil, nil, errors.New("underlying writer cannot hijack")
	}
	rec.status = 101
	return hijacker.Hijack()
}

// Flush lets streaming handlers flush through the recorder.
func (rec *statusRecorder) Flush() {
	if flusher, ok := rec.ResponseWriter.(http.Flusher); ok {
		flusher.Flush()
	}
}

// visitorMiddleware records page visits (same skip list as Python).
func visitorMiddleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		path := r.URL.Path
		if r.Method == "GET" &&
			!strings.HasPrefix(path, "/api") && !strings.HasPrefix(path, "/static") &&
			!strings.HasPrefix(path, "/assets") && !strings.HasPrefix(path, "/chat") &&
			!strings.HasPrefix(path, "/ws") && !strings.HasPrefix(path, "/download") &&
			!strings.HasPrefix(path, "/admin") && !strings.HasPrefix(path, "/panel") {
			recordVisit(clientIP(r), userAgent(r), path)
		}
		next.ServeHTTP(w, r)
	})
}

// recordVisit stores one page view per IP in the DB.
func recordVisit(ip, ua, path string) {
	var v Visitor
	if err := db.First(&v, "ip = ?", ip).Error; err != nil {
		v = Visitor{IP: ip, FirstSeen: time.Now().Unix(), LastSeen: time.Now().Unix(), Views: 1, UserAgent: truncate(ua, 220)}
		db.Create(&v)
		return
	}
	v.LastSeen = time.Now().Unix()
	v.Views++
	if v.UserAgent == "" {
		v.UserAgent = truncate(ua, 220)
	}
	db.Save(&v)
}

// ─────────────────────────────────────────────────────────────
//  Background jobs
// ─────────────────────────────────────────────────────────────

// cleanupStaleSessions drops REST sessions that never connected their
// websocket within 3 minutes (same rule as the Python loop).
func cleanupStaleSessions() {
	for {
		time.Sleep(30 * time.Second)
		cutoff := time.Now().Unix() - 180
		db.Where("joined_at < ? AND last_seen_at < ?", cutoff, cutoff).Delete(&Session{})
	}
}
