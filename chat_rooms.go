package main

import (
	"strings"
	"sync"
)

// ─────────────────────────────────────────────────────────────
//  Rooms, ranks, stickers, avatars — ported from chat_service.py
// ─────────────────────────────────────────────────────────────

// Room describes one chat room.
type Room struct {
	ID       string
	Name     string
	Desc     string
	Image    string
	Type     string // announcement / public / account / team / layer / ugroup / uchannel
	Team     string // only for type "team"
	Level    int    // only for type "layer"
	Category string // channel / group
	Owner    string // only for user-created rooms
	Link     string // public @id (user-created rooms)
	Public   bool   // user-created rooms: joinable without invite
}

// ROOMS is the classic room list used only to SEED the database on the
// very first boot. After that the rooms live in the room_rows table and
// can be created or deleted from the panel.
var ROOMS = []Room{
	{ID: "announcement", Name: "Announcement Channel", Desc: "Official statements — L1 admins only",
		Image: "https://cdn.imgurl.ir/uploads/b120819_1789221806450.png", Type: "announcement", Category: "channel"},
	{ID: "negotiation", Name: "Negotiation", Desc: "Talks with enemies, rivals & friends",
		Image: "https://cdn.imgurl.ir/uploads/o047787_1789300950521.png", Type: "public", Category: "group"},
	{ID: "general", Name: "General", Desc: "Open group for all operators",
		Image: "https://cdn.imgurl.ir/uploads/o047787_1789300950521.png", Type: "account", Category: "group"},
	{ID: "red", Name: "Red Group", Desc: "Red team operations",
		Image: "https://cdn.imgurl.ir/uploads/z444928_1789220774719.png", Type: "team", Team: "RED", Category: "group"},
	{ID: "blue", Name: "Blue Group", Desc: "Blue team operations",
		Image: "https://cdn.imgurl.ir/uploads/a03825_1789221806450.png", Type: "team", Team: "BLUE", Category: "group"},
	{ID: "green", Name: "Green Group", Desc: "Green team operations",
		Image: "https://cdn.imgurl.ir/uploads/t443304_1789335939464.png", Type: "team", Team: "GREEN", Category: "group"},
	{ID: "gray", Name: "Gray Group", Desc: "Gray team operations",
		Image: "https://cdn.imgurl.ir/uploads/o960165_1789223766398.png", Type: "team", Team: "GRAY", Category: "group"},
	{ID: "yellow", Name: "Yellow Group", Desc: "Yellow team operations",
		Image: "https://cdn.imgurl.ir/uploads/w344566_1789223522454.png", Type: "team", Team: "YELLOW", Category: "group"},
	{ID: "layer1", Name: "Layer 1", Desc: "Highest security — L1 clearance",
		Image: "https://cdn.imgurl.ir/uploads/h971156_IMG_20261013_173614_673.jpg", Type: "layer", Level: 1, Category: "group"},
	{ID: "layer2", Name: "Layer 2", Desc: "L2 clearance",
		Image: "", Type: "layer", Level: 2, Category: "group"},
	{ID: "layer3", Name: "Layer 3", Desc: "L3 clearance",
		Image: "", Type: "layer", Level: 3, Category: "group"},
	{ID: "layer4", Name: "Layer 4", Desc: "L4 clearance — all team members",
		Image: "https://cdn.imgurl.ir/uploads/b72596_1789398783677.png", Type: "layer", Level: 4, Category: "group"},
}

// ─── Dynamic room cache ────────────────────────────────────────────────
// The chat reads rooms on every message, so the DB table is loaded into
// memory once and reloaded only when a room is created or deleted.

var roomCache struct {
	sync.RWMutex
	rooms []Room
}

// getRooms returns the room list sorted by display order.
func getRooms() []Room {
	roomCache.RLock()
	defer roomCache.RUnlock()
	return roomCache.rooms
}

// reloadRooms reads the room table from SQLite into the cache.
func reloadRooms() {
	var rows []RoomRow
	db.Order("sort ASC, id ASC").Find(&rows)
	rooms := make([]Room, 0, len(rows))
	for _, row := range rows {
		rooms = append(rooms, Room{
			ID: row.ID, Name: row.Name, Desc: row.Desc, Image: row.Image,
			Type: row.Type, Team: row.Team, Level: row.Level,
			Category: row.Category, Owner: row.Owner,
			Link: row.Link, Public: row.Public,
		})
	}
	roomCache.Lock()
	roomCache.rooms = rooms
	roomCache.Unlock()
}

// roomByID finds a room definition.
func roomByID(id string) *Room {
	for i := range roomCache.rooms {
		if roomCache.rooms[i].ID == id {
			return &roomCache.rooms[i]
		}
	}
	return nil
}

