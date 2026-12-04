package main

import (
	"html"
	"net/url"
	"regexp"
	"strings"
)

// ─────────────────────────────────────────────────────────────
//  Markdown renderer — a careful port of content_service.py.
//  Same block types, same inline rules, same output HTML.
// ─────────────────────────────────────────────────────────────

var (
	reHeading     = regexp.MustCompile(`^(#{1,6})\s+(.+?)\s*#*\s*$`)
	reHR          = regexp.MustCompile(`^\s*(\*\s*){3,}$|^\s*(-\s*){3,}$|^\s*(_\s*){3,}$`)
	reUlItem      = regexp.MustCompile(`^\s*[-*+]\s+`)
	reOlItem      = regexp.MustCompile(`^\s*\d+\.\s+`)
	reBlockStart  = regexp.MustCompile(`^(#{1,6}\s|` + "```" + `|>|\s*[-*+]\s|\s*\d+\.\s)`)
	reTableRowSep = regexp.MustCompile(`^\s*\|?[\s\-:|]+\|?\s*$`)

	reCodeSpan = regexp.MustCompile("`([^`]+)`")
	reImage    = regexp.MustCompile(`!\[([^\]]*)\]\(([^\)\s]+)(?:\s+"[^"]*")?\)`)
	reLink     = regexp.MustCompile(`\[([^\]]+)\]\(([^\)\s]+)(?:\s+"[^"]*")?\)`)
	reBold1    = regexp.MustCompile(`\*\*([^*]+)\*\*`)
	reBold2    = regexp.MustCompile(`__([^_]+)__`)
	reItalic1  = regexp.MustCompile(`(^|[^\w*])\*([^*\n]+)\*([^\w*]|$)`)
	reItalic2  = regexp.MustCompile(`(^|[^\w_])_([^_\n]+)_([^\w_]|$)`)
	reStrike   = regexp.MustCompile(`~~([^~]+)~~`)

	audioExt = regexp.MustCompile(`\.(ogg|oga|opus|mp3|wav|m4a|aac|flac|weba)(?:[?#].*)?$`)
	videoExt = regexp.MustCompile(`\.(mp4|m4v|webm|ogv|mov)(?:[?#].*)?$`)
)

// escapeText escapes only & < > (same as Python's html.escape(quote=False)).
func escapeText(s string) string {
	s = strings.ReplaceAll(s, "&", "&amp;")
	s = strings.ReplaceAll(s, "<", "&lt;")
	s = strings.ReplaceAll(s, ">", "&gt;")
	return s
}

// safeURL blocks javascript:/vbscript: URLs and escapes the rest.
func safeURL(u string) string {
	u = strings.TrimSpace(u)
	low := strings.ToLower(u)
	if strings.HasPrefix(low, "javascript:") || strings.HasPrefix(low, "vbscript:") ||
		strings.HasPrefix(low, "data:text/html") {
		return "#"
	}
	return html.EscapeString(u)
}

// attrValue escapes a value used inside an HTML attribute.
func attrValue(s string) string {
	s = strings.ReplaceAll(s, `"`, "&quot;")
	s = strings.ReplaceAll(s, "'", "&#39;")
	return s
}

// downloadURL wraps a media URL with our same-origin /download proxy.
func downloadURL(mediaURL string) string {
	name := mediaURL
	if i := strings.LastIndex(name, "/"); i >= 0 {
		name = name[i+1:]
	}
	if i := strings.Index(name, "?"); i >= 0 {
		name = name[:i]
	}
	if name == "" {
		name = "download"
	}
	q := url.Values{"url": {mediaURL}, "name": {name}}
	return "/download?" + q.Encode()
}

