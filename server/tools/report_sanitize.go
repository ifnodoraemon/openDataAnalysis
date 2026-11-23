package tools

import (
	"bytes"
	"net/url"
	"regexp"
	"strings"

	"github.com/ifnodoraemon/openDataAnalysis/config"
	"golang.org/x/net/html"
)

// SanitizeReportHTML applies the report-document allowlist to a rendered report.
//
// The client already sanitizes report HTML before it reaches an iframe. This
// server-side pass exists because the same document also leaves through paths a
// browser never sanitizes: the persisted artifact users download, the standalone
// report endpoint, and (later) the headless capture input. Without it those
// three carry model-authored markup untouched, and the preview would not match
// what the user actually receives.
//
// Policies are two, not one, and the split is deliberate:
//
//   - input side: sanitizeHTMLFragment, strict, applied to model-authored block
//     content before it enters the document;
//   - output side: this function, an allowlist that also admits the renderer's
//     own chart/math assets, applied to the finished document.
//
// The rules mirror client/src/utils/sanitize.js; both sides assert against
// testdata/report-sanitize-cases.json so they cannot drift silently.
func SanitizeReportHTML(source string) string {
	if strings.TrimSpace(source) == "" {
		return ""
	}
	doc, err := html.Parse(strings.NewReader(source))
	if err != nil {
		// Unparseable input is not renderable; emitting nothing beats emitting
		// the original.
		return ""
	}
	sanitizeReportTree(doc)
	return renderSanitizedDocument(doc)
}

// RenderSafeReportHTML renders a report and sanitizes it in one step.
//
// Anything that leaves the server must use this instead of RenderReportHTML:
// preview events, the persisted artifact users download, and the standalone
// report endpoint. RenderReportHTML stays raw because callers that re-parse the
// document for structure (and its tests) want the unsanitized tree.
func RenderSafeReportHTML(title, author string, state *ReportState) string {
	return SanitizeReportHTML(RenderReportHTML(title, author, state))
}

var (
	reportAllowedTags = tagSet(
		"html", "head", "body", "meta", "link", "title", "style", "script",
		"div", "span", "p", "br", "hr", "h1", "h2", "h3", "h4", "h5", "h6",
		"table", "thead", "tbody", "tfoot", "tr", "th", "td", "caption",
		"ul", "ol", "li", "dl", "dt", "dd", "a", "strong", "em", "b", "i",
		"u", "s", "mark", "small", "sub", "sup", "blockquote", "pre", "code",
		"img", "figure", "figcaption", "section", "article", "aside", "header",
		"footer", "main", "nav", "details", "summary",
	)
	reportRemoveTags = tagSet(
		"iframe", "object", "embed", "base", "form", "input", "button",
		"select", "textarea", "noscript",
	)
	// Report scripts load exclusively from same-origin static assets. Each
	// (id, path) pair is an exact match, so a CDN URL or a path trick such as
	// /assets/echarts.min.js/../../evil.js is rejected.
	//
	// The base set is static; reportAllowedScriptSources() merges in the
	// configured ECharts URL at call time when it differs from the default.
	reportScriptSourcesBase = map[string]string{
		"oda-echarts-loader":   "/assets/echarts.min.js",
		"oda-chart-runtime":    "/oda-chart-runtime.js",
		"oda-math-loader":      "/assets/katex/katex.min.js",
		"oda-math-auto-render": "/assets/katex/contrib/auto-render.min.js",
		"oda-math-runtime":     "/oda-math-runtime.js",
	}
	keptAttributeNames = map[string]struct{}{
		"target": {}, "rel": {}, "charset": {}, "name": {},
	}
	// Attributes a report document may carry beyond the ones handled explicitly.
	reportAttributeNames = map[string]struct{}{
		"id": {}, "title": {}, "colspan": {}, "rowspan": {}, "width": {},
		"height": {}, "alt": {}, "role": {}, "lang": {}, "dir": {},
	}
	inlineStyleDangerous  = regexp.MustCompile(`(?i)(?:expression|javascript|vbscript|behavior|@import)\s*\(`)
	inlineStyleURL        = regexp.MustCompile(`(?i)url\s*\(`)
	exportSafeDataImageRe = regexp.MustCompile(`(?i)^data:image/(png|jpeg);base64,[a-z0-9+/=]+$`)
	exportAllowedTags     = tagSet(
		"html", "head", "body", "title", "style",
		"div", "span", "p", "br", "hr", "h1", "h2", "h3", "h4", "h5", "h6",
		"table", "thead", "tbody", "tfoot", "tr", "th", "td", "caption",
		"ul", "ol", "li", "dl", "dt", "dd", "a", "strong", "em", "b", "i",
		"u", "s", "mark", "small", "sub", "sup", "blockquote", "pre", "code",
		"img", "figure", "figcaption", "section", "article", "aside", "header",
		"footer", "main", "nav", "details", "summary",
	)
	exportRemoveTags = tagSet(
		"script", "link", "meta", "iframe", "svg", "object", "embed",
		"audio", "video", "applet", "base", "form", "input", "button",
		"select", "textarea", "noscript", "source", "track", "canvas",
	)
)

