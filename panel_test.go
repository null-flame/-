package main

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
)

// ─────────────────────────────────────────────────────────────────────
//  Tests for the delegated panel access model:
//  admin / can_post / can_manage and the rank rules.
// ─────────────────────────────────────────────────────────────────────

// callPanel sends one JSON request to the router and decodes the answer.
func callPanel(t *testing.T, r http.Handler, method, path, body string) map[string]any {
	t.Helper()
	req, _ := http.NewRequest(method, path, strings.NewReader(body))
	rec := httptest.NewRecorder()
	r.ServeHTTP(rec, req)
	var out map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
		t.Fatalf("%s %s: bad JSON: %v", method, path, err)
	}
	return out
}

func TestPanelDelegation(t *testing.T) {
	os.Setenv("GHOST_ROOT_PASSWORD", "test-password")
	openStore()
	r := buildRouter()

	// Root logs in.
	rootLogin := callPanel(t, r, "POST", "/api/login", `{"username":"no.python","password":"test-password"}`)
	if rootLogin["ok"] != true {
		t.Fatal("root login failed")
	}
	rootToken := rootLogin["token"].(string)

	// Root creates a delegated leader: can_post + can_manage, rank 5.
	res := callPanel(t, r, "POST", "/api/admin/users",
		`{"token":"`+rootToken+`","username":"test_leader","password":"pw-leader","team":"RED","rank":5,"trust":2,"can_post":true,"can_manage":true}`)
	if res["ok"] != true {
		t.Fatalf("cannot create delegated leader: %v", res)
	}

	// The leader logs in.
	leaderLogin := callPanel(t, r, "POST", "/api/login", `{"username":"test_leader","password":"pw-leader"}`)
	leaderToken := leaderLogin["token"].(string)
	if leaderLogin["can_post"] != true || leaderLogin["can_manage"] != true || leaderLogin["admin"] != false {
		t.Fatalf("leader payload wrong: %v", leaderLogin)
	}

	// Leader creates a LOWER-rank account — allowed.
	res = callPanel(t, r, "POST", "/api/admin/users",
		`{"token":"`+leaderToken+`","username":"test_soldier","password":"pw-soldier","team":"RED","rank":3,"trust":1}`)
	if res["ok"] != true {
		t.Fatalf("leader must create lower-rank account: %v", res)
	}

	// Leader tries an EQUAL rank — must be refused.
	res = callPanel(t, r, "POST", "/api/admin/users",
		`{"token":"`+leaderToken+`","username":"test_peer","password":"pw","rank":5}`)
	if res["ok"] == true {
		t.Fatal("leader must not create an equal-rank account")
	}

	// Leader tries to grant admin — must be refused.
	res = callPanel(t, r, "POST", "/api/admin/users",
		`{"token":"`+leaderToken+`","username":"test_peer2","password":"pw","rank":2,"admin":true}`)
	if res["ok"] == true {
		t.Fatal("leader must not grant admin")
	}

	// Leader creates a post; the author must be the leader's own username.
	res = callPanel(t, r, "POST", "/api/admin/posts",
		`{"token":"`+leaderToken+`","post":{"slug":"test-leader-post","title":"T","content":"hello"}}`)
	if res["ok"] != true {
		t.Fatalf("leader cannot create post: %v", res)
	}
	post := findPost("test-leader-post")
	if post == nil || post.Author != "test_leader" {
		t.Fatalf("post author must be the logged-in user, got %+v", post)
	}

	// Leader edits their own post — allowed, through PUT.
	res = callPanel(t, r, "PUT", "/api/admin/posts",
		`{"token":"`+leaderToken+`","post":{"slug":"test-leader-post","title":"T2","content":"hi"}}`)
	if res["ok"] != true {
		t.Fatalf("leader must edit their own post: %v", res)
	}

	// A post owned by someone else may NOT be edited by the leader.
	db.Create(&Post{Slug: "test-root-post", Title: "root", Content: "x", Author: RootUsername})
	res = callPanel(t, r, "PUT", "/api/admin/posts",
		`{"token":"`+leaderToken+`","post":{"slug":"test-root-post","title":"hack","content":"x"}}`)
	if res["ok"] == true {
		t.Fatal("leader must not edit another author's post")
	}

	// An account WITHOUT can_post is refused everywhere.
	db.Create(&User{Username: "test_guest", PasswordHash: hashPassword("pw"), Rank: 3})
	guestLogin := callPanel(t, r, "POST", "/api/login", `{"username":"test_guest","password":"pw"}`)
	guestToken := guestLogin["token"].(string)
	res = callPanel(t, r, "POST", "/api/admin/posts",
		`{"token":"`+guestToken+`","post":{"slug":"test-guest-post","title":"T","content":"x"}}`)
	if res["ok"] == true {
		t.Fatal("user without can_post must not create posts")
	}
	res = callPanel(t, r, "POST", "/api/admin/users",
		`{"token":"`+guestToken+`","username":"x","password":"pw","rank":1}`)
	if res["ok"] == true {
		t.Fatal("user without can_manage must not create accounts")
	}

	// ── Rooms (admins only) ──
	res = callPanel(t, r, "POST", "/api/admin/rooms",
		`{"token":"`+rootToken+`","id":"test-room","name":"Test Room","type":"layer","level":2,"sort":50}`)
	if res["ok"] != true {
		t.Fatalf("admin cannot create room: %v", res)
	}
	if roomByID("test-room") == nil {
		t.Fatal("new room is not live in the room cache")
	}
	res = callPanel(t, r, "POST", "/api/admin/rooms",
		`{"token":"`+leaderToken+`","id":"test-room2","name":"X","type":"public"}`)
	if res["ok"] == true {
		t.Fatal("non-admin must not create rooms")
	}
	res = callPanel(t, r, "POST", "/api/admin/rooms/delete", `{"token":"`+rootToken+`","id":"test-room"}`)
	if res["ok"] != true || roomByID("test-room") != nil {
		t.Fatal("room deletion failed")
	}
}

