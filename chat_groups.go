package main

import (
	"strings"
	"time"
)

// ─────────────────────────────────────────────────────────────────────────────
//  User-created groups & channels — the Telegram-like layer of the chat.
//
//  Every handler here is called from the WebSocket loop (chat_ws.go) and
//  receives the live session plus the raw JSON action. Errors are sent back
//  as {type:"error", text:"..."} in Persian, never as raw panics.
//
//  Room types:
//    ugroup   — members talk freely (unless muted)
//    uchannel — only the owner and room admins broadcast; the rest read
// ─────────────────────────────────────────────────────────────────────────────

// isValidLink checks a public @id: 5..40 chars of a-z, 0-9 and underscore.
func isValidLink(link string) bool {
	if len(link) < 5 || len(link) > 40 {
		return false
	}
	for _, r := range link {
		switch {
		case r >= 'a' && r <= 'z', r >= '0' && r <= '9', r == '_':
		default:
			return false
		}
	}
	return true
}

// linkTaken reports whether a public @id is already used by another room.
func linkTaken(link string) bool {
	var count int64
	db.Model(&RoomRow{}).Where("link = ?", link).Count(&count)
	return count > 0
}

// canManageRoom reports whether a session may manage (kick/mute/promote)
// inside a user-created room. The room owner and site admins always can.
func canManageRoom(live *LiveSession, room *Room, role string) bool {
	return live.User.Admin || room.Owner == live.Username || role == "owner" || role == "admin"
}

// isOwner reports whether the session is the owner of the room.
func isOwner(live *LiveSession, room *Room, role string) bool {
	return live.User.Admin || room.Owner == live.Username || role == "owner"
}

// roomMembersJSON returns every member of a room with display info.
func roomMembersJSON(roomID string) []map[string]any {
	var members []RoomMember
	db.Where("room_id = ?", roomID).Order("role = 'owner' DESC, role = 'admin' DESC, id ASC").Find(&members)
	out := make([]map[string]any, 0, len(members))
	for _, m := range members {
		user := findUser(m.Username)
		row := map[string]any{
			"username": m.Username,
			"role":     m.Role,
			"muted":    m.Muted,
			"joined":   m.JoinedAt,
		}
		if user != nil {
			row["display"] = displayOf(user)
			row["color"] = rankColor(user.Team)
			row["rank"] = rankLabel(user.Team, Rank(user.Rank))
			row["avatar"] = userAvatarURL(user.Username)
		} else {
			row["display"] = m.Username
			row["color"] = "#9aa4b2"
			row["rank"] = ""
			row["avatar"] = ""
		}
		out = append(out, row)
	}
	return out
}

// broadcastRoomsTo sends every connected session its own private room list.
// Room membership changed somewhere, so everyone re-renders their sidebar.
func broadcastRoomsTo() {
	hub.forEach(func(s *LiveSession) {
		hub.sendJSON(s, map[string]any{
			"type":  "rooms",
			"rooms": roomsForUser(s.User, s.Trust),
		})
	})
}

// ─────────────────────────────────────────────────────────────────────────────
//  create_group — new group or channel owned by the caller
// ─────────────────────────────────────────────────────────────────────────────

