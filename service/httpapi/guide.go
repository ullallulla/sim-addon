package httpapi

import (
	"encoding/json"
	"html"
	"net/http"
	"regexp"
	"strings"

	"needsim/docs"
	exportfixtures "needsim/fixtures"
	"needsim/protocol"
)

// exampleIdentity is the session and request ID of the example export, which marks its comparisons as the example
// character's rather than the friend's own.
var exampleIdentity = func() struct{ Session, Request string } {
	var export struct {
		Session string `json:"session_id"`
		Request string `json:"request_id"`
	}
	_ = json.Unmarshal(exportfixtures.ExampleExport, &export)
	return struct{ Session, Request string }{export.Session, export.Request}
}()

func isExample(request *protocol.Request) bool {
	return exampleIdentity.Session != "" && request.SessionID == exampleIdentity.Session && request.RequestID == exampleIdentity.Request
}

func registerGuide(mux *http.ServeMux) {
	page := guidePage(docs.Friends)
	mux.HandleFunc("GET /guide", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		_, _ = w.Write([]byte(page))
	})
	mux.HandleFunc("GET /api/v1/example-export", func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, http.StatusOK, struct {
			Export json.RawMessage `json:"export"`
		}{exportfixtures.ExampleExport})
	})
}

// guidePage renders the quick start as a page in the dashboard's style.
func guidePage(markdown string) string {
	var out strings.Builder
	out.WriteString(`<!doctype html>
<html lang="en">
<head>
<meta charset="utf-8">
<meta name="viewport" content="width=device-width, initial-scale=1">
<title>NeedSim quick start</title>
<link rel="stylesheet" href="/dashboard.css">
</head>
<body>
<main class="guide">
<p class="guide-back"><a href="/">Back to the dashboard</a></p>
`)
	out.WriteString(renderMarkdown(markdown))
	out.WriteString("</main>\n</body>\n</html>\n")
	return out.String()
}

// renderMarkdown handles the small subset the quick start is written in: headings, paragraphs, ordered and bulleted
// lists (with indented continuation lines), fenced code, **bold**, `code` and bare http links. Everything is escaped
// first, so the file cannot inject markup.
func renderMarkdown(markdown string) string {
	lines := strings.Split(strings.ReplaceAll(markdown, "\r\n", "\n"), "\n")
	var out strings.Builder
	var paragraph []string
	list := "" // "ol" or "ul" while inside a list
	var item []string
	flushItem := func() {
		if item != nil {
			out.WriteString("<li>" + inline(strings.Join(item, " ")) + "</li>\n")
			item = nil
		}
	}
	closeList := func() {
		flushItem()
		if list != "" {
			out.WriteString("</" + list + ">\n")
			list = ""
		}
	}
	flushParagraph := func() {
		if paragraph != nil {
			out.WriteString("<p>" + inline(strings.Join(paragraph, " ")) + "</p>\n")
			paragraph = nil
		}
	}
	for i := 0; i < len(lines); i++ {
		line := lines[i]
		trimmed := strings.TrimSpace(line)
		switch {
		case strings.HasPrefix(trimmed, "```"):
			flushParagraph()
			closeList()
			var code []string
			for i++; i < len(lines) && !strings.HasPrefix(strings.TrimSpace(lines[i]), "```"); i++ {
				code = append(code, lines[i])
			}
			out.WriteString("<pre><code>" + html.EscapeString(strings.Join(code, "\n")) + "</code></pre>\n")
		case trimmed == "":
			flushParagraph()
			closeList()
		case strings.HasPrefix(line, "## "):
			flushParagraph()
			closeList()
			out.WriteString("<h2>" + inline(line[3:]) + "</h2>\n")
		case strings.HasPrefix(line, "# "):
			flushParagraph()
			closeList()
			out.WriteString("<h1>" + inline(line[2:]) + "</h1>\n")
		case orderedItem.MatchString(line) || strings.HasPrefix(line, "- "):
			flushParagraph()
			kind, text := "ul", strings.TrimPrefix(line, "- ")
			if match := orderedItem.FindStringSubmatch(line); match != nil {
				kind, text = "ol", match[1]
			}
			if list != kind {
				closeList()
				out.WriteString("<" + kind + ">\n")
				list = kind
			}
			flushItem()
			item = []string{text}
		case list != "" && (strings.HasPrefix(line, " ") || strings.HasPrefix(line, "\t")):
			item = append(item, trimmed)
		default:
			closeList()
			paragraph = append(paragraph, trimmed)
		}
	}
	flushParagraph()
	closeList()
	return out.String()
}

var (
	orderedItem = regexp.MustCompile(`^\d+\. (.*)$`)
	boldText    = regexp.MustCompile(`\*\*(.+?)\*\*`)
	bareLink    = regexp.MustCompile(`https?://[^\s<)]+[^\s<).,;:]`)
)

// inline escapes text and renders `code`, **bold** and bare links; code spans are left as they are.
func inline(text string) string {
	parts := strings.Split(text, "`")
	var out strings.Builder
	for i, part := range parts {
		escaped := html.EscapeString(part)
		if i%2 == 1 && i < len(parts)-1 {
			out.WriteString("<code>" + escaped + "</code>")
			continue
		}
		if i%2 == 1 {
			escaped = "`" + escaped // an unpaired backtick stays as text
		}
		escaped = boldText.ReplaceAllString(escaped, "<strong>$1</strong>")
		escaped = bareLink.ReplaceAllStringFunc(escaped, func(link string) string {
			return `<a href="` + link + `">` + link + `</a>`
		})
		out.WriteString(escaped)
	}
	return out.String()
}
