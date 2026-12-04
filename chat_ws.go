package main

import (
	"encoding/json"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/gorilla/websocket"
)

// ─────────────────────────────────────────────────────────────
//  WebSocket layer — one goroutine per client for writing,
//  a hub map for broadcasts. Ported from chat_api.py.
// ─────────────────────────────────────────────────────────────

// LiveSession is one connected websocket client.
type LiveSession struct {
	Token    string
	Username string
	User     *User // account snapshot taken at connect time
	Trust    int
	IP       string
	Send     chan []byte
	close    sync.Once
	done     chan struct{}
	lastSync int64 // last time this session flushed User.LastSeen (own goroutine only)
}

// Hub tracks every live session and broadcasts to them.
type Hub struct {
	mu       sync.Mutex
	sessions map[string]*LiveSession
}

var hub = &Hub{sessions: map[string]*LiveSession{}}

// add registers a session.
func (h *Hub) add(s *LiveSession) {
	h.mu.Lock()
	h.sessions[s.Token] = s
	h.mu.Unlock()
}

// remove drops a session from the map.
func (h *Hub) remove(token string) {
	h.mu.Lock()
	delete(h.sessions, token)
	h.mu.Unlock()
}

// get returns one live session.
func (h *Hub) get(token string) *LiveSession {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.sessions[token]
}

// getByUsername returns the first live session of a username (or nil).
func (h *Hub) getByUsername(username string) *LiveSession {
	h.mu.Lock()
	defer h.mu.Unlock()
	for _, s := range h.sessions {
		if s.Username == username {
			return s
		}
	}
	return nil
}

// forEach runs fn on a snapshot of all sessions.
func (h *Hub) forEach(fn func(s *LiveSession)) {
	h.mu.Lock()
	list := make([]*LiveSession, 0, len(h.sessions))
	for _, s := range h.sessions {
		list = append(list, s)
	}
	h.mu.Unlock()
	for _, s := range list {
		fn(s)
	}
}

// count returns how many clients are online.
func (h *Hub) count() int {
	h.mu.Lock()
	defer h.mu.Unlock()
	return len(h.sessions)
}

// closeSend shuts down a session's writer exactly once.
func (h *Hub) closeSend(s *LiveSession) {
	h.mu.Lock()
	delete(h.sessions, s.Token)
	h.mu.Unlock()
	s.close.Do(func() { close(s.Send) })
}

// sendJSON pushes one payload into a session's write queue.
func (h *Hub) sendJSON(s *LiveSession, payload map[string]any) {
	data, err := json.Marshal(payload)
	if err != nil {
		return
	}
	select {
	case s.Send <- data:
	default: // queue full — drop instead of blocking the whole hub
	}
}

// broadcast sends a payload to every connected client (optionally skipping one).
func (h *Hub) broadcast(payload map[string]any, excludeToken string) {
	h.forEach(func(s *LiveSession) {
		if s.Token != excludeToken {
			hub.sendJSON(s, payload)
		}
	})
}

// broadcastToRoom sends a payload only to clients allowed in the room.
func (h *Hub) broadcastToRoom(payload map[string]any, roomID, excludeToken string) {
	room := roomByID(roomID)
	if room == nil {
		return
	}
	h.forEach(func(s *LiveSession) {
		if s.Token == excludeToken {
			return
		}
		if userCanAccess(s.User, s.Trust, roomID) {
			hub.sendJSON(s, payload)
		}
	})
}

// sendToUser sends a payload to every live session of one username.
func (h *Hub) sendToUser(username string, payload map[string]any) {
	h.forEach(func(s *LiveSession) {
		if s.Username == username {
			h.sendJSON(s, payload)
		}
	})
}

// sendToTokens sends a payload to specific session tokens (monitor fans).
func (h *Hub) sendToTokens(tokens []string, payload map[string]any) {
	for _, t := range tokens {
		if s := h.get(t); s != nil {
			hub.sendJSON(s, payload)
		}
	}
}

// broadcastPresence pushes the online list to everyone.
func broadcastPresence() {
	users := onlineUsers()
	hub.broadcast(map[string]any{"type": "presence", "users": users, "count": len(users)}, "")
}

