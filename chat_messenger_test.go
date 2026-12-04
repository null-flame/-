package main

import (
	"encoding/json"
	"os"
	"testing"
	"time"
)

// ─────────────────────────────────────────────────────────────────────────────
//  Tests for the messenger core: forward, read markers, drafts, blocks,
//  private invite links and voice messages.
// ─────────────────────────────────────────────────────────────────────────────

// drainUntil reads queued payloads until one of the wanted type arrives.
func drainUntil(t *testing.T, live *LiveSession, wantType string) map[string]any {
	t.Helper()
	for i := 0; i < 64; i++ {
		select {
		case raw := <-live.Send:
			var out map[string]any
			if err := json.Unmarshal(raw, &out); err != nil {
				t.Fatalf("bad queued JSON: %v", err)
			}
			if out["type"] == wantType {
				return out
			}
		case <-time.After(time.Second):
			t.Fatalf("no %s queued for %s", wantType, live.Username)
		}
	}
	t.Fatalf("%s never arrived for %s", wantType, live.Username)
	return nil
}

// drainOne reads one queued payload from a live session.
func drainOne(t *testing.T, live *LiveSession) map[string]any {
	t.Helper()
	select {
	case raw := <-live.Send:
		var out map[string]any
		if err := json.Unmarshal(raw, &out); err != nil {
			t.Fatalf("bad queued JSON: %v", err)
		}
		return out
	case <-time.After(time.Second):
		t.Fatal("no queued message for " + live.Username)
		return nil
	}
}

