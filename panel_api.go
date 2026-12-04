package main

import (
	"net/http"
	"strings"
)

// ─────────────────────────────────────────────────────────────────────
//  Panel API — delegated access control.
//
//  Three permission levels, checked on every request:
//    admin       — everything (root always is).
//    CanPost     — may create posts and edit/delete their OWN posts.
//    CanManage   — may create accounts with a rank LOWER than their own,
//                  and can never grant admin/can_manage to anyone.
// ─────────────────────────────────────────────────────────────────────

// requireAdmin checks the token belongs to a logged-in admin.
// On failure it writes the error response and returns nil.
func requireAdmin(w http.ResponseWriter, token string) *User {
	if token == "" {
		jsonError(w, 401, "توکن نامعتبر")
		return nil
	}
	sess, user := sessionWithUser(token)
	if sess == nil || user == nil {
		jsonError(w, 401, "توکن نامعتبر")
		return nil
	}
	if !user.Admin {
		jsonError(w, 403, "دسترسی ادمین ندارید")
		return nil
	}
	return user
}

// requirePoster checks admin OR the delegated can_post permission.
func requirePoster(w http.ResponseWriter, token string) *User {
	if token == "" {
		jsonError(w, 401, "توکن نامعتبر")
		return nil
	}
	sess, user := sessionWithUser(token)
	if sess == nil || user == nil {
		jsonError(w, 401, "توکن نامعتبر")
		return nil
	}
	if !user.Admin && !user.CanPost {
		jsonError(w, 403, "دسترسی ساخت پست ندارید")
		return nil
	}
	return user
}

// requireManager checks admin OR the delegated can_manage permission.
func requireManager(w http.ResponseWriter, token string) *User {
	if token == "" {
		jsonError(w, 401, "توکن نامعتبر")
		return nil
	}
	sess, user := sessionWithUser(token)
	if sess == nil || user == nil {
		jsonError(w, 401, "توکن نامعتبر")
		return nil
	}
	if !user.Admin && !user.CanManage {
		jsonError(w, 403, "دسترسی مدیریت اکانت ندارید")
		return nil
	}
	return user
}

// canTouchUser reports whether an actor may edit/delete a target account.
// Root controls everyone; delegated managers only lower-ranked users,
// and never the root account itself.
func canTouchUser(actor *User, target *User) bool {
	if target.Username == RootUsername {
		return false
	}
	if actor.Admin {
		return true
	}
	return target.Rank < actor.Rank
}

// findUser looks an account up by username.
func findUser(username string) *User {
	var u User
	if err := db.First(&u, "username = ?", username).Error; err != nil {
		return nil
	}
	return &u
}

// ─────────────────────────────────────────────────────────────────────
//  Account management — list / create / update / delete.
// ─────────────────────────────────────────────────────────────────────

// userRowForPanel is the JSON shape of one account in the panel.
func userRowForPanel(u *User) map[string]any {
	return map[string]any{
		"username": u.Username, "team": u.Team, "rank": u.Rank,
		"admin": u.Admin, "can_post": u.CanPost, "can_manage": u.CanManage,
		"can_create_group": u.CanCreateGroup,
		"display":          u.Display, "trust_level": u.TrustLevel,
	}
}

// handlePanelUsersList lists every account.
func handlePanelUsersList(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Token string `json:"token"`
	}
	_ = decodeJSON(r, &body)
	if requireManager(w, body.Token) == nil {
		return
	}
	var users []User
	db.Find(&users)
	out := make([]map[string]any, 0, len(users))
	for i := range users {
		out = append(out, userRowForPanel(&users[i]))
	}
	writeJSON(w, 200, map[string]any{"ok": true, "users": out})
}

// userForm is the shared input of create and update.
type userForm struct {
	Token          string `json:"token"`
	Username       string `json:"username"`
	Password       string `json:"password"` // on update: empty = keep old password
	Team           string `json:"team"`
	Rank           int    `json:"rank"`
	Trust          int    `json:"trust"`
	Admin          bool   `json:"admin"`
	CanPost        bool   `json:"can_post"`
	CanManage      bool   `json:"can_manage"`
	CanCreateGroup *bool  `json:"can_create_group"` // nil on update = keep current
	Display        string `json:"display"`
}

