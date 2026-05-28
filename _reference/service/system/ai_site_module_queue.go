package system

import (
	"bytes"
	"context"
	"crypto/sha1"
	"encoding/hex"
	"encoding/json"
	"fmt"
	stdhtml "html"
	"io"
	"math/rand"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"time"

	"github.com/flipped-aurora/gin-vue-admin/server/global"
	systemReq "github.com/flipped-aurora/gin-vue-admin/server/model/system/request"
)

const aiSiteModulePromptRoot = "website-module-prompts"
const aiSiteModuleIconsMapFile = "iconsMap.json"
const aiSiteModuleIconsMapBaseURL = "https://image.personality.hetuntech.cn/iconfont_19238_white_png/"

type aiSiteModuleSiteSchema struct {
	Version     string                 `json:"version"`
	SiteInfo    aiSiteModuleSiteInfo   `json:"siteInfo"`
	ThemeConfig map[string]interface{} `json:"themeConfig"`
	Assets      map[string]interface{} `json:"assets"`
	Navigation  aiSiteModuleNavigation `json:"navigation"`
	Sections    []aiSiteModuleSection  `json:"sections"`
}

type aiSiteModuleSiteInfo struct {
	SiteName     string              `json:"siteName"`
	SiteDesc     string              `json:"siteDesc"`
	SiteKeywords []string            `json:"siteKeywords"`
	Contact      aiSiteModuleContact `json:"contact"`
}

type aiSiteModuleContact struct {
	Phone   string `json:"phone"`
	Email   string `json:"email"`
	Address string `json:"address"`
}

type aiSiteModuleNavigation struct {
	Items []aiSiteModuleNavItem `json:"items"`
}

type aiSiteModuleNavItem struct {
	Text string `json:"text"`
	Link string `json:"link"`
}

type aiSiteModuleSection struct {
	ID            string                                   `json:"id"`
	Type          string                                   `json:"type"`
	Name          string                                   `json:"name"`
	Title         string                                   `json:"title"`
	LayoutVariant string                                   `json:"layoutVariant"`
	VisualVariant string                                   `json:"visualVariant"`
	StyleSource   systemReq.AISiteWebsiteModuleStyleSource `json:"styleSource"`
	HTMLFragment  string                                   `json:"htmlFragment,omitempty"`
	CSSFragment   string                                   `json:"cssFragment,omitempty"`
	Content       map[string]interface{}                   `json:"content"`
	Style         map[string]interface{}                   `json:"style"`
	Elements      []aiSiteModuleElement                    `json:"elements"`
}

type aiSiteModuleElement struct {
	ElementID string                 `json:"elementId"`
	Kind      string                 `json:"kind"`
	Content   map[string]interface{} `json:"content"`
	Link      map[string]interface{} `json:"link"`
	Style     map[string]interface{} `json:"style"`
}

type aiSiteModuleLLMOutput struct {
	SectionSchema aiSiteModuleSection `json:"sectionSchema"`
	HTMLFragment  string              `json:"htmlFragment"`
	CSSFragment   string              `json:"cssFragment"`
}

type aiSiteChatCompletionResponse struct {
	ID      string `json:"id"`
	Choices []struct {
		Message struct {
			Content string `json:"content"`
		} `json:"message"`
	} `json:"choices"`
	Error *struct {
		Message string `json:"message"`
		Type    string `json:"type"`
	} `json:"error,omitempty"`
}

type aiSiteModuleQueueCallbacks struct {
	OnModuleStart   func(systemReq.AISiteWebsiteModuleQueueItem)
	OnModuleRetry   func(systemReq.AISiteWebsiteModuleQueueItem, int)
	OnModuleFinish  func(systemReq.AISiteWebsiteModuleQueueItem, *aiSiteModuleSiteSchema)
	OnRenderStarted func([]systemReq.AISiteWebsiteModuleQueueItem, *aiSiteModuleSiteSchema)
}

// RenderAISiteModuleHTMLFromSchemaBytes renders module-queue schema with the same
// variant renderer used by the formal AI site generation flow.
func RenderAISiteModuleHTMLFromSchemaBytes(schemaBytes []byte, partial bool) (string, error) {
	var schema aiSiteModuleSiteSchema
	if err := json.Unmarshal(schemaBytes, &schema); err != nil {
		return "", err
	}
	if html, err := renderAISiteModuleFragmentHTML(schema, partial); err == nil {
		return postProcessAISiteModuleRenderedHTML(&schema, html), nil
	}
	if partial {
		html := renderAISiteModuleSelectedHTML(schema)
		return postProcessAISiteModuleRenderedHTML(&schema, html), nil
	}
	html := renderAISiteModuleUnifiedHTML(schema)
	return postProcessAISiteModuleRenderedHTML(&schema, html), nil
}

func (s *AISiteService) GenerateWebsiteByModuleQueue(
	ctx context.Context,
	prdContent string,
	baseInput string,
	req systemReq.AISiteGenerateRequest,
	callbacks aiSiteModuleQueueCallbacks,
) (systemReq.AISiteGenerateResponse, error) {
	modelName := s.resolveModel(req.Model)
	apiKey := strings.TrimSpace(global.GVA_CONFIG.provider_model_placeholder)
	if apiKey == "" {
		return systemReq.AISiteGenerateResponse{}, fmt.Errorf("provider_model_placeholder 未配置")
	}

	prd := strings.TrimSpace(prdContent)
	if input := strings.TrimSpace(baseInput); input != "" {
		prd = strings.TrimSpace(input + "\n\n" + prd)
	}
	info := parseAISiteModuleSiteInfo(prd)
	moduleRoot := resolveAISiteModulePromptRoot()
	modules, err := pickAISiteModuleStylesForPRD(moduleRoot, prd, time.Now().UnixNano())
	if err != nil {
		return systemReq.AISiteGenerateResponse{}, err
	}

	queue := make([]systemReq.AISiteWebsiteModuleQueueItem, 0, len(modules))
	sections := make([]aiSiteModuleSection, 0, len(modules))
	schema := buildAISiteModuleBaseSchema(info, sections)
	schema.Navigation = buildAISiteModuleNavigationFromPRD(prd)

	for i, source := range modules {
		select {
		case <-ctx.Done():
			return systemReq.AISiteGenerateResponse{}, ctx.Err()
		default:
		}

		index := fmt.Sprintf("%02d", i+1)
		started := time.Now()
		item := systemReq.AISiteWebsiteModuleQueueItem{
			Index:       index,
			Module:      source.Module,
			Status:      "running",
			Message:     fmt.Sprintf("%s-%s生成进行中", index, aiSiteModuleLabel(source.Module)),
			StyleSource: source,
			StartedAt:   started.Format(time.RFC3339Nano),
		}
		queue = append(queue, item)
		if callbacks.OnModuleStart != nil {
			callbacks.OnModuleStart(item)
		}

		sec, err := generateAISiteModuleWithLLM(ctx, prd, info, index, source, apiKey, modelName, func(attempt int) {
			item.Message = fmt.Sprintf("%s-%s生成重试中", index, aiSiteModuleLabel(source.Module))
			queue[len(queue)-1] = item
			if callbacks.OnModuleRetry != nil {
				callbacks.OnModuleRetry(item, attempt)
			}
		})
		finished := time.Now()
		item.FinishedAt = finished.Format(time.RFC3339Nano)
		duration := finished.Sub(started)
		item.DurationMS = duration.Milliseconds()
		item.DurationUS = duration.Microseconds()
		if err != nil {
			item.Status = "failed"
			item.Message = fmt.Sprintf("%s-%s生成失败：%v", index, aiSiteModuleLabel(source.Module), err)
			queue[len(queue)-1] = item
			if callbacks.OnModuleFinish != nil {
				callbacks.OnModuleFinish(item, &schema)
			}
			return systemReq.AISiteGenerateResponse{}, fmt.Errorf("%s", item.Message)
		}

		item.Status = "success"
		item.Message = fmt.Sprintf("%s-%s生成成功", index, aiSiteModuleLabel(source.Module))
		queue[len(queue)-1] = item
		sections = append(sections, sec)
		schema = buildAISiteModuleBaseSchema(info, sections)
		schema.Navigation = buildAISiteModuleNavigationFromPRD(prd)
		if callbacks.OnModuleFinish != nil {
			callbacks.OnModuleFinish(item, &schema)
		}
	}

	if callbacks.OnRenderStarted != nil {
		callbacks.OnRenderStarted(queue, &schema)
	}

	indexHTML, err := renderAISiteModuleFragmentHTML(schema, false)
	if err != nil {
		indexHTML = renderAISiteModuleUnifiedHTML(schema)
	}
	indexHTML = postProcessAISiteModuleRenderedHTML(&schema, indexHTML)
	schemaMap, schemaText, err := aiSiteModuleSchemaToMapText(schema)
	if err != nil {
		return systemReq.AISiteGenerateResponse{}, err
	}
	if err := validateGeneratedWebsite(indexHTML, schemaMap); err != nil {
		return systemReq.AISiteGenerateResponse{}, fmt.Errorf("模块队列官网校验失败: %w", err)
	}

	rawMap := map[string]any{
		"queue":         queue,
		"selectedCount": len(queue),
		"successCount":  len(queue),
		"moduleRoot":    moduleRoot,
	}
	return systemReq.AISiteGenerateResponse{
		Model:       modelName,
		Content:     strings.TrimSpace(schemaText) + "\n\n===INDEX_HTML===\n\n" + indexHTML,
		IndexHTML:   indexHTML,
		Schema:      schemaMap,
		SchemaText:  schemaText,
		RawResponse: rawMap,
		ModuleQueue: queue,
	}, nil
}

func resolveAISiteModulePromptRoot() string {
	if root := strings.TrimSpace(os.Getenv("AI_SITE_MODULE_PROMPT_ROOT")); root != "" {
		return root
	}
	root := aiSiteModulePromptRoot
	if _, err := os.Stat(root); err == nil {
		return root
	}
	dir, err := os.Getwd()
	if err != nil {
		return root
	}
	for {
		candidate := filepath.Join(dir, aiSiteModulePromptRoot)
		if _, err := os.Stat(candidate); err == nil {
			return candidate
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			break
		}
		dir = parent
	}
	return root
}

func buildAISiteModuleTemplateSummaryForPRD(root string) string {
	entries, err := os.ReadDir(root)
	if err != nil {
		return ""
	}
	var modules []string
	for _, entry := range entries {
		if entry.IsDir() && regexp.MustCompile(`^0[1-8]-`).MatchString(entry.Name()) {
			modules = append(modules, entry.Name())
		}
	}
	sort.Strings(modules)

	var builder strings.Builder
	for _, module := range modules {
		files, err := filepath.Glob(filepath.Join(root, module, "*.md"))
		if err != nil || len(files) == 0 {
			continue
		}
		sort.Strings(files)
		builder.WriteString("### ")
		builder.WriteString(module)
		builder.WriteString("\n")
		for _, file := range files {
			rawBytes, err := os.ReadFile(file)
			if err != nil {
				continue
			}
			raw := string(rawBytes)
			title := readAISiteModuleTitle(raw, file)
			tone := extractAISiteModulePromptSectionSummary(raw, "整体色调", 4)
			layout := extractAISiteModulePromptSectionSummary(raw, "排版布局", 5)
			scenario := extractAISiteModulePromptSectionSummary(raw, "模块归类", 4)
			builder.WriteString("- ")
			builder.WriteString(title)
			builder.WriteString("：")
			if scenario != "" {
				builder.WriteString("适用/用途：")
				builder.WriteString(scenario)
				builder.WriteString("；")
			}
			if tone != "" {
				builder.WriteString("色调：")
				builder.WriteString(tone)
				builder.WriteString("；")
			}
			if layout != "" {
				builder.WriteString("布局：")
				builder.WriteString(layout)
			}
			builder.WriteString("\n")
		}
	}
	return strings.TrimSpace(builder.String())
}

func extractAISiteModulePromptSectionSummary(raw, heading string, maxItems int) string {
	pattern := regexp.MustCompile(`(?ms)^##\s*` + regexp.QuoteMeta(heading) + `\s*\n(.*?)(?:\n##\s+|\z)`)
	match := pattern.FindStringSubmatch(raw)
	if len(match) != 2 {
		return ""
	}
	lines := strings.Split(match[1], "\n")
	items := make([]string, 0, maxItems)
	for _, line := range lines {
		line = strings.TrimSpace(line)
		line = strings.TrimPrefix(line, "-")
		line = strings.TrimSpace(line)
		if line == "" || strings.HasPrefix(line, "```") {
			continue
		}
		items = append(items, line)
		if len(items) >= maxItems {
			break
		}
	}
	return strings.Join(items, "；")
}

func ensureAISitePRDModuleTemplateSelections(prd string) string {
	if len(parseAISiteModuleTemplateSelections(prd)) == 8 {
		return prd
	}
	modules, err := pickAISiteModuleStyles(resolveAISiteModulePromptRoot(), time.Now().UnixNano())
	if err != nil || len(modules) == 0 {
		return prd
	}
	var builder strings.Builder
	builder.WriteString(strings.TrimSpace(prd))
	builder.WriteString("\n\n## 模块模板选择\n")
	builder.WriteString("以下模板由系统在 PRD 完成后补齐，用于后续按模板生成 HTML。HTML 生成阶段会读取对应模板文件的完整版说明。\n")
	for _, module := range modules {
		builder.WriteString("- ")
		builder.WriteString(module.Module)
		builder.WriteString("：")
		builder.WriteString(module.Title)
		builder.WriteString("，系统补齐模板选择，后续按该模板完整版生成。\n")
	}
	return strings.TrimSpace(builder.String())
}

func pickAISiteModuleStyles(root string, seed int64) ([]systemReq.AISiteWebsiteModuleStyleSource, error) {
	entries, err := os.ReadDir(root)
	if err != nil {
		return nil, err
	}
	r := rand.New(rand.NewSource(seed))
	modules := make([]systemReq.AISiteWebsiteModuleStyleSource, 0, len(entries))
	for _, entry := range entries {
		if !entry.IsDir() {
			continue
		}
		module := entry.Name()
		files, err := filepath.Glob(filepath.Join(root, module, "*.md"))
		if err != nil {
			return nil, err
		}
		sort.Strings(files)
		if len(files) == 0 {
			return nil, fmt.Errorf("%s 下没有模块说明文件", module)
		}
		file := files[r.Intn(len(files))]
		raw, err := os.ReadFile(file)
		if err != nil {
			return nil, err
		}
		sum := sha1.Sum(raw)
		modules = append(modules, systemReq.AISiteWebsiteModuleStyleSource{
			Module: module,
			File:   file,
			Title:  readAISiteModuleTitle(string(raw), file),
			SHA1:   hex.EncodeToString(sum[:]),
		})
	}
	sort.Slice(modules, func(i, j int) bool { return modules[i].Module < modules[j].Module })
	return modules, nil
}

func pickAISiteModuleStylesForPRD(root, prd string, seed int64) ([]systemReq.AISiteWebsiteModuleStyleSource, error) {
	if selected, err := pickAISiteModuleStylesFromPRD(root, prd); err == nil && len(selected) > 0 {
		return selected, nil
	}
	return pickAISiteModuleStyles(root, seed)
}