// onlineUsers lists distinct online users (like GhostDB.online_users).
func onlineUsers() []map[string]any {
	seen := map[string]bool{}
	out := []map[string]any{}
	hub.forEach(func(s *LiveSession) {
		if seen[s.Username] {
			return
		}
		seen[s.Username] = true
		out = append(out, map[string]any{
			"username":    s.Username,
			"display":     displayOf(s.User),
			"rank":        rankLabel(s.User.Team, Rank(s.User.Rank)),
			"color":       rankColor(s.User.Team),
			"admin":       s.User.Admin,
			"team":        s.User.Team,
			"muted":       sessionMuted(s.Token),
			"avatar":      userAvatarURL(s.Username),
			"trust_level": s.Trust,
			"ip":          s.IP,
		})
	})
	return out
}

// sessionMuted reads the mute flag from the DB session row.
func sessionMuted(token string) bool {
	var row Session
	if err := db.First(&row, "token = ?", token).Error; err != nil {
		return false
	}
	return row.Muted
}

// sessionWithUser loads a DB session plus its user account.
func sessionWithUser(token string) (*Session, *User) {
	var row Session
	if err := db.First(&row, "token = ?", token).Error; err != nil {
		return nil, nil
	}
	var user User
	if err := db.First(&user, "username = ?", row.Username).Error; err != nil {
		return nil, nil
	}
	return &row, &user
}

var upgrader = websocket.Upgrader{
	CheckOrigin: func(r *http.Request) bool { return true }, // same CORS policy as Python
}

// ─────────────────────────────────────────────────────────────
//  WS endpoint
// ─────────────────────────────────────────────────────────────

// handleWS is /ws — auth first, then a message loop.
func handleWS(w http.ResponseWriter, r *http.Request) {
	conn, err := upgrader.Upgrade(w, r, nil)
	if err != nil {
		return
	}
	ip := clientIP(r)
	ua := userAgent(r)
	token := ""

	defer func() {
		conn.Close()
		if token != "" {
			onDisconnect(token)
			monitor.logWS(ip, "?", token, "disconnect", ua)
		}
	}()

	// First message must be {"type":"auth","token":"..."}.
	_, raw, err := conn.ReadMessage()
	if err != nil {
		return
	}
	var hello struct {
		Type  string `json:"type"`
		Token string `json:"token"`
	}
	if json.Unmarshal(raw, &hello) != nil || hello.Type != "auth" {
		writeWS(conn, map[string]any{"type": "error", "text": "توکن نامعتبر"})
		conn.WriteControl(websocket.CloseMessage, websocket.FormatCloseMessage(4001, "auth"), time.Now().Add(time.Second))
		return
	}
	token = hello.Token

	sessRow, user := sessionWithUser(token)
	if sessRow == nil || user == nil {
		writeWS(conn, map[string]any{"type": "error", "text": "توکن نامعتبر"})
		conn.WriteControl(websocket.CloseMessage, websocket.FormatCloseMessage(4002, "bad token"), time.Now().Add(time.Second))
		return
	}
	if sessRow.IP == "" {
		sessRow.IP = ip
		db.Save(sessRow)
	}
	trust := trustLevelOf(user)
	touchLastSeen(user.Username)

	live := &LiveSession{
		Token: token, Username: user.Username, User: user,
		Trust: trust, IP: ip, Send: make(chan []byte, 64), done: make(chan struct{}),
	}
	hub.add(live)
	go writePump(conn, live)

	monitor.logWS(ip, user.Username, token, "connect", ua)

	// History of every accessible room + all DM conversations.
	history := map[string]any{}
	pinned := map[string]any{}
	for _, room := range getRooms() {
		if userCanAccess(user, trust, room.ID) {
			history[room.ID] = roomHistory(room.ID)
			if p := pinnedFor(room.ID); p != nil {
				pinned[room.ID] = p
			}
		}
	}
	hub.sendJSON(live, map[string]any{
		"type": "welcome", "you": userPayload(user, trust),
		"rooms": roomsForUser(user, trust), "history": history,
		"pinned":     pinned,
		"dm_history": allDMsFor(user.Username), "stickers": STICKERS,
		"reads": readsFor(user.Username), "drafts": draftsFor(user.Username),
		"last_seen": lastSeenMap(),
	})

	hub.broadcast(map[string]any{
		"type": "system", "text": "👻 " + displayOf(user) + " joined Ghost Union",
		"color": rankColor(user.Team),
	}, token)
	broadcastPresence()

	// Message loop.
	for {
		_, raw, err := conn.ReadMessage()
		if err != nil {
			return
		}
		var data map[string]any
		if json.Unmarshal(raw, &data) != nil {
			continue
		}
		// Keep the last-seen column fresh (one small write per minute).
		if ts := time.Now().Unix(); ts-live.lastSync > 60 {
			live.lastSync = ts
			touchLastSeen(live.Username)
		}
		msgType, _ := data["type"].(string)

		switch msgType {
		case "message":
			if !handleRoomMessage(live, data) {
				return // banned users get disconnected
			}
		case "dm":
			if !handleDM(live, data) {
				return
			}
		case "typing":
			room, _ := data["channel"].(string)
			if room == "" || roomByID(room) == nil {
				continue
			}
			hub.broadcastToRoom(map[string]any{
				"type": "typing", "channel": room, "username": live.Username,
				"display": displayOf(live.User), "typing": boolOf(data["typing"]),
			}, room, token)
		case "ping":
			hub.sendJSON(live, map[string]any{"type": "pong", "t": now()})
		case "create_group":
			handleCreateGroup(live, data)
		case "join_room":
			handleJoinRoom(live, data)
		case "leave_room":
			handleLeaveRoom(live, data)
		case "room_members":
			handleRoomMembers(live, data)
		case "room_set_role":
			handleRoomSetRole(live, data)
		case "room_kick":
			handleRoomKick(live, data)
		case "room_mute":
			handleRoomMute(live, data, true)
		case "room_unmute":
			handleRoomMute(live, data, false)
		case "room_update":
			handleRoomUpdate(live, data)
		case "room_delete":
			handleRoomDelete(live, data)
		case "react":
			handleReact(live, data)
		case "pin":
			handlePin(live, data)
		case "forward":
			handleForward(live, data)
		case "read":
			handleRead(live, data)
		case "save_draft":
			handleSaveDraft(live, data)
		case "block":
			handleBlock(live, data)
		case "room_invite_reset":
			handleInviteReset(live, data)
		case "invite_mode":
			handleInviteMode(live, data)
		case "join_requests":
			handleJoinRequestList(live, data)
		case "join_request_decide":
			handleJoinRequestDecide(live, data)
		case "edit_message":
			handleEditMessage(live, data)
		case "delete_message":
			handleDeleteMessage(live, data)
		default:
			if strings.HasPrefix(msgType, "monitor_") {
				if !handleMonitorAction(live, data, msgType) {
					return
				}
			} else if msgType == "admin" {
				if !live.User.Admin {
					hub.sendJSON(live, map[string]any{"type": "error", "text": "دسترسی ادمین ندارید"})
					continue
				}
				if !handleAdminAction(live, data) {
					return
				}
			}
		}
	}
}

