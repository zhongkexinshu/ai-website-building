package system

import (
	"bytes"
	"fmt"
	"regexp"
	"strconv"
	"strings"

	"golang.org/x/net/html"
)

// 静态渲染：用 schema JSON 在服务端把 HTML 渲染为不依赖运行时 fetch 的版本。
// 通过 replaceableData.{texts,images,links,buttons,forms,controls,icons} 各项的 path（XPath 风格）定位节点，
// 把业务字段写回 DOM，再序列化输出。

var aiSiteTemplatePathSegmentRE = regexp.MustCompile(`^([A-Za-z][A-Za-z0-9]*)\[(\d+)\]$`)

// HTML5 void elements：自闭合标签，不能有子节点。
// 模板 path 生成器把这些标签当成普通容器，导致后续兄弟节点被错误地编进它的子树，
// 例如：a[1]/img[1]/div[1]/...（实际应该是 a[1]/div[1]/...）。
var aiSiteTemplateVoidTags = map[string]struct{}{
	"area": {}, "base": {}, "br": {}, "col": {}, "embed": {},
	"hr": {}, "img": {}, "input": {}, "link": {}, "meta": {},
	"param": {}, "source": {}, "track": {}, "wbr": {},
}

func renderAISiteTemplateStaticHTML(htmlText string, schema map[string]any) (string, error) {
	doc, err := html.Parse(strings.NewReader(htmlText))
	if err != nil {
		return "", fmt.Errorf("解析模板 HTML 失败: %w", err)
	}

	if pageMeta, ok := schema["pageMeta"].(map[string]any); ok {
		applyAISiteTemplatePageMeta(doc, pageMeta)
	}

	replaceable, _ := schema["replaceableData"].(map[string]any)
	if replaceable != nil {
		applyAISiteTemplateItems(doc, replaceable["texts"], applyAISiteTemplateTextItem)
		applyAISiteTemplateItems(doc, replaceable["images"], applyAISiteTemplateImageItem)
		applyAISiteTemplateItems(doc, replaceable["links"], applyAISiteTemplateLinkItem)
		applyAISiteTemplateItems(doc, replaceable["buttons"], applyAISiteTemplateButtonItem)
		applyAISiteTemplateItems(doc, replaceable["forms"], applyAISiteTemplateFormItem)
		applyAISiteTemplateItems(doc, replaceable["controls"], applyAISiteTemplateControlItem)
		applyAISiteTemplateItems(doc, replaceable["icons"], applyAISiteTemplateIconItem)
	}

	// 去掉运行时 fetch index.json 的 <script>，让 HTML 成为纯静态。
	removeAISiteTemplateRuntimeScript(doc)

	var buf bytes.Buffer
	if err := html.Render(&buf, doc); err != nil {
		return "", fmt.Errorf("序列化 HTML 失败: %w", err)
	}
	return buf.String(), nil
}

func applyAISiteTemplateItems(root *html.Node, raw any, apply func(*html.Node, map[string]any)) {
	items := toAISiteTemplateItemList(raw)
	for _, item := range items {
		if item == nil {
			continue
		}
		pathStr, _ := item["path"].(string)
		if strings.TrimSpace(pathStr) == "" {
			continue
		}
		node := findAISiteTemplateNodeByPath(root, pathStr)
		if node == nil {
			continue
		}
		apply(node, item)
	}
}

// LLM 输出可能把数组改成单对象；统一规整为数组以最大限度兜底。
func toAISiteTemplateItemList(raw any) []map[string]any {
	switch typed := raw.(type) {
	case []any:
		out := make([]map[string]any, 0, len(typed))
		for _, v := range typed {
			if m, ok := v.(map[string]any); ok {
				out = append(out, m)
			}
		}
		return out
	case map[string]any:
		return []map[string]any{typed}
	default:
		return nil
	}
}