// SanitizeExportHTML applies a strict AST allowlist suitable for offline
// document export (e.g., pandoc DOCX conversion). It removes all active tags,
// external stylesheets/media, local filesystem paths, and non-PNG/JPEG images.
func SanitizeExportHTML(source string) string {
	if strings.TrimSpace(source) == "" {
		return ""
	}
	doc, err := html.Parse(strings.NewReader(source))
	if err != nil {
		return ""
	}
	sanitizeExportTree(doc)
	return renderSanitizedDocument(doc)
}

func sanitizeExportTree(doc *html.Node) {
	var toUnwrap, toRemove []*html.Node
	for node := doc.FirstChild; node != nil; node = node.NextSibling {
		walkSanitizeTree(node, exportAllowedTags, exportRemoveTags, cleanExportAttributes, &toUnwrap, &toRemove)
	}
	for i := len(toUnwrap) - 1; i >= 0; i-- {
		unwrapNode(toUnwrap[i])
	}
	for i := len(toRemove) - 1; i >= 0; i-- {
		removeNode(toRemove[i])
	}
	for _, node := range collectNodes(doc, "style") {
		setTextContent(node, sanitizeCSS(textContent(node)))
	}
	if body := findFirstNode(doc, "body"); body != nil {
		className := sanitizeBodyClass(attributeValue(body, "class"))
		if className == "" {
			removeAttribute(body, "class")
		} else {
			setAttribute(body, "class", className)
		}
	}
}

func tagSet(tags ...string) map[string]struct{} {
	set := make(map[string]struct{}, len(tags))
	for _, tag := range tags {
		set[tag] = struct{}{}
	}
	return set
}

// sanitizeReportTree walks depth-first, then unwraps and removes in reverse order
// so a mutation never invalidates a node reference still pending.
func sanitizeReportTree(doc *html.Node) {
	var toUnwrap, toRemove []*html.Node
	for node := doc.FirstChild; node != nil; node = node.NextSibling {
		walkSanitizeTree(node, reportAllowedTags, reportRemoveTags, cleanReportAttributes, &toUnwrap, &toRemove)
	}
	for i := len(toUnwrap) - 1; i >= 0; i-- {
		unwrapNode(toUnwrap[i])
	}
	for i := len(toRemove) - 1; i >= 0; i-- {
		removeNode(toRemove[i])
	}
	// Attribute cleaning can strip a script's id, so the allowlist pass runs
	// after it, matching the client's order.
	for _, node := range collectNodes(doc, "script") {
		if !isAllowedReportScript(node) {
			removeNode(node)
		}
	}
	for _, node := range collectNodes(doc, "link") {
		if !strings.EqualFold(strings.TrimSpace(attributeValue(node, "rel")), "stylesheet") ||
			strings.TrimSpace(attributeValue(node, "href")) == "" {
			removeNode(node)
		}
	}
	for _, node := range collectNodes(doc, "style") {
		setTextContent(node, sanitizeCSS(textContent(node)))
	}
	if body := findFirstNode(doc, "body"); body != nil {
		className := sanitizeBodyClass(attributeValue(body, "class"))
		if className == "" {
			removeAttribute(body, "class")
		} else {
			setAttribute(body, "class", className)
		}
	}
}

func walkSanitizeTree(
	node *html.Node,
	allowedTags, removeTags map[string]struct{},
	cleanAttrs func(*html.Node),
	toUnwrap, toRemove *[]*html.Node,
) {
	for child := node.FirstChild; child != nil; {
		next := child.NextSibling
		walkSanitizeTree(child, allowedTags, removeTags, cleanAttrs, toUnwrap, toRemove)
		child = next
	}
	if node.Type != html.ElementNode {
		return
	}
	if _, remove := removeTags[node.Data]; remove {
		*toRemove = append(*toRemove, node)
		return
	}
	if _, allowed := allowedTags[node.Data]; !allowed {
		*toUnwrap = append(*toUnwrap, node)
		return
	}
	cleanAttrs(node)
}