// HARDCODED_AVATARS maps usernames to their official profile pictures.
var HARDCODED_AVATARS = map[string]string{
	"no.python":  "https://cdn.imgurl.ir/uploads/z444928_1789220774719.png",
	"amir":       "https://cdn.imgurl.ir/uploads/a03825_1789221806450.png",
	"ez":         "https://cdn.imgurl.ir/uploads/w344566_1789223522454.png",
	"taha":       "https://cdn.imgurl.ir/uploads/o960165_1789223766398.png",
	"pezeshkean": "https://cdn.imgurl.ir/uploads/t443304_1789335939464.png",
	"kjp":        "https://cdn.imgurl.ir/uploads/k34601_u_2_TSp_Tco.jpeg",
}

// STICKERS is the sticker palette sent to the chat frontend.
// (exact same character list as the Python version).
var STICKERS = []string{
	"♔", "♕", "♖", "♗", "♘", "♙", "♚", "♛",
	"♜", "♝", "♞", "♟", "♩", "♪", "♫", "♬",
	"ϟ", "☀", "☁", "☂", "☃", "⛇", "☽", "☾",
	"❄", "❆", "𖤓", "𖣔", "☏", "✈", "✎", "✏",
	"✐", "𓍝", "⚐", "⚑", "⚖", "𖠦", "𖠿", "𖣘",
	"𖠚", "𖥠", "𖣳", "𓊝", "⛀", "⛁", "⛂", "⛃",
	"⏎", "⇧", "⊞", "⌨", "⎗", "⎘", "⎙", "☺",
	"︎", "☹", "︎", "☠", "︎", "❣", "︎", "❤",
	"︎", "☘", "︎", "⛸", "︎", "♠", "︎", "♥",
	"︎", "♦", "︎", "♣", "︎", "♟", "︎", "⛷",
	"︎", "⛰", "︎", "⏱", "︎", "⏲", "︎", "⚜",
	"︎", "☯", "︎", "☢", "︎", "♡", "♢", "♤",
	"♧", "⚀", "⚁", "⚂", "⚃", "⚄", "⚅", "➊",
	"➋", "➌", "➍", "➎", "➏", "➐", "➑", "➒",
	"➓", "★", "☆", "✡", "✦", "✧", "⌑", "✩",
	"✪", "⍟", "❂", "✫", "✬", "✭", "✮", "✯",
	"✰", "☪", "⚝", "⛤", "⛥", "⛦", "⛧", "⬅",
	"⬆", "⬇",
}

// RANK_COLORS is the color of each team in the UI.
var RANK_COLORS = map[string]string{
	"RED": "#ff3b3b", "BLUE": "#3b9bff", "GREEN": "#2ecc71",
	"GRAY": "#9aa4b2", "YELLOW": "#f1c40f",
}

const goldColor = "#ffd700"

// rankNames maps rank number → title, per team.
var rankNames = map[string]map[Rank]string{
	"RED": {RankShadow: "Spark", RankPhantom: "Glitch", RankSpectre: "Payload",
		RankWraith: "Overload", RankRevenant: "Disruptor", RankECLIPSE: "Exploit",
		RankVoidLord: "Blackout Harbinger", RankGhostPrime: "Chaos Sovereign"},
	"BLUE": {RankShadow: "Shield", RankPhantom: "Lag", RankSpectre: "Freeze",
		RankWraith: "Vanguard", RankRevenant: "Sentinel", RankECLIPSE: "Purifier",
		RankVoidLord: "Iron Bastion", RankGhostPrime: "Apex Defender"},
	"GREEN": {RankShadow: "Signal", RankPhantom: "Patch", RankSpectre: "Gatekeeper",
		RankWraith: "Firewall", RankRevenant: "Encryption", RankECLIPSE: "Architect",
		RankVoidLord: "High Inquisitor", RankGhostPrime: "Fortress Master"},
	"GRAY": {RankShadow: "Trace", RankPhantom: "Lurker", RankSpectre: "Infiltrator",
		RankWraith: "Cipher", RankRevenant: "Specter", RankECLIPSE: "Ghost",
		RankVoidLord: "Eclipse Agent", RankGhostPrime: "Void Director"},
	"YELLOW": {RankShadow: "Scout", RankPhantom: "Analyst", RankSpectre: "Tactician",
		RankWraith: "Commander", RankRevenant: "Strategist", RankECLIPSE: "Overseer",
		RankVoidLord: "Grand Marshal", RankGhostPrime: "Supreme Overlord"},
}

// rankLabel renders "Yellow — Supreme Overlord".
func rankLabel(team string, rank Rank) string {
	names, ok := rankNames[team]
	if !ok {
		names = rankNames["GRAY"]
	}
	title, ok := names[rank]
	if !ok {
		title = "Unknown"
	}
	teamName := strings.ToLower(team)
	if teamName == "" {
		teamName = "gray"
	}
	return strings.ToUpper(teamName[:1]) + teamName[1:] + " — " + title
}

// rankColor returns the team color, gray for guests.
func rankColor(team string) string {
	if c, ok := RANK_COLORS[team]; ok {
		return c
	}
	return "#9aa4b2"
}