func findAISiteTemplateNodeByPath(root *html.Node, path string) *html.Node {
	segments := strings.Split(strings.Trim(path, "/"), "/")

	// 模板 path 有时包含无效的中间段（如 head[1]/meta[1]/meta[1]/body[1]/...）。
	// 找到最后一个 "body" 或 "html" 段作为重新定位的起点，跳过无效前缀。
	// 找到第一个 "html" 或 "body" 段作为起点，跳过无效前缀。
	// 注意：从前往前找，保留完整的 html[1]/body[1]/... 层级。
	startIdx := 0
	for i, seg := range segments {
		tag := aiSiteTemplatePathSegmentRE.FindStringSubmatch(strings.ToLower(seg))
		if len(tag) == 3 && (tag[1] == "html" || tag[1] == "body") {
			startIdx = i
			break
		}
	}
	segments = segments[startIdx:]

	current := root
	for i, seg := range segments {
		matches := aiSiteTemplatePathSegmentRE.FindStringSubmatch(seg)
		if len(matches) != 3 {
			return nil
		}
		tag := strings.ToLower(matches[1])
		idx, _ := strconv.Atoi(matches[2])
		// void tag 作为中间段时，path 生成器把它后面的节点错误地编进了它的子树。
		// 跳过这一段，继续在当前节点查找下一段。
		if _, isVoid := aiSiteTemplateVoidTags[tag]; isVoid && i < len(segments)-1 {
			continue
		}
		current = nthElementChild(current, tag, idx)
		if current == nil {
			return nil
		}
	}
	return current
}

// nthElementChild 在 parent 直接子节点中查找标签名为 tag 的第 nth 个（1-based）。
func nthElementChild(parent *html.Node, tag string, nth int) *html.Node {
	if parent == nil || nth <= 0 {
		return nil
	}
	count := 0
	for c := parent.FirstChild; c != nil; c = c.NextSibling {
		if c.Type != html.ElementNode {
			continue
		}
		if strings.EqualFold(c.Data, tag) {
			count++
			if count == nth {
				return c
			}
		}
	}
	return nil
}

// ===== 字段写入 =====

func setAISiteTemplateAttr(node *html.Node, key, value string) {
	key = strings.ToLower(key)
	for i := range node.Attr {
		if strings.EqualFold(node.Attr[i].Key, key) {
			node.Attr[i].Val = value
			return
		}
	}
	node.Attr = append(node.Attr, html.Attribute{Key: key, Val: value})
}

func removeAISiteTemplateAttr(node *html.Node, key string) {
	key = strings.ToLower(key)
	out := node.Attr[:0]
	for _, a := range node.Attr {
		if !strings.EqualFold(a.Key, key) {
			out = append(out, a)
		}
	}
	node.Attr = out
}

// setAISiteTemplateTextContent 用 text 替换节点的所有子节点（保留元素属性）。
func setAISiteTemplateTextContent(node *html.Node, text string) {
	for c := node.FirstChild; c != nil; {
		next := c.NextSibling
		node.RemoveChild(c)
		c = next
	}
	node.AppendChild(&html.Node{Type: html.TextNode, Data: text})
}

func applyAISiteTemplateTextItem(node *html.Node, item map[string]any) {
	if text, ok := item["text"].(string); ok {
		setAISiteTemplateTextContent(node, text)
	}
}

func applyAISiteTemplateImageItem(node *html.Node, item map[string]any) {
	if v, ok := item["src"].(string); ok && v != "" {
		setAISiteTemplateAttr(node, "src", v)
	}
	if v, ok := item["alt"].(string); ok {
		setAISiteTemplateAttr(node, "alt", v)
	}
	if v, ok := item["title"].(string); ok && v != "" {
		setAISiteTemplateAttr(node, "title", v)
	}
	if v, ok := item["loading"].(string); ok && v != "" {
		setAISiteTemplateAttr(node, "loading", v)
	}
	if v, ok := item["width"].(string); ok && v != "" {
		setAISiteTemplateAttr(node, "width", v)
	}
	if v, ok := item["height"].(string); ok && v != "" {
		setAISiteTemplateAttr(node, "height", v)
	}
}