// writePump drains the Send queue into the socket (one goroutine per client).
func writePump(conn *websocket.Conn, live *LiveSession) {
	for data := range live.Send {
		if err := conn.WriteMessage(websocket.TextMessage, data); err != nil {
			return
		}
	}
	conn.Close()
}

// writeWS sends one message directly (used before the hub knows the client).
func writeWS(conn *websocket.Conn, payload map[string]any) {
	data, _ := json.Marshal(payload)
	conn.WriteMessage(websocket.TextMessage, data)
}

// boolOf converts any JSON value into a bool.
func boolOf(v any) bool {
	b, _ := v.(bool)
	return b
}

// onDisconnect marks the DB session and tells everyone the user left.
func onDisconnect(token string) {
	row, user := sessionWithUser(token)
	if user == nil {
		return
	}
	hub.remove(token)
	monitor.mu.Lock()
	delete(monitor.subscribers, token)
	monitor.mu.Unlock()
	touchLastSeen(user.Username)
	_ = row
	hub.broadcast(map[string]any{
		"type": "system", "text": "💨 " + displayOf(user) + " left",
	}, token)
	broadcastPresence()
}

// ─────────────────────────────────────────────────────────────
//  Message + DM handling
// ─────────────────────────────────────────────────────────────

// isBanned checks the ban table.
func isBanned(username string) bool {
	var count int64
	db.Model(&BanRow{}).Where("username = ?", username).Count(&count)
	return count > 0
}

