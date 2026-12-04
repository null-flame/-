package main

import (
	"log"
	"time"

	"github.com/glebarez/sqlite"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"
)

// ─────────────────────────────────────────────────────────────
//  Models — every table below is stored in ghost.db on disk.
//  GORM maps each struct to a table automatically (AutoMigrate).
// ─────────────────────────────────────────────────────────────

// User is a chat/blog account. The root user (no.python) is seeded at boot
// and can create the other accounts from the panel.
//
// Delegated permissions (given by root to trusted leaders):
//
//	CanPost        — may create posts, and edit/delete their own posts.
//	CanManage      — may create accounts with a lower rank; no admin/can_manage.
//	CanCreateGroup — may create their own groups & channels in the chat
//	                 (default ON for every new account).
type User struct {
	Username       string `gorm:"primaryKey;size:32"`
	PasswordHash   string // format: "salt$sha256hex"
	Team           string // RED / BLUE / GREEN / GRAY / YELLOW / ""
	Rank           int    // 1..8 (RankShadow..RankGhostPrime)
	Admin          bool
	CanPost        bool
	CanManage      bool
	CanCreateGroup bool
	Display        string `gorm:"size:32"`
	TrustLevel     int    // 0 = negotiation only, 1+ = general & layers
	LastSeen       int64  // unix time of the last WS activity (last-seen status)
	CreatedAt      time.Time
}

// Session is a login token. Stored in the DB so sessions survive restarts.
type Session struct {
	Token      string `gorm:"primaryKey;size:64"`
	Username   string `gorm:"index"`
	IP         string `gorm:"size:64"`
	Muted      bool
	JoinedAt   int64
	LastSeenAt int64
}

// Message is one chat message in a room.
type Message struct {
	ID           uint   `gorm:"primaryKey;autoIncrement"`
	Channel      string `gorm:"index"`
	Username     string
	Display      string `gorm:"size:32"`
	Color        string `gorm:"size:16"`
	RankText     string `gorm:"size:64"`
	Text         string `gorm:"size:800"`
	ImageID      string `gorm:"size:64"`
	AvatarURL    string `gorm:"size:300"`
	IsAdmin      bool
	TrustLevel   int
	Team         string `gorm:"size:16"`
	ReplyID      uint
	ReplyText    string `gorm:"size:80"`
	ReplyColor   string `gorm:"size:16"`
	ReplyDisplay string `gorm:"size:32"`
	ReplyImage   bool
	ForwardFrom  string `gorm:"size:32"` // display name of the original author when forwarded
	VoiceID      string `gorm:"size:64"` // image-table id of a recorded voice message
	VoiceSecs    int    // voice message duration in seconds
	Pinned       bool   // pinned by a room admin (rooms only)
	EditedAt     int64  // non-zero = the text was edited
	CreatedAt    int64  `gorm:"index"`
}

// DM is one private message between two users.
type DM struct {
	ID           uint   `gorm:"primaryKey;autoIncrement"`
	Sender       string `gorm:"index"`
	Receiver     string `gorm:"index"`
	Username     string
	Display      string `gorm:"size:32"`
	Color        string `gorm:"size:16"`
	RankText     string `gorm:"size:64"`
	Text         string `gorm:"size:800"`
	ImageID      string `gorm:"size:64"`
	AvatarURL    string `gorm:"size:300"`
	IsAdmin      bool
	TrustLevel   int
	Team         string `gorm:"size:16"`
	ReplyID      uint
	ReplyText    string `gorm:"size:80"`
	ReplyColor   string `gorm:"size:16"`
	ReplyDisplay string `gorm:"size:32"`
	ReplyImage   bool
	ForwardFrom  string `gorm:"size:32"` // display name of the original author when forwarded
	VoiceID      string `gorm:"size:64"` // image-table id of a recorded voice message
	VoiceSecs    int    // voice message duration in seconds
	EditedAt     int64  // non-zero = the text was edited
	CreatedAt    int64  `gorm:"index"`
}

// Image is an uploaded picture stored as base64 (same as the Python version).
type Image struct {
	ID        string `gorm:"primaryKey;size:64"`
	Data      string
	Mime      string `gorm:"size:40"`
	Size      int
	Owner     string `gorm:"size:32"`
	CreatedAt int64
}