func pickAISiteModuleStylesFromPRD(root, prd string) ([]systemReq.AISiteWebsiteModuleStyleSource, error) {
	selections := parseAISiteModuleTemplateSelections(prd)
	if len(selections) == 0 {
		return nil, fmt.Errorf("PRD 未包含模块模板选择")
	}
	modules := make([]string, 0, len(selections))
	for module := range selections {
		modules = append(modules, module)
	}
	sort.Strings(modules)

	result := make([]systemReq.AISiteWebsiteModuleStyleSource, 0, len(modules))
	for _, module := range modules {
		source, err := resolveAISiteModuleStyleSourceByTitle(root, module, selections[module])
		if err != nil {
			return nil, err
		}
		result = append(result, source)
	}
	if len(result) != 8 {
		return nil, fmt.Errorf("PRD 模板选择数量不是 8 个: %d", len(result))
	}
	return result, nil
}

func parseAISiteModuleTemplateSelections(prd string) map[string]string {
	selections := map[string]string{}
	linePattern := regexp.MustCompile(`(?m)^\s*(?:[-*]\s*)?(0[1-8]-[^：:\n|]+)\s*[：:|]\s*([^|\n]+)`)
	for _, match := range linePattern.FindAllStringSubmatch(prd, -1) {
		if len(match) != 3 {
			continue
		}
		module := strings.TrimSpace(match[1])
		title := normalizeAISiteModuleTemplateTitle(match[2])
		if module != "" && title != "" {
			selections[module] = title
		}
	}
	return selections
}

func normalizeAISiteModuleTemplateTitle(value string) string {
	value = strings.TrimSpace(value)
	value = strings.Trim(value, "`* _　")
	value = strings.TrimSuffix(value, ".md")
	if idx := strings.Index(value, "，"); idx >= 0 {
		value = strings.TrimSpace(value[:idx])
	}
	if idx := strings.Index(value, ","); idx >= 0 {
		value = strings.TrimSpace(value[:idx])
	}
	if idx := strings.Index(value, "；"); idx >= 0 {
		value = strings.TrimSpace(value[:idx])
	}
	if idx := strings.Index(value, ";"); idx >= 0 {
		value = strings.TrimSpace(value[:idx])
	}
	return strings.TrimSpace(value)
}

func resolveAISiteModuleStyleSourceByTitle(root, module, title string) (systemReq.AISiteWebsiteModuleStyleSource, error) {
	files, err := filepath.Glob(filepath.Join(root, module, "*.md"))
	if err != nil {
		return systemReq.AISiteWebsiteModuleStyleSource{}, err
	}
	sort.Strings(files)
	if len(files) == 0 {
		return systemReq.AISiteWebsiteModuleStyleSource{}, fmt.Errorf("%s 下没有模块说明文件", module)
	}
	normalizedTitle := normalizeAISiteModuleTemplateTitle(title)
	for _, file := range files {
		raw, err := os.ReadFile(file)
		if err != nil {
			return systemReq.AISiteWebsiteModuleStyleSource{}, err
		}
		fileTitle := readAISiteModuleTitle(string(raw), file)
		if fileTitle == normalizedTitle || strings.TrimSuffix(filepath.Base(file), filepath.Ext(file)) == normalizedTitle {
			sum := sha1.Sum(raw)
			return systemReq.AISiteWebsiteModuleStyleSource{
				Module: module,
				File:   file,
				Title:  fileTitle,
				SHA1:   hex.EncodeToString(sum[:]),
			}, nil
		}
	}
	return systemReq.AISiteWebsiteModuleStyleSource{}, fmt.Errorf("%s 未找到 PRD 指定模板: %s", module, title)
}

func generateAISiteModuleWithLLM(ctx context.Context, prd string, info aiSiteModuleSiteInfo, index string, source systemReq.AISiteWebsiteModuleStyleSource, apiKey, modelName string, onRetry func(int)) (aiSiteModuleSection, error) {
	styleRaw, err := os.ReadFile(source.File)
	if err != nil {
		return aiSiteModuleSection{}, err
	}
	iconsMapRaw := readAISiteModuleIconsMapForPrompt()

	var lastErr error
	for attempt := 1; attempt <= 3; attempt++ {
		prompt := buildAISiteModuleLLMPrompt(prd, info, index, source, string(styleRaw), iconsMapRaw)
		if attempt > 1 {
			prompt += "\n\n上一次输出不是合法 JSON。请重新生成，必须只返回一个可被 json.Unmarshal 解析的 JSON 对象，不能有多余逗号、注释、代码块或截断内容。"
			if onRetry != nil {
				onRetry(attempt)
			}
		}
		content, err := callAISiteModuleprovider_model_placeholder(ctx, apiKey, modelName, prompt)
		if err != nil {
			lastErr = err
			continue
		}
		output, err := parseAISiteModuleLLMOutput(content)
		if err != nil {
			lastErr = fmt.Errorf("解析模块模型输出失败: %w; raw=%s", err, truncateAISiteModuleText(content, 500))
			continue
		}
		if output.SectionSchema.ID == "" {
			lastErr = fmt.Errorf("模型未返回 sectionSchema.id")
			continue
		}
		output.SectionSchema.StyleSource = source
		output.SectionSchema.ID = canonicalAISiteModuleSectionID(source.Module, output.SectionSchema.ID)
		output.SectionSchema.LayoutVariant = inferAISiteModuleLayoutVariant(source)
		output.SectionSchema.VisualVariant = inferAISiteModuleVisualVariant(source)
		htmlFragment := firstAISiteModuleNonEmpty(output.HTMLFragment, output.SectionSchema.HTMLFragment)
		cssFragment := firstAISiteModuleNonEmpty(output.CSSFragment, output.SectionSchema.CSSFragment)
		output.SectionSchema.HTMLFragment = cleanAISiteModuleHTMLFragment(source.Module, htmlFragment)
		output.SectionSchema.CSSFragment = cleanAISiteModuleCSSFragment(source.Module, cssFragment)
		if output.SectionSchema.HTMLFragment == "" {
			lastErr = fmt.Errorf("模型未返回有效 htmlFragment")
			continue
		}
		if output.SectionSchema.CSSFragment == "" {
			lastErr = fmt.Errorf("模型未返回有效 cssFragment")
			continue
		}
		prefix := "mod-" + aiSiteModuleNumber(source.Module) + "-"
		if !strings.Contains(output.SectionSchema.HTMLFragment, prefix) || !strings.Contains(output.SectionSchema.CSSFragment, prefix) {
			lastErr = fmt.Errorf("模型输出模块前缀不匹配，期望 %s", prefix)
			continue
		}
		normalizeAISiteModuleSectionLinks(&output.SectionSchema)
		return output.SectionSchema, nil
	}
	return aiSiteModuleSection{}, lastErr
}

func canonicalAISiteModuleSectionID(module, fallback string) string {
	switch {
	case strings.HasPrefix(module, "01-"):
		return "top-navigation"
	case strings.HasPrefix(module, "02-"):
		return "home"
	case strings.HasPrefix(module, "03-"):
		return "services"
	case strings.HasPrefix(module, "04-"):
		return "advantages"
	case strings.HasPrefix(module, "05-"):
		return "cases"
	case strings.HasPrefix(module, "06-"):
		return "about"
	case strings.HasPrefix(module, "07-"):
		return "contact"
	case strings.HasPrefix(module, "08-"):
		return "footer"
	default:
		return fallback
	}
}

func inferAISiteModuleLayoutVariant(source systemReq.AISiteWebsiteModuleStyleSource) string {
	text := strings.ToLower(source.Module + " " + source.Title + " " + filepath.Base(source.File))
	isNav := strings.HasPrefix(source.Module, "01-")
	isHero := strings.HasPrefix(source.Module, "02-")
	switch {
	case isNav && strings.Contains(text, "搜索") && strings.Contains(text, "导航"):
		return "search_nav"
	case isNav && strings.Contains(text, "胶囊"):
		return "pill_nav"
	case isNav && strings.Contains(text, "汉堡"):
		return "hamburger_nav"
	case isNav && strings.Contains(text, "紧凑") && strings.Contains(text, "导航"):
		return "compact_nav"
	case isNav && strings.Contains(text, "电话") && strings.Contains(text, "导航"):
		return "contact_nav"
	case isHero && (strings.Contains(text, "极简") || strings.Contains(text, "网格背景")):
		return "minimal_grid_hero"
	case isHero && (strings.Contains(text, "功能图标行") || strings.Contains(text, "信任图标")):
		return "icon_row_hero"
	case isHero && (strings.Contains(text, "四卡片") || strings.Contains(text, "光点") || strings.Contains(text, "数据栏")):
		return "glow_metrics_hero"
	case isHero && (strings.Contains(text, "几何") || strings.Contains(text, "光晕")):
		return "geometric_glow_hero"
	case isHero && (strings.Contains(text, "能力卡片") || strings.Contains(text, "浅紫分栏")):
		return "split_capability_hero"
	case strings.Contains(text, "深色") || strings.Contains(text, "暗色") || strings.Contains(text, "暗紫"):
		if strings.Contains(text, "导航") {
			return "dark_nav"
		}
		if strings.Contains(text, "页脚") {
			return "dark_columns_footer"
		}
		return "dark_radar"
	case strings.Contains(text, "雷达") || strings.Contains(text, "搜索"):
		return "radar_search"
	case strings.Contains(text, "右侧") || strings.Contains(text, "左右") || strings.Contains(text, "分栏"):
		if strings.Contains(text, "表单") || strings.Contains(text, "联系") {
			return "split_contact"
		}
		return "split_feature"
	case strings.Contains(text, "底部") && (strings.Contains(text, "指标") || strings.Contains(text, "统计") || strings.Contains(text, "横条")):
		return "bottom_metrics"
	case strings.Contains(text, "三层") || strings.Contains(text, "双层"):
		return "layered_stack"
	case strings.Contains(text, "六宫格") || strings.Contains(text, "矩阵") || strings.Contains(text, "四列") || strings.Contains(text, "六格"):
		return "grid_matrix"
	case strings.Contains(text, "步骤") || strings.Contains(text, "新旧"):
		return "timeline_steps"
	case strings.Contains(text, "引用") || strings.Contains(text, "评价") || strings.Contains(text, "客户案例"):
		return "quote_cards"
	case strings.Contains(text, "隐私") || strings.Contains(text, "宽幅") || strings.Contains(text, "双列"):
		return "wide_form"
	case strings.Contains(text, "居中"):
		return "centered"
	case strings.Contains(text, "多列") || strings.Contains(text, "三列") || strings.Contains(text, "四列"):
		return "multi_column_footer"
	default:
		return "default"
	}
}

func inferAISiteModuleVisualVariant(source systemReq.AISiteWebsiteModuleStyleSource) string {
	text := strings.ToLower(source.Title + " " + filepath.Base(source.File))
	switch {
	case strings.Contains(text, "深色") || strings.Contains(text, "暗色") || strings.Contains(text, "暗紫"):
		return "dark"
	case strings.Contains(text, "紫") || strings.Contains(text, "紫蓝"):
		return "purple"
	case strings.Contains(text, "浅绿") || strings.Contains(text, "青绿") || strings.Contains(text, "绿"):
		return "green"
	case strings.Contains(text, "浅蓝") || strings.Contains(text, "蓝白"):
		return "blue"
	case strings.Contains(text, "暖橙") || strings.Contains(text, "金色") || strings.Contains(text, "米白"):
		return "warm"
	default:
		return "clean"
	}
}

func parseAISiteModuleLLMOutput(content string) (aiSiteModuleLLMOutput, error) {
	var raw map[string]interface{}
	if err := json.Unmarshal([]byte(extractAISiteModuleJSONObject(content)), &raw); err != nil {
		return aiSiteModuleLLMOutput{}, err
	}
	secMap, ok := raw["sectionSchema"].(map[string]interface{})
	if !ok {
		return aiSiteModuleLLMOutput{}, fmt.Errorf("sectionSchema 不是对象")
	}
	return aiSiteModuleLLMOutput{
		SectionSchema: parseAISiteModuleSectionSchema(secMap),
		HTMLFragment:  stringFromAny(raw["htmlFragment"]),
		CSSFragment:   stringFromAny(raw["cssFragment"]),
	}, nil
}

func parseAISiteModuleSectionSchema(raw map[string]interface{}) aiSiteModuleSection {
	sec := aiSiteModuleSection{
		ID:           stringFromAny(raw["id"]),
		Type:         stringFromAny(raw["type"]),
		Name:         stringFromAny(raw["name"]),
		Title:        stringFromAny(raw["title"]),
		HTMLFragment: stringFromAny(raw["htmlFragment"]),
		CSSFragment:  stringFromAny(raw["cssFragment"]),
		Content:      mapFromAny(raw["content"]),
		Style:        mapFromAny(raw["style"]),
		Elements:     []aiSiteModuleElement{},
	}
	if items, ok := raw["elements"].([]interface{}); ok {
		for i, item := range items {
			itemMap, ok := item.(map[string]interface{})
			if !ok {
				continue
			}
			el := aiSiteModuleElement{
				ElementID: stringFromAny(itemMap["elementId"]),
				Kind:      stringFromAny(itemMap["kind"]),
				Content:   mapFromAny(itemMap["content"]),
				Link:      mapFromAny(itemMap["link"]),
				Style:     mapFromAny(itemMap["style"]),
			}
			if el.ElementID == "" {
				el.ElementID = fmt.Sprintf("%s-el-%d", sec.ID, i+1)
			}
			if el.Kind == "" {
				el.Kind = "text"
			}
			sec.Elements = append(sec.Elements, el)
		}
	}
	return sec
}

func mapFromAny(value interface{}) map[string]interface{} {
	switch v := value.(type) {
	case map[string]interface{}:
		return v
	case string:
		if strings.TrimSpace(v) == "" {
			return map[string]interface{}{}
		}
		return map[string]interface{}{"text": v}
	case []interface{}:
		return map[string]interface{}{"items": v}
	case nil:
		return map[string]interface{}{}
	default:
		return map[string]interface{}{"value": v}
	}
}

func stringFromAny(value interface{}) string {
	switch v := value.(type) {
	case nil:
		return ""
	case string:
		return strings.TrimSpace(v)
	case map[string]interface{}:
		for _, key := range []string{"text", "title", "label", "name", "highlight", "desc", "description", "subtitle"} {
			if text := stringFromAny(v[key]); text != "" {
				return text
			}
		}
		return ""
	case []interface{}:
		parts := make([]string, 0, len(v))
		for _, item := range v {
			if text := stringFromAny(item); text != "" {
				parts = append(parts, text)
			}
		}
		return strings.Join(parts, " ")
	default:
		return strings.TrimSpace(fmt.Sprint(v))
	}
}

func readAISiteModuleIconsMapForPrompt() string {
	raw, err := os.ReadFile(aiSiteModuleIconsMapFile)
	if err != nil {
		return ""
	}
	return strings.TrimSpace(string(raw))
}

