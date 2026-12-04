package main

// ─────────────────────────────────────────────────────────────────────────────
//  Telegram-style extras: emoji reactions and pinned messages.
//  Both work on room messages (target "message") and DMs (target "dm").
// ─────────────────────────────────────────────────────────────────────────────

// handleReact toggles the caller's reaction on one message and broadcasts
// the fresh reaction list to everyone who can see the message.
func handleReact(live *LiveSession, data map[string]any) {
	rawID := numberOrNil(data["message_id"])
	emoji := truncate(stringOf(data["emoji"]), 8)
	if rawID == nil || emoji == "" {
		return
	}
	target := stringOf(data["target"])
	if target == "" {
		target = "message"
	}
	if target != "message" && target != "dm" {
		return
	}

	// The caller must be able to see the message they react to.
	if !canSeeMessage(live, target, *rawID) {
		hub.sendJSON(live, map[string]any{"type": "error", "text": "به این پیام دسترسی ندارید"})
		return
	}

	var existing ReactionRow
	err := db.First(&existing, "target = ? AND msg_id = ? AND username = ? AND emoji = ?",
		target, *rawID, live.Username, emoji).Error
	if err == nil {
		db.Delete(&existing) // same emoji again → remove the reaction
	} else {
		db.Create(&ReactionRow{
			Target: target, MsgID: *rawID, Username: live.Username,
			Emoji: emoji, ID: 0,
		})
	}

	reactions := reactionsFor(target, *rawID)
	payload := map[string]any{
		"type": "message_reactions", "target": target, "id": *rawID,
		"reactions": reactions,
	}
	if target == "message" {
		var m Message
		if db.First(&m, "id = ?", *rawID).Error == nil {
			payload["channel"] = m.Channel
			hub.broadcastToRoom(payload, m.Channel, "")
			return
		}
	}
	// DM: deliver to both sides only.
	var d DM
	if db.First(&d, "id = ?", *rawID).Error == nil {
		hub.forEach(func(s *LiveSession) {
			if s.Username == d.Sender || s.Username == d.Receiver {
				hub.sendJSON(s, payload)
			}
		})
	}
}

// canSeeMessage reports whether the session may read one stored message.
func canSeeMessage(live *LiveSession, target string, msgID uint) bool {
	if target == "dm" {
		var d DM
		if err := db.First(&d, "id = ?", msgID).Error; err != nil {
			return false
		}
		return d.Sender == live.Username || d.Receiver == live.Username
	}
	var m Message
	if err := db.First(&m, "id = ?", msgID).Error; err != nil {
		return false
	}
	return userCanAccess(live.User, live.Trust, m.Channel)
}

// handlePin pins or unpins one room message. Allowed for the site admin
// and for the owner/room-admins of user-created rooms.
func handlePin(live *LiveSession, data map[string]any) {
	rawID := numberOrNil(data["message_id"])
	if rawID == nil {
		return
	}
	var m Message
	if err := db.First(&m, "id = ?", *rawID).Error; err != nil {
		return
	}
	role := roomMemberRole(m.Channel, live.Username)
	room := roomByID(m.Channel)
	mayPin := live.User.Admin ||
		(room != nil && isUserRoom(room) && canManageRoom(live, room, role))
	if !mayPin {
		hub.sendJSON(live, map[string]any{"type": "error", "text": "اجازه سنجاق کردن ندارید"})
		return
	}

	// Only one pinned message per room, Telegram-style.
	if !m.Pinned {
		db.Model(&Message{}).Where("channel = ? AND pinned = ?", m.Channel, true).
			Update("pinned", false)
	}
	m.Pinned = !m.Pinned
	db.Save(&m)

	hub.broadcastToRoom(map[string]any{
		"type": "message_pinned", "channel": m.Channel, "id": m.ID,
		"pinned": m.Pinned,
	}, m.Channel, "")
}

// ─────────────────────────────────────────────────────────────────────────────
//  Reaction aggregation for the JSON payloads
// ─────────────────────────────────────────────────────────────────────────────

// reactionsFor returns {"👍": ["user1", ...]} for one message.
func reactionsFor(target string, msgID uint) map[string]any {
	var rows []ReactionRow
	db.Where("target = ? AND msg_id = ?", target, msgID).Find(&rows)
	out := map[string]any{}
	for _, r := range rows {
		users, _ := out[r.Emoji].([]string)
		users = append(users, r.Username)
		out[r.Emoji] = users
	}
	return out
}

// attachReactions fills the "reactions" field of every message map in the
// list (used by history builders and single-message broadcasts).
func attachReactions(target string, list []map[string]any) {
	for _, m := range list {
		if id, ok := m["id"].(uint); ok {
			m["reactions"] = reactionsFor(target, id)
			continue
		}
		if f, ok := m["id"].(float64); ok {
			m["reactions"] = reactionsFor(target, uint(f))
		}
	}
}

// pinnedFor returns the pinned message of a room (or nil).
func pinnedFor(channel string) map[string]any {
	var m Message
	if err := db.First(&m, "channel = ? AND pinned = ?", channel, true).Error; err != nil {
		return nil
	}
	return messageJSON(&m)
}

// pinStateJSON is the payload sent when a room's pin state is needed.
func pinStateJSON(channel string) map[string]any {
	return map[string]any{"type": "pin_state", "channel": channel, "message": pinnedFor(channel)}
}