func TestMessengerCore(t *testing.T) {
	os.Setenv("GHOST_ROOT_PASSWORD", "test-password")
	openStore()
	buildRouter()

	alice := &User{Username: "msg_alice", Rank: 3, Team: "RED", CanCreateGroup: true}
	bob := &User{Username: "msg_bob", Rank: 3, Team: "RED"}
	outsider := &User{Username: "msg_outsider", Rank: 3}
	db.Create(alice)
	db.Create(bob)
	db.Create(outsider)

	liveA := &LiveSession{Token: "mt-a", Username: alice.Username, User: alice, Trust: 4, Send: make(chan []byte, 64)}
	liveB := &LiveSession{Token: "mt-b", Username: bob.Username, User: bob, Trust: 4, Send: make(chan []byte, 64)}
	liveO := &LiveSession{Token: "mt-o", Username: outsider.Username, User: outsider, Trust: 0, Send: make(chan []byte, 64)}
	hub.add(liveA)
	hub.add(liveB)
	hub.add(liveO)
	defer func() {
		hub.closeSend(liveA)
		hub.closeSend(liveB)
		hub.closeSend(liveO)
	}()

	// Alice creates a PRIVATE group.
	handleCreateGroup(liveA, map[string]any{"type": "create_group", "name": "Secret", "kind": "group", "link": "msg_secret"})
	drainUntil(t, liveA, "group_created")
	roomID := "u_msg_secret"
	if room := roomByID(roomID); room == nil {
		t.Fatal("created room missing from cache")
	} else if room.Invite == "" {
		t.Fatal("created room must carry an invite token")
	}

	// A private room refuses strangers ...
	handleJoinRoom(liveO, map[string]any{"type": "join_room", "room_id": roomID})
	if got := drainUntil(t, liveO, "error"); got["type"] != "error" {
		t.Fatal("private room must refuse strangers")
	}
	if roomMemberRole(roomID, outsider.Username) != "" {
		t.Fatal("stranger must not join a private room without a token")
	}

	// ... but the invite token opens the door.
	var row RoomRow
	db.First(&row, "id = ?", roomID)
	handleJoinRoom(liveO, map[string]any{"type": "join_room", "invite": row.Invite})
	drainUntil(t, liveO, "room_joined")
	if roomMemberRole(roomID, outsider.Username) != "member" {
		t.Fatal("valid invite token must open a private room")
	}

	// Resetting the invite kills the old token (owner only).
	handleInviteReset(liveB, map[string]any{"type": "room_invite_reset", "room_id": roomID})
	drainUntil(t, liveB, "error") // refusal
	var inviteRow RoomRow
	db.First(&inviteRow, "id = ?", roomID)
	if inviteRow.Invite != row.Invite {
		t.Fatal("non-manager must not reset the invite token")
	}
	handleInviteReset(liveA, map[string]any{"type": "room_invite_reset", "room_id": roomID})
	res := drainUntil(t, liveA, "room_invite")
	if res["invite"] == row.Invite {
		t.Fatalf("owner invite reset failed: %v", res)
	}

	// Voice message: stored with its duration.
	db.Create(&Image{ID: "msg_voice1", Data: "aGk=", Mime: "audio/webm", Size: 2, Owner: alice.Username, CreatedAt: time.Now().Unix()})
	handleRoomMessage(liveA, map[string]any{"type": "message", "channel": roomID, "voice_id": "msg_voice1", "voice_secs": 7})
	var voiceMsg Message
	db.Where("channel = ? AND voice_id = ?", roomID, "msg_voice1").First(&voiceMsg)
	if voiceMsg.ID == 0 || voiceMsg.VoiceSecs != 7 {
		t.Fatal("voice message not stored correctly")
	}
	drainUntil(t, liveA, "message")
	drainUntil(t, liveO, "message")

	// Forward the voice message into Bob's DM.
	handleForward(liveA, map[string]any{"type": "forward", "message_id": voiceMsg.ID, "target": "dm", "to": bob.Username})
	drainUntil(t, liveA, "dm")
	var fwd DM
	db.Where("sender = ? AND receiver = ?", alice.Username, bob.Username).Order("id DESC").First(&fwd)
	if fwd.ID == 0 || fwd.ForwardFrom != alice.Username || fwd.VoiceID != "msg_voice1" {
		t.Fatalf("forward into DM wrong: %+v", fwd)
	}

	// Forward a room message into another room is not tested twice — the
	// DM path above covers source lookup, rights and the copy itself.

	// Read markers: Bob reads the room up to the voice message.
	handleRead(liveB, map[string]any{"type": "read", "room": roomID, "last_id": voiceMsg.ID})
	var rr ReadRow
	db.First(&rr, "username = ? AND chat = ?", bob.Username, roomID)
	if rr.LastID != voiceMsg.ID {
		t.Fatalf("room read marker wrong: %+v", rr)
	}
	// DM read marker uses the sorted a|b chat key.
	handleRead(liveB, map[string]any{"type": "read", "dm": alice.Username, "last_id": fwd.ID})
	var drr ReadRow
	db.First(&drr, "username = ? AND chat = ?", bob.Username, dmKey(alice.Username, bob.Username))
	if drr.LastID != fwd.ID {
		t.Fatalf("dm read marker wrong: %+v", drr)
	}
	if readsFor(bob.Username)[roomID] != voiceMsg.ID || readsFor(bob.Username)[dmKey(alice.Username, bob.Username)] != fwd.ID {
		t.Fatal("readsFor must expose both markers")
	}

	// Drafts: saved, then removed when emptied.
	handleSaveDraft(liveA, map[string]any{"type": "save_draft", "chat": roomID, "text": "yeki daram midam"})
	if draftsFor(alice.Username)[roomID] != "yeki daram midam" {
		t.Fatal("draft not saved")
	}
	handleSaveDraft(liveA, map[string]any{"type": "save_draft", "chat": roomID, "text": ""})
	if _, ok := draftsFor(alice.Username)[roomID]; ok {
		t.Fatal("empty draft must be deleted")
	}

	// Blocking: Bob silences Alice — her DM is refused, Bob's own still works.
	handleBlock(liveB, map[string]any{"type": "block", "username": alice.Username, "blocked": true})
	if !isBlocked(bob.Username, alice.Username) {
		t.Fatal("block row missing")
	}
	handleDM(liveA, map[string]any{"type": "dm", "to": bob.Username, "text": "salam"})
	if got := drainUntil(t, liveA, "error"); got["type"] != "error" {
		t.Fatalf("blocked DM must answer an error, got %v", got)
	}
	handleDM(liveB, map[string]any{"type": "dm", "to": bob.Username, "text": "self note"})
	drainUntil(t, liveB, "dm")
	var selfDM DM
	db.Where("sender = ? AND receiver = ?", bob.Username, bob.Username).Order("id DESC").First(&selfDM)
	if selfDM.ID == 0 || selfDM.Text != "self note" {
		t.Fatal("Saved Messages (self DM) must keep working")
	}

	// Last seen: the touch helper persists activity.
	touchLastSeen(alice.Username)
	if lastSeenMap()[alice.Username] == 0 {
		t.Fatal("lastSeenMap must include touched users")
	}
}