func buildAISiteModuleLLMPrompt(prd string, info aiSiteModuleSiteInfo, index string, source systemReq.AISiteWebsiteModuleStyleSource, styleRaw string, iconsMapRaw string) string {
	iconsBlock := "iconsMap.json 未读取到；如需图标，只能使用 inline SVG、CSS 图形或文字编号。"
	if strings.TrimSpace(iconsMapRaw) != "" {
		iconsBlock = "iconsMapBaseURL: " + aiSiteModuleIconsMapBaseURL + "\niconsMap.json 图标 JSON 数据：\n" + truncateAISiteModuleText(iconsMapRaw, 10000)
	}
	moduleNo := aiSiteModuleNumber(source.Module)
	colorPolicy := extractAISiteModulePRDColorPolicy(prd)
	if colorPolicy == "" {
		colorPolicy = "PRD 未明确主题色/主色/色值，本模块可沿用当前模板默认色调。"
	}
	return fmt.Sprintf(`你是官网模块生成模型。请根据 PRD 和当前模块样式说明，只生成官网模块 %s（真实模块编号 %s）。

硬性要求：
- 必须只输出一个 JSON 对象，不能输出 markdown、解释或代码块。
- JSON 格式固定为 {"sectionSchema": {...}, "htmlFragment": "...", "cssFragment": "..."}。
- 返回前必须自检 JSON 合法性，确保无多余逗号、无注释、无截断、字符串内换行已正确转义。
- sectionSchema 必须包含 id、type、name、title、content、style、elements。
- sectionSchema 必须包含 layoutVariant 和 visualVariant。layoutVariant 根据当前样式说明总结为 snake_case，例如 dark_radar、center_stats、right_cards、split_feature、grid_matrix、timeline_steps、quote_cards、wide_form、multi_column_footer。
- elements 内每个元素必须包含 elementId、kind、content、link、style。
- link 必须是对象：{"href":"#真实sectionId","target":"_self","unbind":false}；不能输出 javascript:void(0)、#! 或空 href。
- 颜色优先级：如果 PRD 中明确写了主题色、主色调、辅助色、强调色、转化色或具体色值，必须以 PRD 色彩方案为最高优先级，8 个模块都要统一继承并改写当前模板默认色；当前模块样式说明里的颜色只能作为布局参考和缺省备选。
- 如果 PRD 没有明确主题色/主色/色值，才允许沿用当前模块样式说明中的默认整体色调。
- cssFragment、sectionSchema.style、content 中涉及背景、标题、按钮、强调文字、图标容器、边框、阴影的颜色必须与 PRD 色彩方案一致；不能因为模板写了浅蓝/浅绿/紫色/橙色就忽略 PRD 指定主题色。
- htmlFragment 必须是当前模块完整 HTML 片段，必须严格按照“当前模块样式说明”的布局结构生成，不能套用通用模板。
- cssFragment 必须只包含当前模块需要的 CSS 规则，不要包含 <style> 标签。
- cssFragment 必须包含 htmlFragment 中主要 class 的样式，不能只写局部样式；当前模块在裸页面中必须能完整排版。
- htmlFragment 不能包含 <!DOCTYPE>、<html>、<head>、<body>、<script>。
- 当前模块真实编号是 %s，所有 id/class 前缀必须使用 mod-%s-；不能使用队列序号 %s 作为模块编号。
- 禁止输出其他模块前缀。例如当前模块是 04 时，不能输出 mod-01/mod-02/mod-03/mod-05 等。
- 当前模块是整站页面中的一个 section，不是独立落地页：可以使用 100%% 宽度背景色/背景图，但真实内容必须包在内层容器中。
- 内层内容容器必须设置 max-width:1200px 到 1280px、margin:0 auto、左右 padding 24px；移动端左右 padding 16px。
- 03 到 08 模块禁止使用 width:100vw、min-height:100vh、max-width 超过 1280px 或贴边的大面积内容；卡片/网格/标题都必须在内容容器内。
- 03 到 08 模块桌面垂直 padding 控制在 64px 到 96px；模块标题 font-size 控制在 32px 到 48px，卡片标题 18px 到 24px，正文 15px 到 18px。
- 中文标题和正文必须横向正常排版，禁止 writing-mode、竖排、单字成列、white-space:nowrap；卡片标题至少要有 160px 文本宽度。
- 四列卡片内如果包含图标、标题、正文和箭头，卡片内部优先上下排版；不要在 260px 左右的窄卡片里横向塞入大图标 + 大间距 + 长标题。
- 卡片禁止固定 height，使用 min-height 或 auto，让正文自然撑开；不能使用 line-clamp 截断关键中文内容。
- 只能生成当前模块：01 才能输出 header/nav；02 只能输出首屏 section/main，不允许输出 header/nav/footer；08 才能输出 footer。
- 不允许输出 inline onclick/onload/onerror 等内联 JS 事件；按钮跳转使用 <a href="#...">。
- cssFragment 不能使用全局 body/html/* 重置；类名必须带模块前缀，例如 mod-01- 或 mod-02-，避免污染其他模块。
- htmlFragment 内所有 HTML 属性必须使用单引号，例如 <section id='mod-02-hero'>，不要使用双引号，减少 JSON 转义错误。
- htmlFragment 和 cssFragment 必须是 JSON 字符串；如需换行必须写成 \n，不能在字符串中直接换行。
- 必须返回一个完整 JSON 对象，不能返回多个对象，不能在 sectionSchema 结束后另起一个顶层对象。
- 严禁使用 emoji、系统彩色图标或装饰符号作为图标，例如 📅、📜、⚡、📍、🐬、🌐、📞、✅、⭐、🔥 等都不允许出现在 htmlFragment。
- 图标只允许三种来源：1) inline SVG 线性图标；2) CSS 绘制的简单几何图形/数字编号；3) 从 iconsMap.json 中选择语义匹配的文件名，并拼接 iconsMapBaseURL 作为 <img src>。
- 如果使用 iconsMap 图标，必须使用完整 URL，且这些图标是白色图标，图标容器背景必须是深色、品牌色或渐变色，不能放在白底/浅底上。
- 如果找不到合适图标，就不要展示图标，改用数字编号或纯文字排版。
- 最终页面直接拼接 htmlFragment/cssFragment，所以当前样式说明中的结构差异必须体现在 HTML 结构中。
- content 中建议包含 subtitle/desc/eyebrow/note/cta 等文本字段；elements 中每张卡片、按钮、表单字段都要单独列出。
- 如果当前模块是 06-关于我们，且样式说明包含左右分栏或右侧视觉区，右侧不允许设计成自绘空卡片、抽象占位框、几何装饰块、假设备轮廓或无业务含义图形；请改用文字指标、能力清单、真实图标语义、资质/服务数据或可读的信息排版。
- 当前模块是 %s，模块名称是 %s。顶部导航必须生成为 header/nav；页脚必须生成为 footer。
- 使用中文文案，匹配 PRD 场景。
- 不要编造联系方式，使用：电话 %s，邮箱 %s，地址 %s。

PRD：
%s

全站色彩约束：
%s

当前模块样式说明：
%s

可用图标 JSON 数据：
%s
`, source.Module, moduleNo, moduleNo, moduleNo, index, source.Module, aiSiteModuleLabel(source.Module), info.Contact.Phone, info.Contact.Email, info.Contact.Address, truncateAISiteModuleText(prd, 9000), colorPolicy, styleRaw, iconsBlock)
}

func extractAISiteModulePRDColorPolicy(prd string) string {
	lines := strings.Split(prd, "\n")
	keywords := []string{"主题色", "主色调", "主色", "辅助色", "强调色", "转化色", "色彩方案", "色彩体系", "品牌色"}
	colorPattern := regexp.MustCompile(`(?i)#[0-9a-f]{3,8}|rgb[a]?\([^)]+\)|hsl[a]?\([^)]+\)`)
	var matched []string
	for _, line := range lines {
		trimmed := strings.TrimSpace(line)
		if trimmed == "" {
			continue
		}
		hasKeyword := false
		for _, keyword := range keywords {
			if strings.Contains(trimmed, keyword) {
				hasKeyword = true
				break
			}
		}
		if !hasKeyword && !colorPattern.MatchString(trimmed) {
			continue
		}
		if hasKeyword || colorPattern.MatchString(trimmed) {
			matched = append(matched, trimmed)
		}
		if len(matched) >= 12 {
			break
		}
	}
	if len(matched) == 0 {
		return ""
	}
	return "PRD 已明确色彩方案，所有模块必须统一继承以下色彩要求，并覆盖模板默认色：\n- " + strings.Join(matched, "\n- ")
}

func aiSiteModuleNumber(module string) string {
	parts := strings.SplitN(module, "-", 2)
	if len(parts) > 0 && strings.TrimSpace(parts[0]) != "" {
		return strings.TrimSpace(parts[0])
	}
	return module
}

func callAISiteModuleprovider_model_placeholder(ctx context.Context, apiKey, modelName, prompt string) (string, error) {
	body := map[string]interface{}{
		"model": modelName,
		"messages": []map[string]string{
			{"role": "system", "content": "你是严格的 JSON 生成器。只输出合法 JSON。"},
			{"role": "user", "content": prompt},
		},
		"temperature": 0.2,
		"max_tokens":  8192,
	}
	raw, err := json.Marshal(body)
	if err != nil {
		return "", err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, "https://your-llm-endpoint.example.com/v1", bytes.NewReader(raw))
	if err != nil {
		return "", err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+apiKey)

	client := &http.Client{Timeout: 3 * time.Minute}
	resp, err := client.Do(req)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()
	respRaw, err := io.ReadAll(resp.Body)
	if err != nil {
		return "", err
	}
	var decoded aiSiteChatCompletionResponse
	_ = json.Unmarshal(respRaw, &decoded)
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		if decoded.Error != nil && decoded.Error.Message != "" {
			return "", fmt.Errorf("LLM HTTP %d: %s", resp.StatusCode, decoded.Error.Message)
		}
		return "", fmt.Errorf("LLM HTTP %d: %s", resp.StatusCode, truncateAISiteModuleText(string(respRaw), 500))
	}
	if decoded.Error != nil && decoded.Error.Message != "" {
		return "", fmt.Errorf("LLM error: %s", decoded.Error.Message)
	}
	if len(decoded.Choices) == 0 {
		return "", fmt.Errorf("LLM 返回空 choices")
	}
	content := strings.TrimSpace(decoded.Choices[0].Message.Content)
	if content == "" {
		return "", fmt.Errorf("LLM 返回空内容")
	}
	return content, nil
}

func buildAISiteModuleBaseSchema(info aiSiteModuleSiteInfo, sections []aiSiteModuleSection) aiSiteModuleSiteSchema {
	return aiSiteModuleSiteSchema{
		Version:  "2.0.0",
		SiteInfo: info,
		ThemeConfig: map[string]interface{}{
			"colors": map[string]string{
				"primary": "#165DFF",
				"accent":  "#FF7D00",
				"text":    "#111827",
				"bg":      "#FFFFFF",
			},
			"typography": map[string]interface{}{
				"fontFamily": "PingFang SC, Microsoft YaHei, Arial, sans-serif",
				"h1": map[string]interface{}{
					"fontSize":   48,
					"fontWeight": 800,
					"lineHeight": 1.15,
				},
			},
			"spacing": map[string]interface{}{"unit": 8, "sectionY": 80},
			"layout":  map[string]interface{}{"contentMaxWidth": 1200},
		},
		Assets: map[string]interface{}{
			"icons": map[string]interface{}{},
			"images": map[string]string{
				"hero-machine":  "https://images.unsplash.com/photo-1563013544-824ae1b704d3?auto=format&fit=crop&w=1600&q=80",
				"factory-floor": "https://images.unsplash.com/photo-1581091226825-a6a2a5aee158?auto=format&fit=crop&w=1200&q=80",
				"service-site":  "https://images.unsplash.com/photo-1581092160607-ee22621dd758?auto=format&fit=crop&w=1200&q=80",
			},
		},
		Navigation: aiSiteModuleNavigation{Items: []aiSiteModuleNavItem{
			{Text: "首页", Link: "#home"},
			{Text: "产品服务", Link: "#services"},
			{Text: "核心优势", Link: "#advantages"},
			{Text: "案例展示", Link: "#cases"},
			{Text: "关于我们", Link: "#about"},
			{Text: "联系我们", Link: "#contact"},
		}},
		Sections: sections,
	}
}

func buildAISiteModuleNavigationFromPRD(prd string) aiSiteModuleNavigation {
	labels := extractAISiteModuleNavigationLabelsFromPRD(prd)
	if len(labels) < 6 {
		labels = []string{"首页", "产品服务", "核心优势", "案例展示", "关于我们", "联系我们"}
	}
	links := []string{"#home", "#services", "#advantages", "#cases", "#about", "#contact"}
	items := make([]aiSiteModuleNavItem, 0, 6)
	for i := 0; i < len(links) && i < len(labels); i++ {
		label := strings.TrimSpace(labels[i])
		if label == "" {
			continue
		}
		items = append(items, aiSiteModuleNavItem{Text: label, Link: links[i]})
	}
	return aiSiteModuleNavigation{Items: items}
}

func extractAISiteModuleNavigationLabelsFromPRD(prd string) []string {
	pattern := regexp.MustCompile(`(?m)(?:导航菜单|导航栏|建议导航栏|导航项)[^\n：:]*[：:（(]([^\n）)]+)[）)]?`)
	for _, match := range pattern.FindAllStringSubmatch(prd, -1) {
		if len(match) != 2 {
			continue
		}
		labels := splitAISiteModuleNavigationLabels(match[1])
		if len(labels) >= 6 && containsString(labels, "首页") && containsString(labels, "联系我们") {
			return labels[:6]
		}
	}
	return nil
}

func splitAISiteModuleNavigationLabels(value string) []string {
	value = strings.TrimSpace(value)
	value = strings.ReplaceAll(value, "，", "、")
	value = strings.ReplaceAll(value, ",", "、")
	value = strings.ReplaceAll(value, "、", "|")
	value = strings.ReplaceAll(value, "/", "|")
	value = strings.ReplaceAll(value, "｜", "|")
	parts := strings.Split(value, "|")
	labels := make([]string, 0, len(parts))
	for _, part := range parts {
		part = strings.TrimSpace(part)
		part = strings.Trim(part, "（）() ：:;；,.，。 ")
		part = regexp.MustCompile(`^\d+个?`).ReplaceAllString(part, "")
		part = strings.TrimSpace(part)
		if part != "" {
			labels = append(labels, part)
		}
	}
	return labels
}

func parseAISiteModuleSiteInfo(prd string) aiSiteModuleSiteInfo {
	info := aiSiteModuleSiteInfo{
		SiteName:     "合豚网络科技智能售货机官网",
		SiteDesc:     "20年深耕智能售货领域，软硬件一体化全场景智能售货解决方案服务商",
		SiteKeywords: []string{"智能售货机解决方案", "软硬件一体化售货机服务商", "合肥智能售货机定制", "全场景智能零售升级"},
		Contact: aiSiteModuleContact{
			Phone:   "110-101-110",
			Email:   "2384636535@qq.com",
			Address: "安徽省合肥市包河区中国世界A1栋",
		},
	}
	if v := matchAISiteModuleLineValue(prd, `应用名称：([^\n]+)`); v != "" {
		info.SiteName = v
	}
	if v := matchAISiteModuleLineValue(prd, `核心定位：([^\n]+)`); v != "" {
		info.SiteDesc = v
	}
	if v := matchAISiteModuleLineValue(prd, `联系电话：([^、，\n]+)`); v != "" {
		info.Contact.Phone = v
	}
	if v := matchAISiteModuleLineValue(prd, `邮箱：([A-Za-z0-9._%+\-]+@[A-Za-z0-9.\-]+\.[A-Za-z]{2,})`); v != "" {
		info.Contact.Email = v
	}
	if v := matchAISiteModuleLineValue(prd, `公司地址：([^、，\n]+)`); v != "" {
		info.Contact.Address = v
	}
	return info
}