func handleCreateGroup(live *LiveSession, data map[string]any) {
	if !live.User.Admin && !live.User.CanCreateGroup {
		hub.sendJSON(live, map[string]any{"type": "error", "text": "🚫 اجازه ساخت گروه یا کانال ندارید"})
		return
	}
	name := truncate(strings.TrimSpace(stringOf(data["name"])), 80)
	kind := stringOf(data["kind"]) // "group" or "channel"
	link := strings.ToLower(strings.TrimSpace(stringOf(data["link"])))
	desc := truncate(strings.TrimSpace(stringOf(data["desc"])), 160)
	public := boolOf(data["public"])

	if name == "" {
		hub.sendJSON(live, map[string]any{"type": "error", "text": "نام الزامی است"})
		return
	}
	if kind != "group" && kind != "channel" {
		kind = "group"
	}
	if !isValidLink(link) {
		hub.sendJSON(live, map[string]any{"type": "error", "text": "آی‌دی عمومی باید ۵ تا ۴۰ کاراکتر انگلیسی، عدد و _ باشد"})
		return
	}
	if linkTaken(link) {
		hub.sendJSON(live, map[string]any{"type": "error", "text": "این آی‌دی عمومی قبلاً گرفته شده است"})
		return
	}

	roomType := "ugroup"
	category := "group"
	if kind == "channel" {
		roomType = "uchannel"
		category = "channel"
	}

	// The room id is derived from the @link so join links stay readable.
	roomID := "u_" + link
	var count int64
	db.Model(&RoomRow{}).Where("id = ?", roomID).Count(&count)
	if count > 0 {
		hub.sendJSON(live, map[string]any{"type": "error", "text": "اتاقی با این شناسه وجود دارد"})
		return
	}

	row := RoomRow{
		ID: roomID, Name: name, Desc: desc, Image: stringOf(data["image"]),
		Type: roomType, Category: category, Sort: 1000,
		Owner: live.Username, Link: link, Invite: newToken(16), Public: public,
	}
	if err := db.Create(&row).Error; err != nil {
		hub.sendJSON(live, map[string]any{"type": "error", "text": "ذخیره ناموفق بود"})
		return
	}

	member := RoomMember{
		RoomID: roomID, Username: live.Username, Role: "owner", JoinedAt: time.Now().Unix(),
	}
	db.Create(&member)
	reloadRooms()
	broadcastRoomsTo()

	hub.sendJSON(live, map[string]any{
		"type": "group_created", "room_id": roomID, "link": link,
		"join_url": "/chat#/join/" + link,
	})
}

// ─────────────────────────────────────────────────────────────────────────────
//  join_room / leave_room
// ─────────────────────────────────────────────────────────────────────────────

func handleJoinRoom(live *LiveSession, data map[string]any) {
	// Clients may join by room id, the public @link, or a private invite token.
	roomID := strings.TrimSpace(stringOf(data["room_id"]))
	link := strings.ToLower(strings.TrimSpace(stringOf(data["link"])))
	invite := strings.TrimSpace(stringOf(data["invite"]))
	if roomID == "" && link != "" {
		var row RoomRow
		if err := db.First(&row, "link = ?", link).Error; err != nil {
			hub.sendJSON(live, map[string]any{"type": "error", "text": "چنین گروه یا کانالی وجود ندارد"})
			return
		}
		roomID = row.ID
	}
	if roomID == "" && invite != "" {
		var row RoomRow
		if err := db.First(&row, "invite = ?", invite).Error; err != nil {
			hub.sendJSON(live, map[string]any{"type": "error", "text": "لینک دعوت نامعتبر است یا باطل شده است"})
			return
		}
		roomID = row.ID
	}
	room := roomByID(roomID)
	if room == nil || !isUserRoom(room) {
		hub.sendJSON(live, map[string]any{"type": "error", "text": "چنین گروه یا کانالی وجود ندارد"})
		return
	}

	member := roomMember(room.ID, live.Username)
	// Request-mode invite link: a stranger joining through the link sends
	// a join request to the room managers instead of joining directly.
	if member == nil && invite != "" && room.InviteRequest &&
		room.Owner != live.Username && !live.User.Admin {
		var pending int64
		db.Model(&JoinRequestRow{}).Where("room_id = ? AND username = ?", room.ID, live.Username).Count(&pending)
		if pending > 0 {
			hub.sendJSON(live, map[string]any{
				"type": "join_requested", "room_id": room.ID, "pending": true,
			})
			return
		}
		db.Create(&JoinRequestRow{RoomID: room.ID, Username: live.Username, CreatedAt: time.Now().Unix()})
		notifyRoomManagers(room.ID, map[string]any{
			"type": "join_request", "room_id": room.ID,
			"username": live.Username, "display": displayOf(live.User),
		})
		hub.sendJSON(live, map[string]any{
			"type": "join_requested", "room_id": room.ID, "pending": false,
		})
		return
	}
	if member == nil {
		if !room.Public && room.Owner != live.Username && !live.User.Admin {
			var inviteCount int64
			db.Model(&RoomRow{}).Where("id = ? AND invite = ?", room.ID, invite).Count(&inviteCount)
			if inviteCount == 0 {
				hub.sendJSON(live, map[string]any{"type": "error", "text": "این اتاق خصوصی است — فقط با لینک دعوت"})
				return
			}
		}
		role := "member"
		if room.Owner == live.Username {
			role = "owner"
		}
		member = &RoomMember{
			RoomID: room.ID, Username: live.Username, Role: role, JoinedAt: time.Now().Unix(),
		}
		db.Create(member)
		hub.broadcastToRoom(map[string]any{
			"type": "system", "text": "👋 " + displayOf(live.User) + " عضو شد",
			"color": rankColor(live.User.Team),
		}, room.ID, "")
	}
	broadcastRoomsTo()
	hub.sendJSON(live, map[string]any{
		"type": "room_joined", "room_id": room.ID, "history": roomHistory(room.ID),
		"members": roomMembersJSON(room.ID),
	})
}

