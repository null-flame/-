package main

import (
	"strings"
)

// ─────────────────────────────────────────────────────────────
//  Admin actions (via WS) + root account management (via REST).
// ─────────────────────────────────────────────────────────────

// kickToken disconnects one session by token (used by kick/ban/monitor).
func kickToken(token, reason string, code int) {
	if s := hub.get(token); s != nil {
		hub.sendJSON(s, map[string]any{"type": "kick", "reason": reason})
		hub.closeSend(s)
	}
	hub.remove(token)
	monitor.mu.Lock()
	delete(monitor.subscribers, token)
	monitor.mu.Unlock()
	db.Delete(&Session{}, "token = ?", token)
}

// kickUsername disconnects every session of one username.
func kickUsername(username, reason string, code int) {
	var tokens []string
	for _, s := range liveSessions() {
		if s.Username == username {
			tokens = append(tokens, s.Token)
		}
	}
	for _, t := range tokens {
		kickToken(t, reason, code)
	}
}

// liveSessions snapshots all live sessions.
func liveSessions() []*LiveSession {
	list := []*LiveSession{}
	hub.forEach(func(s *LiveSession) { list = append(list, s) })
	return list
}

// handleMonitorAction serves the monitor_* messages. Only no.python passes.
// Returns false when the client must be disconnected.
func handleMonitorAction(live *LiveSession, data map[string]any, action string) bool {
	if live.Username != MonitorUser {
		hub.sendJSON(live, map[string]any{"type": "error", "text": "Denied"})
		return true
	}
	sendSnapshot := func() {
		hub.sendJSON(live, monitor.snapshot())
	}

	switch action {
	case "monitor_subscribe":
		monitor.mu.Lock()
		monitor.subscribers[live.Token] = true
		monitor.mu.Unlock()
		sendSnapshot()
		hub.sendJSON(live, map[string]any{"type": "monitor_status", "subscribed": true})
	case "monitor_unsubscribe":
		monitor.mu.Lock()
		delete(monitor.subscribers, live.Token)
		monitor.mu.Unlock()
		hub.sendJSON(live, map[string]any{"type": "monitor_status", "subscribed": false})
	case "monitor_refresh":
		sendSnapshot()
	case "monitor_clear":
		monitor.clear()
		hub.sendJSON(live, map[string]any{"type": "monitor_cleared"})
		sendSnapshot()
	case "monitor_block_ip":
		ip := strings.TrimSpace(stringOf(data["ip"]))
		if ip != "" {
			monitor.blockIP(ip)
			hub.sendJSON(live, map[string]any{"type": "monitor_ok", "text": "⛔ IP blocked: " + ip})
			sendSnapshot()
		}
	case "monitor_unblock_ip":
		ip := strings.TrimSpace(stringOf(data["ip"]))
		if ip != "" {
			monitor.unblockIP(ip)
			hub.sendJSON(live, map[string]any{"type": "monitor_ok", "text": "✅ Unblocked: " + ip})
			sendSnapshot()
		}
	case "monitor_kick_session":
		token := strings.TrimSpace(stringOf(data["token"]))
		if token != "" {
			kickToken(token, "👁 Session terminated", 4006)
			hub.sendJSON(live, map[string]any{"type": "monitor_ok", "text": "Session terminated"})
			broadcastPresence()
		}
	}
	return true
}