// renderMediaInline turns ![alt](url) into an image, audio player or video
// player, each with a download button (same HTML as the Python renderer).
func renderMediaInline(alt, rawURL string) string {
	var urls []string
	for _, u := range strings.Split(rawURL, "|") {
		if u = strings.TrimSpace(u); u != "" {
			urls = append(urls, u)
		}
	}
	if len(urls) == 0 {
		return ""
	}
	first := urls[0]
	altSafe := attrValue(alt)
	dl := html.EscapeString(downloadURL(first))

	var sources strings.Builder
	for _, u := range urls {
		sources.WriteString(`<source src="` + safeURL(u) + `">`)
	}

	if audioExt.MatchString(first) {
		return `<div class="media-wrap">` +
			`<audio controls preload="metadata" class="audio-player" aria-label="` + altSafe + `">` + sources.String() + `</audio>` +
			`<div class="media-actions"><a class="dl-btn" href="` + dl + `" download rel="noopener">⬇ دانلود صدا</a></div></div>`
	}
	if videoExt.MatchString(first) {
		return `<div class="media-wrap">` +
			`<video controls preload="metadata" class="video-player" aria-label="` + altSafe + `">` + sources.String() + `</video>` +
			`<div class="media-actions"><a class="dl-btn" href="` + dl + `" download rel="noopener">⬇ دانلود ویدیو</a></div></div>`
	}
	return `<img src="` + safeURL(first) + `" alt="` + altSafe + `" loading="lazy">`
}

// renderInline formats one line of markdown (or a paragraph body) to HTML.
func renderInline(text string) string {
	text = escapeText(text)

	// 1. Stash inline code so later rules cannot touch its contents.
	var codeSpans []string
	stash := func(match string) string {
		code := strings.Trim(match, "`") // ReplaceAllStringFunc gives the whole match
		codeSpans = append(codeSpans, code)
		return "\x00C" + itoa(len(codeSpans)-1) + "\x00"
	}
	text = reCodeSpan.ReplaceAllStringFunc(text, stash)

	// 2. Images (audio/video detection included).
	text = reImage.ReplaceAllStringFunc(text, func(m string) string {
		g := reImage.FindStringSubmatch(m)
		return renderMediaInline(g[1], g[2])
	})

	// 3. Links.
	text = reLink.ReplaceAllStringFunc(text, func(m string) string {
		g := reLink.FindStringSubmatch(m)
		return `<a href="` + safeURL(g[2]) + `" target="_blank" rel="noopener">` + g[1] + `</a>`
	})

	// 4. Bold, italic, strikethrough.
	text = reBold1.ReplaceAllString(text, "<strong>$1</strong>")
	text = reBold2.ReplaceAllString(text, "<strong>$1</strong>")
	text = reItalic1.ReplaceAllString(text, "$1<em>$2</em>$3")
	text = reItalic2.ReplaceAllString(text, "$1<em>$2</em>$3")
	text = reStrike.ReplaceAllString(text, "<del>$1</del>")

	// 5. Restore the stashed code spans.
	for i, c := range codeSpans {
		text = strings.ReplaceAll(text, "\x00C"+itoa(i)+"\x00", "<code>"+c+"</code>")
	}
	return text
}

// itoa is a tiny helper so the renderer reads cleanly.
func itoa(n int) string {
	if n == 0 {
		return "0"
	}
	digits := ""
	for n > 0 {
		digits = string(rune('0'+n%10)) + digits
		n /= 10
	}
	return digits
}