// handleRoomMessage stores and fans out one room message.
// Returns false when the client must be disconnected.
func handleRoomMessage(live *LiveSession, data map[string]any) bool {
	if isBanned(live.Username) {
		hub.sendJSON(live, map[string]any{"type": "error", "text": "⛔ مسدود هستید"})
		return false
	}
	if sessionMuted(live.Token) {
		hub.sendJSON(live, map[string]any{"type": "error", "text": "🔇 در حالت سکوت"})
		return true
	}
	roomID, _ := data["channel"].(string)
	if roomID == "" || roomByID(roomID) == nil {
		hub.sendJSON(live, map[string]any{"type": "error", "text": "ابتدا یک گروه یا کانال انتخاب کنید"})
		return true
	}
	if !userCanAccess(live.User, live.Trust, roomID) {
		hub.sendJSON(live, map[string]any{"type": "error", "text": "دسترسی ندارید"})
		return true
	}
	if !userCanPost(live.User, live.Trust, roomID) {
		hub.sendJSON(live, map[string]any{"type": "error", "text": "🔒 فقط L1 می‌توانند بنویسند"})
		return true
	}

	text := truncate(strings.TrimSpace(stringOf(data["text"])), 800)
	imageID, _ := data["image_id"].(string)
	if imageID != "" && !imageExists(imageID) {
		imageID = ""
	}
	voiceID, _ := data["voice_id"].(string)
	if voiceID != "" && !imageExists(voiceID) {
		voiceID = ""
	}
	if text == "" && imageID == "" && voiceID == "" {
		return true
	}

	msg := buildMessage(live, roomID, text, imageID, data)
	msg.VoiceID, msg.VoiceSecs = voiceFields(data, voiceID)
	db.Create(&msg)
	out := messageJSON(&msg)
	attachReactions("message", []map[string]any{out})
	hub.broadcastToRoom(map[string]any{"type": "message", "message": out}, roomID, "")
	return true
}

// handleDM stores and delivers one private message.
func handleDM(live *LiveSession, data map[string]any) bool {
	if isBanned(live.Username) {
		hub.sendJSON(live, map[string]any{"type": "error", "text": "⛔ مسدود هستید"})
		return false
	}
	if sessionMuted(live.Token) {
		hub.sendJSON(live, map[string]any{"type": "error", "text": "🔇 در حالت سکوت"})
		return true
	}
	toUser := strings.TrimSpace(stringOf(data["to"]))
	if toUser == "" {
		return true
	}
	// Saving to yourself is allowed — it is the Saved Messages chat.
	if toUser != live.Username && isBanned(toUser) {
		hub.sendJSON(live, map[string]any{"type": "error", "text": "کاربر مسدود است"})
		return true
	}
	// The receiver may have silenced this sender.
	if toUser != live.Username && isBlocked(toUser, live.Username) {
		hub.sendJSON(live, map[string]any{"type": "error", "text": "پیام شما به این کاربر مسدود است"})
		return true
	}

	text := truncate(strings.TrimSpace(stringOf(data["text"])), 800)
	imageID, _ := data["image_id"].(string)
	if imageID != "" && !imageExists(imageID) {
		imageID = ""
	}
	voiceID, _ := data["voice_id"].(string)
	if voiceID != "" && !imageExists(voiceID) {
		voiceID = ""
	}
	if text == "" && imageID == "" && voiceID == "" {
		return true
	}

	dm := buildDM(live, toUser, text, imageID, data)
	dm.VoiceID, dm.VoiceSecs = voiceFields(data, voiceID)
	db.Create(&dm)
	out := dmJSON(&dm)
	attachReactions("dm", []map[string]any{out})
	payload := map[string]any{"type": "dm", "message": out}
	hub.forEach(func(s *LiveSession) {
		if s.Username == live.Username || s.Username == toUser {
			hub.sendJSON(s, payload)
		}
	})
	return true
}

// stringOf converts a JSON value into a plain string.
func stringOf(v any) string {
	s, _ := v.(string)
	return s
}