// handleAdminAction serves the "admin" WS messages.
// Returns false when the client must be disconnected.
func handleAdminAction(live *LiveSession, data map[string]any) bool {
	action, _ := data["action"].(string)
	target, _ := data["target"].(string)
	room, _ := data["channel"].(string)
	if room == "" {
		room = "negotiation"
	}

	switch action {
	case "kick":
		kickUsername(target, "اخراج", 4004)
		hub.broadcast(map[string]any{"type": "system", "text": "⚡ " + target + " kicked", "color": goldColor}, "")
		broadcastPresence()
		hub.sendJSON(live, map[string]any{"type": "admin_ok", "text": target + " اخراج شد"})

	case "ban":
		db.Create(&BanRow{Username: target})
		kickUsername(target, "بن شدید", 4005)
		hub.broadcast(map[string]any{"type": "system", "text": "⛔ " + target + " banned", "color": goldColor}, "")
		broadcastPresence()
		hub.sendJSON(live, map[string]any{"type": "admin_ok", "text": target + " بن شد"})

	case "unban":
		db.Delete(&BanRow{}, "username = ?", target)
		hub.sendJSON(live, map[string]any{"type": "admin_ok", "text": target + " آنبن شد"})

	case "mute", "unmute":
		muted := action == "mute"
		db.Model(&Session{}).Where("username = ?", target).Update("muted", muted)
		for _, s := range liveSessions() {
			if s.Username == target {
				kind := "unmuted"
				if muted {
					kind = "muted"
				}
				hub.sendJSON(s, map[string]any{"type": kind})
			}
		}
		icon := "🔊"
		if muted {
			icon = "🔇"
		}
		hub.broadcast(map[string]any{"type": "system", "text": icon + " " + target + " " + action + "d", "color": goldColor}, "")
		hub.sendJSON(live, map[string]any{"type": "admin_ok", "text": target + " " + action + "d"})

	case "clear":
		db.Delete(&Message{}, "channel = ?", room)
		hub.broadcastToRoom(map[string]any{"type": "clear", "channel": room}, room, "")
		hub.sendJSON(live, map[string]any{"type": "admin_ok", "text": "گروه پاک شد"})

	case "delete_msg":
		id := numberOrNil(data["msg_id"])
		if id == nil {
			hub.sendJSON(live, map[string]any{"type": "error", "text": "شناسه نامعتبر"})
			return true
		}
		res := db.Delete(&Message{}, "id = ? AND channel = ?", *id, room)
		if res.RowsAffected == 0 {
			hub.sendJSON(live, map[string]any{"type": "error", "text": "پیام پیدا نشد"})
			return true
		}
		hub.broadcastToRoom(map[string]any{"type": "delete_msg", "msg_id": *id, "channel": room}, room, "")
		hub.sendJSON(live, map[string]any{"type": "admin_ok", "text": "حذف شد"})

	case "delete_dm":
		id := numberOrNil(data["msg_id"])
		if id == nil {
			hub.sendJSON(live, map[string]any{"type": "error", "text": "شناسه نامعتبر"})
			return true
		}
		var d DM
		if err := db.First(&d, "id = ?", *id).Error; err != nil {
			hub.sendJSON(live, map[string]any{"type": "error", "text": "پیدا نشد"})
			return true
		}
		participants := []string{d.Sender, d.Receiver}
		db.Delete(&d)
		hub.forEach(func(s *LiveSession) {
			for _, p := range participants {
				if s.Username == p {
					hub.sendJSON(s, map[string]any{
						"type": "delete_dm", "msg_id": *id, "participants": participants,
					})
				}
			}
		})
		hub.sendJSON(live, map[string]any{"type": "admin_ok", "text": "DM حذف شد"})

	case "broadcast":
		text := truncate(strings.TrimSpace(stringOf(data["text"])), 300)
		if text != "" {
			hub.broadcast(map[string]any{"type": "system", "text": "📢 [ADMIN] " + text, "color": goldColor}, "")
		}

	case "set_trust":
		if target == "" {
			hub.sendJSON(live, map[string]any{"type": "error", "text": "کاربر را انتخاب کنید"})
			return true
		}
		level := 0
		if n := numberOrNil(data["level"]); n != nil {
			level = int(*n)
		}
		if level > 4 {
			level = 4
		}
		db.Model(&User{}).Where("username = ?", target).Update("trust_level", level)
		for _, s := range liveSessions() {
			if s.Username == target {
				s.Trust = level
				hub.sendJSON(s, map[string]any{
					"type": "trust_update", "trust_level": level,
					"rooms": roomsForUser(s.User, level), "you": userPayload(s.User, level),
				})
			}
		}
		hub.broadcast(map[string]any{"type": "system", "text": "⭐ " + target + " → Trust L" + itoa(level), "color": goldColor}, "")
		broadcastPresence()
		hub.sendJSON(live, map[string]any{"type": "admin_ok", "text": target + " = L" + itoa(level)})

	case "list_trust":
		var users []User
		db.Where("trust_level > 0").Find(&users)
		entries := []string{}
		for _, u := range users {
			entries = append(entries, u.Username+"=L"+itoa(u.TrustLevel))
		}
		hub.sendJSON(live, map[string]any{"type": "admin_ok", "text": "Trust: " + strings.Join(entries, ", ")})

	case "server_stats":
		var messages, dms, images int64
		db.Model(&Message{}).Count(&messages)
		db.Model(&DM{}).Count(&dms)
		db.Model(&Image{}).Count(&images)
		banned := []string{}
		var bans []BanRow
		db.Find(&bans)
		for _, b := range bans {
			banned = append(banned, b.Username)
		}
		hub.sendJSON(live, map[string]any{
			"type": "server_stats", "sessions": hub.count(),
			"messages": messages, "dms": dms, "images": images, "banned": banned,
		})
	}
	return true
}