func renderAISiteModuleFragmentHTML(schema aiSiteModuleSiteSchema, partial bool) (string, error) {
	if len(schema.Sections) == 0 {
		return "", fmt.Errorf("schema sections empty")
	}
	hasFragment := false
	var css strings.Builder
	var body strings.Builder
	for _, sec := range schema.Sections {
		htmlPart := cleanAISiteModuleHTMLFragment(sec.StyleSource.Module, sec.HTMLFragment)
		cssPart := cleanAISiteModuleCSSFragment(sec.StyleSource.Module, sec.CSSFragment)
		if htmlPart == "" {
			return "", fmt.Errorf("module %s missing htmlFragment", sec.StyleSource.Module)
		}
		hasFragment = true
		if cssPart != "" {
			css.WriteString("\n/* " + sec.StyleSource.Module + " - " + sec.StyleSource.Title + " */\n")
			css.WriteString(cssPart)
			css.WriteString("\n")
		}
		moduleNo := strings.TrimSuffix(sec.StyleSource.Module, "-")
		body.WriteString("\n<!-- " + sec.StyleSource.File + " -->\n")
		body.WriteString("<div class=\"module-fragment module-fragment-" + stdhtml.EscapeString(moduleNo) + "\">\n")
		body.WriteString(htmlPart)
		body.WriteString("\n</div>\n")
	}
	if !hasFragment {
		return "", fmt.Errorf("no htmlFragment found")
	}

	var b strings.Builder
	b.WriteString("<!DOCTYPE html>\n<html lang=\"zh-CN\">\n<head>\n")
	b.WriteString("  <meta charset=\"UTF-8\">\n")
	b.WriteString("  <meta name=\"viewport\" content=\"width=device-width, initial-scale=1.0\">\n")
	b.WriteString("  <title>" + stdhtml.EscapeString(schema.SiteInfo.SiteName) + "</title>\n")
	b.WriteString("  <meta name=\"description\" content=\"" + stdhtml.EscapeString(schema.SiteInfo.SiteDesc) + "\">\n")
	b.WriteString(`  <style>
:root{--primary:#165DFF;--accent:#FF7D00;--ink:#111827;--muted:#667085;--line:#E5E7EB;--soft:#F5F7FA}
html{scroll-behavior:smooth}body{margin:0;font-family:PingFang SC,Microsoft YaHei,Arial,sans-serif;color:var(--ink);background:#fff;overflow-x:hidden}a{text-decoration:none;color:inherit}button,input,select,textarea{font:inherit}
.module-fragment{width:100%;overflow:hidden}.module-fragment *{box-sizing:border-box}.module-fragment>section,.module-fragment>main,.module-fragment>header,.module-fragment>footer{width:100%;overflow:hidden}
[class^="mod-"][class*="container"],[class*=" mod-"][class*="container"],[class^="mod-"][class*="inner"],[class*=" mod-"][class*="inner"],[class^="mod-"][class*="wrap"],[class*=" mod-"][class*="wrap"]{max-width:1280px;margin-left:auto;margin-right:auto}
@media (max-width:768px){[class^="mod-"][class*="container"],[class*=" mod-"][class*="container"],[class^="mod-"][class*="inner"],[class*=" mod-"][class*="inner"],[class^="mod-"][class*="wrap"],[class*=" mod-"][class*="wrap"]{max-width:100%;padding-left:16px;padding-right:16px}}
`)
	b.WriteString(css.String())
	b.WriteString(aiSiteModuleFragmentSafetyCSS())
	b.WriteString("  </style>\n</head>\n<body>\n")
	b.WriteString(body.String())
	b.WriteString(aiSiteModuleUnifiedJS())
	b.WriteString("</body>\n</html>\n")
	return b.String(), nil
}

func cleanAISiteModuleHTMLFragment(module string, value string) string {
	value = strings.TrimSpace(value)
	if value == "" {
		return ""
	}
	for _, pattern := range []string{`(?is)<!doctype[^>]*>`, `(?is)</?html[^>]*>`, `(?is)<head[^>]*>.*?</head>`, `(?is)</?body[^>]*>`, `(?is)<script[^>]*>.*?</script>`} {
		value = regexp.MustCompile(pattern).ReplaceAllString(value, "")
	}
	if !strings.HasPrefix(module, "01-") {
		value = regexp.MustCompile(`(?is)<header[^>]*>.*?</header>`).ReplaceAllString(value, "")
	}
	if !strings.HasPrefix(module, "08-") {
		value = regexp.MustCompile(`(?is)<footer[^>]*>.*?</footer>`).ReplaceAllString(value, "")
	}
	value = regexp.MustCompile(`(?is)\s+on[a-z]+\s*=\s*"[^"]*"`).ReplaceAllString(value, "")
	value = regexp.MustCompile(`(?is)\s+on[a-z]+\s*=\s*'[^']*'`).ReplaceAllString(value, "")
	value = stripAISiteModuleDisallowedEmojiIcons(value)
	return strings.TrimSpace(value)
}

func stripAISiteModuleDisallowedEmojiIcons(value string) string {
	replacer := strings.NewReplacer(
		"📅", "", "📆", "", "🗓️", "", "🗓", "",
		"📜", "", "⚡", "", "⚡️", "", "📍", "", "📌", "",
		"🐬", "", "🌐", "", "📞", "", "☎️", "", "☎", "",
		"✅", "", "✔️", "", "⭐", "", "🔥", "", "💡", "",
		"🚀", "", "🏆", "", "🎯", "", "📈", "", "📊", "",
		"🔍", "", "🛡️", "", "🛡", "", "🕒", "", "⏱️", "", "⏱", "",
	)
	return replacer.Replace(value)
}

func cleanAISiteModuleCSSFragment(module string, value string) string {
	value = strings.TrimSpace(value)
	if value == "" {
		return ""
	}
	value = regexp.MustCompile(`(?is)</?style[^>]*>`).ReplaceAllString(value, "")
	value = regexp.MustCompile(`(?is)<script[^>]*>.*?</script>`).ReplaceAllString(value, "")
	value = regexp.MustCompile(`(?i)width\s*:\s*100vw`).ReplaceAllString(value, "width:100%")
	value = regexp.MustCompile(`(?i)writing-mode\s*:[^;}]+;?`).ReplaceAllString(value, "")
	value = regexp.MustCompile(`(?i)white-space\s*:\s*nowrap;?`).ReplaceAllString(value, "white-space:normal;")
	value = regexp.MustCompile(`(?i)-webkit-line-clamp\s*:\s*[0-9]+;?`).ReplaceAllString(value, "")
	value = regexp.MustCompile(`(?i)-webkit-box-orient\s*:\s*vertical;?`).ReplaceAllString(value, "")
	value = regexp.MustCompile(`(?i)max-width\s*:\s*([0-9]+)px`).ReplaceAllStringFunc(value, func(match string) string {
		parts := regexp.MustCompile(`[0-9]+`).FindString(match)
		if parts == "" {
			return match
		}
		var width int
		if _, err := fmt.Sscanf(parts, "%d", &width); err != nil {
			return match
		}
		if width > 1280 {
			return regexp.MustCompile(`[0-9]+px`).ReplaceAllString(match, "1280px")
		}
		return match
	})
	if !strings.HasPrefix(module, "02-") {
		value = regexp.MustCompile(`(?i)min-height\s*:\s*100vh`).ReplaceAllString(value, "min-height:auto")
		value = regexp.MustCompile(`(?i)font-size\s*:\s*([0-9]+)px`).ReplaceAllStringFunc(value, func(match string) string {
			parts := regexp.MustCompile(`[0-9]+`).FindString(match)
			if parts == "" {
				return match
			}
			var size int
			if _, err := fmt.Sscanf(parts, "%d", &size); err != nil {
				return match
			}
			if size > 48 {
				return regexp.MustCompile(`[0-9]+px`).ReplaceAllString(match, "48px")
			}
			return match
		})
		value = clampAISiteModuleLargePadding(value)
	}
	return strings.TrimSpace(value)
}

func clampAISiteModuleLargePadding(value string) string {
	return regexp.MustCompile(`(?i)padding\s*:\s*([0-9]+)px([^;}]*)`).ReplaceAllStringFunc(value, func(match string) string {
		parts := regexp.MustCompile(`[0-9]+`).FindString(match)
		if parts == "" {
			return match
		}
		var top int
		if _, err := fmt.Sscanf(parts, "%d", &top); err != nil {
			return match
		}
		if top <= 96 {
			return match
		}
		return regexp.MustCompile(`(?i)padding\s*:\s*[0-9]+px`).ReplaceAllString(match, "padding:96px")
	})
}

func aiSiteModuleFragmentSafetyCSS() string {
	return `
.module-fragment>section,.module-fragment>main,.module-fragment>header,.module-fragment>footer,.module-fragment>[class*="container"],.module-fragment>[class*="wrap"],.module-fragment>[class*="inner"]{width:100%!important;max-width:none!important;margin-left:0!important;margin-right:0!important}
.module-fragment>*>[class*="container"],.module-fragment>*>[class*="wrap"],.module-fragment>*>[class*="inner"]{max-width:1280px!important;margin-left:auto!important;margin-right:auto!important}
.module-fragment-01-顶部导航>header,.module-fragment-08-页脚>footer{width:100%!important;max-width:none!important;margin-left:0!important;margin-right:0!important}
.module-fragment [class*="card"]:not([class*="icon"]):not([class*="arrow"]):not([class*="img"]){height:auto!important;overflow:visible!important;flex-wrap:wrap!important;gap:20px!important}
.module-fragment [class*="card-grid"],.module-fragment [class*="cards-grid"],.module-fragment [class*="features-grid"],.module-fragment [class*="solution-grid"],.module-fragment [class*="solutions-grid"]{grid-template-columns:repeat(auto-fit,minmax(260px,1fr))!important}
.module-fragment [class*="card-content"],.module-fragment [class*="card-text"],.module-fragment [class*="feature-content"],.module-fragment [class*="feature-text"]{min-width:160px!important;max-width:100%!important;flex:1 1 160px!important}
.module-fragment [class*="title"],.module-fragment [class*="desc"],.module-fragment [class*="subtitle"],.module-fragment [class*="text"],.module-fragment p,.module-fragment h1,.module-fragment h2,.module-fragment h3,.module-fragment h4,.module-fragment h5,.module-fragment span,.module-fragment a{writing-mode:horizontal-tb!important;text-orientation:mixed!important;word-break:normal!important;overflow-wrap:break-word!important;white-space:normal!important}
.module-fragment [class*="card-title"],.module-fragment [class*="feature-title"],.module-fragment [class*="solution-title"]{font-size:clamp(18px,1.6vw,24px)!important;line-height:1.35!important}
.module-fragment [class*="card-desc"],.module-fragment [class*="feature-desc"],.module-fragment [class*="solution-desc"]{display:block!important;line-height:1.65!important;overflow:visible!important}
@media (max-width:1200px){.module-fragment [class*="card-grid"],.module-fragment [class*="cards-grid"],.module-fragment [class*="features-grid"],.module-fragment [class*="solution-grid"],.module-fragment [class*="solutions-grid"]{grid-template-columns:repeat(2,minmax(260px,1fr))!important}}
@media (max-width:768px){.module-fragment [class*="card-grid"],.module-fragment [class*="cards-grid"],.module-fragment [class*="features-grid"],.module-fragment [class*="solution-grid"],.module-fragment [class*="solutions-grid"]{grid-template-columns:1fr!important}.module-fragment [class*="card-content"],.module-fragment [class*="card-text"],.module-fragment [class*="feature-content"],.module-fragment [class*="feature-text"]{min-width:0!important}}
`
}

func normalizeAISiteModuleFragmentMissingAnchors(indexHTML string) string {
	idSet := collectAISiteModuleHTMLIDs(indexHTML)
	normalize := func(rawHref string) string {
		href := normalizeSinglePageLink(rawHref)
		if !strings.HasPrefix(href, "#") {
			return href
		}
		target := strings.TrimPrefix(href, "#")
		if target == "" || hasEquivalentAnchorTarget(idSet, target) {
			return href
		}
		if fallback := resolveAISiteModuleAnchorFallback(target, idSet); fallback != "" {
			return "#" + fallback
		}
		return "#contact"
	}
	indexHTML = singlePageHrefDoubleQuotePattern.ReplaceAllStringFunc(indexHTML, func(match string) string {
		submatches := singlePageHrefDoubleQuotePattern.FindStringSubmatch(match)
		if len(submatches) != 2 {
			return match
		}
		return `href="` + normalize(submatches[1]) + `"`
	})
	return singlePageHrefSingleQuotePattern.ReplaceAllStringFunc(indexHTML, func(match string) string {
		submatches := singlePageHrefSingleQuotePattern.FindStringSubmatch(match)
		if len(submatches) != 2 {
			return match
		}
		return `href='` + normalize(submatches[1]) + `'`
	})
}

func postProcessAISiteModuleRenderedHTML(schema *aiSiteModuleSiteSchema, indexHTML string) string {
	indexHTML = sanitizeGeneratedHTML(normalizeSinglePageHTMLLinks(indexHTML))
	indexHTML = normalizeAISiteModuleFragmentMissingAnchors(indexHTML)
	normalizeAISiteModuleSchemaSectionIDs(schema, indexHTML)
	normalizeAISiteModuleSchemaNavigationAnchors(schema, indexHTML)
	return normalizeAISiteModuleRenderedNavigation(schema, indexHTML)
}

func normalizeAISiteModuleSchemaNavigationAnchors(schema *aiSiteModuleSiteSchema, indexHTML string) {
	if schema == nil {
		return
	}
	idSet := collectAISiteModuleHTMLIDs(indexHTML)
	if items := canonicalAISiteModuleNavigationItems(idSet); len(items) > 0 {
		schema.Navigation.Items = items
		return
	}
	for i := range schema.Navigation.Items {
		link := normalizeSinglePageLink(schema.Navigation.Items[i].Link)
		if !strings.HasPrefix(link, "#") {
			continue
		}
		target := strings.TrimPrefix(link, "#")
		if target == "" || hasEquivalentAnchorTarget(idSet, target) {
			schema.Navigation.Items[i].Link = link
			continue
		}
		if fallback := resolveAISiteModuleAnchorFallback(target, idSet); fallback != "" {
			schema.Navigation.Items[i].Link = "#" + fallback
		}
	}
}