func handleLeaveRoom(live *LiveSession, data map[string]any) {
	roomID := strings.TrimSpace(stringOf(data["room_id"]))
	room := roomByID(roomID)
	if room == nil || !isUserRoom(room) {
		return
	}
	if room.Owner == live.Username && !live.User.Admin {
		hub.sendJSON(live, map[string]any{"type": "error", "text": "برای ترک اتاق ابتدا باید آن را حذف یا مالکیت را منتقل کنید"})
		return
	}
	db.Delete(&RoomMember{}, "room_id = ? AND username = ?", roomID, live.Username)
	broadcastRoomsTo()
	hub.sendJSON(live, map[string]any{"type": "room_left", "room_id": roomID})
}

// ─────────────────────────────────────────────────────────────────────────────
//  room_members — member list for the manage dialog
// ─────────────────────────────────────────────────────────────────────────────

func handleRoomMembers(live *LiveSession, data map[string]any) {
	roomID := strings.TrimSpace(stringOf(data["room_id"]))
	if roomByID(roomID) == nil {
		return
	}
	hub.sendJSON(live, map[string]any{
		"type": "room_members", "room_id": roomID, "members": roomMembersJSON(roomID),
	})
}

// ─────────────────────────────────────────────────────────────────────────────
//  room_set_role — promote/demote (owner only)
// ─────────────────────────────────────────────────────────────────────────────

func handleRoomSetRole(live *LiveSession, data map[string]any) {
	roomID := strings.TrimSpace(stringOf(data["room_id"]))
	username := strings.TrimSpace(stringOf(data["username"]))
	role := stringOf(data["role"])
	room := roomByID(roomID)
	if room == nil || !isUserRoom(room) {
		return
	}
	myRole := roomMemberRole(roomID, live.Username)
	if !isOwner(live, room, myRole) {
		hub.sendJSON(live, map[string]any{"type": "error", "text": "فقط مالک اتاق می‌تواند ادمین تعیین کند"})
		return
	}
	if username == room.Owner {
		hub.sendJSON(live, map[string]any{"type": "error", "text": "نمی‌توانید نقش مالک را تغییر دهید"})
		return
	}
	if role != "admin" && role != "member" {
		hub.sendJSON(live, map[string]any{"type": "error", "text": "نقش نامعتبر است"})
		return
	}
	target := roomMember(roomID, username)
	if target == nil {
		hub.sendJSON(live, map[string]any{"type": "error", "text": "این کاربر عضو اتاق نیست"})
		return
	}
	target.Role = role
	db.Save(target)
	broadcastRoomsTo()
	hub.sendJSON(live, map[string]any{
		"type": "room_members", "room_id": roomID, "members": roomMembersJSON(roomID),
	})
}

// ─────────────────────────────────────────────────────────────────────────────
//  room_kick / room_mute / room_unmute
// ─────────────────────────────────────────────────────────────────────────────