func applyAISiteTemplateLinkItem(node *html.Node, item map[string]any) {
	if v, ok := item["href"].(string); ok && v != "" {
		setAISiteTemplateAttr(node, "href", v)
	}
	if v, ok := item["target"].(string); ok {
		if v == "" {
			removeAISiteTemplateAttr(node, "target")
		} else {
			setAISiteTemplateAttr(node, "target", v)
		}
	}
	if v, ok := item["title"].(string); ok {
		if v == "" {
			removeAISiteTemplateAttr(node, "title")
		} else {
			setAISiteTemplateAttr(node, "title", v)
		}
	}
	if v, ok := item["rel"].(string); ok && v != "" {
		setAISiteTemplateAttr(node, "rel", v)
	}
	if v, ok := item["text"].(string); ok && v != "" {
		setAISiteTemplateTextContent(node, v)
	}
}

func applyAISiteTemplateButtonItem(node *html.Node, item map[string]any) {
	tag := strings.ToLower(node.Data)
	if v, ok := item["text"].(string); ok && v != "" && tag == "button" {
		setAISiteTemplateTextContent(node, v)
	}
	if v, ok := item["value"].(string); ok && v != "" {
		setAISiteTemplateAttr(node, "value", v)
	}
	if v, ok := item["type"].(string); ok && v != "" {
		setAISiteTemplateAttr(node, "type", v)
	}
	if v, ok := item["name"].(string); ok && v != "" {
		setAISiteTemplateAttr(node, "name", v)
	}
	if v, ok := item["href"].(string); ok && v != "" && tag == "a" {
		setAISiteTemplateAttr(node, "href", v)
	}
}

func applyAISiteTemplateFormItem(node *html.Node, item map[string]any) {
	if v, ok := item["action"].(string); ok && v != "" {
		setAISiteTemplateAttr(node, "action", v)
	}
	if v, ok := item["method"].(string); ok && v != "" {
		setAISiteTemplateAttr(node, "method", v)
	}
	if v, ok := item["autocomplete"].(string); ok && v != "" {
		setAISiteTemplateAttr(node, "autocomplete", v)
	}
}

func applyAISiteTemplateControlItem(node *html.Node, item map[string]any) {
	if v, ok := item["placeholder"].(string); ok && v != "" {
		setAISiteTemplateAttr(node, "placeholder", v)
	}
	if v, ok := item["value"].(string); ok && v != "" {
		setAISiteTemplateAttr(node, "value", v)
	}
	if v, ok := item["name"].(string); ok && v != "" {
		setAISiteTemplateAttr(node, "name", v)
	}
	if v, ok := item["type"].(string); ok && v != "" {
		setAISiteTemplateAttr(node, "type", v)
	}
}

func applyAISiteTemplateIconItem(node *html.Node, item map[string]any) {
	if v, ok := item["classId"].(string); ok && v != "" {
		setAISiteTemplateAttr(node, "class", v)
	}
}

// ===== pageMeta =====

func applyAISiteTemplatePageMeta(root *html.Node, meta map[string]any) {
	if title, ok := meta["title"].(string); ok && title != "" {
		if node := findAISiteTemplateFirstElement(root, "title"); node != nil {
			setAISiteTemplateTextContent(node, title)
		}
	}
	metaList, _ := meta["meta"].([]any)
	for _, raw := range metaList {
		m, ok := raw.(map[string]any)
		if !ok {
			continue
		}
		name, _ := m["name"].(string)
		content, hasContent := m["content"].(string)
		if name == "" || !hasContent {
			continue
		}
		if node := findAISiteTemplateMetaByName(root, name); node != nil {
			setAISiteTemplateAttr(node, "content", content)
		}
	}
}

func findAISiteTemplateFirstElement(root *html.Node, tag string) *html.Node {
	var result *html.Node
	var walk func(*html.Node)
	walk = func(n *html.Node) {
		if result != nil || n == nil {
			return
		}
		if n.Type == html.ElementNode && strings.EqualFold(n.Data, tag) {
			result = n
			return
		}
		for c := n.FirstChild; c != nil; c = c.NextSibling {
			walk(c)
		}
	}
	walk(root)
	return result
}