func normalizeAISiteModuleRenderedNavigation(schema *aiSiteModuleSiteSchema, indexHTML string) string {
	idSet := collectAISiteModuleHTMLIDs(indexHTML)
	items := schemaAISiteModuleNavigationItems(schema, idSet)
	if len(items) == 0 {
		items = canonicalAISiteModuleNavigationItems(idSet)
	}
	if len(items) == 0 {
		return indexHTML
	}
	navPattern := regexp.MustCompile(`(?is)<nav([^>]*)>.*?</nav>`)
	replaced := false
	return navPattern.ReplaceAllStringFunc(indexHTML, func(match string) string {
		if replaced {
			return match
		}
		replaced = true
		submatches := navPattern.FindStringSubmatch(match)
		attrs := ""
		if len(submatches) == 2 {
			attrs = submatches[1]
		}
		var b strings.Builder
		b.WriteString("<nav" + attrs + ">")
		for i, item := range items {
			className := "mod-01-nav-item"
			if i == 0 {
				className += " active"
			}
			b.WriteString(`<a href="` + stdhtml.EscapeString(item.Link) + `" class="` + className + `">` + stdhtml.EscapeString(item.Text) + `</a>`)
		}
		b.WriteString("</nav>")
		return b.String()
	})
}

func schemaAISiteModuleNavigationItems(schema *aiSiteModuleSiteSchema, idSet map[string]struct{}) []aiSiteModuleNavItem {
	if schema == nil || len(schema.Navigation.Items) == 0 {
		return nil
	}
	items := make([]aiSiteModuleNavItem, 0, len(schema.Navigation.Items))
	for _, item := range schema.Navigation.Items {
		text := strings.TrimSpace(item.Text)
		link := normalizeSinglePageLink(item.Link)
		if text == "" || !strings.HasPrefix(link, "#") {
			continue
		}
		target := strings.TrimPrefix(link, "#")
		if target == "" || !hasEquivalentAnchorTarget(idSet, target) {
			if fallback := resolveAISiteModuleAnchorFallback(target, idSet); fallback != "" {
				link = "#" + fallback
			}
		}
		items = append(items, aiSiteModuleNavItem{Text: text, Link: link})
	}
	return items
}

func canonicalAISiteModuleNavigationItems(idSet map[string]struct{}) []aiSiteModuleNavItem {
	resolve := func(primary string, fallbacks ...string) string {
		for _, candidate := range append([]string{primary}, fallbacks...) {
			if candidate == "" {
				continue
			}
			if _, ok := idSet[candidate]; ok {
				return "#" + candidate
			}
			if fallback := firstAISiteModuleAnchorID(idSet, candidate); fallback != "" {
				return "#" + fallback
			}
		}
		return ""
	}
	items := []aiSiteModuleNavItem{
		{Text: "首页", Link: resolve("mod-02", "home", "hero")},
		{Text: "产品服务", Link: resolve("mod-03", "services", "product", "products")},
		{Text: "核心优势", Link: resolve("mod-04", "advantages", "strength", "core")},
		{Text: "案例展示", Link: resolve("mod-05", "cases", "case")},
		{Text: "关于我们", Link: resolve("mod-06", "about")},
		{Text: "联系我们", Link: resolve("mod-07", "contact")},
	}
	filtered := items[:0]
	for _, item := range items {
		if item.Link != "" {
			filtered = append(filtered, item)
		}
	}
	return filtered
}

func normalizeAISiteModuleSchemaSectionIDs(schema *aiSiteModuleSiteSchema, indexHTML string) {
	if schema == nil {
		return
	}
	idSet := collectAISiteModuleHTMLIDs(indexHTML)
	for i := range schema.Sections {
		id := strings.TrimSpace(schema.Sections[i].ID)
		if _, ok := idSet[id]; id != "" && ok {
			continue
		}
		moduleNo := "mod-" + aiSiteModuleNumber(schema.Sections[i].StyleSource.Module)
		if moduleNo == "mod-" {
			moduleNo = strings.TrimSuffix(schema.Sections[i].StyleSource.Module, "-")
		}
		if fallback := firstAISiteModuleAnchorID(idSet, moduleNo); fallback != "" {
			schema.Sections[i].ID = fallback
			continue
		}
		if fallback := resolveAISiteModuleAnchorFallback(id, idSet); fallback != "" {
			schema.Sections[i].ID = fallback
		}
	}
}

func collectAISiteModuleHTMLIDs(indexHTML string) map[string]struct{} {
	ids := map[string]struct{}{}
	idPattern := regexp.MustCompile(`(?i)\bid\s*=\s*["']([^"']+)["']`)
	for _, match := range idPattern.FindAllStringSubmatch(indexHTML, -1) {
		if len(match) == 2 && strings.TrimSpace(match[1]) != "" {
			ids[strings.TrimSpace(match[1])] = struct{}{}
		}
	}
	return ids
}

func resolveAISiteModuleAnchorFallback(target string, idSet map[string]struct{}) string {
	lower := strings.ToLower(strings.TrimSpace(target))
	switch {
	case strings.Contains(lower, "about"):
		return firstAISiteModuleAnchorID(idSet, "mod-06", "about")
	case strings.Contains(lower, "contact"):
		return firstAISiteModuleAnchorID(idSet, "mod-07", "contact")
	case strings.Contains(lower, "footer") || strings.Contains(lower, "privacy") || strings.Contains(lower, "terms"):
		return firstAISiteModuleAnchorID(idSet, "mod-08", "footer")
	case strings.Contains(lower, "hero") || strings.Contains(lower, "home"):
		return firstAISiteModuleAnchorID(idSet, "mod-02", "home")
	case strings.Contains(lower, "strength") || strings.Contains(lower, "advantage") || strings.Contains(lower, "core"):
		return firstAISiteModuleAnchorID(idSet, "mod-04", "advantages")
	case strings.Contains(lower, "case"):
		return firstAISiteModuleAnchorID(idSet, "mod-05", "cases")
	case strings.Contains(lower, "product") || strings.Contains(lower, "service") || strings.Contains(lower, "solution"):
		if strings.HasPrefix(lower, "mod-06") {
			return firstAISiteModuleAnchorID(idSet, "mod-06", "about")
		}
		return firstAISiteModuleAnchorID(idSet, "mod-03", "services")
	case strings.Contains(lower, "login"):
		return firstAISiteModuleAnchorID(idSet, "mod-07", "contact")
	}
	if match := regexp.MustCompile(`(?i)^mod-(\d{2})`).FindStringSubmatch(lower); len(match) == 2 {
		if id := firstAISiteModuleAnchorID(idSet, "mod-"+match[1], ""); id != "" {
			return id
		}
	}
	return firstAISiteModuleAnchorID(idSet, "mod-07", "contact")
}

func firstAISiteModuleAnchorID(idSet map[string]struct{}, prefixes ...string) string {
	for _, prefix := range prefixes {
		prefix = strings.TrimSpace(prefix)
		if prefix == "" {
			continue
		}
		if _, ok := idSet[prefix]; ok {
			return prefix
		}
		candidates := make([]string, 0, len(idSet))
		for id := range idSet {
			if strings.HasPrefix(id, prefix) {
				candidates = append(candidates, id)
			}
		}
		sort.Strings(candidates)
		if len(candidates) > 0 {
			return candidates[0]
		}
	}
	return ""
}

func renderAISiteModuleUnifiedHTML(schema aiSiteModuleSiteSchema) string {
	header := aiSiteModuleSectionByModule(schema, "01-")
	hero := aiSiteModuleSectionByModule(schema, "02-")
	services := aiSiteModuleSectionByModule(schema, "03-")
	advantages := aiSiteModuleSectionByModule(schema, "04-")
	cases := aiSiteModuleSectionByModule(schema, "05-")
	about := aiSiteModuleSectionByModule(schema, "06-")
	contact := aiSiteModuleSectionByModule(schema, "07-")
	footer := aiSiteModuleSectionByModule(schema, "08-")

	var b strings.Builder
	b.WriteString("<!DOCTYPE html>\n<html lang=\"zh-CN\">\n<head>\n")
	b.WriteString("  <meta charset=\"UTF-8\">\n  <meta name=\"viewport\" content=\"width=device-width, initial-scale=1.0\">\n")
	b.WriteString("  <title>" + aiSiteModuleEsc(schema.SiteInfo.SiteName) + "</title>\n")
	b.WriteString("  <meta name=\"description\" content=\"" + aiSiteModuleEsc(schema.SiteInfo.SiteDesc) + "\">\n")
	b.WriteString(aiSiteModuleUnifiedCSS())
	b.WriteString("</head>\n<body>\n")
	b.WriteString(renderAISiteModuleHeader(schema, header))
	b.WriteString(renderAISiteModuleHero(hero))
	b.WriteString(renderAISiteModuleServices(services))
	b.WriteString(renderAISiteModuleAdvantages(advantages))
	b.WriteString(renderAISiteModuleCases(cases))
	b.WriteString(renderAISiteModuleAbout(about, schema.SiteInfo))
	b.WriteString(renderAISiteModuleContact(contact, schema.SiteInfo.Contact))
	b.WriteString(renderAISiteModuleFooter(footer, schema.SiteInfo))
	b.WriteString(aiSiteModuleUnifiedJS())
	b.WriteString("</body>\n</html>\n")
	return b.String()
}

func renderAISiteModuleSelectedHTML(schema aiSiteModuleSiteSchema) string {
	header := aiSiteModuleSectionByModule(schema, "01-")
	hero := aiSiteModuleSectionByModule(schema, "02-")
	services := aiSiteModuleSectionByModule(schema, "03-")
	advantages := aiSiteModuleSectionByModule(schema, "04-")
	cases := aiSiteModuleSectionByModule(schema, "05-")
	about := aiSiteModuleSectionByModule(schema, "06-")
	contact := aiSiteModuleSectionByModule(schema, "07-")
	footer := aiSiteModuleSectionByModule(schema, "08-")

	var b strings.Builder
	b.WriteString("<!DOCTYPE html>\n<html lang=\"zh-CN\">\n<head>\n")
	b.WriteString("  <meta charset=\"UTF-8\">\n  <meta name=\"viewport\" content=\"width=device-width, initial-scale=1.0\">\n")
	b.WriteString("  <title>" + aiSiteModuleEsc(schema.SiteInfo.SiteName) + "</title>\n")
	b.WriteString("  <meta name=\"description\" content=\"" + aiSiteModuleEsc(schema.SiteInfo.SiteDesc) + "\">\n")
	b.WriteString(aiSiteModuleUnifiedCSS())
	b.WriteString("</head>\n<body>\n")
	if header != nil {
		b.WriteString(renderAISiteModuleHeader(schema, header))
	}
	if hero != nil {
		b.WriteString(renderAISiteModuleHero(hero))
	}
	if services != nil {
		b.WriteString(renderAISiteModuleServices(services))
	}
	if advantages != nil {
		b.WriteString(renderAISiteModuleAdvantages(advantages))
	}
	if cases != nil {
		b.WriteString(renderAISiteModuleCases(cases))
	}
	if about != nil {
		b.WriteString(renderAISiteModuleAbout(about, schema.SiteInfo))
	}
	if contact != nil {
		b.WriteString(renderAISiteModuleContact(contact, schema.SiteInfo.Contact))
	}
	if footer != nil {
		b.WriteString(renderAISiteModuleFooter(footer, schema.SiteInfo))
	}
	b.WriteString(aiSiteModuleUnifiedJS())
	b.WriteString("</body>\n</html>\n")
	return b.String()
}

