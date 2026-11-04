package httpapi

import (
	"strings"
	"testing"

	"needsim/docs"
)

// The renderer covers what the quick start uses and escapes everything else.
func TestRenderMarkdown(t *testing.T) {
	got := renderMarkdown("# Title\n\nA **bold** `needsim serve` line\ncontinues at http://127.0.0.1:7331.\n\n1. One\n   more\n2. Two\n\n- a <b>\n\n```\nneedsim update <x>\n```\n")
	for _, want := range []string{
		"<h1>Title</h1>",
		"<p>A <strong>bold</strong> <code>needsim serve</code> line continues at <a href=\"http://127.0.0.1:7331\">http://127.0.0.1:7331</a>.</p>",
		"<ol>\n<li>One more</li>\n<li>Two</li>\n</ol>",
		"<ul>\n<li>a &lt;b&gt;</li>\n</ul>",
		"<pre><code>needsim update &lt;x&gt;</code></pre>",
	} {
		if !strings.Contains(got, want) {
			t.Errorf("missing %q in:\n%s", want, got)
		}
	}
	if strings.Contains(renderMarkdown(`<script>alert(1)</script> **<img src=x>**`), "<script>") {
		t.Fatal("markup in the file must be escaped")
	}
}

// Every heading of the real quick start reaches the page, and nothing is left as raw markdown.
func TestTheGuidePageShowsTheWholeQuickStart(t *testing.T) {
	page := guidePage(docs.Friends)
	for _, line := range strings.Split(docs.Friends, "\n") {
		if heading, ok := strings.CutPrefix(line, "## "); ok && !strings.Contains(page, "<h2>"+inline(heading)+"</h2>") {
			t.Errorf("heading %q missing", heading)
		}
	}
	for _, raw := range []string{"**", "```", "\n## ", "\n- "} {
		if strings.Contains(page, raw) {
			t.Errorf("raw markdown %q left on the page", raw)
		}
	}
	if !strings.Contains(page, `href="/dashboard.css"`) || !strings.Contains(page, `href="/"`) {
		t.Fatal("the page must use the dashboard's style and link back to it")
	}
}
