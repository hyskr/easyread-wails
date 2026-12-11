package importer

import (
	"net/url"
	"regexp"
	"slices"
	"strings"
	"unicode/utf8"

	"golang.org/x/net/html"
)

var hfSpacePathRE = regexp.MustCompile(`^/spaces/([\w-]+)/([\w-]+)/?$`)
var hfSpaceHostRE = regexp.MustCompile(`^([\w-]+)(?:\.static)?\.hf\.space$`)

func httpsURL(raw string) bool {
	u, err := url.Parse(raw)
	return err == nil && u.Scheme == "https"
}

func spaceSlug(raw string) string {
	u, err := url.Parse(raw)
	if err != nil || u.Scheme != "https" || u.User != nil {
		return ""
	}
	m := hfSpaceHostRE.FindStringSubmatch(strings.ToLower(u.Host))
	if m == nil {
		return ""
	}
	return m[1]
}

func spaceFrame(doc *html.Node, pageURL string) string {
	u, err := url.Parse(pageURL)
	if err != nil || u.Scheme != "https" || u.User != nil {
		return ""
	}
	host := strings.ToLower(u.Host)
	if host != "huggingface.co" && host != "www.huggingface.co" {
		return ""
	}
	parts := hfSpacePathRE.FindStringSubmatch(u.Path)
	if parts == nil {
		return ""
	}
	slug := strings.ReplaceAll(strings.ToLower(parts[1]+"-"+parts[2]), "_", "-")
	for n := range doc.Descendants() {
		if n.Type == html.ElementNode && n.Data == "iframe" {
			frame := resolve(pageURL, attr(n, "src"))
			if spaceSlug(frame) == slug {
				return frame
			}
		}
	}
	return ""
}

var removedTags = map[string]bool{"script": true, "noscript": true, "base": true, "iframe": true, "object": true, "embed": true, "form": true, "template": true}

func nonBodyTags(tag string) bool {
	switch tag {
	case "style", "svg", "math", "nav", "footer", "button", "textarea", "select":
		return true
	}
	return removedTags[tag]
}

func nonProseTags(tag string) bool {
	return tag == "code" || tag == "pre" || nonBodyTags(tag)
}

var hiddenStyle = regexp.MustCompile(`(?i)display\s*:\s*none|visibility\s*:\s*hidden`)

func hasAttr(n *html.Node, key string) bool {
	for _, a := range n.Attr {
		if a.Key == key {
			return true
		}
	}
	return false
}

func isVisibleNode(n *html.Node) bool {
	return !hasAttr(n, "hidden") && attr(n, "aria-hidden") != "true" && !hiddenStyle.MatchString(attr(n, "style"))
}

func excludesProse(n *html.Node) bool {
	classes := strings.Fields(attr(n, "class"))
	return attr(n, "translate") == "no" || slices.Contains(classes, "katex") || slices.Contains(classes, "MathJax")
}

func hasBodyText(scope *html.Node) bool {
	if scope == nil {
		return false
	}
	size := 0
	for n := range scope.Descendants() {
		if n.Type != html.TextNode {
			continue
		}
		count := utf8.RuneCountInString(strings.TrimSpace(n.Data))
		if count == 0 {
			continue
		}
		pre, prose, visible := false, true, true
		for p := n.Parent; p != nil; p = p.Parent {
			if nonBodyTags(p.Data) || !isVisibleNode(p) {
				visible = false
				break
			}
			pre = pre || p.Data == "pre"
			prose = prose && !nonProseTags(p.Data) && !excludesProse(p)
		}
		if visible && (prose || pre) {
			size += count
			if size >= 160 {
				return true
			}
		}
	}
	return false
}

func firstElement(doc *html.Node, tag string) *html.Node {
	for n := range doc.Descendants() {
		if n.Type == html.ElementNode && n.Data == tag {
			return n
		}
	}
	return nil
}

func bodyScope(doc *html.Node) *html.Node {
	for _, tag := range []string{"article", "main"} {
		for n := range doc.Descendants() {
			if n.Type == html.ElementNode && n.Data == tag && hasBodyText(n) {
				return n
			}
		}
	}
	return firstElement(doc, "body")
}

func interactiveControls(doc *html.Node) bool {
	for n := range doc.Descendants() {
		if n.Type != html.ElementNode {
			continue
		}
		if n.Data == "canvas" || attr(n, "role") == "slider" {
			return true
		}
		if n.Data != "input" && n.Data != "select" {
			continue
		}
		for p := n.Parent; p != nil; p = p.Parent {
			if n.Data == "select" && p.Data == "article" {
				return true
			}
			if n.Data == "input" && (p.Data == "d-figure" || (p.Data == "article" || p.Data == "main") && strings.EqualFold(attr(n, "type"), "range")) {
				return true
			}
		}
	}
	return false
}