func aiSiteModuleUnifiedCSS() string {
	return `  <style>
:root{--primary:#165DFF;--accent:#FF7D00;--ink:#111827;--muted:#667085;--line:#E5E7EB;--soft:#F5F7FA;--teal:#27B8B0;--green:#58C878}
*{box-sizing:border-box}html{scroll-behavior:smooth}body{margin:0;font-family:PingFang SC,Microsoft YaHei,Arial,sans-serif;color:var(--ink);background:#fff}a{text-decoration:none;color:inherit}button,input,select,textarea{font:inherit}.container{max-width:1200px;margin:0 auto;padding:0 24px}.site-header{position:sticky;top:0;z-index:50;background:rgba(255,255,255,.95);border-bottom:1px solid var(--line);backdrop-filter:blur(14px)}.site-header.dark{background:#0F172A;color:#fff;border-bottom-color:rgba(255,255,255,.12)}.site-header.dark .nav-link,.site-header.dark .brand-sub{color:#CBD5E1}.nav{height:72px;display:flex;align-items:center;gap:24px}.nav.center{justify-content:center}.nav.center .brand{margin:0 36px}.nav.compact{height:60px}.nav.compact .brand-mark{width:36px;height:36px}.nav.compact .nav-links{gap:16px}.nav.search .brand{margin-right:20px}.nav-search{width:210px;height:38px;border:1px solid var(--line);border-radius:999px;padding:0 14px;color:var(--muted);background:#F8FAFC;font-weight:700;font-size:13px}.nav-contact{font-weight:900;color:var(--primary);white-space:nowrap}.brand{display:flex;align-items:center;gap:12px;margin-right:auto}.brand-mark{width:44px;height:44px;border-radius:8px;background:var(--primary);color:#fff;display:grid;place-items:center;font-weight:900}.brand-title{font-size:22px;font-weight:900;line-height:1}.brand-sub{font-size:12px;color:var(--muted);font-weight:700;margin-top:3px}.nav-links{display:flex;align-items:center;gap:24px}.nav-link{font-size:15px;font-weight:800;color:#334155}.nav-tools{display:flex;align-items:center;gap:12px;margin-left:auto}.hamburger{width:42px;height:42px;border:1px solid var(--line);border-radius:8px;background:#fff}.pill .nav-link{height:38px;padding:0 14px;display:inline-flex;align-items:center;border-radius:999px}.pill .nav-link:first-child{background:#EEF8FF;color:var(--primary)}.btn{display:inline-flex;align-items:center;justify-content:center;min-height:44px;padding:0 22px;border-radius:8px;background:var(--ink);color:#fff;font-weight:900;border:0;cursor:pointer}.btn.primary{background:var(--accent)}.btn.ghost{background:#fff;color:var(--primary);border:1px solid rgba(22,93,255,.35)}.section{padding:72px 0}.eyebrow{display:inline-flex;align-items:center;gap:8px;min-height:36px;padding:8px 18px;border-radius:999px;background:#EEF8FF;color:var(--primary);font-weight:900;font-size:13px}.eyebrow-dot{width:9px;height:9px;border-radius:999px;background:linear-gradient(135deg,var(--primary),var(--green))}.section-head{max-width:760px;margin:0 auto 34px;text-align:center}.section-title{font-size:38px;line-height:1.22;margin:14px 0 12px;font-weight:900}.section-desc{font-size:16px;line-height:1.75;color:var(--muted);margin:0}.hero{min-height:590px;display:flex;align-items:center;background:linear-gradient(135deg,#fff 0%,#F1FFF8 100%);overflow:hidden}.hero.dark{background:#101525;color:#fff}.hero.purple{background:linear-gradient(135deg,#F6F1FF 0%,#EEF7FF 100%)}.hero.warm{background:linear-gradient(135deg,#FFF8ED 0%,#FFF 72%)}.hero.clean{background:#fff}.hero.minimal-grid{background-color:#fff;background-image:linear-gradient(rgba(22,93,255,.08) 1px,transparent 1px),linear-gradient(90deg,rgba(22,93,255,.08) 1px,transparent 1px);background-size:42px 42px}.hero.geometric{background:radial-gradient(circle at 74% 45%,rgba(109,93,251,.2),transparent 28%),linear-gradient(135deg,#fff,#F7F5FF)}.hero.glow-metrics{background:radial-gradient(circle at 72% 42%,rgba(124,63,230,.22),transparent 24%),linear-gradient(135deg,#F8F5FF,#EEF7FF)}.hero-grid{display:grid;grid-template-columns:minmax(0,1fr) minmax(420px,.92fr);gap:58px;align-items:center}.hero-centered{text-align:center}.hero-centered .hero-desc{margin:0 auto}.hero-title{font-size:54px;line-height:1.12;margin:24px 0 22px;font-weight:900;letter-spacing:0}.hero-desc{font-size:18px;line-height:1.8;color:var(--muted);max-width:620px}.hero.dark .hero-desc{color:#CBD5E1}.hero-actions{display:flex;gap:14px;flex-wrap:wrap;margin-top:30px}.hero-centered .hero-actions{justify-content:center}.hero-icon-row{display:flex;justify-content:center;gap:22px;flex-wrap:wrap;margin-top:34px}.hero-icon-item{display:flex;align-items:center;gap:10px;font-weight:900;color:#334155}.hero-cards{display:grid;gap:18px}.hero-card,.service-card,.adv-card,.case-card,.about-card,.metric-card,.quote-card{border:1px solid var(--line);border-radius:8px;background:#fff}.hero-card{display:flex;align-items:center;gap:22px;padding:24px;box-shadow:0 18px 50px rgba(15,23,42,.06)}.hero.dark .hero-card{background:rgba(255,255,255,.08);border-color:rgba(255,255,255,.14);color:#fff}.capability-board{display:grid;grid-template-columns:1fr 1fr;gap:18px;position:relative}.capability-board.stagger .hero-card:nth-child(even){transform:translateY(34px)}.glow-board{position:relative;min-height:410px;display:grid;grid-template-columns:1fr 1fr;gap:18px;align-content:center}.glow-board:before{content:"";position:absolute;inset:95px 150px;border-radius:999px;background:radial-gradient(circle,rgba(124,63,230,.28),rgba(22,93,255,.1),transparent 68%);filter:blur(4px)}.glow-board .hero-card{position:relative}.hero-metrics,.metric-strip{display:grid;grid-template-columns:repeat(4,1fr);gap:14px;margin-top:36px}.metric-card{padding:20px;text-align:center}.metrics-row{display:grid;grid-template-columns:repeat(3,1fr);gap:12px;margin-top:30px;max-width:560px}.metrics-row .metric-card{text-align:left;background:rgba(255,255,255,.82)}.radar-visual{min-height:360px;border-radius:8px;background:radial-gradient(circle,rgba(39,184,176,.45),rgba(22,93,255,.12) 36%,transparent 37%),repeating-radial-gradient(circle,rgba(22,93,255,.22) 0 1px,transparent 1px 48px);border:1px solid rgba(22,93,255,.22);display:grid;place-items:center}.radar-dot{width:112px;height:112px;border-radius:999px;background:rgba(255,255,255,.86);display:grid;place-items:center;color:var(--primary);font-weight:900}.icon{width:54px;height:54px;border-radius:999px;display:grid;place-items:center;flex:0 0 auto;color:#fff;background:var(--primary);font-weight:900}.icon.green{background:var(--green)}.icon.purple{background:#7C3FE6}.icon.orange{background:#F5A72E}.card-title{font-size:22px;line-height:1.25;margin:0 0 8px;font-weight:900}.card-desc{font-size:15px;line-height:1.65;color:var(--muted);margin:0}.service{background:#F7FFFB}.service-layout{display:grid;grid-template-columns:.85fr 1.15fr;gap:48px;align-items:center}.service-title{font-size:44px;line-height:1.16;margin:22px 0}.service-desc{font-size:16px;line-height:1.75;color:var(--muted)}.service-list{display:grid;gap:16px}.service-card{display:flex;align-items:center;gap:20px;padding:22px;box-shadow:0 14px 38px rgba(15,23,42,.05)}.service-stack{display:grid;gap:18px}.service-stack .service-card:nth-child(even){margin-left:48px}.color-grid .adv-card:nth-child(3n+1){background:#EEF8FF}.color-grid .adv-card:nth-child(3n+2){background:#F1FFF8}.color-grid .adv-card:nth-child(3n){background:#FFF7ED}.grid-3{display:grid;grid-template-columns:repeat(3,1fr);gap:18px}.grid-4{display:grid;grid-template-columns:repeat(4,1fr);gap:18px}.adv-card,.about-card,.case-card,.quote-card{padding:24px}.case-card{text-align:center}.case-number{font-size:42px;font-weight:900;color:var(--teal);line-height:1;margin-bottom:14px}.timeline{display:grid;grid-template-columns:repeat(4,1fr);gap:18px;counter-reset:step}.timeline .adv-card{position:relative;padding-top:54px}.timeline .adv-card:before{counter-increment:step;content:"0" counter(step);position:absolute;top:18px;left:24px;color:var(--primary);font-weight:900}.quote-grid{display:grid;grid-template-columns:repeat(3,1fr);gap:18px}.quote-card:before{content:"“";font-size:52px;color:var(--primary);line-height:1}.about{background:linear-gradient(180deg,#fff 0%,#F2FFF8 100%)}.about.center{text-align:center}.about-layout{display:grid;grid-template-columns:1fr .75fr;gap:44px;align-items:center}.about-facts{display:grid;grid-template-columns:repeat(2,1fr);gap:16px}.about-fact{min-height:118px;border:1px solid var(--line);border-radius:8px;background:#fff;padding:22px}.about-fact-icon{width:38px;height:38px;border-radius:8px;background:#EEF8FF;color:var(--primary);display:grid;place-items:center;font-weight:900;margin-bottom:14px}.about-fact strong{display:block;font-size:24px;color:var(--ink);margin-bottom:6px}.about-fact span{display:block;color:var(--muted);line-height:1.55}.contact{background:#fff}.contact.split{background:#F7FBFF}.contact-panel{max-width:760px;margin:0 auto}.contact-split{display:grid;grid-template-columns:.8fr 1.2fr;gap:32px;align-items:start}.form{display:grid;grid-template-columns:1fr 1fr;gap:16px}.form.wide{background:#fff;border:1px solid var(--line);border-radius:8px;padding:28px;box-shadow:0 20px 60px rgba(15,23,42,.08)}.field{display:flex;flex-direction:column;gap:8px}.field.full{grid-column:1/-1}.field label{font-size:14px;font-weight:800}.field input,.field select,.field textarea{border:1px solid #D0D5DD;border-radius:8px;padding:13px 14px;min-height:46px}.field textarea{min-height:96px;resize:vertical}.form-actions{margin-top:20px;text-align:center}.footer{background:#0B0F1A;color:#A8B0C0;padding:56px 0 34px}.footer-grid{display:grid;grid-template-columns:1fr 1fr;gap:32px}.footer.multi .footer-grid{grid-template-columns:1.2fr repeat(3,1fr)}.footer strong{display:block;color:#fff;font-size:22px;margin-bottom:12px}.footer a{display:inline-flex;margin:0 14px 10px 0;color:#A8B0C0}.footer.multi a{display:block;margin:0 0 10px}.footer-bottom{border-top:1px solid rgba(255,255,255,.08);margin-top:32px;padding-top:22px;text-align:center;font-size:13px}
@media(max-width:900px){.nav-links{display:none}.hero-grid,.service-layout,.about-layout,.footer-grid,.footer.multi .footer-grid,.contact-split{grid-template-columns:1fr}.hero{min-height:auto}.hero-title{font-size:38px}.service-title,.section-title{font-size:30px}.grid-3,.grid-4,.hero-metrics,.metric-strip,.quote-grid,.timeline{grid-template-columns:1fr}.form{grid-template-columns:1fr}.section{padding:54px 0}.hero-card,.service-card{padding:18px}.service-stack .service-card:nth-child(even){margin-left:0}.container{padding:0 18px}}
  </style>
`
}

func renderAISiteModuleHeader(schema aiSiteModuleSiteSchema, sec *aiSiteModuleSection) string {
	brand := schema.SiteInfo.SiteName
	if sec != nil {
		brand = firstAISiteModuleNonEmpty(aiSiteModuleValue(sec.Content, "brand"), aiSiteModuleValue(sec.Content, "text"), brand)
	}
	variant := aiSiteModuleVariant(sec)
	headerClass := "site-header"
	navClass := "container nav"
	if variant == "dark_nav" {
		headerClass += " dark"
	}
	if variant == "centered" {
		navClass += " center"
	}
	if variant == "pill_nav" {
		navClass += " pill"
	}
	if variant == "compact_nav" {
		navClass += " compact"
	}
	if variant == "search_nav" {
		navClass += " search"
	}
	var b strings.Builder
	b.WriteString(`<header id="top-navigation" class="` + headerClass + `"><nav class="` + navClass + `">`)
	if variant == "hamburger_nav" {
		b.WriteString(`<button class="hamburger" aria-label="打开菜单">☰</button>`)
	}
	b.WriteString(`<a class="brand" href="#home" data-action="anchor" data-target="home"><span class="brand-mark">HT</span><span><span class="brand-title">` + aiSiteModuleEsc(shortAISiteModuleBrand(brand)) + `</span><span class="brand-sub">20年全场景服务商</span></span></a>`)
	if variant == "search_nav" {
		b.WriteString(`<div class="nav-search">搜索产品 / 场景 / 案例</div>`)
	}
	b.WriteString(`<div class="nav-links">`)
	for _, item := range []aiSiteModuleNavItem{{"首页", "#home"}, {"产品服务", "#services"}, {"核心优势", "#advantages"}, {"案例展示", "#cases"}, {"关于我们", "#about"}, {"联系我们", "#contact"}} {
		b.WriteString(`<a class="nav-link" href="` + item.Link + `" data-action="anchor" data-target="` + strings.TrimPrefix(item.Link, "#") + `">` + aiSiteModuleEsc(item.Text) + `</a>`)
	}
	b.WriteString(`</div><div class="nav-tools">`)
	if variant == "contact_nav" {
		b.WriteString(`<span class="nav-contact">400-咨询热线</span>`)
	}
	b.WriteString(`<a class="btn" href="#contact" data-action="anchor" data-target="contact">免费获取方案</a></div></nav></header>` + "\n")
	return b.String()
}

func renderAISiteModuleHero(sec *aiSiteModuleSection) string {
	title := "20年深耕智能售货领域"
	desc := "软硬件一体化全场景智能售货解决方案服务商"
	eyebrow := "20年深耕 铸就行业标杆"
	if sec != nil {
		title = firstAISiteModuleNonEmpty(stripAISiteModuleTags(sec.Title), aiSiteModuleValue(sec.Content, "title"), title)
		desc = firstAISiteModuleNonEmpty(aiSiteModuleValue(sec.Content, "subtitle"), aiSiteModuleValue(sec.Content, "desc"), aiSiteModuleValue(sec.Content, "text"), desc)
		eyebrow = firstAISiteModuleNonEmpty(aiSiteModuleValue(sec.Content, "eyebrow"), eyebrow)
	}
	cards := fallbackAISiteModuleCards(sec, []string{"软件定制", "硬件供应", "平台服务"})
	variant := aiSiteModuleVariant(sec)
	visual := aiSiteModuleVisual(sec)
	if variant == "minimal_grid_hero" {
		return `<main><section id="home" class="hero hero-centered minimal-grid"><div class="container"><span class="eyebrow"><span class="eyebrow-dot"></span>` + aiSiteModuleEsc(eyebrow) + `</span><h1 class="hero-title">` + aiSiteModuleEsc(title) + `</h1><p class="hero-desc">` + aiSiteModuleEsc(desc) + `</p><div class="hero-actions"><a class="btn primary" href="#contact" data-action="anchor" data-target="contact">立即获取定制方案</a><a class="btn ghost" href="#services" data-action="anchor" data-target="services">查看产品矩阵</a></div></div></section></main>` + "\n"
	}
	if variant == "icon_row_hero" {
		var b strings.Builder
		b.WriteString(`<main><section id="home" class="hero hero-centered ` + visual + `"><div class="container"><span class="eyebrow"><span class="eyebrow-dot"></span>` + aiSiteModuleEsc(eyebrow) + `</span><h1 class="hero-title">` + aiSiteModuleEsc(title) + `</h1><p class="hero-desc">` + aiSiteModuleEsc(desc) + `</p><div class="hero-actions"><a class="btn primary" href="#contact" data-action="anchor" data-target="contact">立即获取定制方案</a><a class="btn ghost" href="#services" data-action="anchor" data-target="services">查看产品矩阵</a></div><div class="hero-icon-row">`)
		for i, card := range cards[:minAISiteModuleInt(len(cards), 4)] {
			b.WriteString(`<div class="hero-icon-item"><span class="icon ` + aiSiteModuleIconColor(i) + `">` + aiSiteModuleIconText(i) + `</span>` + aiSiteModuleEsc(card.title) + `</div>`)
		}
		b.WriteString(`</div></div></section></main>` + "\n")
		return b.String()
	}
	if variant == "split_capability_hero" || variant == "geometric_glow_hero" {
		heroClass := "hero purple"
		boardClass := "capability-board stagger"
		if variant == "geometric_glow_hero" {
			heroClass = "hero geometric"
			boardClass = "capability-board"
		}
		var b strings.Builder
		b.WriteString(`<main><section id="home" class="` + heroClass + `"><div class="container hero-grid"><div><span class="eyebrow"><span class="eyebrow-dot"></span>` + aiSiteModuleEsc(eyebrow) + `</span><h1 class="hero-title">` + aiSiteModuleEsc(title) + `</h1><p class="hero-desc">` + aiSiteModuleEsc(desc) + `</p><div class="hero-actions"><a class="btn primary" href="#contact" data-action="anchor" data-target="contact">立即获取定制方案</a><a class="btn ghost" href="#services" data-action="anchor" data-target="services">查看产品矩阵</a></div></div><div class="` + boardClass + `">`)
		for i, card := range cards[:minAISiteModuleInt(len(cards), 4)] {
			b.WriteString(`<article class="hero-card"><div class="icon ` + aiSiteModuleIconColor(i) + `">` + aiSiteModuleIconText(i) + `</div><div><h3 class="card-title">` + aiSiteModuleEsc(card.title) + `</h3><p class="card-desc">` + aiSiteModuleEsc(card.desc) + `</p></div></article>`)
		}
		b.WriteString(`</div></div></section></main>` + "\n")
		return b.String()
	}
	if variant == "glow_metrics_hero" {
		var b strings.Builder
		b.WriteString(`<main><section id="home" class="hero glow-metrics"><div class="container hero-grid"><div><span class="eyebrow"><span class="eyebrow-dot"></span>` + aiSiteModuleEsc(eyebrow) + `</span><h1 class="hero-title">` + aiSiteModuleEsc(title) + `</h1><p class="hero-desc">` + aiSiteModuleEsc(desc) + `</p><div class="hero-actions"><a class="btn primary" href="#contact" data-action="anchor" data-target="contact">立即获取定制方案</a><a class="btn ghost" href="#services" data-action="anchor" data-target="services">查看产品矩阵</a></div><div class="metrics-row">`)
		for _, card := range cards[:minAISiteModuleInt(len(cards), 3)] {
			b.WriteString(`<article class="metric-card"><h3 class="card-title">` + aiSiteModuleEsc(card.title) + `</h3><p class="card-desc">` + aiSiteModuleEsc(card.desc) + `</p></article>`)
		}
		b.WriteString(`</div></div><div class="glow-board">`)
		for i, card := range cards[:minAISiteModuleInt(len(cards), 4)] {
			b.WriteString(`<article class="hero-card"><div class="icon ` + aiSiteModuleIconColor(i) + `">` + aiSiteModuleIconText(i) + `</div><div><h3 class="card-title">` + aiSiteModuleEsc(card.title) + `</h3><p class="card-desc">` + aiSiteModuleEsc(card.desc) + `</p></div></article>`)
		}
		b.WriteString(`</div></div></section></main>` + "\n")
		return b.String()
	}
	if variant == "centered" || variant == "bottom_metrics" {
		var b strings.Builder
		b.WriteString(`<main><section id="home" class="hero hero-centered ` + visual + `"><div class="container"><span class="eyebrow"><span class="eyebrow-dot"></span>` + aiSiteModuleEsc(eyebrow) + `</span><h1 class="hero-title">` + aiSiteModuleEsc(title) + `</h1><p class="hero-desc">` + aiSiteModuleEsc(desc) + `</p><div class="hero-actions"><a class="btn primary" href="#contact" data-action="anchor" data-target="contact">立即获取定制方案</a><a class="btn ghost" href="#services" data-action="anchor" data-target="services">查看产品矩阵</a></div><div class="hero-metrics">`)
		for _, card := range cards[:minAISiteModuleInt(len(cards), 4)] {
			b.WriteString(`<article class="metric-card"><h3 class="card-title">` + aiSiteModuleEsc(card.title) + `</h3><p class="card-desc">` + aiSiteModuleEsc(card.desc) + `</p></article>`)
		}
		b.WriteString(`</div></div></section></main>` + "\n")
		return b.String()
	}
	if variant == "dark_radar" || variant == "radar_search" {
		className := "hero"
		if variant == "dark_radar" {
			className += " dark"
		} else {
			className += " purple"
		}
		return `<main><section id="home" class="` + className + `"><div class="container hero-grid"><div><span class="eyebrow"><span class="eyebrow-dot"></span>` + aiSiteModuleEsc(eyebrow) + `</span><h1 class="hero-title">` + aiSiteModuleEsc(title) + `</h1><p class="hero-desc">` + aiSiteModuleEsc(desc) + `</p><div class="hero-actions"><a class="btn primary" href="#contact" data-action="anchor" data-target="contact">预约演示</a><a class="btn ghost" href="#cases" data-action="anchor" data-target="cases">查看案例</a></div></div><div class="radar-visual"><div class="radar-dot">AI GEO</div></div></div></section></main>` + "\n"
	}
	var b strings.Builder
	b.WriteString(`<main><section id="home" class="hero ` + visual + `"><div class="container hero-grid"><div><span class="eyebrow"><span class="eyebrow-dot"></span>` + aiSiteModuleEsc(eyebrow) + `</span><h1 class="hero-title">` + aiSiteModuleEsc(title) + `</h1><p class="hero-desc">` + aiSiteModuleEsc(desc) + `</p><div class="hero-actions"><a class="btn primary" href="#contact" data-action="anchor" data-target="contact">立即获取定制方案</a><a class="btn ghost" href="#services" data-action="anchor" data-target="services">查看产品矩阵</a></div></div><div class="hero-cards">`)
	for i, card := range cards[:minAISiteModuleInt(len(cards), 3)] {
		b.WriteString(`<article class="hero-card"><div class="icon ` + aiSiteModuleIconColor(i) + `">` + aiSiteModuleIconText(i) + `</div><div><h3 class="card-title">` + aiSiteModuleEsc(card.title) + `</h3><p class="card-desc">` + aiSiteModuleEsc(card.desc) + `</p></div></article>`)
	}
	b.WriteString(`</div></div></section></main>` + "\n")
	return b.String()
}

