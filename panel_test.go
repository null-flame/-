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