func cleanExportAttributes(node *html.Node) {
	for _, attr := range append([]html.Attribute(nil), node.Attr...) {
		name := strings.ToLower(strings.TrimSpace(attr.Key))
		value := attr.Val
		switch {
		case strings.HasPrefix(name, "on"):
			removeAttribute(node, attr.Key)
		case name == "src":
			trimmed := strings.TrimSpace(value)
			if node.Data == "img" && exportSafeDataImageRe.MatchString(trimmed) {
				setAttribute(node, attr.Key, trimmed)
			} else {
				removeAttribute(node, attr.Key)
			}
		case name == "href":
			if node.Data == "a" {
				if safe, ok := sanitizeExportHref(value); ok {
					setAttribute(node, attr.Key, safe)
					setAttribute(node, "rel", "noopener noreferrer")
					setAttribute(node, "target", "_blank")
					continue
				}
			}
			removeAttribute(node, attr.Key)
		case name == "style":
			if safe := sanitizeInlineStyle(value); safe != "" {
				setAttribute(node, attr.Key, safe)
			} else {
				removeAttribute(node, attr.Key)
			}
		case name == "class":
			if safe := sanitizeBodyClass(value); safe != "" {
				setAttribute(node, attr.Key, safe)
			} else {
				removeAttribute(node, attr.Key)
			}
		case name == "id" || isReportAttributeName(name):
			// Keep structural ids and presentation attributes.
		case name == "target" || name == "rel":
			// Only preserved on safe <a> elements above; strip elsewhere.
			if node.Data != "a" {
				removeAttribute(node, attr.Key)
			}
		default:
			removeAttribute(node, attr.Key)
		}
	}
}

func sanitizeExportHref(raw string) (string, bool) {
	value := strings.TrimSpace(raw)
	if value == "" || strings.HasPrefix(value, "//") || strings.Contains(value, "\\") {
		return "", false
	}
	if strings.HasPrefix(value, "#") {
		return value, true
	}
	parsed, err := url.Parse(value)
	if err != nil {
		return "", false
	}
	switch strings.ToLower(parsed.Scheme) {
	case "http", "https", "mailto":
		return value, true
	default:
		return "", false
	}
}

func cleanReportAttributes(node *html.Node) {
	for _, attr := range append([]html.Attribute(nil), node.Attr...) {
		name := strings.ToLower(strings.TrimSpace(attr.Key))
		value := attr.Val
		switch {
		case strings.HasPrefix(name, "on"):
			removeAttribute(node, attr.Key)
		case name == "id" || name == "content":
			// Reports depend on ids (blocks, charts, anchors). Scripts are the
			// exception: only the five loader ids are real.
			// content is allowed on <meta> (e.g. viewport) but stripped elsewhere.
			allowed := false
			if name == "id" {
				allowed = node.Data != "script" || isAllowedReportScriptID(value)
			} else if name == "content" {
				allowed = node.Data == "meta"
			}
			if !allowed {
				removeAttribute(node, attr.Key)
			}
		case name == "href" || name == "src":
			safe := ""
			if node.Data == "link" && name == "href" {
				if isAllowedLocalAppPath(value) {
					safe = strings.TrimSpace(value)
				}
			} else if node.Data == "script" && name == "src" {
				if isAllowedReportScript(node) {
					safe = strings.TrimSpace(value)
				}
			} else if resolved, ok := sanitizeURL(strings.TrimSpace(value)); ok {
				safe = resolved
			}
			if safe == "" {
				removeAttribute(node, attr.Key)
				continue
			}
			setAttribute(node, attr.Key, safe)
			if name == "href" && node.Data == "a" {
				setAttribute(node, "rel", "noopener noreferrer")
				setAttribute(node, "target", "_blank")
			}
		case name == "rel" && node.Data == "link":
			if !strings.EqualFold(strings.TrimSpace(value), "stylesheet") {
				removeAttribute(node, attr.Key)
			}
		case name == "style":
			// Reports own chart styling, so inline style survives but without
			// any load or script vector.
			if safe := sanitizeInlineStyle(value); safe != "" {
				setAttribute(node, attr.Key, safe)
			} else {
				removeAttribute(node, attr.Key)
			}
		case name == "class":
			// Block ids, chart boxes and layout classes all ride on class in
			// report mode; the token allowlist is the guard.
			if safe := sanitizeBodyClass(value); safe != "" {
				setAttribute(node, attr.Key, safe)
			} else {
				removeAttribute(node, attr.Key)
			}
		case strings.HasPrefix(name, "data-"):
			// data-chart-option carries chart facts; dropping it blanks charts.
		case isReportAttributeName(name):
			// Presentation attributes stay.
		default:
			if _, kept := keptAttributeNames[name]; !kept {
				removeAttribute(node, attr.Key)
			}
		}
	}
}

func isReportAttributeName(name string) bool {
	if strings.HasPrefix(name, "aria-") {
		return true
	}
	_, ok := reportAttributeNames[name]
	return ok
}

func isAllowedReportScriptID(id string) bool {
	_, ok := reportAllowedScriptSources()[id]
	return ok
}