// ─────────────────────────────────────────────────────────────
//  Permissions — the new access model:
//  trust 0  → negotiation only
//  trust 1+ → general and the matching layers
// ─────────────────────────────────────────────────────────────

// userCanAccess reports whether a user may read a room.
func userCanAccess(u *User, trust int, roomID string) bool {
	room := roomByID(roomID)
	if room == nil {
		return false
	}
	switch room.Type {
	case "public":
		return true
	case "account":
		return trust >= 1 || u.Admin
	case "announcement":
		return true
	case "team":
		return u.Admin || u.Team == room.Team
	case "layer":
		return (trust != 0 && trust <= room.Level) || (u.Admin && room.Level <= 4)
	case "ugroup", "uchannel":
		if u.Admin {
			return true
		}
		if room.Public {
			return true
		}
		return roomMemberRole(roomID, u.Username) != ""
	}
	return false
}

// userCanPost reports whether a user may write in a room.
func userCanPost(u *User, trust int, roomID string) bool {
	if !userCanAccess(u, trust, roomID) {
		return false
	}
	room := roomByID(roomID)
	if room == nil {
		return false
	}
	switch room.Type {
	case "announcement":
		return u.Admin || trust == 1
	case "uchannel": // channels: only the owner and room admins broadcast
		role := roomMemberRole(roomID, u.Username)
		return u.Admin || role == "owner" || role == "admin"
	case "ugroup": // groups: every member talks, muted members cannot
		member := roomMember(roomID, u.Username)
		return u.Admin || (member != nil && !member.Muted)
	}
	return true
}

// ─── Room membership (user-created groups & channels) ──────────────────────────────

// roomMember returns the membership row, or nil when not a member.
func roomMember(roomID, username string) *RoomMember {
	var m RoomMember
	if err := db.First(&m, "room_id = ? AND username = ?", roomID, username).Error; err != nil {
		return nil
	}
	return &m
}

// roomMemberRole returns "owner" / "admin" / "member", or "" when absent.
func roomMemberRole(roomID, username string) string {
	m := roomMember(roomID, username)
	if m == nil {
		return ""
	}
	return m.Role
}

// roomRoleOf is the same lookup used by the group handlers.
func roomRoleOf(username string, roomID string) string {
	return roomMemberRole(roomID, username)
}

// displayOf returns the custom nickname or the account display name.
func displayOf(u *User) string {
	var row DisplayName
	if err := db.First(&row, "username = ?", u.Username).Error; err == nil && row.Name != "" {
		return row.Name
	}
	if u.Display != "" {
		return u.Display
	}
	return u.Username
}

// userAvatarURL resolves the profile picture: upload > custom URL > official.
func userAvatarURL(username string) string {
	var img AvatarImageRow
	if err := db.First(&img, "username = ?", username).Error; err == nil {
		return "/api/image/" + img.ImageID
	}
	var url AvatarURLRow
	if err := db.First(&url, "username = ?", username).Error; err == nil && url.URL != "" {
		return url.URL
	}
	return HARDCODED_AVATARS[username]
}

// userPayload is the public JSON shape of a user (same as Python).
func userPayload(u *User, trust int) map[string]any {
	return map[string]any{
		"username":         u.Username,
		"display":          displayOf(u),
		"rank":             rankLabel(u.Team, Rank(u.Rank)),
		"color":            rankColor(u.Team),
		"team":             u.Team,
		"admin":            u.Admin,
		"can_post":         u.Admin || u.CanPost,
		"can_manage":       u.Admin || u.CanManage,
		"can_create_group": u.Admin || u.CanCreateGroup,
		"avatar":           userAvatarURL(u.Username),
		"trust_level":      trust,
		"can_monitor":      u.Username == MonitorUser,
	}
}

// roomsForUser builds the room list with per-room access flags.
// User-created rooms also carry their @link, owner, my role and the
// manage flag the frontend uses to show or hide the manage button.
func roomsForUser(u *User, trust int) []map[string]any {
	rooms := getRooms()
	out := make([]map[string]any, 0, len(rooms))
	for _, room := range rooms {
		var image any
		if room.Image != "" {
			image = room.Image
		}
		entry := map[string]any{
			"id": room.ID, "name": room.Name, "desc": room.Desc,
			"image": image, "type": room.Type, "category": room.Category,
			"accessible": userCanAccess(u, trust, room.ID),
			"can_post":   userCanPost(u, trust, room.ID),
		}
		if isUserRoom(&room) {
			entry["link"] = room.Link
			entry["owner"] = room.Owner
			entry["public"] = room.Public
			role := roomMemberRole(room.ID, u.Username)
			entry["my_role"] = role
			entry["can_manage_room"] = u.Admin || role == "owner" || role == "admin"
		}
		out = append(out, entry)
	}
	return out
}

// isUserRoom reports whether a room was created by a user (not seeded).
func isUserRoom(room *Room) bool {
	return room.Type == "ugroup" || room.Type == "uchannel"
}