// ─────────────────────────────────────────────────────────────────────────────
//  Tests for the Telegram-like layer: user groups & channels, roles,
//  joining by public @link, message editing and deletion.
// ─────────────────────────────────────────────────────────────────────────────

// callGroup runs one fake WS action directly against its handler.
// (The WS loop only dispatches; these handlers take the same inputs.)
func callGroup(live *LiveSession, data map[string]any) map[string]any {
	// Drain whatever the handler answers into the session queue.
	switch data["type"] {
	case "create_group":
		handleCreateGroup(live, data)
	case "join_room":
		handleJoinRoom(live, data)
	case "edit_message":
		handleEditMessage(live, data)
	case "delete_message":
		handleDeleteMessage(live, data)
	}
	drain := <-live.Send
	var out map[string]any
	_ = json.Unmarshal(drain, &out)
	return out
}

func TestUserGroupsAndChannels(t *testing.T) {
	os.Setenv("GHOST_ROOT_PASSWORD", "test-password")
	openStore()
	buildRouter()

	root := &User{Username: RootUsername, Admin: true, Rank: 8, Team: "RED"}
	member := &User{Username: "grp_member", Rank: 3, Team: "RED"}
	db.Create(member)
	outsider := &User{Username: "grp_outsider", Rank: 3}
	db.Create(outsider)

	liveRoot := &LiveSession{Token: "t-root", Username: root.Username, User: root, Trust: 4, Send: make(chan []byte, 32)}
	liveMember := &LiveSession{Token: "t-member", Username: member.Username, User: member, Trust: 4, Send: make(chan []byte, 32)}
	liveOutsider := &LiveSession{Token: "t-out", Username: outsider.Username, User: outsider, Trust: 0, Send: make(chan []byte, 32)}

	// An account without can_create_group is refused.
	noPerm := &User{Username: "grp_noperm", Rank: 3}
	res := callGroup(&LiveSession{Token: "t-np", Username: noPerm.Username, User: noPerm, Send: make(chan []byte, 8)},
		map[string]any{"type": "create_group", "name": "X", "kind": "group", "link": "noperm_grp"})
	if res["type"] == "group_created" {
		t.Fatal("user without can_create_group must not create groups")
	}

	// Root creates a public group with a valid @link.
	res = callGroup(liveRoot, map[string]any{"type": "create_group", "name": "Ops Room", "kind": "group", "link": "ops_room", "public": true})
	if res["type"] != "group_created" {
		t.Fatalf("create group failed: %v", res)
	}
	if roomByID("u_ops_room") == nil || roomMemberRole("u_ops_room", root.Username) != "owner" {
		t.Fatal("room cache or owner role missing after create")
	}

	// The @link must be unique.
	res = callGroup(liveMember, map[string]any{"type": "create_group", "name": "Copycat", "kind": "group", "link": "ops_room"})
	if res["type"] == "group_created" {
		t.Fatal("duplicate @link must be refused")
	}

	// A public group can be joined by link.
	res = callGroup(liveMember, map[string]any{"type": "join_room", "link": "ops_room"})
	if res["type"] != "room_joined" || roomMemberRole("u_ops_room", member.Username) != "member" {
		t.Fatalf("join by link failed: %v", res)
	}

	// Private channel: only the owner (root) broadcasts; member only reads.
	res = callGroup(liveRoot, map[string]any{"type": "create_group", "name": "News", "kind": "channel", "link": "news_feed"})
	if res["type"] != "group_created" {
		t.Fatalf("create channel failed: %v", res)
	}
	if userCanPost(member, 4, "u_news_feed") {
		t.Fatal("plain member must not broadcast in a channel")
	}
	if !userCanPost(root, 4, "u_news_feed") {
		t.Fatal("owner must be able to broadcast in a channel")
	}

	// Only the owner promotes; a plain member cannot.
	liveRoot2 := liveRoot
	handleRoomSetRole(liveRoot2, map[string]any{"type": "room_set_role", "room_id": "u_ops_room", "username": member.Username, "role": "admin"})
	if roomMemberRole("u_ops_room", member.Username) != "admin" {
		t.Fatal("owner promotion failed")
	}
	handleRoomSetRole(liveMember, map[string]any{"type": "room_set_role", "room_id": "u_ops_room", "username": outsider.Username, "role": "admin"})
	if roomMemberRole("u_ops_room", outsider.Username) == "admin" {
		t.Fatal("non-owner must not promote")
	}

	// Mute: muted members cannot post in a ugroup.
	handleRoomMute(liveRoot2, map[string]any{"type": "room_mute", "room_id": "u_ops_room", "username": outsider.Username}, false)
	// outsider is not a member of the public group; join first, then mute.
	handleJoinRoom(liveOutsider, map[string]any{"type": "join_room", "room_id": "u_ops_room"})
	handleRoomMute(liveRoot2, map[string]any{"type": "room_mute", "room_id": "u_ops_room", "username": outsider.Username}, true)
	if userCanPost(outsider, 0, "u_ops_room") {
		t.Fatal("muted member must not post")
	}

	// Edit + delete: only the author (or managers) may.
	msg := Message{Channel: "u_ops_room", Username: member.Username, Display: "m", Text: "hello", CreatedAt: 1}
	db.Create(&msg)
	handleEditMessage(liveMember, map[string]any{"type": "edit_message", "message_id": float64(msg.ID), "text": "edited!"})
	var edited Message
	db.First(&edited, "id = ?", msg.ID)
	if edited.Text != "edited!" || edited.EditedAt == 0 {
		t.Fatal("author edit failed")
	}
	handleEditMessage(liveOutsider, map[string]any{"type": "edit_message", "message_id": float64(msg.ID), "text": "hack"})
	db.First(&edited, "id = ?", msg.ID)
	if edited.Text != "edited!" {
		t.Fatal("non-author must not edit")
	}
	handleDeleteMessage(liveMember, map[string]any{"type": "delete_message", "message_id": float64(msg.ID)})
	var count int64
	db.Model(&Message{}).Where("id = ?", msg.ID).Count(&count)
	if count != 0 {
		t.Fatal("author delete failed")
	}
}