// TestJoinByRequest covers the "approve to join" invite-link mode:
// pending requests, manager listing, approve / reject, and invite reset
// clearing the pending queue.
func TestJoinByRequest(t *testing.T) {
	os.Setenv("GHOST_ROOT_PASSWORD", "test-password")
	openStore()
	buildRouter()

	alice := &User{Username: "req_alice", Rank: 3, Team: "RED", CanCreateGroup: true}
	bob := &User{Username: "req_bob", Rank: 3, Team: "RED"}
	carol := &User{Username: "req_carol", Rank: 3, Team: "RED"}
	db.Create(alice)
	db.Create(bob)
	db.Create(carol)

	liveA := &LiveSession{Token: "jr-a", Username: alice.Username, User: alice, Trust: 4, Send: make(chan []byte, 64)}
	liveB := &LiveSession{Token: "jr-b", Username: bob.Username, User: bob, Trust: 4, Send: make(chan []byte, 64)}
	liveC := &LiveSession{Token: "jr-c", Username: carol.Username, User: carol, Trust: 4, Send: make(chan []byte, 64)}
	hub.add(liveA)
	hub.add(liveB)
	hub.add(liveC)
	defer func() {
		hub.closeSend(liveA)
		hub.closeSend(liveB)
		hub.closeSend(liveC)
	}()

	handleCreateGroup(liveA, map[string]any{"type": "create_group", "name": "Gate", "kind": "group", "link": "req_gate"})
	drainUntil(t, liveA, "group_created")
	roomID := "u_req_gate"
	token := roomByID(roomID).Invite
	if token == "" {
		t.Fatal("created room must have an invite token")
	}

	// Switch the invite link to approval mode.
	handleInviteMode(liveA, map[string]any{"type": "invite_mode", "room_id": roomID, "request": true})
	drainUntil(t, liveA, "room_invite_mode")
	if !roomByID(roomID).InviteRequest {
		t.Fatal("invite_request flag must be stored")
	}

	// Carol joins through the link -> a join request, NOT membership.
	handleJoinRoom(liveC, map[string]any{"type": "join_room", "invite": token})
	if got := drainUntil(t, liveC, "join_requested"); got["pending"] != false {
		t.Fatalf("first request must be pending=false, got %v", got)
	}
	if got := drainUntil(t, liveA, "join_request"); got["username"] != carol.Username {
		t.Fatalf("manager must be notified, got %v", got)
	}
	var count int64
	db.Model(&JoinRequestRow{}).Where("room_id = ?", roomID).Count(&count)
	if count != 1 {
		t.Fatal("one pending request expected")
	}
	if roomMember(roomID, carol.Username) != nil {
		t.Fatal("request mode must not add the member yet")
	}

	// A second attempt does not duplicate the row.
	handleJoinRoom(liveC, map[string]any{"type": "join_room", "invite": token})
	if got := drainUntil(t, liveC, "join_requested"); got["pending"] != true {
		t.Fatalf("second attempt must be pending=true, got %v", got)
	}

	// The manager sees the pending list.
	handleJoinRequestList(liveA, map[string]any{"type": "join_requests", "room_id": roomID})
	list := drainUntil(t, liveA, "join_requests")
	reqs := list["requests"].([]any)
	if len(reqs) != 1 || reqs[0].(map[string]any)["username"] != carol.Username {
		t.Fatalf("pending list wrong: %v", reqs)
	}

	// Bob also asks to join, then gets REJECTED.
	handleJoinRoom(liveB, map[string]any{"type": "join_room", "invite": token})
	drainUntil(t, liveB, "join_requested")
	drainUntil(t, liveA, "join_request")
	handleJoinRequestDecide(liveA, map[string]any{"type": "join_request_decide", "room_id": roomID, "username": bob.Username, "approve": false})
	if got := drainUntil(t, liveB, "join_rejected"); got["type"] != "join_rejected" {
		t.Fatalf("rejected user must be notified, got %v", got)
	}
	if roomMember(roomID, bob.Username) != nil {
		t.Fatal("rejected user must not become a member")
	}

	// Carol is APPROVED -> member + room delivered to her client.
	handleJoinRequestDecide(liveA, map[string]any{"type": "join_request_decide", "room_id": roomID, "username": carol.Username, "approve": true})
	drainUntil(t, liveC, "room_joined")
	if roomMember(roomID, carol.Username) == nil {
		t.Fatal("approved user must become a member")
	}

	// Resetting the invite drops the dead link's pending requests.
	handleJoinRoom(liveB, map[string]any{"type": "join_room", "invite": token})
	drainUntil(t, liveB, "join_requested")
	handleInviteReset(liveA, map[string]any{"type": "room_invite_reset", "room_id": roomID})
	drainUntil(t, liveA, "room_invite")
	db.Model(&JoinRequestRow{}).Where("room_id = ?", roomID).Count(&count)
	if count != 0 {
		t.Fatal("invite reset must clear pending requests")
	}
	handleJoinRoom(liveB, map[string]any{"type": "join_room", "invite": token})
	if got := drainUntil(t, liveB, "error"); got["type"] != "error" {
		t.Fatalf("old token must be dead, got %v", got)
	}
}