// validateUserForm enforces the delegation rules shared by create/update:
//   - rank 1..8, trust 0..4, team must be a known team or empty
//   - target rank must be lower than the actor's rank (root exempt)
//   - only root may grant admin / can_manage
//
// It returns the cleaned form and the actor, or writes the error itself.
func validateUserForm(w http.ResponseWriter, form *userForm, actor *User) bool {
	if form.Username == "" || len(form.Username) > 20 {
		jsonError(w, 400, "username باید ۱ تا ۲۰ کاراکتر باشد")
		return false
	}
	switch form.Team {
	case "RED", "BLUE", "GREEN", "GRAY", "YELLOW", "":
	default:
		jsonError(w, 400, "تیم نامعتبر است")
		return false
	}
	if form.Rank < 1 || form.Rank > 8 {
		jsonError(w, 400, "رنک باید بین ۱ تا ۸ باشد")
		return false
	}
	if form.Trust < 0 || form.Trust > 4 {
		jsonError(w, 400, "Trust باید بین ۰ تا ۴ باشد")
		return false
	}
	if !actor.Admin && form.Rank >= actor.Rank {
		jsonError(w, 403, "فقط می‌توانید اکانت با رنک پایین‌تر از خودتان بسازید")
		return false
	}
	if (form.Admin || form.CanManage) && !actor.Admin {
		jsonError(w, 403, "دادن دسترسی ادمین/مدیریت فقط از دست ریشه برمی‌آید")
		return false
	}
	return true
}

// handlePanelUserCreate creates an account with exact access settings.
func handlePanelUserCreate(w http.ResponseWriter, r *http.Request) {
	var form userForm
	_ = decodeJSON(r, &form)
	actor := requireManager(w, form.Token)
	if actor == nil {
		return
	}
	form.Username = strings.TrimSpace(form.Username)
	if form.Password == "" {
		jsonError(w, 400, "رمز عبور الزامی است")
		return
	}
	var count int64
	db.Model(&User{}).Where("username = ?", form.Username).Count(&count)
	if count > 0 {
		jsonError(w, 409, "این username قبلاً وجود دارد")
		return
	}
	if !validateUserForm(w, &form, actor) {
		return
	}
	if form.Display == "" {
		form.Display = form.Username
	}
	user := User{
		Username: form.Username, PasswordHash: hashPassword(form.Password),
		Team: form.Team, Rank: form.Rank, TrustLevel: form.Trust,
		Admin: form.Admin, CanPost: form.CanPost, CanManage: form.CanManage,
		Display: form.Display,
	}
	if form.CanCreateGroup != nil {
		user.CanCreateGroup = *form.CanCreateGroup
	} else {
		user.CanCreateGroup = true // default: ON for every new account
	}
	if err := db.Create(&user).Error; err != nil {
		jsonError(w, 500, "ذخیره ناموفق بود")
		return
	}
	writeJSON(w, 200, map[string]any{"ok": true, "username": user.Username})
}

// handlePanelUserUpdate edits an account. Empty password keeps the old one.
func handlePanelUserUpdate(w http.ResponseWriter, r *http.Request) {
	var form userForm
	_ = decodeJSON(r, &form)
	actor := requireManager(w, form.Token)
	if actor == nil {
		return
	}
	form.Username = strings.TrimSpace(form.Username)
	target := findUser(form.Username)
	if target == nil {
		jsonError(w, 404, "اکانت پیدا نشد")
		return
	}
	if !canTouchUser(actor, target) {
		jsonError(w, 403, "اجازه ویرایش این اکانت را ندارید")
		return
	}
	if !validateUserForm(w, &form, actor) {
		return
	}
	target.Team = form.Team
	target.Rank = form.Rank
	target.TrustLevel = form.Trust
	target.Admin = form.Admin
	target.CanPost = form.CanPost
	target.CanManage = form.CanManage
	if form.CanCreateGroup != nil {
		target.CanCreateGroup = *form.CanCreateGroup
	}
	if form.Display != "" {
		target.Display = form.Display
	}
	if form.Password != "" {
		target.PasswordHash = hashPassword(form.Password)
	}
	if err := db.Save(target).Error; err != nil {
		jsonError(w, 500, "ذخیره ناموفق بود")
		return
	}
	kickUsername(form.Username, "اطلاعات اکانت شما به‌روز شد — دوباره وارد شوید", 4003)
	writeJSON(w, 200, map[string]any{"ok": true})
}

// handlePanelUserDelete removes an account and all its sessions.
func handlePanelUserDelete(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Token    string `json:"token"`
		Username string `json:"username"`
	}
	_ = decodeJSON(r, &body)
	actor := requireManager(w, body.Token)
	if actor == nil {
		return
	}
	target := findUser(strings.TrimSpace(body.Username))
	if target == nil {
		jsonError(w, 404, "اکانت پیدا نشد")
		return
	}
	if !canTouchUser(actor, target) {
		jsonError(w, 403, "اجازه حذف این اکانت را ندارید")
		return
	}
	db.Delete(&User{}, "username = ?", target.Username)
	db.Delete(&Session{}, "username = ?", target.Username)
	kickUsername(target.Username, "حساب حذف شد", 4004)
	broadcastPresence()
	writeJSON(w, 200, map[string]any{"ok": true})
}