// RoomRow is a chat room. Seeded with the 12 classic rooms at first boot;
// admins can create or delete rooms from the panel.
//
// User-created rooms use Type "ugroup" (members talk) or "uchannel"
// (only the owner and room admins post, everyone else reads).
//
//	Owner  — username of the creator
//	Link   — public @id (uniqueness is enforced in code, see linkTaken),
//	         used in join links /chat#/join/<link>
//	Public — false = join only through the owner / an invite link
type RoomRow struct {
	ID       string `gorm:"primaryKey;size:60"`
	Name     string `gorm:"size:80"`
	Desc     string `gorm:"size:160"`
	Image    string `gorm:"size:300"`
	Type     string `gorm:"size:20"` // announcement / public / account / team / layer / ugroup / uchannel
	Team     string `gorm:"size:16"`
	Level    int
	Category string `gorm:"size:16"` // channel / group
	Sort     int
	Owner    string `gorm:"size:32;index"`
	Link     string `gorm:"size:40;index"` // uniqueness enforced in code
	Invite   string `gorm:"size:32;index"` // revocable invite token (regenerated on demand)
	// InviteRequest: true = the invite link sends a join request to the
	// owner instead of joining directly (Telegram "approve to join").
	InviteRequest bool
	Public        bool
}

// ReactionRow is one emoji reaction of one user on one message.
// Target is "message" (room) or "dm" (private); toggling deletes the row.
type ReactionRow struct {
	ID       uint   `gorm:"primaryKey;autoIncrement"`
	Target   string `gorm:"size:12;uniqueIndex:idx_reaction"`
	MsgID    uint   `gorm:"uniqueIndex:idx_reaction"`
	Username string `gorm:"size:32;uniqueIndex:idx_reaction"`
	Emoji    string `gorm:"size:8;uniqueIndex:idx_reaction"`
}

// ReadRow stores how far a user has read one chat. Chat is the room id for
// rooms and the "a|b" conversation key for direct messages.
type ReadRow struct {
	ID       uint   `gorm:"primaryKey;autoIncrement"`
	Username string `gorm:"size:32;uniqueIndex:idx_read"`
	Chat     string `gorm:"size:60;uniqueIndex:idx_read"`
	LastID   uint
}

// DraftRow is one unsent input box text per chat, kept across restarts.
type DraftRow struct {
	ID       uint   `gorm:"primaryKey;autoIncrement"`
	Username string `gorm:"size:32;uniqueIndex:idx_draft"`
	Chat     string `gorm:"size:60;uniqueIndex:idx_draft"`
	Text     string `gorm:"size:800"`
}

// JoinRequestRow is one pending "approve to join" request for a
// request-mode invite link. One row per user per room.
type JoinRequestRow struct {
	ID        uint   `gorm:"primaryKey;autoIncrement"`
	RoomID    string `gorm:"size:60;uniqueIndex:idx_joinreq"`
	Username  string `gorm:"size:32;uniqueIndex:idx_joinreq"`
	CreatedAt int64
}

// BlockRow silences direct messages from one user to another.
type BlockRow struct {
	ID       uint   `gorm:"primaryKey;autoIncrement"`
	Username string `gorm:"size:32;uniqueIndex:idx_block"` // the blocking user
	Blocked  string `gorm:"size:32;uniqueIndex:idx_block"` // the blocked user
}

// RoomMember is one user inside a user-created room.
// Role is "owner", "admin" or "member"; Muted silences one member.
type RoomMember struct {
	ID       uint   `gorm:"primaryKey;autoIncrement"`
	RoomID   string `gorm:"size:60;uniqueIndex:idx_room_user"`
	Username string `gorm:"size:32;uniqueIndex:idx_room_user"`
	Role     string `gorm:"size:12;default:member"` // owner / admin / member
	Muted    bool
	JoinedAt int64
}

// Post is a blog post. This replaces the old remote a.json completely.
type Post struct {
	Slug     string `gorm:"primaryKey;size:120"`
	Title    string `gorm:"size:200"`
	Excerpt  string `gorm:"size:400"`
	Content  string
	Cover    string `gorm:"size:300"`
	Author   string `gorm:"size:32"` // filled automatically from the logged-in user
	Team     string `gorm:"size:16"`
	Rank     string `gorm:"size:64"`
	Date     string `gorm:"size:32;index"`
	Tags     string `gorm:"size:400"` // comma-separated
	Featured bool
}

// Comment is a blog comment (with optional nesting through ParentID).
type Comment struct {
	ID        uint   `gorm:"primaryKey;autoIncrement"`
	Slug      string `gorm:"index"`
	Author    string `gorm:"size:24"`
	Text      string `gorm:"size:1000"`
	ParentID  *uint
	CreatedAt int64
}

// ViewRow counts post views.
type ViewRow struct {
	Slug  string `gorm:"primaryKey;size:120"`
	Count int
}

