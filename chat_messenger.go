package main

import (
	"strings"
	"time"
)

// ─────────────────────────────────────────────────────────────────────────────
//  Messenger core — the remaining Telegram-style basics, all over the same
//  WebSocket protocol (no MTProto, no supergroups):
//
//	forward          — copy a message / DM into another room or conversation
//	read             — "I have read up to message X" (unread badges + receipts)
//	save_draft       — keep the input box text per chat, across restarts
//	block            — silence direct messages from one user
//	room_invite_reset— generate a fresh private invite token for a room
// ─────────────────────────────────────────────────────────────────────────────

// handleForward copies one message or DM to another room or conversation.
// data: message_id, target ("message" | "dm"), channel (room id) or to (username).
func handleForward(live *LiveSession, data map[string]any) {
	srcID := numberOrNil(data["message_id"])
	if srcID == nil {
		return
	}
	target := stringOf(data["target"])
	if target != "dm" {
		target = "message"
	}

	var fwdDisplay, text, imageID, voiceID string
	var voiceSecs int
	if src := findMessageFor(live, *srcID); src != nil {
		fwdDisplay, text, imageID, voiceID, voiceSecs = src.Display, src.Text, src.ImageID, src.VoiceID, src.VoiceSecs
	} else if src := findDMFor(live, *srcID); src != nil {
		fwdDisplay, text, imageID, voiceID, voiceSecs = src.Display, src.Text, src.ImageID, src.VoiceID, src.VoiceSecs
	} else {
		hub.sendJSON(live, map[string]any{"type": "error", "text": "پیام یافت نشد یا به آن دسترسی ندارید"})
		return
	}
	if text == "" && imageID == "" && voiceID == "" {
		return
	}

	if target == "dm" {
		toUser := strings.TrimSpace(stringOf(data["to"]))
		if toUser == "" || toUser == live.Username {
			return
		}
		if isBlocked(toUser, live.Username) {
			hub.sendJSON(live, map[string]any{"type": "error", "text": "نمی‌توانید به این کاربر پیام بفرستید"})
			return
		}
		dm := buildDM(live, toUser, truncate(text, 800), imageID, data)
		dm.ForwardFrom = fwdDisplay
		dm.VoiceID, dm.VoiceSecs = voiceID, voiceSecs
		db.Create(&dm)
		out := dmJSON(&dm)
		attachReactions("dm", []map[string]any{out})
		payload := map[string]any{"type": "dm", "message": out}
		hub.forEach(func(s *LiveSession) {
			if s.Username == live.Username || s.Username == toUser {
				hub.sendJSON(s, payload)
			}
		})
		return
	}

	roomID := stringOf(data["channel"])
	if roomByID(roomID) == nil || !userCanAccess(live.User, live.Trust, roomID) ||
		!userCanPost(live.User, live.Trust, roomID) {
		hub.sendJSON(live, map[string]any{"type": "error", "text": "اینجا نمی‌توانید پیام بفرستید"})
		return
	}
	msg := buildMessage(live, roomID, truncate(text, 800), imageID, data)
	msg.ForwardFrom = fwdDisplay
	msg.VoiceID, msg.VoiceSecs = voiceID, voiceSecs
	db.Create(&msg)
	out := messageJSON(&msg)
	attachReactions("message", []map[string]any{out})
	hub.broadcastToRoom(map[string]any{"type": "message", "message": out}, roomID, "")
}

// findMessageFor returns the room message when the user may see it.
func findMessageFor(live *LiveSession, id uint) *Message {
	var m Message
	if err := db.First(&m, "id = ?", id).Error; err != nil {
		return nil
	}
	if room := roomByID(m.Channel); room == nil || !userCanAccess(live.User, live.Trust, m.Channel) {
		return nil
	}
	return &m
}

// findDMFor returns a DM when the user is one of its two parties.
func findDMFor(live *LiveSession, id uint) *DM {
	var d DM
	if err := db.First(&d, "id = ?", id).Error; err != nil {
		return nil
	}
	if d.Sender != live.Username && d.Receiver != live.Username {
		return nil
	}
	return &d
}

// ─── Read markers ────────────────────────────────────────────────────────────

// handleRead records how far a user has read and broadcasts the receipt.
// data: room + last_id  OR  dm (partner username) + last_id.
func handleRead(live *LiveSession, data map[string]any) {
	lastID := numberOrNil(data["last_id"])
	if lastID == nil {
		return
	}
	if roomID := stringOf(data["room"]); roomID != "" {
		upsertRead(live.Username, roomID, *lastID)
		hub.broadcastToRoom(map[string]any{
			"type": "room_read", "room": roomID,
			"username": live.Username, "last_id": *lastID,
		}, roomID, "")
		return
	}
	if partner := stringOf(data["dm"]); partner != "" {
		key := dmKey(live.Username, partner)
		upsertRead(live.Username, key, *lastID)
		payload := map[string]any{
			"type": "dm_read", "chat": key, "reader": live.Username, "last_id": *lastID,
		}
		hub.forEach(func(s *LiveSession) {
			if s.Username == live.Username || s.Username == partner {
				hub.sendJSON(s, payload)
			}
		})
	}
}