// ─────────────────────────────────────────────────────────────────────
//  Room (group) management — admins only.
// ─────────────────────────────────────────────────────────────────────

// handlePanelRoomsList returns every chat room for the panel.
func handlePanelRoomsList(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Token string `json:"token"`
	}
	_ = decodeJSON(r, &body)
	if requireAdmin(w, body.Token) == nil {
		return
	}
	var rooms []RoomRow
	db.Order("sort ASC, id ASC").Find(&rooms)
	out := make([]map[string]any, 0, len(rooms))
	for _, room := range rooms {
		out = append(out, map[string]any{
			"id": room.ID, "name": room.Name, "desc": room.Desc,
			"image": room.Image, "type": room.Type, "team": room.Team,
			"level": room.Level, "category": room.Category, "sort": room.Sort,
		})
	}
	writeJSON(w, 200, map[string]any{"ok": true, "rooms": out})
}

// roomForm is the input of room create (and the shared validator).
type roomForm struct {
	Token    string `json:"token"`
	ID       string `json:"id"`
	Name     string `json:"name"`
	Desc     string `json:"desc"`
	Image    string `json:"image"`
	Type     string `json:"type"`
	Team     string `json:"team"`
	Level    int    `json:"level"`
	Category string `json:"category"`
	Sort     int    `json:"sort"`
}

// validateRoomForm checks the room fields. It returns false after writing
// the error response if anything is wrong.
func validateRoomForm(w http.ResponseWriter, form *roomForm) bool {
	if !isRoomID(form.ID) {
		jsonError(w, 400, "شناسه اتاق فقط حروف کوچک لاتین، عدد و خط تیره (۱ تا ۶۰ کاراکتر)")
		return false
	}
	if form.Name == "" || len(form.Name) > 80 {
		jsonError(w, 400, "نام اتاق الزامی است (حداکثر ۸۰ کاراکتر)")
		return false
	}
	switch form.Type {
	case "announcement", "public", "account", "team", "layer":
	default:
		jsonError(w, 400, "نوع اتاق نامعتبر است")
		return false
	}
	if form.Type == "team" {
		switch form.Team {
		case "RED", "BLUE", "GREEN", "GRAY", "YELLOW":
		default:
			jsonError(w, 400, "برای اتاق تیمی، انتخاب تیم الزامی است")
			return false
		}
	}
	if form.Type == "layer" && (form.Level < 1 || form.Level > 4) {
		jsonError(w, 400, "لایه باید بین ۱ تا ۴ باشد")
		return false
	}
	if form.Category != "channel" && form.Category != "group" {
		form.Category = "group"
	}
	return true
}

// isRoomID allows only lowercase letters, digits and dashes.
func isRoomID(id string) bool {
	if len(id) < 1 || len(id) > 60 {
		return false
	}
	for _, r := range id {
		switch {
		case r >= 'a' && r <= 'z', r >= '0' && r <= '9', r == '-':
		default:
			return false
		}
	}
	return true
}

// handlePanelRoomCreate adds a new chat room (visible immediately).
func handlePanelRoomCreate(w http.ResponseWriter, r *http.Request) {
	var form roomForm
	_ = decodeJSON(r, &form)
	if requireAdmin(w, form.Token) == nil {
		return
	}
	if !validateRoomForm(w, &form) {
		return
	}
	var count int64
	db.Model(&RoomRow{}).Where("id = ?", form.ID).Count(&count)
	if count > 0 {
		jsonError(w, 409, "اتاقی با این شناسه وجود دارد")
		return
	}
	row := RoomRow{
		ID: form.ID, Name: form.Name, Desc: form.Desc, Image: form.Image,
		Type: form.Type, Team: form.Team, Level: form.Level,
		Category: form.Category, Sort: form.Sort,
	}
	if err := db.Create(&row).Error; err != nil {
		jsonError(w, 500, "ذخیره ناموفق بود")
		return
	}
	reloadRooms()
	writeJSON(w, 200, map[string]any{"ok": true})
}

// handlePanelRoomDelete removes a room and its message history.
func handlePanelRoomDelete(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Token string `json:"token"`
		ID    string `json:"id"`
	}
	_ = decodeJSON(r, &body)
	if requireAdmin(w, body.Token) == nil {
		return
	}
	result := db.Delete(&RoomRow{}, "id = ?", body.ID)
	if result.Error != nil || result.RowsAffected == 0 {
		jsonError(w, 404, "اتاق پیدا نشد")
		return
	}
	db.Delete(&Message{}, "channel = ?", body.ID)
	reloadRooms()
	writeJSON(w, 200, map[string]any{"ok": true})
}