// replySnapshot looks a reply target up in the DB (works across restarts).
func replySnapshot(table, roomID, toUser, fromUser string, msgID uint) (id uint, display, color, preview string, hasImage bool) {
	if table == "dm" {
		var d DM
		if err := db.First(&d, "id = ?", msgID).Error; err != nil {
			return 0, "", "", "", false
		}
		if !((d.Sender == toUser && d.Receiver == fromUser) ||
			(d.Sender == fromUser && d.Receiver == toUser)) {
			return 0, "", "", "", false
		}
		id, display, color = d.ID, d.Display, d.Color
		preview, hasImage = d.Text, d.ImageID != ""
	} else {
		var m Message
		if err := db.First(&m, "id = ? AND channel = ?", msgID, roomID).Error; err != nil {
			return 0, "", "", "", false
		}
		id, display, color = m.ID, m.Display, m.Color
		preview, hasImage = m.Text, m.ImageID != ""
	}
	if preview == "" && hasImage {
		preview = "📷 image"
	}
	return id, display, color, truncate(preview, 80), hasImage
}

// buildMessage assembles a Message row (including the reply snapshot).
func buildMessage(live *LiveSession, roomID, text, imageID string, data map[string]any) Message {
	m := Message{
		Channel: roomID, Username: live.Username,
		Display: displayOf(live.User), Color: rankColor(live.User.Team),
		RankText: rankLabel(live.User.Team, Rank(live.User.Rank)),
		Text:     text, ImageID: imageID, AvatarURL: userAvatarURL(live.Username),
		IsAdmin: live.User.Admin, TrustLevel: live.Trust,
		Team: orGuest(live.User.Team), CreatedAt: time.Now().Unix(),
	}
	if rawID := numberOrNil(data["reply_to"]); rawID != nil {
		if id, disp, col, preview, hasImg := replySnapshot("message", roomID, "", "", *rawID); id != 0 {
			m.ReplyID = id
			m.ReplyText = preview
			m.ReplyColor = col
			m.ReplyDisplay = disp
			m.ReplyImage = hasImg
		}
	}
	return m
}

// buildDM assembles a DM row (including the reply snapshot).
func buildDM(live *LiveSession, toUser, text, imageID string, data map[string]any) DM {
	d := DM{
		Sender: live.Username, Receiver: toUser, Username: live.Username,
		Display: displayOf(live.User), Color: rankColor(live.User.Team),
		RankText: rankLabel(live.User.Team, Rank(live.User.Rank)),
		Text:     text, ImageID: imageID, AvatarURL: userAvatarURL(live.Username),
		IsAdmin: live.User.Admin, TrustLevel: live.Trust,
		Team: orGuest(live.User.Team), CreatedAt: time.Now().Unix(),
	}
	if rawID := numberOrNil(data["reply_to"]); rawID != nil {
		if id, disp, col, preview, hasImg := replySnapshot("dm", "", toUser, live.Username, *rawID); id != 0 {
			d.ReplyID = id
			d.ReplyText = preview
			d.ReplyColor = col
			d.ReplyDisplay = disp
			d.ReplyImage = hasImg
		}
	}
	return d
}

// voiceFields validates the voice attachment of an outgoing message.
func voiceFields(data map[string]any, voiceID string) (string, int) {
	if voiceID == "" {
		return "", 0
	}
	secs := 0
	if n := numberOrNil(data["voice_secs"]); n != nil {
		secs = int(*n)
	}
	return voiceID, secs
}

// numberOrNil extracts an unsigned number from a JSON value (id fields).
func numberOrNil(v any) *uint {
	switch n := v.(type) {
	case float64:
		if n > 0 {
			u := uint(n)
			return &u
		}
	case int:
		if n > 0 {
			u := uint(n)
			return &u
		}
	case uint:
		return &n
	case uint64:
		if n > 0 {
			u := uint(n)
			return &u
		}
	case string:
		if u, err := parseUint(n); err == nil && u > 0 {
			return &u
		}
	}
	return nil
}

// orGuest replaces an empty team with GUEST.
func orGuest(team string) string {
	if team == "" {
		return "GUEST"
	}
	return team
}

// dmKey builds the sorted "a|b" conversation key (same as Python).
func dmKey(a, b string) string {
	if a > b {
		a, b = b, a
	}
	return a + "|" + b
}

// imageExists checks the image table.
func imageExists(id string) bool {
	var count int64
	db.Model(&Image{}).Where("id = ?", id).Count(&count)
	return count > 0
}

// ─────────────────────────────────────────────────────────────
//  JSON shapes for stored chat data
// ─────────────────────────────────────────────────────────────

// timeOf renders HH:MM:SS for a stored timestamp.
func timeOf(ts int64) string {
	return time.Unix(ts, 0).Format("15:04:05")
}

