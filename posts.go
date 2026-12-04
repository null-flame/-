package main

import (
	"crypto/md5"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"
)

// ─────────────────────────────────────────────────────────────
//  Posts live in SQLite. The old remote a.json fetch is gone.
// ─────────────────────────────────────────────────────────────

// readPostsFile parses the legacy a.json (only used for the one-time import).
func readPostsFile(path string) ([]Post, error) {
	raw, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	var parsed struct {
		Posts []struct {
			Slug     string   `json:"slug"`
			Title    string   `json:"title"`
			Excerpt  string   `json:"excerpt"`
			Content  string   `json:"content"`
			Cover    string   `json:"cover"`
			Author   string   `json:"author"`
			Team     string   `json:"team"`
			Rank     string   `json:"rank"`
			Date     string   `json:"date"`
			Tags     []string `json:"tags"`
			Featured bool     `json:"featured"`
		} `json:"posts"`
	}
	if err := json.Unmarshal(raw, &parsed); err != nil {
		return nil, err
	}
	out := make([]Post, 0, len(parsed.Posts))
	for _, p := range parsed.Posts {
		out = append(out, Post{
			Slug:     p.Slug,
			Title:    p.Title,
			Excerpt:  p.Excerpt,
			Content:  p.Content,
			Cover:    p.Cover,
			Author:   p.Author,
			Team:     p.Team,
			Rank:     p.Rank,
			Date:     p.Date,
			Tags:     strings.Join(p.Tags, ","),
			Featured: p.Featured,
		})
	}
	return out, nil
}

// postTags splits the comma-separated tag column back into a list.
func postTags(p *Post) []string {
	if p.Tags == "" {
		return []string{}
	}
	parts := strings.Split(p.Tags, ",")
	out := make([]string, 0, len(parts))
	for _, t := range parts {
		if t = strings.TrimSpace(t); t != "" {
			out = append(out, t)
		}
	}
	return out
}

// sortedPosts returns all posts, newest first (same as the Python version).
func sortedPosts() []Post {
	var posts []Post
	db.Order("date DESC").Find(&posts)
	return posts
}

// findPost looks a post up by slug.
func findPost(slug string) *Post {
	var p Post
	if err := db.First(&p, "slug = ?", slug).Error; err != nil {
		return nil
	}
	return &p
}

// ─────────────────────────────────────────────────────────────
//  Helper maths — identical to content_service.py
// ─────────────────────────────────────────────────────────────

var markdownNoise = regexp.MustCompile("[#*`>\\[\\]()!_-]")
var whitespace = regexp.MustCompile("\\s+")

// postExcerpt returns the excerpt, or builds one from the content.
func postExcerpt(p *Post) string {
	if p.Excerpt != "" {
		return p.Excerpt
	}
	raw := markdownNoise.ReplaceAllString(p.Content, "")
	runes := []rune(raw)
	if len(runes) > 165 {
		return strings.TrimSpace(string(runes[:165])) + "…"
	}
	return strings.TrimSpace(string(runes))
}

// readingTime estimates minutes of reading (220 words per minute).
func readingTime(p *Post) int {
	words := len(whitespace.ReplaceAllString(p.Content, " "))
	minutes := (words + 219) / 220
	if minutes < 1 {
		return 1
	}
	return minutes
}

// formatDate renders "Nov 05, 2026" from an ISO date string.
func formatDate(iso string) string {
	t, err := time.Parse(time.RFC3339, iso)
	if err != nil {
		return iso
	}
	return t.Format("Jan 02, 2006")
}

// colorHash turns any name into a stable hsl() color (md5, like Python).
func colorHash(name string) string {
	sum := md5.Sum([]byte(name))
	h, _ := strconv.ParseInt(hex.EncodeToString(sum[:])[:6], 16, 64)
	return fmt.Sprintf("hsl(%d, 65%%, 48%%)", h%360)
}

// coverGradient builds a two-tone gradient for posts without a cover image.
func coverGradient(slug string) string {
	sum := md5.Sum([]byte(slug))
	h, _ := strconv.ParseInt(hex.EncodeToString(sum[:])[:6], 16, 64)
	return fmt.Sprintf("linear-gradient(135deg, hsl(%d,55%%,22%%), hsl(%d,60%%,36%%))", h%360, (h+70)%360)
}

// bumpView adds one view to a post (stored in the DB, not in RAM).
func bumpView(slug string) {
	db.Exec("INSERT INTO view_rows (slug, count) VALUES (?, 1) ON CONFLICT(slug) DO UPDATE SET count = count + 1", slug)
}

// viewsOf returns the stored view count of a post.
func viewsOf(slug string) int {
	var row ViewRow
	if err := db.First(&row, "slug = ?", slug).Error; err != nil {
		return 0
	}
	return row.Count
}

// authorInitial is the first letter shown inside the avatar circle.
func authorInitial(name string) string {
	for _, r := range name {
		return strings.ToUpper(string(r))
	}
	return "?"
}

// tagCounts counts how often each tag is used across all posts.
func tagCounts(posts []Post) map[string]int {
	counts := map[string]int{}
	for i := range posts {
		for _, t := range postTags(&posts[i]) {
			counts[t]++
		}
	}
	return counts
}