// upsertRead stores the read marker (one row per user + chat).
func upsertRead(username, chat string, lastID uint) {
	var row ReadRow
	if err := db.First(&row, "username = ? AND chat = ?", username, chat).Error; err != nil {
		db.Create(&ReadRow{Username: username, Chat: chat, LastID: lastID})
		return
	}
	if lastID > row.LastID {
		db.Model(&row).Update("last_id", lastID)
	}
}

// readsFor builds the welcome payload: chat key → last read message id.
func readsFor(username string) map[string]uint {
	out := map[string]uint{}
	var rows []ReadRow
	db.Where("username = ?", username).Find(&rows)
	for _, r := range rows {
		out[r.Chat] = r.LastID
	}
	return out
}

// ─── Drafts ──────────────────────────────────────────────────────────────────

// handleSaveDraft keeps the input box text of one chat. Empty text deletes it.
func handleSaveDraft(live *LiveSession, data map[string]any) {
	chat := strings.TrimSpace(stringOf(data["chat"]))
	if chat == "" {
		return
	}
	text := truncate(strings.TrimSpace(stringOf(data["text"])), 800)
	if text == "" {
		db.Delete(&DraftRow{}, "username = ? AND chat = ?", live.Username, chat)
		return
	}
	var row DraftRow
	if err := db.First(&row, "username = ? AND chat = ?", live.Username, chat).Error; err != nil {
		db.Create(&DraftRow{Username: live.Username, Chat: chat, Text: text})
		return
	}
	db.Model(&row).Update("text", text)
}

// draftsFor builds the welcome payload: chat key → draft text.
func draftsFor(username string) map[string]string {
	out := map[string]string{}
	var rows []DraftRow
	db.Where("username = ?", username).Find(&rows)
	for _, r := range rows {
		out[r.Chat] = r.Text
	}
	return out
}

// ─── Blocking ────────────────────────────────────────────────────────────────

// handleBlock toggles a DM block. data: username, blocked (bool).
func handleBlock(live *LiveSession, data map[string]any) {
	target := strings.TrimSpace(stringOf(data["username"]))
	if target == "" || target == live.Username {
		return
	}
	if boolOf(data["blocked"]) {
		db.Create(&BlockRow{Username: live.Username, Blocked: target})
	} else {
		db.Delete(&BlockRow{}, "username = ? AND blocked = ?", live.Username, target)
	}
	hub.sendJSON(live, map[string]any{"type": "block_state", "username": target, "blocked": boolOf(data["blocked"])})
}

// isBlocked reports whether `owner` has silenced `sender`.
func isBlocked(owner, sender string) bool {
	var count int64
	db.Model(&BlockRow{}).Where("username = ? AND blocked = ?", owner, sender).Count(&count)
	return count > 0
}

// ─── Private invite links ────────────────────────────────────────────────────

// handleInviteReset generates a fresh invite token for a room
// (owner and room admins only — old links stop working immediately).
func handleInviteReset(live *LiveSession, data map[string]any) {
	roomID := stringOf(data["room_id"])
	room := roomByID(roomID)
	if room == nil || !isUserRoom(room) {
		hub.sendJSON(live, map[string]any{"type": "error", "text": "چنین گروه یا کانالی وجود ندارد"})
		return
	}
	if !canManageRoom(live, room, roomRoleOf(live.Username, roomID)) {
		hub.sendJSON(live, map[string]any{"type": "error", "text": "اجازه‌ی مدیریت این اتاق را ندارید"})
		return
	}
	token := newToken(16)
	if err := db.Model(&RoomRow{}).Where("id = ?", roomID).Update("invite", token).Error; err != nil {
		hub.sendJSON(live, map[string]any{"type": "error", "text": "ذخیره ناموفق بود"})
		return
	}
	reloadRooms()
	broadcastRoomsTo()
	hub.sendJSON(live, map[string]any{
		"type": "room_invite", "room_id": roomID, "invite": token,
		"join_url": "/chat#/join/" + token,
	})
}

// ─── Last seen ───────────────────────────────────────────────────────────────

// lastSeenMap lists the last activity of every user (welcome payload).
func lastSeenMap() map[string]int64 {
	out := map[string]int64{}
	var rows []User
	db.Where("last_seen > 0").Find(&rows)
	for _, u := range rows {
		out[u.Username] = u.LastSeen
	}
	return out
}

// touchLastSeen refreshes the last-seen column (throttled by the caller).
func touchLastSeen(username string) {
	db.Model(&User{}).Where("username = ?", username).Update("last_seen", time.Now().Unix())
}