func isAllowedReportScript(node *html.Node) bool {
	src := strings.TrimSpace(attributeValue(node, "src"))
	id := attributeValue(node, "id")
	if src == "" || id == "" {
		return false
	}
	expected, ok := reportAllowedScriptSources()[id]
	if !ok {
		return false
	}
	// There is no request origin at render time, so only relative same-origin
	// paths are accepted; an absolute URL is never allowlisted.
	return isSameOriginPath(src) && src == expected
}

// reportAllowedScriptSources returns the script allowlist, dynamically merging
// the configured ReportEchartsUrl when it differs from the compiled-in default.
func reportAllowedScriptSources() map[string]string {
	if config.Cfg == nil || config.Cfg.ReportEchartsUrl == "" || config.Cfg.ReportEchartsUrl == reportScriptSourcesBase["oda-echarts-loader"] {
		return reportScriptSourcesBase
	}
	merged := make(map[string]string, len(reportScriptSourcesBase))
	for k, v := range reportScriptSourcesBase {
		merged[k] = v
	}
	merged["oda-echarts-loader"] = config.Cfg.ReportEchartsUrl
	return merged
}

// isSameOriginPath reports whether a URL is a document-relative path. Absolute
// URLs cannot be proven same-origin without a request origin, so they fail.
func isSameOriginPath(value string) bool {
	raw := strings.TrimSpace(value)
	if raw == "" || strings.Contains(raw, "\\") {
		return false
	}
	return strings.HasPrefix(raw, "/") && !strings.HasPrefix(raw, "//")
}

func sanitizeInlineStyle(value string) string {
	normalized := decodeCSSEscapes(cssCommentRe.ReplaceAllString(value, ""))
	for _, candidate := range []string{value, normalized} {
		if strings.ContainsRune(candidate, '<') {
			return ""
		}
		if inlineStyleDangerous.MatchString(candidate) || inlineStyleURL.MatchString(candidate) || cssStripRe.MatchString(candidate) {
			return ""
		}
	}
	return value
}

func renderSanitizedDocument(doc *html.Node) string {
	root := findFirstNode(doc, "html")
	if root == nil {
		return ""
	}
	var buf bytes.Buffer
	if err := html.Render(&buf, root); err != nil {
		return ""
	}
	return "<!DOCTYPE html>\n" + buf.String()
}

func collectNodes(node *html.Node, tag string) []*html.Node {
	var found []*html.Node
	var walk func(*html.Node)
	walk = func(current *html.Node) {
		for child := current.FirstChild; child != nil; child = child.NextSibling {
			if child.Type == html.ElementNode && child.Data == tag {
				found = append(found, child)
			}
			walk(child)
		}
	}
	walk(node)
	return found
}

func findFirstNode(node *html.Node, tag string) *html.Node {
	if node.Type == html.ElementNode && node.Data == tag {
		return node
	}
	for child := node.FirstChild; child != nil; child = child.NextSibling {
		if found := findFirstNode(child, tag); found != nil {
			return found
		}
	}
	return nil
}

func textContent(node *html.Node) string {
	var buf bytes.Buffer
	var walk func(*html.Node)
	walk = func(current *html.Node) {
		for child := current.FirstChild; child != nil; child = child.NextSibling {
			if child.Type == html.TextNode {
				buf.WriteString(child.Data)
			}
			walk(child)
		}
	}
	walk(node)
	return buf.String()
}

func setTextContent(node *html.Node, text string) {
	for child := node.FirstChild; child != nil; {
		next := child.NextSibling
		node.RemoveChild(child)
		child = next
	}
	node.AppendChild(&html.Node{Type: html.TextNode, Data: text})
}

func attributeValue(node *html.Node, name string) string {
	for _, attr := range node.Attr {
		if strings.EqualFold(attr.Key, name) {
			return attr.Val
		}
	}
	return ""
}

func setAttribute(node *html.Node, name, value string) {
	for i := range node.Attr {
		if strings.EqualFold(node.Attr[i].Key, name) {
			node.Attr[i].Val = value
			return
		}
	}
	node.Attr = append(node.Attr, html.Attribute{Key: name, Val: value})
}

func removeAttribute(node *html.Node, name string) {
	kept := node.Attr[:0]
	for _, attr := range node.Attr {
		if !strings.EqualFold(attr.Key, name) {
			kept = append(kept, attr)
		}
	}
	node.Attr = kept
}

func unwrapNode(node *html.Node) {
	parent := node.Parent
	if parent == nil {
		return
	}
	for child := node.FirstChild; child != nil; {
		next := child.NextSibling
		node.RemoveChild(child)
		parent.InsertBefore(child, node)
		child = next
	}
	parent.RemoveChild(node)
}

func removeNode(node *html.Node) {
	if node.Parent != nil {
		node.Parent.RemoveChild(node)
	}
}