// replyToJSON shapes the reply preview (null when there is none).
func replyToJSON(id uint, display, text, color string, hasImage bool) any {
	if id == 0 {
		return nil
	}
	return map[string]any{
		"id": id, "display": display, "color": color,
		"text": text, "has_image": hasImage,
	}
}

// messageJSON is the client-side shape of one room message.
func messageJSON(m *Message) map[string]any {
	out := map[string]any{
		"id": m.ID, "time": timeOf(m.CreatedAt), "ts": float64(m.CreatedAt),
		"channel": m.Channel, "user": m.Username, "username": m.Username, "display": m.Display,
		"color": m.Color, "rank_text": m.RankText, "text": m.Text,
		"image_id": m.ImageID, "avatar_url": m.AvatarURL,
		"is_admin": m.IsAdmin, "trust_level": m.TrustLevel, "team": m.Team,
		"reply_to":  replyToJSON(m.ReplyID, m.ReplyDisplay, m.ReplyText, m.ReplyColor, m.ReplyImage),
		"edited_at": editedOrNull(m.EditedAt),
	}
	if m.ForwardFrom != "" {
		out["forwarded_from"] = m.ForwardFrom
	}
	if m.VoiceID != "" {
		out["voice_id"] = m.VoiceID
		out["voice_secs"] = m.VoiceSecs
	}
	return out
}

// editedOrNull renders the edit timestamp (null when never edited).
func editedOrNull(ts int64) any {
	if ts == 0 {
		return nil
	}
	return float64(ts)
}

// dmJSON is the client-side shape of one private message.
func dmJSON(d *DM) map[string]any {
	out := map[string]any{
		"id": d.ID, "time": timeOf(d.CreatedAt), "ts": float64(d.CreatedAt),
		"sender": d.Sender, "receiver": d.Receiver, "user": d.Username,
		"display": d.Display, "color": d.Color, "rank_text": d.RankText,
		"text": d.Text, "image_id": d.ImageID, "avatar_url": d.AvatarURL,
		"is_admin": d.IsAdmin, "trust_level": d.TrustLevel, "team": d.Team,
		"reply_to":  replyToJSON(d.ReplyID, d.ReplyDisplay, d.ReplyText, d.ReplyColor, d.ReplyImage),
		"edited_at": editedOrNull(d.EditedAt),
	}
	if d.ForwardFrom != "" {
		out["forwarded_from"] = d.ForwardFrom
	}
	if d.VoiceID != "" {
		out["voice_id"] = d.VoiceID
		out["voice_secs"] = d.VoiceSecs
	}
	return out
}

// roomHistory returns the last 150 messages of a room, oldest first.
func roomHistory(channel string) []map[string]any {
	var rows []Message
	db.Where("channel = ?", channel).Order("id DESC").Limit(150).Find(&rows)
	out := make([]map[string]any, 0, len(rows))
	for i := len(rows) - 1; i >= 0; i-- {
		out = append(out, messageJSON(&rows[i]))
	}
	attachReactions("message", out)
	return out
}

// dmHistory returns the last 200 DMs between two users, oldest first.
func dmHistory(a, b string) []map[string]any {
	var rows []DM
	key := dmKey(a, b)
	parts := strings.Split(key, "|")
	db.Where("(sender = ? AND receiver = ?) OR (sender = ? AND receiver = ?)",
		parts[0], parts[1], parts[1], parts[0]).
		Order("id DESC").Limit(200).Find(&rows)
	out := make([]map[string]any, 0, len(rows))
	for i := len(rows) - 1; i >= 0; i-- {
		out = append(out, dmJSON(&rows[i]))
	}
	attachReactions("dm", out)
	return out
}

// allDMsFor groups every DM conversation of a user by partner.
func allDMsFor(username string) map[string]any {
	out := map[string]any{}
	var rows []DM
	db.Where("sender = ? OR receiver = ?", username, username).Order("id ASC").Find(&rows)
	for _, d := range rows {
		other := d.Receiver
		if d.Sender == username {
			other = d.Sender
		}
		if other == username {
			continue
		}
		list, _ := out[other].([]map[string]any)
		list = append(list, dmJSON(&d))
		if len(list) > 150 {
			list = list[len(list)-150:]
		}
		out[other] = list
	}
	for k := range out {
		if list, ok := out[k].([]map[string]any); ok {
			attachReactions("dm", list)
		}
	}
	return out
}