func findAISiteTemplateMetaByName(root *html.Node, name string) *html.Node {
	var result *html.Node
	var walk func(*html.Node)
	walk = func(n *html.Node) {
		if result != nil || n == nil {
			return
		}
		if n.Type == html.ElementNode && strings.EqualFold(n.Data, "meta") {
			for _, a := range n.Attr {
				if strings.EqualFold(a.Key, "name") && a.Val == name {
					result = n
					return
				}
			}
		}
		for c := n.FirstChild; c != nil; c = c.NextSibling {
			walk(c)
		}
	}
	walk(root)
	return result
}

// removeAISiteTemplateRuntimeScript 移除 HTML 末尾运行时 fetch index.json 的 <script> 块。
// 通过脚本内容里出现 "DATA_URL" 且引用 "index.json" 来识别。
func removeAISiteTemplateRuntimeScript(root *html.Node) {
	var targets []*html.Node
	var walk func(*html.Node)
	walk = func(n *html.Node) {
		if n == nil {
			return
		}
		if n.Type == html.ElementNode && strings.EqualFold(n.Data, "script") {
			text := aiSiteTemplateScriptText(n)
			if strings.Contains(text, "DATA_URL") && strings.Contains(text, "index.json") &&
				strings.Contains(text, "applyData") {
				targets = append(targets, n)
			}
		}
		for c := n.FirstChild; c != nil; c = c.NextSibling {
			walk(c)
		}
	}
	walk(root)
	for _, n := range targets {
		if n.Parent != nil {
			n.Parent.RemoveChild(n)
		}
	}
}

func aiSiteTemplateScriptText(node *html.Node) string {
	var b strings.Builder
	for c := node.FirstChild; c != nil; c = c.NextSibling {
		if c.Type == html.TextNode {
			b.WriteString(c.Data)
		}
	}
	return b.String()
}

// extractAISiteTemplateTexts 用 Go html.Parse 从 HTML 抽取可见文本节点，
// 生成与渲染端完全一致的 path，用于写入 index.json 的 replaceableData.texts。
func extractAISiteTemplateTexts(htmlText string, existingPaths map[string]struct{}) ([]map[string]any, error) {
	doc, err := html.Parse(strings.NewReader(htmlText))
	if err != nil {
		return nil, err
	}

	// 这些标签不收集文本，但仍计入 path（ancestors）
	noTextTags := map[string]struct{}{
		"script": {}, "style": {}, "noscript": {}, "template": {},
		"html": {}, "head": {}, "body": {},
	}

	var results []map[string]any
	seenPaths := map[string]struct{}{}

	var walk func(*html.Node, []string)
	walk = func(n *html.Node, ancestors []string) {
		if n.Type != html.ElementNode {
			return
		}
		tag := strings.ToLower(n.Data)
		if _, isVoid := aiSiteTemplateVoidTags[tag]; isVoid {
			return
		}

		idx := 1
		if n.Parent != nil {
			for sib := n.Parent.FirstChild; sib != nil && sib != n; sib = sib.NextSibling {
				if sib.Type == html.ElementNode && strings.EqualFold(sib.Data, tag) {
					idx++
				}
			}
		}
		seg := fmt.Sprintf("%s[%d]", tag, idx)
		path := "/" + strings.Join(append(ancestors, seg), "/")

		if _, skip := noTextTags[tag]; !skip {
			var parts []string
			for c := n.FirstChild; c != nil; c = c.NextSibling {
				if c.Type == html.TextNode {
					if t := strings.TrimSpace(c.Data); t != "" {
						parts = append(parts, t)
					}
				}
			}
			if len(parts) > 0 {
				combined := strings.Join(parts, " ")
				if len(combined) >= 2 {
					if _, dup := seenPaths[path]; !dup {
						if _, inExisting := existingPaths[path]; !inExisting {
							seenPaths[path] = struct{}{}
							results = append(results, map[string]any{
								"path": path,
								"tag":  tag,
								"text": combined,
							})
						}
					}
				}
			}
		}

		newAncestors := append(ancestors, seg)
		for c := n.FirstChild; c != nil; c = c.NextSibling {
			walk(c, newAncestors)
		}
	}

	for c := doc.FirstChild; c != nil; c = c.NextSibling {
		walk(c, nil)
	}
	return results, nil
}
