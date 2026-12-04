package main

import (
	"encoding/base64"
	"net/http"
	"strings"
	"time"
)

// ─────────────────────────────────────────────────────────────
//  Chat REST API — login, logout, verify, profile, uploads,
//  and the root-only account management. Ported from chat_api.py.
// ─────────────────────────────────────────────────────────────

// handleLogin checks credentials and issues a session token.
func handleLogin(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Username string `json:"username"`
		Password string `json:"password"`
	}
	_ = decodeJSON(r, &body)
	username := strings.TrimSpace(body.Username)
	password := strings.TrimSpace(body.Password)

	if username == "" || len(username) > 20 {
		jsonError(w, 400, "نام کاربری نامعتبر")
		return
	}
	if password == "" {
		jsonError(w, 400, "رمز عبور الزامی است")
		return
	}
	if isBanned(username) {
		jsonError(w, 403, "⛔ مسدود هستید")
		return
	}

	var user User
	if err := db.First(&user, "username = ?", username).Error; err != nil ||
		!checkPassword(password, user.PasswordHash) {
		jsonError(w, 401, "نام کاربری یا رمز اشتباه")
		return
	}

	token := newToken(24)
	db.Create(&Session{
		Token: token, Username: username, IP: clientIP(r),
		JoinedAt: time.Now().Unix(), LastSeenAt: time.Now().Unix(),
	})
	payload := userPayload(&user, trustLevelOf(&user))
	payload["ok"] = true
	payload["token"] = token
	writeJSON(w, 200, payload)
}

// handleLogout removes the session and disconnects the client.
func handleLogout(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Token string `json:"token"`
	}
	_ = decodeJSON(r, &body)
	if body.Token != "" {
		if s := hub.get(body.Token); s != nil {
			hub.sendJSON(s, map[string]any{"type": "kick", "reason": "خروج"})
			hub.closeSend(s)
		}
		kickToken(body.Token, "", 0)
		broadcastPresence()
	}
	writeJSON(w, 200, map[string]any{"ok": true})
}

// handleVerify re-checks a token (used when the page reloads).
func handleVerify(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Token string `json:"token"`
	}
	_ = decodeJSON(r, &body)
	sess, user := sessionWithUser(body.Token)
	if sess == nil {
		jsonError(w, 401, "توکن نامعتبر")
		return
	}
	db.Model(sess).Update("last_seen_at", time.Now().Unix())
	payload := userPayload(user, trustLevelOf(user))
	payload["ok"] = true
	payload["token"] = body.Token
	writeJSON(w, 200, payload)
}

// handleSetProfile updates the nickname and/or the avatar URL.
func handleSetProfile(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Token     string  `json:"token"`
		Display   *string `json:"display"`
		AvatarURL *string `json:"avatar_url"`
	}
	_ = decodeJSON(r, &body)
	sess, user := sessionWithUser(body.Token)
	if sess == nil {
		jsonError(w, 401, "توکن نامعتبر")
		return
	}

	changed := false
	if body.Display != nil {
		name := truncate(strings.TrimSpace(*body.Display), 20)
		if name != "" {
			db.Save(&DisplayName{Username: user.Username, Name: name})
		} else {
			db.Delete(&DisplayName{}, "username = ?", user.Username)
		}
		changed = true
	}
	if body.AvatarURL != nil {
		url := strings.TrimSpace(*body.AvatarURL)
		if url != "" {
			if !(strings.HasPrefix(url, "http://") || strings.HasPrefix(url, "https://") || strings.HasPrefix(url, "data:")) {
				jsonError(w, 400, "Invalid URL")
				return
			}
			if len(url) > 1000 {
				jsonError(w, 400, "URL too long")
				return
			}
			db.Save(&AvatarURLRow{Username: user.Username, URL: url})
			db.Delete(&AvatarImageRow{}, "username = ?", user.Username)
		} else {
			db.Delete(&AvatarURLRow{}, "username = ?", user.Username)
		}
		changed = true
	}
	if !changed {
		jsonError(w, 400, "چیزی برای تغییر نیست")
		return
	}

	payload := userPayload(user, trustLevelOf(user))
	if s := hub.get(body.Token); s != nil {
		hub.sendJSON(s, map[string]any{"type": "profile_update", "you": payload})
	}
	hub.broadcast(map[string]any{"type": "profile_changed", "user": payload}, "")
	broadcastPresence()
	writeJSON(w, 200, map[string]any{"ok": true, "profile": payload})
}

// handleUpload stores an uploaded image (chat picture or avatar).
func handleUpload(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Token string `json:"token"`
		Data  string `json:"data"`
		Mime  string `json:"mime"`
		Kind  string `json:"kind"`
	}
	_ = decodeJSON(r, &body)
	sess, user := sessionWithUser(body.Token)
	if sess == nil {
		jsonError(w, 401, "توکن نامعتبر")
		return
	}
	mime := strings.ToLower(strings.TrimSpace(body.Mime))
	switch mime {
	case "image/png", "image/jpeg", "image/jpg", "image/gif", "image/webp",
		"audio/webm", "audio/ogg", "audio/mp4", "audio/mpeg":
	default:
		jsonError(w, 400, "فرمت پشتیبانی نمی‌شود")
		return
	}
	if body.Data == "" {
		jsonError(w, 400, "داده خالی")
		return
	}

	raw, err := base64.StdEncoding.DecodeString(body.Data)
	if err != nil || len(raw) == 0 || len(raw) > 800*1024 {
		jsonError(w, 400, "حجم نامعتبر (حداکثر 800KB)")
		return
	}
	iid := "u_" + itoa(int(time.Now().Unix())) + "_" + newToken(5)
	db.Create(&Image{ID: iid, Data: body.Data, Mime: mime, Size: len(raw), Owner: user.Username, CreatedAt: time.Now().Unix()})

	if body.Kind == "avatar" {
		db.Save(&AvatarImageRow{Username: user.Username, ImageID: iid})
		db.Delete(&AvatarURLRow{}, "username = ?", user.Username)
		payload := userPayload(user, trustLevelOf(user))
		if s := hub.get(body.Token); s != nil {
			hub.sendJSON(s, map[string]any{"type": "profile_update", "you": payload})
		}
		hub.broadcast(map[string]any{"type": "profile_changed", "user": payload}, "")
		broadcastPresence()
	}
	writeJSON(w, 200, map[string]any{"ok": true, "image_id": iid})
}

// handleGetImage serves a stored image by id.
func handleGetImage(w http.ResponseWriter, r *http.Request) {
	var img Image
	if err := db.First(&img, "id = ?", r.PathValue("image_id")).Error; err != nil {
		w.WriteHeader(404)
		return
	}
	raw, err := base64.StdEncoding.DecodeString(img.Data)
	if err != nil {
		w.WriteHeader(500)
		return
	}
	w.Header().Set("Content-Type", img.Mime)
	w.Header().Set("Cache-Control", "public, max-age=86400")
	w.Write(raw)
}

// Account management (list / create / update / delete) moved to
// panel_api.go — with the delegated can_post / can_manage access model.