func handleRoomKick(live *LiveSession, data map[string]any) {
	roomID := strings.TrimSpace(stringOf(data["room_id"]))
	username := strings.TrimSpace(stringOf(data["username"]))
	room := roomByID(roomID)
	if room == nil || !isUserRoom(room) {
		return
	}
	myRole := roomMemberRole(roomID, live.Username)
	if !canManageRoom(live, room, myRole) {
		hub.sendJSON(live, map[string]any{"type": "error", "text": "اجازه مدیریت این اتاق را ندارید"})
		return
	}
	if room.Owner == username {
		hub.sendJSON(live, map[string]any{"type": "error", "text": "مالک اتاق قابل حذف نیست"})
		return
	}
	target := roomMember(roomID, username)
	if target == nil {
		return
	}
	if target.Role == "admin" && !isOwner(live, room, myRole) {
		hub.sendJSON(live, map[string]any{"type": "error", "text": "حذف ادمین فقط توسط مالک ممکن است"})
		return
	}
	db.Delete(&RoomMember{}, "room_id = ? AND username = ?", roomID, username)
	// If the kicked member is online and lost access, refresh their rooms.
	if s := hub.getByUsername(username); s != nil && !userCanAccess(s.User, s.Trust, roomID) {
		hub.sendJSON(s, map[string]any{"type": "rooms", "rooms": roomsForUser(s.User, s.Trust)})
	}
	broadcastRoomsTo()
	hub.sendJSON(live, map[string]any{
		"type": "room_members", "room_id": roomID, "members": roomMembersJSON(roomID),
	})
}

func handleRoomMute(live *LiveSession, data map[string]any, mute bool) {
	roomID := strings.TrimSpace(stringOf(data["room_id"]))
	username := strings.TrimSpace(stringOf(data["username"]))
	room := roomByID(roomID)
	if room == nil || !isUserRoom(room) || room.Type != "ugroup" {
		return
	}
	myRole := roomMemberRole(roomID, live.Username)
	if !canManageRoom(live, room, myRole) {
		hub.sendJSON(live, map[string]any{"type": "error", "text": "اجازه مدیریت این اتاق را ندارید"})
		return
	}
	target := roomMember(roomID, username)
	if target == nil || target.Role == "owner" {
		return
	}
	target.Muted = mute
	db.Save(target)
	if s := hub.getByUsername(username); s != nil {
		hub.sendJSON(s, map[string]any{
			"type": "muted_state", "room_id": roomID, "muted": mute,
		})
	}
	hub.sendJSON(live, map[string]any{
		"type": "room_members", "room_id": roomID, "members": roomMembersJSON(roomID),
	})
}

// ─────────────────────────────────────────────────────────────────────────────
//  room_update / room_delete
// ─────────────────────────────────────────────────────────────────────────────

func handleRoomUpdate(live *LiveSession, data map[string]any) {
	roomID := strings.TrimSpace(stringOf(data["room_id"]))
	room := roomByID(roomID)
	if room == nil || !isUserRoom(room) {
		return
	}
	if !isOwner(live, room, roomMemberRole(roomID, live.Username)) {
		hub.sendJSON(live, map[string]any{"type": "error", "text": "فقط مالک اتاق می‌تواند تنظیمات را تغییر دهد"})
		return
	}
	var row RoomRow
	if err := db.First(&row, "id = ?", roomID).Error; err != nil {
		return
	}
	if name := truncate(strings.TrimSpace(stringOf(data["name"])), 80); name != "" {
		row.Name = name
	}
	if desc := truncate(strings.TrimSpace(stringOf(data["desc"])), 160); desc != "" || data["desc"] != nil {
		row.Desc = desc
	}
	if img := strings.TrimSpace(stringOf(data["image"])); img != "" {
		row.Image = img
	}
	if data["public"] != nil {
		row.Public = boolOf(data["public"])
	}
	db.Save(&row)
	reloadRooms()
	broadcastRoomsTo()
	hub.sendJSON(live, map[string]any{"type": "room_updated", "room_id": roomID})
}