// Visitor is one IP that browsed the blog pages.
type Visitor struct {
	IP        string `gorm:"primaryKey;size:64"`
	FirstSeen int64
	LastSeen  int64
	Views     int
	UserAgent string `gorm:"size:220"`
}

// BanRow is a permanently banned chat username.
type BanRow struct {
	Username string `gorm:"primaryKey;size:32"`
}

// DisplayName is a custom nickname chosen by the user.
type DisplayName struct {
	Username string `gorm:"primaryKey;size:32"`
	Name     string `gorm:"size:32"`
}

// AvatarURLRow is a custom profile picture URL chosen by the user.
type AvatarURLRow struct {
	Username string `gorm:"primaryKey;size:32"`
	URL      string `gorm:"size:1000"`
}

// AvatarImageRow links a user to an uploaded image (as their avatar).
type AvatarImageRow struct {
	Username string `gorm:"primaryKey;size:32"`
	ImageID  string `gorm:"size:64"`
}

// ─────────────────────────────────────────────────────────────
//  Opening the database
// ─────────────────────────────────────────────────────────────

// db is the single database handle used everywhere.
var db *gorm.DB

// openStore opens ghost.db, enables WAL mode, and migrates all tables.
func openStore() {
	var err error
	db, err = gorm.Open(sqlite.Open(DBFile+"?_journal_mode=WAL&_busy_timeout=5000"), &gorm.Config{
		Logger: logger.Default.LogMode(logger.Silent),
	})
	if err != nil {
		log.Fatal("cannot open database: ", err)
	}

	tables := []any{
		&User{}, &Session{}, &Message{}, &DM{}, &Image{},
		&Post{}, &Comment{}, &ViewRow{}, &Visitor{}, &BanRow{},
		&DisplayName{}, &AvatarURLRow{}, &AvatarImageRow{}, &RoomRow{},
		&RoomMember{}, &JoinRequestRow{}, &ReactionRow{}, &ReadRow{}, &DraftRow{}, &BlockRow{},
	}
	if err := db.AutoMigrate(tables...); err != nil {
		log.Fatal("cannot migrate database: ", err)
	}

	seedRootUser()
	seedPostsFromJSON()
	cleanupLegacyRooms()
	reloadRooms()
}

// seedRootUser creates the root account if it does not exist yet.
func seedRootUser() {
	var count int64
	db.Model(&User{}).Where("username = ?", RootUsername).Count(&count)
	if count > 0 {
		return
	}
	root := User{
		Username:     RootUsername,
		PasswordHash: hashPassword(rootPassword()),
		Team:         "RED",
		Rank:         int(RankGhostPrime),
		Admin:        true, CanPost: true, CanManage: true, CanCreateGroup: true,
		Display:    RootUsername,
		TrustLevel: 4,
	}
	if err := db.Create(&root).Error; err != nil {
		log.Fatal("cannot seed root user: ", err)
	}
	log.Printf("root account created: %s", RootUsername)
}

// seedPostsFromJSON is a one-time migration: if the posts table is empty and
// the old a.json file is still in the repo folder, its posts are imported
// into SQLite. After that, a.json is no longer needed.
func seedPostsFromJSON() {
	var count int64
	db.Model(&Post{}).Count(&count)
	if count > 0 {
		return
	}
	posts, err := readPostsFile("a.json")
	if err != nil {
		return // no a.json next to the binary — start with an empty blog
	}
	for _, p := range posts {
		db.Create(&p)
	}
	if len(posts) > 0 {
		log.Printf("imported %d posts from a.json into SQLite", len(posts))
	}
}

// cleanupLegacyRooms deletes the old pre-installed default rooms. The
// messenger now starts completely empty, Telegram-style: every room is
// created by a user (or an admin from the panel), never shipped built-in.
func cleanupLegacyRooms() {
	legacy := []string{
		"announcement", "negotiation", "general", "red", "blue", "green",
		"gray", "yellow", "layer1", "layer2", "layer3", "layer4",
	}
	result := db.Delete(&RoomRow{}, "id IN ?", legacy)
	if result.RowsAffected > 0 {
		db.Delete(&Message{}, "channel IN ?", legacy)
		db.Delete(&RoomMember{}, "room_id IN ?", legacy)
		db.Delete(&JoinRequestRow{}, "room_id IN ?", legacy)
		log.Printf("removed %d legacy default rooms", result.RowsAffected)
	}
}

// trustLevelOf returns the access level of a user:
// stored value if set by an admin, otherwise 4 for team members, else 0.
func trustLevelOf(u *User) int {
	if u.TrustLevel != 0 {
		return u.TrustLevel
	}
	if u.Team != "" {
		return 4
	}
	return 0
}