// renderMarkdown converts a full markdown document to HTML.
func renderMarkdown(text string) string {
	if text == "" {
		return ""
	}
	lines := strings.Split(strings.ReplaceAll(text, "\r\n", "\n"), "\n")
	var out []string
	i, n := 0, len(lines)

	for i < n {
		line := lines[i]

		// Fenced code block ``` ... ```
		if strings.HasPrefix(strings.TrimLeft(line, " \t"), "```") {
			lang := strings.TrimSpace(strings.TrimLeft(line, " \t"))[3:]
			lang = strings.TrimSpace(lang)
			i++
			var buf []string
			for i < n && !strings.HasPrefix(strings.TrimLeft(lines[i], " \t"), "```") {
				buf = append(buf, lines[i])
				i++
			}
			i++
			cls := ""
			if lang != "" {
				cls = ` class="language-` + attrValue(lang) + `"`
			}
			out = append(out, "<pre><code"+cls+">"+escapeText(strings.Join(buf, "\n"))+"</code></pre>")
			continue
		}

		// Heading ## ...
		if m := reHeading.FindStringSubmatch(line); m != nil {
			lvl := len(m[1])
			out = append(out, "<h"+itoa(lvl)+">"+renderInline(m[2])+"</h"+itoa(lvl)+">")
			i++
			continue
		}

		// Horizontal rule ---
		if reHR.MatchString(line) {
			out = append(out, "<hr>")
			i++
			continue
		}

		// Blockquote > ...
		if strings.HasPrefix(strings.TrimLeft(line, " \t"), ">") {
			var buf []string
			quoteStrip := regexp.MustCompile(`^\s*>\s?`)
			for i < n && strings.HasPrefix(strings.TrimLeft(lines[i], " \t"), ">") {
				buf = append(buf, quoteStrip.ReplaceAllString(lines[i], ""))
				i++
			}
			out = append(out, "<blockquote>"+renderMarkdown(strings.Join(buf, "\n"))+"</blockquote>")
			continue
		}

		// Table | a | b | with a |---|---| separator line
		if strings.Contains(line, "|") && i+1 < n &&
			reTableRowSep.MatchString(lines[i+1]) && strings.Contains(lines[i+1], "-") {
			header := splitTableRow(line)
			i += 2
			var rows [][]string
			for i < n && strings.Contains(lines[i], "|") && strings.TrimSpace(lines[i]) != "" {
				rows = append(rows, splitTableRow(lines[i]))
				i++
			}
			var th, tb strings.Builder
			th.WriteString("<tr>")
			for _, c := range header {
				th.WriteString("<th>" + renderInline(c) + "</th>")
			}
			th.WriteString("</tr>")
			for _, row := range rows {
				tb.WriteString("<tr>")
				for _, c := range row {
					tb.WriteString("<td>" + renderInline(c) + "</td>")
				}
				tb.WriteString("</tr>")
			}
			out = append(out, "<table><thead>"+th.String()+"</thead><tbody>"+tb.String()+"</tbody></table>")
			continue
		}

		// Unordered list - item
		if reUlItem.MatchString(line) {
			var items strings.Builder
			for i < n && reUlItem.MatchString(lines[i]) {
				text := reUlItem.ReplaceAllString(lines[i], "")
				items.WriteString("<li>" + renderInline(text) + "</li>")
				i++
			}
			out = append(out, "<ul>"+items.String()+"</ul>")
			continue
		}

		// Ordered list 1. item
		if reOlItem.MatchString(line) {
			var items strings.Builder
			for i < n && reOlItem.MatchString(lines[i]) {
				text := reOlItem.ReplaceAllString(lines[i], "")
				items.WriteString("<li>" + renderInline(text) + "</li>")
				i++
			}
			out = append(out, "<ol>"+items.String()+"</ol>")
			continue
		}

		// Blank line — skip
		if strings.TrimSpace(line) == "" {
			i++
			continue
		}

		// Paragraph: consecutive plain lines joined with <br>
		var buf []string
		for i < n && strings.TrimSpace(lines[i]) != "" && !reBlockStart.MatchString(lines[i]) {
			if strings.Contains(lines[i], "|") && i+1 < n &&
				reTableRowSep.MatchString(lines[i+1]) && strings.Contains(lines[i+1], "-") {
				break
			}
			buf = append(buf, lines[i])
			i++
		}
		if len(buf) > 0 {
			rendered := strings.ReplaceAll(renderInline(strings.Join(buf, "\n")), "\n", "<br>\n")
			out = append(out, "<p>"+rendered+"</p>")
		}
	}

	return stripDangerousTags(strings.Join(out, "\n"))
}

// splitTableRow cuts "| a | b |" into ["a", "b"].
func splitTableRow(line string) []string {
	line = strings.TrimSpace(line)
	line = strings.Trim(line, "|")
	parts := strings.Split(line, "|")
	for j := range parts {
		parts[j] = strings.TrimSpace(parts[j])
	}
	return parts
}

// stripDangerousTags removes script/style/iframe/object/embed/form blocks.
// RE2 has no backreferences, so one regex pair per tag is used instead.
func stripDangerousTags(htmlIn string) string {
	tags := []string{"script", "style", "iframe", "object", "embed", "form"}
	for _, tag := range tags {
		paired := regexp.MustCompile(`(?is)<\s*` + tag + `[^>]*>.*?<\s*/\s*` + tag + `\s*>`)
		htmlIn = paired.ReplaceAllString(htmlIn, "")
		single := regexp.MustCompile(`(?i)<\s*` + tag + `[^>]*/?>`)
		htmlIn = single.ReplaceAllString(htmlIn, "")
	}
	return htmlIn
}