func renderAISiteModuleServices(sec *aiSiteModuleSection) string {
	title := "全场景业务矩阵"
	desc := "四大核心板块覆盖智能售货全生命周期"
	if sec != nil {
		title = firstAISiteModuleNonEmpty(stripAISiteModuleTags(sec.Title), aiSiteModuleValue(sec.Content, "title"), title)
		desc = firstAISiteModuleNonEmpty(aiSiteModuleValue(sec.Content, "desc"), aiSiteModuleValue(sec.Content, "subtitle"), desc)
	}
	cards := fallbackAISiteModuleCards(sec, []string{"软件定制", "硬件供应", "平台服务", "定制化解决方案"})
	variant := aiSiteModuleVariant(sec)
	if variant == "grid_matrix" || variant == "layered_stack" {
		gridClass := "grid-3 color-grid"
		if variant == "layered_stack" {
			gridClass = "service-stack"
		}
		var b strings.Builder
		b.WriteString(`<section id="services" class="section service"><div class="container"><div class="section-head"><span class="eyebrow"><span class="eyebrow-dot"></span>产品服务</span><h2 class="section-title">` + aiSiteModuleEsc(title) + `</h2><p class="section-desc">` + aiSiteModuleEsc(desc) + `</p></div><div class="` + gridClass + `">`)
		for i, card := range cards[:minAISiteModuleInt(len(cards), 6)] {
			b.WriteString(`<article class="service-card"><div class="icon ` + aiSiteModuleIconColor(i) + `">` + aiSiteModuleIconText(i) + `</div><div><h3 class="card-title">` + aiSiteModuleEsc(card.title) + `</h3><p class="card-desc">` + aiSiteModuleEsc(card.desc) + `</p></div></article>`)
		}
		b.WriteString(`</div></div></section>` + "\n")
		return b.String()
	}
	if variant == "bottom_metrics" {
		var b strings.Builder
		b.WriteString(`<section id="services" class="section"><div class="container"><div class="section-head"><span class="eyebrow"><span class="eyebrow-dot"></span>解决方案平台</span><h2 class="section-title">` + aiSiteModuleEsc(title) + `</h2><p class="section-desc">` + aiSiteModuleEsc(desc) + `</p></div><div class="metric-strip">`)
		for _, card := range cards[:minAISiteModuleInt(len(cards), 4)] {
			b.WriteString(`<article class="metric-card"><h3 class="card-title">` + aiSiteModuleEsc(card.title) + `</h3><p class="card-desc">` + aiSiteModuleEsc(card.desc) + `</p></article>`)
		}
		b.WriteString(`</div></div></section>` + "\n")
		return b.String()
	}
	var b strings.Builder
	b.WriteString(`<section id="services" class="section service"><div class="container service-layout"><div><span class="eyebrow"><span class="eyebrow-dot"></span>产品服务</span><h2 class="service-title">` + aiSiteModuleEsc(title) + `</h2><p class="service-desc">` + aiSiteModuleEsc(desc) + `</p><p><a class="btn ghost" href="#contact" data-action="anchor" data-target="contact">查看完整服务能力</a></p></div><div class="service-list">`)
	for i, card := range cards[:minAISiteModuleInt(len(cards), 4)] {
		b.WriteString(`<article class="service-card"><div class="icon ` + aiSiteModuleIconColor(i) + `">` + aiSiteModuleIconText(i) + `</div><div><h3 class="card-title">` + aiSiteModuleEsc(card.title) + `</h3><p class="card-desc">` + aiSiteModuleEsc(card.desc) + `</p></div></article>`)
	}
	b.WriteString(`</div></div></section>` + "\n")
	return b.String()
}

func renderAISiteModuleAdvantages(sec *aiSiteModuleSection) string {
	variant := aiSiteModuleVariant(sec)
	if variant == "timeline_steps" {
		return renderAISiteModuleCardSectionWithClass("advantages", "核心优势", sec, []string{"旧模式痛点", "智能诊断", "方案生成", "持续增长"}, "timeline")
	}
	if variant == "quote_cards" {
		return renderAISiteModuleCardSectionWithClass("advantages", "客户信任", sec, []string{"客户评价", "行业指标", "落地案例"}, "quote-grid")
	}
	if variant == "bottom_metrics" {
		return renderAISiteModuleCardSectionWithClass("advantages", "核心指标", sec, []string{"响应速度", "交付周期", "服务覆盖", "增长转化"}, "metric-strip")
	}
	return renderAISiteModuleCardSection("advantages", "核心优势", sec, []string{"全自主研发", "全场景适配", "极速生产交付", "智能运维平台", "全国服务网络", "全生命周期保障"})
}

func renderAISiteModuleCases(sec *aiSiteModuleSection) string {
	title := "合作案例展示"
	desc := "按场景展示智能售货机落地成果"
	if sec != nil {
		title = firstAISiteModuleNonEmpty(stripAISiteModuleTags(sec.Title), aiSiteModuleValue(sec.Content, "title"), title)
		desc = firstAISiteModuleNonEmpty(aiSiteModuleValue(sec.Content, "desc"), aiSiteModuleValue(sec.Content, "subtitle"), desc)
	}
	items := fallbackAISiteModuleCards(sec, []string{"200+ 覆盖城市", "1200+ 合作客户", "87% 复购转介绍", "25% 平均增收"})
	variant := aiSiteModuleVariant(sec)
	if variant == "split_feature" {
		var b strings.Builder
		b.WriteString(`<section id="cases" class="section"><div class="container service-layout"><div><span class="eyebrow"><span class="eyebrow-dot"></span>案例展示</span><h2 class="service-title">` + aiSiteModuleEsc(title) + `</h2><p class="service-desc">` + aiSiteModuleEsc(desc) + `</p></div><div class="service-list">`)
		for i, item := range items[:minAISiteModuleInt(len(items), 4)] {
			b.WriteString(`<article class="service-card"><div class="icon ` + aiSiteModuleIconColor(i) + `">` + aiSiteModuleIconText(i) + `</div><div><h3 class="card-title">` + aiSiteModuleEsc(item.title) + `</h3><p class="card-desc">` + aiSiteModuleEsc(item.desc) + `</p></div></article>`)
		}
		b.WriteString(`</div></div></section>` + "\n")
		return b.String()
	}
	if variant == "grid_matrix" {
		return renderAISiteModuleCardSectionWithClass("cases", "案例展示", sec, []string{"行业案例", "增长数据", "转化路径", "客户复购", "内容沉淀", "投放成效"}, "grid-3 color-grid")
	}
	var b strings.Builder
	b.WriteString(`<section id="cases" class="section"><div class="container"><div class="section-head"><span class="eyebrow"><span class="eyebrow-dot"></span>案例展示</span><h2 class="section-title">` + aiSiteModuleEsc(title) + `</h2><p class="section-desc">` + aiSiteModuleEsc(desc) + `</p></div><div class="grid-4">`)
	for _, item := range items[:minAISiteModuleInt(len(items), 4)] {
		number, label := splitAISiteModuleStat(item.title)
		b.WriteString(`<article class="case-card"><div class="case-number">` + aiSiteModuleEsc(number) + `</div><h3 class="card-title">` + aiSiteModuleEsc(label) + `</h3><p class="card-desc">` + aiSiteModuleEsc(item.desc) + `</p></article>`)
	}
	b.WriteString(`</div></div></section>` + "\n")
	return b.String()
}

func renderAISiteModuleAbout(sec *aiSiteModuleSection, info aiSiteModuleSiteInfo) string {
	title := "关于合豚网络科技"
	desc := "专注智能售货机软硬件研发、生产、销售、服务一体化"
	if sec != nil {
		title = firstAISiteModuleNonEmpty(stripAISiteModuleTags(sec.Title), aiSiteModuleValue(sec.Content, "title"), title)
		desc = firstAISiteModuleNonEmpty(aiSiteModuleValue(sec.Content, "desc"), aiSiteModuleValue(sec.Content, "text"), desc)
	}
	cards := fallbackAISiteModuleCards(sec, []string{"使命", "愿景", "价值观"})
	variant := aiSiteModuleVariant(sec)
	if variant == "centered" {
		var b strings.Builder
		b.WriteString(`<section id="about" class="section about center"><div class="container"><span class="eyebrow"><span class="eyebrow-dot"></span>关于我们</span><h2 class="section-title">` + aiSiteModuleEsc(title) + `</h2><p class="section-desc">` + aiSiteModuleEsc(desc) + `</p><div class="metric-strip">`)
		for _, card := range cards[:minAISiteModuleInt(len(cards), 4)] {
			b.WriteString(`<article class="metric-card"><h3 class="card-title">` + aiSiteModuleEsc(card.title) + `</h3><p class="card-desc">` + aiSiteModuleEsc(card.desc) + `</p></article>`)
		}
		b.WriteString(`</div></div></section>` + "\n")
		return b.String()
	}
	rightFacts := []aiSiteModuleCardData{
		{"20年行业积淀", "深耕智能售货领域，覆盖软硬件研发、生产、销售、服务全链路。"},
		{"30项授权专利", "核心技术自主可控，支撑多场景定制化落地。"},
		{"1000+合作客户", "服务全国多行业客户，持续验证商业价值。"},
		{"300+覆盖城市", "建立覆盖全国的交付与响应网络。"},
	}
	var b strings.Builder
	b.WriteString(`<section id="about" class="section about"><div class="container about-layout"><div><span class="eyebrow"><span class="eyebrow-dot"></span>关于我们</span><h2 class="section-title">` + aiSiteModuleEsc(title) + `</h2><p class="section-desc">` + aiSiteModuleEsc(desc) + `</p></div><div class="about-facts">`)
	for i, fact := range rightFacts {
		b.WriteString(`<article class="about-fact"><div class="about-fact-icon">` + aiSiteModuleEsc(aiSiteModuleIconText(i)) + `</div><strong>` + aiSiteModuleEsc(fact.title) + `</strong><span>` + aiSiteModuleEsc(fact.desc) + `</span></article>`)
	}
	b.WriteString(`</div></div></section>` + "\n")
	return b.String()
}