func handleRoomDelete(live *LiveSession, data map[string]any) {
	roomID := strings.TrimSpace(stringOf(data["room_id"]))
	room := roomByID(roomID)
	if room == nil || !isUserRoom(room) {
		return
	}
	if !isOwner(live, room, roomMemberRole(roomID, live.Username)) {
		hub.sendJSON(live, map[string]any{"type": "error", "text": "فقط مالک یا ادمین سایت می‌تواند اتاق را حذف کند"})
		return
	}
	db.Delete(&RoomRow{}, "id = ?", roomID)
	db.Delete(&RoomMember{}, "room_id = ?", roomID)
	db.Delete(&JoinRequestRow{}, "room_id = ?", roomID)
	db.Delete(&Message{}, "channel = ?", roomID)
	reloadRooms()
	broadcastRoomsTo()
	hub.sendJSON(live, map[string]any{"type": "room_deleted", "room_id": roomID})
}

// ─────────────────────────────────────────────────────────────────────────────
//  edit_message / delete_message
// ─────────────────────────────────────────────────────────────────────────────

func handleEditMessage(live *LiveSession, data map[string]any) {
	rawID := numberOrNil(data["message_id"])
	if rawID == nil {
		return
	}
	text := truncate(strings.TrimSpace(stringOf(data["text"])), 800)
	if text == "" {
		return
	}
	table := stringOf(data["target"])
	if table == "" {
		table = "message"
	}

	if table == "dm" {
		var d DM
		if err := db.First(&d, "id = ?", *rawID).Error; err != nil {
			return
		}
		if d.Sender != live.Username {
			hub.sendJSON(live, map[string]any{"type": "error", "text": "فقط نویسنده پیام می‌تواند آن را ویرایش کند"})
			return
		}
		d.Text = text
		d.EditedAt = time.Now().Unix()
		db.Save(&d)
		payload := map[string]any{"type": "message_edited", "target": "dm", "id": *rawID, "text": text, "edited_at": d.EditedAt}
		hub.forEach(func(s *LiveSession) {
			if s.Username == d.Sender || s.Username == d.Receiver {
				hub.sendJSON(s, payload)
			}
		})
		return
	}

	var m Message
	if err := db.First(&m, "id = ?", *rawID).Error; err != nil {
		return
	}
	if m.Username != live.Username {
		hub.sendJSON(live, map[string]any{"type": "error", "text": "فقط نویسنده پیام می‌تواند آن را ویرایش کند"})
		return
	}
	m.Text = text
	m.EditedAt = time.Now().Unix()
	db.Save(&m)
	hub.broadcastToRoom(map[string]any{
		"type": "message_edited", "target": "message", "id": *rawID,
		"channel": m.Channel, "text": text, "edited_at": m.EditedAt,
	}, m.Channel, "")
}

func handleDeleteMessage(live *LiveSession, data map[string]any) {
	rawID := numberOrNil(data["message_id"])
	if rawID == nil {
		return
	}
	table := stringOf(data["target"])
	if table == "" {
		table = "message"
	}

	if table == "dm" {
		var d DM
		if err := db.First(&d, "id = ?", *rawID).Error; err != nil {
			return
		}
		if d.Sender != live.Username && !live.User.Admin {
			hub.sendJSON(live, map[string]any{"type": "error", "text": "اجازه حذف این پیام را ندارید"})
			return
		}
		db.Delete(&DM{}, "id = ?", *rawID)
		payload := map[string]any{"type": "message_deleted", "target": "dm", "id": *rawID}
		hub.forEach(func(s *LiveSession) {
			if s.Username == d.Sender || s.Username == d.Receiver {
				hub.sendJSON(s, payload)
			}
		})
		return
	}

	var m Message
	if err := db.First(&m, "id = ?", *rawID).Error; err != nil {
		return
	}
	role := roomMemberRole(m.Channel, live.Username)
	room := roomByID(m.Channel)
	mayDelete := m.Username == live.Username || live.User.Admin ||
		(room != nil && isUserRoom(room) && canManageRoom(live, room, role))
	if !mayDelete {
		hub.sendJSON(live, map[string]any{"type": "error", "text": "اجازه حذف این پیام را ندارید"})
		return
	}
	db.Delete(&Message{}, "id = ?", *rawID)
	hub.broadcastToRoom(map[string]any{
		"type": "message_deleted", "target": "message", "id": *rawID, "channel": m.Channel,
	}, m.Channel, "")
}