// relatedPosts finds posts sharing the most tags with the given one.
func relatedPosts(post *Post, limit int) []Post {
	tags := map[string]bool{}
	for _, t := range postTags(post) {
		tags[t] = true
	}
	type scored struct {
		p    Post
		n    int
	}
	var matches []scored
	for _, p := range sortedPosts() {
		if p.Slug == post.Slug {
			continue
		}
		common := 0
		for _, t := range postTags(&p) {
			if tags[t] {
				common++
			}
		}
		if common > 0 {
			matches = append(matches, scored{p, common})
		}
	}
	sort.Slice(matches, func(i, j int) bool { return matches[i].n > matches[j].n })
	out := make([]Post, 0, limit)
	for i, m := range matches {
		if i >= limit {
			break
		}
		out = append(out, m.p)
	}
	return out
}

// ─────────────────────────────────────────────────────────────
//  Admin panel handlers — create, edit, list, delete posts.
//  The author is ALWAYS the logged-in user, taken from the session.
// ─────────────────────────────────────────────────────────────

type postInput struct {
	Slug     string   `json:"slug"`
	Title    string   `json:"title"`
	Excerpt  string   `json:"excerpt"`
	Content  string   `json:"content"`
	Cover    string   `json:"cover"`
	Team     string   `json:"team"`
	Rank     string   `json:"rank"`
	Date     string   `json:"date"`
	Tags     []string `json:"tags"`
	Featured bool     `json:"featured"`
}

// handleAdminPostsList returns every post for the panel.
func handleAdminPostsList(w http.ResponseWriter, r *http.Request) {
	var body struct{ Token string `json:"token"` }
	_ = decodeJSON(r, &body)
	if requirePoster(w, body.Token) == nil {
		return
	}
	posts := sortedPosts()
	out := make([]map[string]any, 0, len(posts))
	for i := range posts {
		p := &posts[i]
		out = append(out, map[string]any{
			"slug": p.Slug, "title": p.Title, "excerpt": p.Excerpt,
			"content": p.Content, "cover": p.Cover, "author": p.Author,
			"team": p.Team, "rank": p.Rank, "date": p.Date,
			"tags": postTags(p), "featured": p.Featured, "views": viewsOf(p.Slug),
		})
	}
	writeJSON(w, 200, map[string]any{"ok": true, "posts": out})
}

// handleAdminPostCreate stores a new post. Author = the logged-in user.
func handleAdminPostCreate(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Token string    `json:"token"`
		Post  postInput `json:"post"`
	}
	_ = decodeJSON(r, &body)
	user := requirePoster(w, body.Token)
	if user == nil {
		return
	}
	in := body.Post
	if in.Slug == "" || in.Title == "" {
		jsonError(w, 400, "slug و title الزامی است")
		return
	}
	if findPost(in.Slug) != nil {
		jsonError(w, 409, "این slug قبلاً وجود دارد")
		return
	}
	if in.Date == "" {
		in.Date = time.Now().UTC().Format("2006-01-02T15:04:05Z")
	}
	p := Post{
		Slug: in.Slug, Title: in.Title, Excerpt: in.Excerpt,
		Content: in.Content, Cover: in.Cover,
		Author: user.Username, // real author, straight from the session
		Team:   user.Team,
		// Rank/Team are always the author's own — the panel never sends them.
		Rank:   rankLabel(user.Team, Rank(user.Rank)),
		Date:   in.Date,
		Tags:   strings.Join(in.Tags, ","), Featured: in.Featured,
	}
	if err := db.Create(&p).Error; err != nil {
		jsonError(w, 500, "ذخیره ناموفق بود")
		return
	}
	writeJSON(w, 200, map[string]any{"ok": true, "slug": p.Slug})
}

// handleAdminPostUpdate edits an existing post (admins may edit anyone's).
func handleAdminPostUpdate(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Token string    `json:"token"`
		Post  postInput `json:"post"`
	}
	_ = decodeJSON(r, &body)
	user := requirePoster(w, body.Token)
	if user == nil {
		return
	}
	in := body.Post
	p := findPost(in.Slug)
	if p == nil {
		jsonError(w, 404, "پست پیدا نشد")
		return
	}
	if !canEditPost(user, p) {
		jsonError(w, 403, "فقط پست‌های خودتان را می‌توانید ویرایش کنید")
		return
	}
	p.Title = in.Title
	p.Excerpt = in.Excerpt
	p.Content = in.Content
	p.Cover = in.Cover
	p.Rank = rankLabel(user.Team, Rank(user.Rank))
	p.Date = in.Date
	p.Tags = strings.Join(in.Tags, ",")
	p.Featured = in.Featured
	if err := db.Save(p).Error; err != nil {
		jsonError(w, 500, "ذخیره ناموفق بود")
		return
	}
	writeJSON(w, 200, map[string]any{"ok": true})
}

// canEditPost reports whether a user may edit/delete a given post.
// Admins touch everything; delegated posters only their own posts.
func canEditPost(user *User, post *Post) bool {
	return user.Admin || post.Author == user.Username
}

// handleAdminPostDelete removes a post and its comments.
func handleAdminPostDelete(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Token string `json:"token"`
		Slug  string `json:"slug"`
	}
	_ = decodeJSON(r, &body)
	user := requirePoster(w, body.Token)
	if user == nil {
		return
	}
	post := findPost(body.Slug)
	if post == nil {
		jsonError(w, 404, "پست پیدا نشد")
		return
	}
	if !canEditPost(user, post) {
		jsonError(w, 403, "فقط پست‌های خودتان را می‌توانید حذف کنید")
		return
	}
	db.Delete(&Post{}, "slug = ?", body.Slug)
	db.Delete(&Comment{}, "slug = ?", body.Slug)
	db.Delete(&ViewRow{}, "slug = ?", body.Slug)
	writeJSON(w, 200, map[string]any{"ok": true})
}