func renderAISiteModuleContact(sec *aiSiteModuleSection, c aiSiteModuleContact) string {
	title := "提交咨询 获取专属方案"
	desc := "填写信息后，我们的客户经理将在2小时内与您联系。"
	if sec != nil {
		title = firstAISiteModuleNonEmpty(stripAISiteModuleTags(sec.Title), aiSiteModuleValue(sec.Content, "title"), title)
		desc = firstAISiteModuleNonEmpty(aiSiteModuleValue(sec.Content, "desc"), aiSiteModuleValue(sec.Content, "subtitle"), desc)
	}
	form := `<form class="form wide" data-action="submitForm"><div class="field"><label>姓名</label><input required placeholder="请输入您的姓名"></div><div class="field"><label>联系电话</label><input required type="tel" placeholder="请输入您的联系电话"></div><div class="field"><label>公司名称</label><input required placeholder="请填写您的公司名称"></div><div class="field"><label>需求类型</label><select required><option value="">请选择</option><option>软件定制</option><option>硬件供应</option><option>平台服务</option><option>定制化解决方案</option></select></div><div class="field full"><label>补充说明</label><textarea placeholder="请简述您的具体需求"></textarea></div><div class="field full form-actions"><button class="btn primary" type="submit">提交获取专属方案</button></div></form>`
	variant := aiSiteModuleVariant(sec)
	if variant == "split_contact" {
		return `<section id="contact" class="section contact split"><div class="container contact-split"><div><span class="eyebrow"><span class="eyebrow-dot"></span>联系我们</span><h2 class="section-title">` + aiSiteModuleEsc(title) + `</h2><p class="section-desc">` + aiSiteModuleEsc(desc) + `</p><p class="section-desc">电话：<a href="tel:` + aiSiteModuleEsc(c.Phone) + `">` + aiSiteModuleEsc(c.Phone) + `</a><br>邮箱：<a href="mailto:` + aiSiteModuleEsc(c.Email) + `">` + aiSiteModuleEsc(c.Email) + `</a><br>地址：` + aiSiteModuleEsc(c.Address) + `</p></div>` + form + `</div></section>` + "\n"
	}
	return `<section id="contact" class="section contact"><div class="container contact-panel"><div class="section-head"><span class="eyebrow"><span class="eyebrow-dot"></span>联系我们</span><h2 class="section-title">` + aiSiteModuleEsc(title) + `</h2><p class="section-desc">` + aiSiteModuleEsc(desc) + `</p></div>` + form + `<p class="section-desc" style="text-align:center;margin-top:26px">电话：<a href="tel:` + aiSiteModuleEsc(c.Phone) + `">` + aiSiteModuleEsc(c.Phone) + `</a>　邮箱：<a href="mailto:` + aiSiteModuleEsc(c.Email) + `">` + aiSiteModuleEsc(c.Email) + `</a><br>地址：` + aiSiteModuleEsc(c.Address) + `</p></div></section>` + "\n"
}

func renderAISiteModuleFooter(sec *aiSiteModuleSection, info aiSiteModuleSiteInfo) string {
	desc := info.SiteDesc
	if sec != nil {
		desc = firstAISiteModuleNonEmpty(aiSiteModuleValue(sec.Content, "description"), aiSiteModuleValue(sec.Content, "desc"), desc)
	}
	if aiSiteModuleVariant(sec) == "multi_column_footer" || aiSiteModuleVariant(sec) == "dark_columns_footer" {
		return `<footer id="footer" class="footer multi"><div class="container footer-grid"><div><strong>` + aiSiteModuleEsc(shortAISiteModuleBrand(info.SiteName)) + `</strong><p>` + aiSiteModuleEsc(desc) + `</p></div><div><strong>站点导航</strong><a href="#home">首页</a><a href="#services">产品服务</a><a href="#advantages">核心优势</a></div><div><strong>服务支持</strong><a href="#cases">案例展示</a><a href="#about">关于我们</a><a href="#contact">联系我们</a></div><div><strong>联系方式</strong><p>` + aiSiteModuleEsc(info.Contact.Phone) + `</p><p>` + aiSiteModuleEsc(info.Contact.Email) + `</p><p>` + aiSiteModuleEsc(info.Contact.Address) + `</p></div></div><div class="container footer-bottom">Copyright © 2026 合豚网络科技有限公司 版权所有</div></footer>` + "\n"
	}
	return `<footer id="footer" class="footer"><div class="container footer-grid"><div><strong>` + aiSiteModuleEsc(shortAISiteModuleBrand(info.SiteName)) + `</strong><p>` + aiSiteModuleEsc(desc) + `</p></div><div><a href="#home" data-action="anchor" data-target="home">首页</a><a href="#services" data-action="anchor" data-target="services">产品服务</a><a href="#advantages" data-action="anchor" data-target="advantages">核心优势</a><a href="#contact" data-action="anchor" data-target="contact">联系我们</a><p>电话：` + aiSiteModuleEsc(info.Contact.Phone) + `</p><p>邮箱：` + aiSiteModuleEsc(info.Contact.Email) + `</p><p>地址：` + aiSiteModuleEsc(info.Contact.Address) + `</p></div></div><div class="container footer-bottom">Copyright © 2026 合豚网络科技有限公司 版权所有</div></footer>` + "\n"
}

func renderAISiteModuleCardSection(id, label string, sec *aiSiteModuleSection, fallback []string) string {
	return renderAISiteModuleCardSectionWithClass(id, label, sec, fallback, "grid-3")
}

func renderAISiteModuleCardSectionWithClass(id, label string, sec *aiSiteModuleSection, fallback []string, gridClass string) string {
	title := label
	desc := "用稳定的技术、服务和交付能力降低B端客户合作风险。"
	if sec != nil {
		title = firstAISiteModuleNonEmpty(stripAISiteModuleTags(sec.Title), aiSiteModuleValue(sec.Content, "title"), title)
		desc = firstAISiteModuleNonEmpty(aiSiteModuleValue(sec.Content, "desc"), aiSiteModuleValue(sec.Content, "subtitle"), desc)
	}
	cards := fallbackAISiteModuleCards(sec, fallback)
	var b strings.Builder
	b.WriteString(`<section id="` + id + `" class="section"><div class="container"><div class="section-head"><span class="eyebrow"><span class="eyebrow-dot"></span>` + aiSiteModuleEsc(label) + `</span><h2 class="section-title">` + aiSiteModuleEsc(title) + `</h2><p class="section-desc">` + aiSiteModuleEsc(desc) + `</p></div><div class="` + gridClass + `">`)
	for i, card := range cards[:minAISiteModuleInt(len(cards), 6)] {
		cardClass := "adv-card"
		if strings.Contains(gridClass, "quote") {
			cardClass = "quote-card"
		}
		if strings.Contains(gridClass, "metric") {
			cardClass = "metric-card"
		}
		b.WriteString(`<article class="` + cardClass + `"><div class="icon ` + aiSiteModuleIconColor(i) + `">` + aiSiteModuleIconText(i) + `</div><h3 class="card-title">` + aiSiteModuleEsc(card.title) + `</h3><p class="card-desc">` + aiSiteModuleEsc(card.desc) + `</p></article>`)
	}
	b.WriteString(`</div></div></section>` + "\n")
	return b.String()
}

func aiSiteModuleUnifiedJS() string {
	return `<script>
document.querySelectorAll('[data-action="anchor"],a[href^="#"]').forEach(function(el){el.addEventListener('click',function(e){var targetId=el.getAttribute('data-target')||(el.getAttribute('href')||'').replace(/^#/,'');var target=document.getElementById(targetId);if(!target)return;e.preventDefault();target.scrollIntoView({behavior:'smooth',block:'start'});});});
document.querySelectorAll('[data-action="submitForm"]').forEach(function(form){form.addEventListener('submit',function(e){e.preventDefault();alert('提交成功，我们的客户经理将在2小时内与您联系。');form.reset();});});
</script>
`
}

type aiSiteModuleCardData struct {
	title string
	desc  string
}

func fallbackAISiteModuleCards(sec *aiSiteModuleSection, fallback []string) []aiSiteModuleCardData {
	var cards []aiSiteModuleCardData
	if sec != nil {
		for _, el := range sec.Elements {
			if !isAISiteModuleCardElementKind(el.Kind) {
				continue
			}
			title := firstAISiteModuleNonEmpty(aiSiteModuleValue(el.Content, "title"), aiSiteModuleValue(el.Content, "text"), aiSiteModuleValue(el.Content, "label"), aiSiteModuleValue(el.Content, "name"))
			desc := firstAISiteModuleNonEmpty(aiSiteModuleValue(el.Content, "desc"), aiSiteModuleValue(el.Content, "description"), aiSiteModuleValue(el.Content, "scene"), aiSiteModuleValue(el.Content, "subtitle"))
			statValue := aiSiteModuleValue(el.Content, "value")
			if statValue != "" || strings.Contains(strings.ToLower(el.Kind), "stat") {
				statLabel := firstAISiteModuleNonEmpty(aiSiteModuleValue(el.Content, "label"), aiSiteModuleValue(el.Content, "title"), aiSiteModuleValue(el.Content, "text"))
				title = strings.TrimSpace(statValue + " " + statLabel)
			}
			if title == "" {
				continue
			}
			if desc == "" {
				desc = "围绕当前模块目标提供清晰、可执行的服务说明。"
			}
			cards = append(cards, aiSiteModuleCardData{stripAISiteModuleTags(title), stripAISiteModuleTags(desc)})
		}
	}
	for _, item := range fallback {
		if len(cards) >= len(fallback) {
			break
		}
		cards = append(cards, aiSiteModuleCardData{item, "围绕" + item + "提供专业能力、落地流程和转化支持。"})
	}
	return cards
}

func isAISiteModuleCardElementKind(kind string) bool {
	kind = strings.ToLower(strings.TrimSpace(kind))
	if kind == "" {
		return false
	}
	for _, blocked := range []string{"nav", "button", "text", "paragraph", "heading", "eyebrow", "image", "divider", "form", "footer", "header", "link"} {
		if strings.Contains(kind, blocked) {
			return false
		}
	}
	for _, allowed := range []string{"card", "feature", "advantage", "stat", "case", "service", "benefit", "item"} {
		if strings.Contains(kind, allowed) {
			return true
		}
	}
	return false
}

func aiSiteModuleSectionByModule(schema aiSiteModuleSiteSchema, prefix string) *aiSiteModuleSection {
	for i := range schema.Sections {
		if strings.HasPrefix(schema.Sections[i].StyleSource.Module, prefix) {
			return &schema.Sections[i]
		}
	}
	return nil
}

func aiSiteModuleVariant(sec *aiSiteModuleSection) string {
	if sec == nil {
		return "default"
	}
	if strings.TrimSpace(sec.LayoutVariant) != "" {
		return strings.TrimSpace(sec.LayoutVariant)
	}
	return inferAISiteModuleLayoutVariant(sec.StyleSource)
}

func aiSiteModuleVisual(sec *aiSiteModuleSection) string {
	if sec == nil {
		return "clean"
	}
	if strings.TrimSpace(sec.VisualVariant) != "" {
		return strings.TrimSpace(sec.VisualVariant)
	}
	return inferAISiteModuleVisualVariant(sec.StyleSource)
}

func aiSiteModuleSchemaToMapText(schema aiSiteModuleSiteSchema) (map[string]any, string, error) {
	raw, err := json.MarshalIndent(schema, "", "  ")
	if err != nil {
		return nil, "", err
	}
	var schemaMap map[string]any
	if err := json.Unmarshal(raw, &schemaMap); err != nil {
		return nil, "", err
	}
	return schemaMap, string(raw), nil
}

func normalizeAISiteModuleSectionLinks(sec *aiSiteModuleSection) {
	for i := range sec.Elements {
		if sec.Elements[i].Link == nil {
			sec.Elements[i].Link = map[string]interface{}{"href": "#" + sec.ID, "target": "_self", "unbind": true}
			continue
		}
		href := strings.TrimSpace(fmt.Sprint(sec.Elements[i].Link["href"]))
		if href == "" || href == "#" || href == "#!" || strings.HasPrefix(strings.ToLower(href), "javascript:") {
			sec.Elements[i].Link["href"] = "#" + sec.ID
			sec.Elements[i].Link["unbind"] = true
		}
		if strings.TrimSpace(fmt.Sprint(sec.Elements[i].Link["target"])) == "" {
			sec.Elements[i].Link["target"] = "_self"
		}
	}
}

func resolveAISiteModuleQueueProgress(stage string) int {
	if strings.HasPrefix(stage, "module_") {
		n := 0
		_, _ = fmt.Sscanf(stage, "module_%02d", &n)
		if n > 0 {
			return 45 + ((n - 1) * 50 / 8)
		}
	}
	if strings.HasPrefix(stage, "module_done_") {
		n := 0
		_, _ = fmt.Sscanf(stage, "module_done_%02d", &n)
		if n > 0 {
			return 45 + (n * 50 / 8)
		}
	}
	if stage == "render" {
		return 98
	}
	return 0
}

func extractAISiteModuleJSONObject(input string) string {
	value := strings.TrimSpace(input)
	value = strings.TrimPrefix(value, "```json")
	value = strings.TrimPrefix(value, "```")
	value = strings.TrimSuffix(value, "```")
	value = strings.TrimSpace(value)
	start := strings.Index(value, "{")
	end := strings.LastIndex(value, "}")
	if start >= 0 && end > start {
		return value[start : end+1]
	}
	return value
}

func readAISiteModuleTitle(raw, file string) string {
	for _, line := range strings.Split(raw, "\n") {
		line = strings.TrimSpace(line)
		if strings.HasPrefix(line, "# ") {
			return strings.TrimSpace(strings.TrimPrefix(line, "# "))
		}
	}
	return strings.TrimSuffix(filepath.Base(file), filepath.Ext(file))
}

func matchAISiteModuleLineValue(input, pattern string) string {
	re := regexp.MustCompile(pattern)
	m := re.FindStringSubmatch(input)
	if len(m) < 2 {
		return ""
	}
	return strings.TrimSpace(m[1])
}

func aiSiteModuleLabel(module string) string {
	parts := strings.SplitN(module, "-", 2)
	if len(parts) == 2 {
		return parts[1]
	}
	return module
}

func firstAISiteModuleNonEmpty(values ...string) string {
	for _, value := range values {
		value = strings.TrimSpace(value)
		if value != "" && value != "<nil>" {
			return value
		}
	}
	return ""
}

func stripAISiteModuleTags(value string) string {
	re := regexp.MustCompile(`<[^>]+>`)
	return strings.TrimSpace(re.ReplaceAllString(value, ""))
}

func shortAISiteModuleBrand(value string) string {
	value = strings.TrimSpace(value)
	value = strings.TrimSuffix(value, "官网")
	if strings.Contains(value, "合豚") {
		return "合豚智能售货机"
	}
	return value
}

func aiSiteModuleValue(m map[string]interface{}, key string) string {
	if v, ok := m[key]; ok {
		return stringFromAny(v)
	}
	return ""
}

func aiSiteModuleEsc(s string) string {
	return stdhtml.EscapeString(s)
}

func aiSiteModuleIconColor(i int) string {
	switch i % 4 {
	case 1:
		return "green"
	case 2:
		return "purple"
	case 3:
		return "orange"
	default:
		return ""
	}
}

func aiSiteModuleIconText(i int) string {
	return []string{"01", "02", "03", "04", "05", "06"}[i%6]
}

func splitAISiteModuleStat(value string) (string, string) {
	parts := strings.Fields(value)
	if len(parts) >= 2 && regexp.MustCompile(`\d`).MatchString(parts[0]) {
		return parts[0], strings.Join(parts[1:], "")
	}
	return value, "关键数据"
}

func minAISiteModuleInt(a, b int) int {
	if a < b {
		return a
	}
	return b
}

func truncateAISiteModuleText(value string, max int) string {
	if len(value) <= max {
		return value
	}
	return value[:max] + "...[truncated]"
}