// ─────────────────────────────────────────────────────────────────────────────
//  Tests for reactions, pins and the removal of the legacy default rooms.
// ─────────────────────────────────────────────────────────────────────────────

func TestReactionsAndPins(t *testing.T) {
	os.Setenv("GHOST_ROOT_PASSWORD", "test-password")
	openStore()

	admin := &User{Username: RootUsername, Admin: true, Rank: 8, Team: "RED"}
	member := &User{Username: "rx_member", Rank: 3, Team: "RED"}
	db.Create(member)
	liveAdmin := &LiveSession{Token: "rx-a", Username: admin.Username, User: admin, Trust: 4, Send: make(chan []byte, 32)}
	liveMember := &LiveSession{Token: "rx-m", Username: member.Username, User: member, Trust: 4, Send: make(chan []byte, 32)}

	db.Create(&RoomRow{ID: "u_rx_room", Name: "RX", Type: "ugroup", Category: "group", Owner: admin.Username, Link: "rx_room", Public: true})
	db.Create(&RoomMember{RoomID: "u_rx_room", Username: member.Username, Role: "member", JoinedAt: 1})
	reloadRooms()

	msg := Message{Channel: "u_rx_room", Username: member.Username, Display: "m", Text: "hello", CreatedAt: 1}
	db.Create(&msg)

	// Member reacts; the row must exist.
	handleReact(liveMember, map[string]any{"type": "react", "message_id": float64(msg.ID), "target": "message", "emoji": "👍"})
	var count int64
	db.Model(&ReactionRow{}).Where("msg_id = ?", msg.ID).Count(&count)
	if count != 1 {
		t.Fatal("reaction was not stored")
	}

	// Same reaction again → removed (toggle).
	handleReact(liveMember, map[string]any{"type": "react", "message_id": float64(msg.ID), "target": "message", "emoji": "👍"})
	db.Model(&ReactionRow{}).Where("msg_id = ?", msg.ID).Count(&count)
	if count != 0 {
		t.Fatal("reaction toggle did not remove the row")
	}

	// Admin pins; only one pin per room.
	m1 := Message{Channel: "u_rx_room", Username: admin.Username, Display: "a", Text: "first", CreatedAt: 2}
	m2 := Message{Channel: "u_rx_room", Username: admin.Username, Display: "a", Text: "second", CreatedAt: 3}
	db.Create(&m1)
	db.Create(&m2)
	handlePin(liveAdmin, map[string]any{"type": "pin", "message_id": float64(m1.ID)})
	handlePin(liveAdmin, map[string]any{"type": "pin", "message_id": float64(m2.ID)})
	var pins int64
	db.Model(&Message{}).Where("channel = ? AND pinned = ?", "u_rx_room", true).Count(&pins)
	if pins != 1 {
		t.Fatalf("expected exactly 1 pinned message, got %d", pins)
	}
	if pinnedFor("u_rx_room") == nil || pinnedFor("u_rx_room")["text"] != "second" {
		t.Fatal("pinned message lookup failed")
	}
}

func TestLegacyRoomsRemoved(t *testing.T) {
	os.Setenv("GHOST_ROOT_PASSWORD", "test-password")
	openStore()

	// The classic default rooms must never exist, even on an old database.
	db.Create(&RoomRow{ID: "negotiation", Name: "Old", Type: "public", Category: "group"})
	cleanupLegacyRooms()
	reloadRooms()
	if roomByID("negotiation") != nil {
		t.Fatal("legacy default room still present after cleanup")
	}
}
