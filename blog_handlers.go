package main

import (
	"net/http"
	"strings"
	"time"
)

// ─────────────────────────────────────────────────────────────
//  Blog REST API — same JSON shape as the Python version,
//  but every byte comes from SQLite now.
// ─────────────────────────────────────────────────────────────

// handleBlogSite returns the site identity block.
func handleBlogSite(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, 200, map[string]any{
		"name":        siteInfo.Name,
		"tagline":     siteInfo.Tagline,
		"description": siteInfo.Description,
		"lang":        "en",
		"dir":         "ltr",
		"logo":        siteInfo.Logo,
		"has_chat":    true,
	})
}

// blogPostSummary is the list view of one post.
func blogPostSummary(p *Post) map[string]any {
	cover := p.Cover
	var gradient any
	if cover == "" {
		gradient = coverGradient(p.Slug)
	}
	return map[string]any{
		"slug":            p.Slug,
		"title":           p.Title,
		"excerpt":         postExcerpt(p),
		"date":            p.Date,
		"date_formatted":  formatDate(p.Date),
		"author":          p.Author,
		"author_initial":  authorInitial(p.Author),
		"author_color":    colorHash(p.Author),
		"rank":            p.Rank,
		"team":            p.Team,
		"cover":           cover,
		"cover_gradient":  gradient,
		"tags":            postTags(p),
		"featured":        p.Featured,
		"reading_time":    readingTime(p),
		"views":           viewsOf(p.Slug),
	}
}

// handleBlogPosts returns every post plus the tag cloud.
func handleBlogPosts(w http.ResponseWriter, r *http.Request) {
	posts := sortedPosts()
	out := make([]map[string]any, 0, len(posts))
	for i := range posts {
		out = append(out, blogPostSummary(&posts[i]))
	}
	writeJSON(w, 200, map[string]any{"posts": out, "tags": tagCounts(posts)})
}

// handleBlogPost returns one full post (HTML content included) and
// counts one view for it.
func handleBlogPost(w http.ResponseWriter, r *http.Request) {
	slug := r.PathValue("slug")
	p := findPost(slug)
	if p == nil {
		jsonError(w, 404, "Post not found")
		return
	}
	bumpView(slug)

	related := relatedPosts(p, 3)
	relatedOut := make([]map[string]any, 0, len(related))
	for i := range related {
		relatedOut = append(relatedOut, map[string]any{
			"slug":           related[i].Slug,
			"title":          related[i].Title,
			"date_formatted": formatDate(related[i].Date),
		})
	}

	summary := blogPostSummary(p)
	summary["content_html"] = renderMarkdown(p.Content)
	summary["related"] = relatedOut
	writeJSON(w, 200, summary)
}

// ─────────────────────────────────────────────────────────────
//  Comments — stored in SQLite with nesting through parent_id.
// ─────────────────────────────────────────────────────────────

func commentTree(slug string) []map[string]any {
	var comments []Comment
	db.Where("slug = ?", slug).Order("id ASC").Find(&comments)

	nodes := map[uint]map[string]any{}
	var roots []map[string]any
	for _, c := range comments {
		nodes[c.ID] = map[string]any{
			"id": c.ID, "author": c.Author, "text": c.Text,
			"time": time.Unix(c.CreatedAt, 0).UTC().Format("15:04 MST"),
			"ts":   c.CreatedAt, "parent_id": c.ParentID,
			"color": colorHash(c.Author), "initial": authorInitial(c.Author),
			"replies": []map[string]any{},
		}
	}
	var appendReply func(parent map[string]any, child map[string]any)
	appendReply = func(parent map[string]any, child map[string]any) {
		list := parent["replies"].([]map[string]any)
		parent["replies"] = append(list, child)
	}
	// Nest replies under their parents.
	for _, c := range comments {
		node := nodes[c.ID]
		if c.ParentID != nil {
			if parent, ok := nodes[*c.ParentID]; ok {
				appendReply(parent, node)
				continue
			}
		}
		roots = append(roots, node)
	}
	if roots == nil {
		roots = []map[string]any{}
	}
	return roots
}

// handleGetComments returns the comment tree of one post.
func handleGetComments(w http.ResponseWriter, r *http.Request) {
	slug := r.PathValue("slug")
	var total int64
	db.Model(&Comment{}).Where("slug = ?", slug).Count(&total)
	writeJSON(w, 200, map[string]any{
		"comments": commentTree(slug),
		"count":    total,
	})
}

// handlePostComment adds a new comment.
func handlePostComment(w http.ResponseWriter, r *http.Request) {
	slug := r.PathValue("slug")
	if findPost(slug) == nil {
		jsonError(w, 404, "Post not found")
		return
	}
	var body struct {
		Author   string `json:"author"`
		Text     string `json:"text"`
		ParentID any    `json:"parent_id"`
	}
	if !decodeJSON(r, &body) {
		jsonError(w, 400, "Missing fields")
		return
	}
	author := truncate(strings.TrimSpace(body.Author), 24)
	text := truncate(strings.TrimSpace(body.Text), 1000)
	if author == "" || text == "" {
		jsonError(w, 400, "Missing fields")
		return
	}

	var parentID *uint
	if s, ok := body.ParentID.(string); ok {
		if n, err := parseUint(s); err == nil {
			parentID = &n
		}
	} else if f, ok := body.ParentID.(float64); ok {
		n := uint(f)
		parentID = &n
	}
	if parentID != nil {
		var count int64
		db.Model(&Comment{}).Where("id = ? AND slug = ?", *parentID, slug).Count(&count)
		if count == 0 {
			parentID = nil
		}
	}

	c := Comment{Slug: slug, Author: author, Text: text, ParentID: parentID, CreatedAt: time.Now().Unix()}
	db.Create(&c)

	writeJSON(w, 200, map[string]any{
		"id": c.ID, "author": c.Author, "text": c.Text,
		"time": time.Unix(c.CreatedAt, 0).UTC().Format("15:04 MST"),
		"parent_id": c.ParentID, "color": colorHash(c.Author),
		"initial": authorInitial(c.Author),
	})
}
