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
	// Pending requests belong to the dead link.
	db.Delete(&JoinRequestRow{}, "room_id = ?", roomID)
	reloadRooms()
	broadcastRoomsTo()
	hub.sendJSON(live, map[string]any{
		"type": "room_invite", "room_id": roomID, "invite": token,
		"join_url": "/chat#/join/" + token,
	})
}

// handleInviteMode switches the private invite link between direct join
// and "approve to join" (a join request is sent to the room managers).
func handleInviteMode(live *LiveSession, data map[string]any) {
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
	request := boolOf(data["request"])
	if err := db.Model(&RoomRow{}).Where("id = ?", roomID).
		Update("invite_request", request).Error; err != nil {
		hub.sendJSON(live, map[string]any{"type": "error", "text": "ذخیره ناموفق بود"})
		return
	}
	reloadRooms()
	broadcastRoomsTo()
	hub.sendJSON(live, map[string]any{
		"type": "room_invite_mode", "room_id": roomID, "request": request,
	})
}

// handleJoinRequestList sends the pending join requests of one room
// to a room manager (the manage modal loads them on demand).
func handleJoinRequestList(live *LiveSession, data map[string]any) {
	roomID := stringOf(data["room_id"])
	room := roomByID(roomID)
	if room == nil || !isUserRoom(room) {
		return
	}
	if !canManageRoom(live, room, roomRoleOf(live.Username, roomID)) {
		return
	}
	hub.sendJSON(live, map[string]any{
		"type": "join_requests", "room_id": roomID,
		"requests": joinRequestsFor(roomID),
	})
}

// handleJoinRequestDecide approves or rejects one pending join request.
func handleJoinRequestDecide(live *LiveSession, data map[string]any) {
	roomID := stringOf(data["room_id"])
	username := strings.TrimSpace(stringOf(data["username"]))
	room := roomByID(roomID)
	if room == nil || !isUserRoom(room) || username == "" {
		return
	}
	if !canManageRoom(live, room, roomRoleOf(live.Username, roomID)) {
		hub.sendJSON(live, map[string]any{"type": "error", "text": "اجازه‌ی مدیریت این اتاق را ندارید"})
		return
	}
	var req JoinRequestRow
	if err := db.First(&req, "room_id = ? AND username = ?", roomID, username).Error; err != nil {
		return
	}
	db.Delete(&req)

	if !boolOf(data["approve"]) {
		notifyRoomManagers(roomID, map[string]any{
			"type": "join_requests_changed", "room_id": roomID,
		})
		hub.sendToUser(username, map[string]any{
			"type": "join_rejected", "room_id": roomID, "room_name": room.Name,
		})
		return
	}

	if roomMember(roomID, username) == nil {
		member := &RoomMember{RoomID: roomID, Username: username, Role: "member", JoinedAt: time.Now().Unix()}
		db.Create(member)
		name, color := username, rankColor("")
		if u := userByUsername(username); u != nil {
			name, color = displayOf(u), rankColor(u.Team)
		}
		hub.broadcastToRoom(map[string]any{
			"type": "system", "text": "👋 " + name + " عضو شد",
			"color": color,
		}, roomID, "")
	}
	broadcastRoomsTo()
	// Deliver the room to the approved user on every live session of theirs.
	joined := map[string]any{
		"type": "room_joined", "room_id": roomID,
		"history": roomHistory(roomID), "members": roomMembersJSON(roomID),
	}
	hub.forEach(func(s *LiveSession) {
		if s.Username == username {
			hub.sendJSON(s, joined)
		}
	})
	notifyRoomManagers(roomID, map[string]any{
		"type": "join_requests_changed", "room_id": roomID,
	})
}

// userByUsername loads one account (nil when it does not exist).
func userByUsername(username string) *User {
	var u User
	if err := db.First(&u, "username = ?", username).Error; err != nil {
		return nil
	}
	return &u
}

// joinRequestsFor lists the pending join requests of a room.
func joinRequestsFor(roomID string) []map[string]any {
	var rows []JoinRequestRow
	db.Where("room_id = ?", roomID).Order("id ASC").Find(&rows)
	out := make([]map[string]any, 0, len(rows))
	for _, r := range rows {
		display := r.Username
		if u := userByUsername(r.Username); u != nil {
			display = displayOf(u)
		}
		out = append(out, map[string]any{
			"username": r.Username,
			"display":  display,
			"ts":       float64(r.CreatedAt),
		})
	}
	return out
}

// notifyRoomManagers pushes a payload to every live session that can
// manage the room (owner, room admins, site admins).
func notifyRoomManagers(roomID string, payload map[string]any) {
	room := roomByID(roomID)
	if room == nil {
		return
	}
	hub.forEach(func(s *LiveSession) {
		if canManageRoom(s, room, roomRoleOf(s.Username, roomID)) {
			hub.sendJSON(s, payload)
		}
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
