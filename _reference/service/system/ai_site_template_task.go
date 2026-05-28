package system

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"regexp"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/flipped-aurora/gin-vue-admin/server/global"
	systemModel "github.com/flipped-aurora/gin-vue-admin/server/model/system"
	systemReq "github.com/flipped-aurora/gin-vue-admin/server/model/system/request"
	"github.com/volcengine/volcengine-go-sdk/service/arkruntime"
	"github.com/volcengine/volcengine-go-sdk/service/arkruntime/model/responses"
	"github.com/volcengine/volcengine-go-sdk/volcengine"
	"go.uber.org/zap"
	"golang.org/x/sync/errgroup"
)

const aiSiteTemplateFillTimeout = 20 * time.Minute
const aiSiteTemplateChunkMaxChars = 12000
const aiSiteTemplateProjectContextMaxChars = 6000

var aiSiteTemplateDataImageRE = regexp.MustCompile(`data:image/([a-zA-Z0-9.+-]+);base64,([A-Za-z0-9+/=\r\n]+)`)

var aiSiteTemplateReplaceableDataKeys = []string{
	"texts",
	"images",
	"links",
	"buttons",
	"forms",
	"controls",
	"icons",
}

var aiSiteTemplateLLMSkipKeys = map[string]struct{}{
	"cssRules":    {},
	"styleTokens": {},
	"runtimeData": {},
	"validation":  {},
	"classes":     {},
	"ids":         {},
}

// 结构定位字段：LLM 不得修改，填充后强制从原始值恢复。
var aiSiteTemplateStructuralFields = map[string]struct{}{
	"path":    {},
	"tag":     {},
	"domId":   {},
	"classId": {},
}

// restoreAISiteTemplateStructuralFields 用原始值（orig）中的结构字段覆盖 LLM 输出（filled）。
// 支持 map、[]any（逐元素对齐）。
func restoreAISiteTemplateStructuralFields(orig, filled any) any {
	switch origTyped := orig.(type) {
	case map[string]any:
		filledMap, ok := filled.(map[string]any)
		if !ok {
			return orig
		}
		for k := range aiSiteTemplateStructuralFields {
			if v, exists := origTyped[k]; exists {
				filledMap[k] = v
			}
		}
		return filledMap
	case []any:
		filledArr, ok := filled.([]any)
		if !ok {
			// LLM 把数组改成单对象：包装后恢复第一个元素，剩余保持原始
			if filledMap, ok := filled.(map[string]any); ok && len(origTyped) > 0 {
				first := restoreAISiteTemplateStructuralFields(origTyped[0], filledMap)
				result := make([]any, len(origTyped))
				copy(result, origTyped)
				result[0] = first
				return result
			}
			return orig
		}
		// 以原始长度为准，逐元素恢复结构字段
		result := make([]any, len(origTyped))
		copy(result, origTyped)
		for i := 0; i < len(origTyped) && i < len(filledArr); i++ {
			result[i] = restoreAISiteTemplateStructuralFields(origTyped[i], filledArr[i])
		}
		return result
	default:
		return filled
	}
}

type aiSiteTemplateJSONChunk struct {
	Name          string
	Path          []any
	Value         any
	HasArrayRange bool
	ArrayStart    int
	ArrayEnd      int
}

func (s *AISiteTaskService) runTemplateWebsiteTask(taskID string) {
	taskValue, ok := aiSiteProjectInfoTasks.Load(taskID)
	if !ok {
		return
	}
	task := taskValue.(*aiSiteProjectInfoTask)

	task.mu.Lock()
	task.Status = aiSiteTaskStatusRunning
	task.Message = "模板建站：读取模板文件"
	task.UpdatedAt = time.Now()
	applicationID := task.ApplicationID
	templateID := task.TemplateID
	req := task.Request
	var projectInfo *systemReq.AISiteProjectInfoResponse
	if task.Result != nil {
		projectInfo = task.Result.ProjectInfo
		task.Result.Stage = "template_fetch"
	} else {
		task.Result = &systemReq.AISiteTaskResult{Stage: "template_fetch"}
	}
	task.mu.Unlock()

	if applicationID != 0 && global.GVA_DB != nil {
		_ = global.GVA_DB.Model(&systemModel.GeoAISiteApplication{}).
			Where("id = ?", applicationID).
			Update("status", systemModel.AISiteApplicationStatusWebsiteGenerating).Error
	}

	ctx, cancel := context.WithTimeout(context.Background(), aiSiteTemplateFillTimeout)
	defer cancel()

	var template systemModel.GeoHTMLTemplate
	if err := global.GVA_DB.WithContext(ctx).Where("id = ? AND status = ?", templateID, systemModel.HTMLTemplateStatusEnabled).First(&template).Error; err != nil {
		s.failTemplateWebsiteTask(task, applicationID, fmt.Errorf("模板不存在或不可用: %w", err))
		return
	}

	htmlText, err := fetchAISiteTemplateText(ctx, template.HTMLURL)
	if err != nil {
		s.failTemplateWebsiteTask(task, applicationID, fmt.Errorf("读取模板 HTML 失败: %w", err))
		return
	}
	jsonText, err := fetchAISiteTemplateText(ctx, template.JSONURL)
	if err != nil {
		s.failTemplateWebsiteTask(task, applicationID, fmt.Errorf("读取模板 JSON 失败: %w", err))
		return
	}

	var templateJSON map[string]any
	if err := json.Unmarshal([]byte(jsonText), &templateJSON); err != nil {
		s.failTemplateWebsiteTask(task, applicationID, fmt.Errorf("解析模板 JSON 失败: %w", err))
		return
	}
	base64ImageCache := make(map[string]string)
	normalizedJSON, err := normalizeAISiteTemplateBase64Images(applicationID, templateJSON, base64ImageCache)
	if err != nil {
		s.failTemplateWebsiteTask(task, applicationID, fmt.Errorf("上传模板 JSON 内联图片失败: %w", err))
		return
	}
	if typed, ok := normalizedJSON.(map[string]any); ok {
		templateJSON = typed
	}
	htmlText, err = normalizeAISiteTemplateHTMLBase64Images(applicationID, htmlText, base64ImageCache)
	if err != nil {
		s.failTemplateWebsiteTask(task, applicationID, fmt.Errorf("上传模板 HTML 内联图片失败: %w", err))
		return
	}
	if err := ensureAISiteTemplateReplaceableTexts(htmlText, templateJSON); err != nil {
		s.failTemplateWebsiteTask(task, applicationID, fmt.Errorf("抽取模板 HTML 文本节点失败: %w", err))
		return
	}

	task.mu.Lock()
	task.Message = "模板建站：填充模板 JSON"
	task.Result.Stage = "template_json"
	task.UpdatedAt = time.Now()
	task.mu.Unlock()

	filledJSON, err := fillAISiteTemplateJSON(ctx, applicationID, req, projectInfo, templateJSON, func(current, total int, name string) {
		task.mu.Lock()
		task.Message = fmt.Sprintf("模板建站：填充模板 JSON（%d/%d %s）", current, total, name)
		task.UpdatedAt = time.Now()
		task.mu.Unlock()
	})
	if err != nil {
		s.failTemplateWebsiteTask(task, applicationID, err)
		return
	}
	filledJSONBytes, err := json.MarshalIndent(filledJSON, "", "  ")
	if err != nil {
		s.failTemplateWebsiteTask(task, applicationID, fmt.Errorf("序列化模板 JSON 失败: %w", err))
		return
	}

	jsonURL, err := uploadAISiteArtifactToOSS(applicationID, "index.json", string(filledJSONBytes))
	if err != nil {
		s.failTemplateWebsiteTask(task, applicationID, fmt.Errorf("上传模板 JSON 失败: %w", err))
		return
	}
	renderedHTML, err := renderAISiteTemplateStaticHTML(htmlText, filledJSON)
	if err != nil {
		s.failTemplateWebsiteTask(task, applicationID, fmt.Errorf("静态渲染模板 HTML 失败: %w", err))
		return
	}

	resultPayload := map[string]any{
		"taskId":      taskID,
		"stage":       "template_website",
		"templateId":  templateID,
		"template":    template,
		"jsonUrl":     jsonURL,
		"projectInfo": projectInfo,
		"schema":      filledJSON,
	}
	resultBytes, err := json.MarshalIndent(resultPayload, "", "  ")
	if err != nil {
		s.failTemplateWebsiteTask(task, applicationID, fmt.Errorf("序列化模板结果失败: %w", err))
		return
	}

	htmlURL, err := uploadAISiteArtifactToOSS(applicationID, "index.html", renderedHTML)
	if err != nil {
		s.failTemplateWebsiteTask(task, applicationID, fmt.Errorf("上传模板 HTML 失败: %w", err))
		return
	}
	resultURL, err := uploadAISiteArtifactToOSS(applicationID, "result.json", string(resultBytes))
	if err != nil {
		s.failTemplateWebsiteTask(task, applicationID, fmt.Errorf("上传模板 result.json 失败: %w", err))
		return
	}
	if global.GVA_DB != nil {
		if err := global.GVA_DB.Model(&systemModel.GeoAISiteApplication{}).
			Where("id = ?", applicationID).
			Updates(map[string]any{
				"html_url":   htmlURL,
				"schema_url": jsonURL,
				"result_url": resultURL,
				"status":     systemModel.AISiteApplicationStatusSucceeded,
			}).Error; err != nil {
			s.failTemplateWebsiteTask(task, applicationID, fmt.Errorf("更新模板建站应用记录失败: %w", err))
			return
		}
	}

	var schemaMap map[string]any
	_ = json.Unmarshal(filledJSONBytes, &schemaMap)
	task.mu.Lock()
	if task.Result == nil {
		task.Result = &systemReq.AISiteTaskResult{}
	}
	task.Result.Stage = "template_website"
	task.Result.Website = &systemReq.AISiteGenerateResponse{
		Content:    renderedHTML,
		IndexHTML:  renderedHTML,
		Schema:     schemaMap,
		SchemaText: string(filledJSONBytes),
	}
	task.Status = aiSiteTaskStatusSucceeded
	task.Message = "模板建站生成成功"
	task.UpdatedAt = time.Now()
	task.mu.Unlock()
}

func (s *AISiteTaskService) failTemplateWebsiteTask(task *aiSiteProjectInfoTask, applicationID uint, err error) {
	task.mu.Lock()
	task.Status = aiSiteTaskStatusFailed
	task.Message = err.Error()
	task.UpdatedAt = time.Now()
	task.mu.Unlock()
	if applicationID != 0 && global.GVA_DB != nil {
		_ = global.GVA_DB.Model(&systemModel.GeoAISiteApplication{}).
			Where("id = ?", applicationID).
			Update("status", systemModel.AISiteApplicationStatusFailed).Error
	}
	if global.GVA_LOG != nil {
		global.GVA_LOG.Error("模板建站任务失败", zap.Uint("applicationId", applicationID), zap.Error(err))
	}
}

func fetchAISiteTemplateText(ctx context.Context, rawURL string) (string, error) {
	rawURL = strings.TrimSpace(rawURL)
	if rawURL == "" {
		return "", fmt.Errorf("URL 为空")
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, rawURL, nil)
	if err != nil {
		return "", err
	}
	resp, err := (&http.Client{Timeout: 90 * time.Second}).Do(req)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return "", fmt.Errorf("HTTP %d", resp.StatusCode)
	}
	data, err := io.ReadAll(io.LimitReader(resp.Body, 20<<20))
	if err != nil {
		return "", err
	}
	return string(data), nil
}

func fillAISiteTemplateJSON(ctx context.Context, applicationID uint, req systemReq.AISiteProjectInfoRequest, projectInfo *systemReq.AISiteProjectInfoResponse, root map[string]any, onProgress func(current, total int, name string)) (map[string]any, error) {
	chunks := buildAISiteTemplateJSONChunks(root)
	projectContext := buildAISiteTemplateProjectContext(req, projectInfo)

	var cacheMu sync.Mutex
	base64ImageCache := make(map[string]string)

	type chunkResult struct {
		chunk  aiSiteTemplateJSONChunk
		filled any
	}
	results := make([]chunkResult, len(chunks))

	var progressMu sync.Mutex
	done := 0

	g, gctx := errgroup.WithContext(ctx)
	for i, chunk := range chunks {
		i, chunk := i, chunk
		g.Go(func() error {
			filled, err := fillAISiteTemplateJSONChunk(gctx, applicationID, req, projectContext, chunk, base64ImageCache, &cacheMu)
			if err != nil {
				return fmt.Errorf("填充模板 JSON 片段 %s 失败: %w", chunk.Name, err)
			}
			results[i] = chunkResult{chunk, filled}
			if onProgress != nil {
				progressMu.Lock()
				done++
				onProgress(done, len(chunks), chunk.Name)
				progressMu.Unlock()
			}
			return nil
		})
	}
	if err := g.Wait(); err != nil {
		return nil, err
	}

	for _, r := range results {
		if r.filled == nil {
			continue
		}
		filled := restoreAISiteTemplateStructuralFields(r.chunk.Value, r.filled)
		if r.chunk.HasArrayRange {
			setAISiteTemplateJSONArrayRange(root, r.chunk.Path, r.chunk.ArrayStart, r.chunk.ArrayEnd, filled)
		} else {
			setAISiteTemplateJSONPath(root, r.chunk.Path, filled)
		}
	}
	return root, nil
}

func buildAISiteTemplateJSONChunks(root map[string]any) []aiSiteTemplateJSONChunk {
	var chunks []aiSiteTemplateJSONChunk
	if value, ok := getAISiteTemplateJSONPath(root, []any{"schema", "siteInfo"}); ok {
		chunks = append(chunks, aiSiteTemplateJSONChunk{Name: "schema.siteInfo", Path: []any{"schema", "siteInfo"}, Value: value})
	}
	if value, ok := getAISiteTemplateJSONPath(root, []any{"schema", "navigation"}); ok {
		chunks = append(chunks, aiSiteTemplateJSONChunk{Name: "schema.navigation", Path: []any{"schema", "navigation"}, Value: value})
	}
	if value, ok := getAISiteTemplateJSONPath(root, []any{"schema", "assets"}); ok {
		chunks = append(chunks, aiSiteTemplateJSONChunk{Name: "schema.assets", Path: []any{"schema", "assets"}, Value: value})
	}
	if sections, ok := getAISiteTemplateJSONPath(root, []any{"schema", "sections"}); ok {
		if items, ok := sections.([]any); ok {
			for i, section := range items {
				name := fmt.Sprintf("schema.sections[%d]", i)
				if sectionMap, ok := section.(map[string]any); ok {
					if id := strings.TrimSpace(stringValue(sectionMap["id"])); id != "" {
						name += "." + id
					}
				}
				chunks = append(chunks, aiSiteTemplateJSONChunk{Name: name, Path: []any{"schema", "sections", i}, Value: section})
			}
		}
	}
	chunks = append(chunks, buildAISiteTemplateReplaceableDataChunks(root)...)
	if len(chunks) == 0 {
		chunks = buildGenericAISiteTemplateJSONChunks(root, nil, "root", 0)
	}
	return chunks
}

func ensureAISiteTemplateReplaceableTexts(htmlText string, root map[string]any) error {
	if root == nil || strings.TrimSpace(htmlText) == "" {
		return nil
	}

	replaceableData, _ := root["replaceableData"].(map[string]any)
	if replaceableData == nil {
		replaceableData = make(map[string]any)
		root["replaceableData"] = replaceableData
	}

	existingItems := toAISiteTemplateItemList(replaceableData["texts"])
	existingPaths := make(map[string]struct{}, len(existingItems))
	for _, item := range existingItems {
		path, _ := item["path"].(string)
		if strings.TrimSpace(path) != "" {
			existingPaths[path] = struct{}{}
		}
	}

	extracted, err := extractAISiteTemplateTexts(htmlText, existingPaths)
	if err != nil {
		return err
	}
	if len(extracted) == 0 {
		return nil
	}

	merged := make([]any, 0, len(existingItems)+len(extracted))
	for _, item := range existingItems {
		merged = append(merged, item)
	}
	for _, item := range extracted {
		merged = append(merged, item)
	}
	replaceableData["texts"] = merged
	return nil
}

func buildAISiteTemplateReplaceableDataChunks(root map[string]any) []aiSiteTemplateJSONChunk {
	var chunks []aiSiteTemplateJSONChunk
	if value, ok := root["pageMeta"]; ok && !isAISiteTemplateEmptyJSONValue(value) {
		chunks = append(chunks, buildGenericAISiteTemplateJSONChunks(value, []any{"pageMeta"}, "pageMeta", 0)...)
	}
	replaceableData, ok := root["replaceableData"].(map[string]any)
	if !ok {
		return chunks
	}
	for _, key := range aiSiteTemplateReplaceableDataKeys {
		value, ok := replaceableData[key]
		if !ok || isAISiteTemplateEmptyJSONValue(value) {
			continue
		}
		path := []any{"replaceableData", key}
		name := "replaceableData." + key
		chunks = append(chunks, buildGenericAISiteTemplateJSONChunks(value, path, name, 0)...)
	}
	return chunks
}

func fillAISiteTemplateJSONChunk(ctx context.Context, applicationID uint, req systemReq.AISiteProjectInfoRequest, projectContext string, chunk aiSiteTemplateJSONChunk, base64ImageCache map[string]string, cacheMu *sync.Mutex) (any, error) {
	// texts chunk 特化：只把 text 字符串数组发给 LLM，path/tag 等结构字段在 Go 端回填。
	// 原 chunk 一条 item 的 path 长达 ~120 字符，整个 chunk 的 path 字符占 70% 以上的 token。
	// 把 path/tag 从 LLM 输入输出中剥离，可以把 token 用量压到原来的 1/3 左右，
	// 避免 8192 输出 token 上限被打满后 LLM 原样返回原文。
	if strings.HasPrefix(chunk.Name, "replaceableData.texts") {
		if filled, ok, err := fillAISiteTemplateTextsChunk(ctx, req, projectContext, chunk); ok {
			return filled, err
		}
	}

	raw, err := json.MarshalIndent(chunk.Value, "", "  ")
	if err != nil {
		return nil, err
	}
	prompt := buildAISiteTemplateFillPrompt(projectContext, chunk.Name, string(raw), req.Urls)
	output := ""
	if shouldUseAISiteTemplateChunkMultimodal(req.Urls, chunk.Name, string(raw)) {
		release, err := acquireAISiteLLMSlot(ctx)
		if err != nil {
			return nil, err
		}
		result, err := callAISiteConversationMultimodalLLM(ctx, req.Model, "你是严格的 JSON 模板字段填充器。", prompt, req.Urls, "", 8192, 0.1)
		release()
		if err != nil {
			return nil, err
		}
		output = result.Output
	} else {
		apiKey := strings.TrimSpace(global.GVA_CONFIG.provider_model_placeholder)
		if apiKey == "" {
			return nil, fmt.Errorf("provider_model_placeholder 未配置")
		}
		modelName := (&AISiteService{}).resolveModel(req.Model)
		client := arkruntime.NewClientWithApiKey(apiKey, arkruntime.WithBaseUrl("https://your-llm-endpoint.example.com/v1"))
		resp, err := createAISiteResponses(ctx, client, &responses.ResponsesRequest{
			Model: modelName,
			Input: &responses.ResponsesInput{Union: &responses.ResponsesInput_StringValue{
				StringValue: prompt,
			}},
			Instructions:    volcengine.String("你是严格的 JSON 模板字段填充器。只返回一个合法 JSON 值，不要输出 Markdown、解释、代码块。"),
			MaxOutputTokens: volcengine.Int64(8192),
			Temperature:     volcengine.Float64(0.1),
		})
		if err != nil {
			return nil, err
		}
		rawResp, _ := json.Marshal(resp)
		var rawMap map[string]any
		_ = json.Unmarshal(rawResp, &rawMap)
		output = extractResponseText(rawMap)
	}
	var filled any
	jsonText := extractJSONBlock(output)
	if jsonText == "" {
		jsonText = output
	}
	dec := json.NewDecoder(bytes.NewReader([]byte(jsonText)))
	dec.UseNumber()
	if err := dec.Decode(&filled); err != nil {
		return nil, fmt.Errorf("LLM 返回不是合法 JSON: %w", err)
	}
	return normalizeAISiteTemplateBase64Images(applicationID, filled, base64ImageCache, cacheMu)
}

// fillAISiteTemplateTextsChunk 专门处理 replaceableData.texts chunk：
// 只把 text 字符串数组发给 LLM，path/tag 等结构字段在 Go 端按位置回填，
// 避免 path 占满 token 导致 LLM 原样返回原文。
func fillAISiteTemplateTextsChunk(ctx context.Context, req systemReq.AISiteProjectInfoRequest, projectContext string, chunk aiSiteTemplateJSONChunk) (any, bool, error) {
	items := toAISiteTemplateItemList(chunk.Value)
	if len(items) == 0 {
		return nil, false, nil
	}

	// 提取纯文本数组
	origTexts := make([]string, len(items))
	for i, item := range items {
		origTexts[i], _ = item["text"].(string)
	}

	textsJSON, _ := json.Marshal(origTexts)
	prompt := buildAISiteTemplateFillPrompt(projectContext, chunk.Name, string(textsJSON), req.Urls)

	apiKey := strings.TrimSpace(global.GVA_CONFIG.provider_model_placeholder)
	if apiKey == "" {
		return nil, false, fmt.Errorf("provider_model_placeholder 未配置")
	}
	modelName := (&AISiteService{}).resolveModel(req.Model)
	client := arkruntime.NewClientWithApiKey(apiKey, arkruntime.WithBaseUrl("https://your-llm-endpoint.example.com/v1"))
	resp, err := createAISiteResponses(ctx, client, &responses.ResponsesRequest{
		Model: modelName,
		Input: &responses.ResponsesInput{Union: &responses.ResponsesInput_StringValue{
			StringValue: prompt,
		}},
		Instructions:    volcengine.String("你是严格的 JSON 翻译器。只返回一个合法 JSON 字符串数组，长度必须与输入完全一致，不要输出 Markdown、解释、代码块。"),
		MaxOutputTokens: volcengine.Int64(8192),
		Temperature:     volcengine.Float64(0.1),
	})
	if err != nil {
		return nil, false, err
	}
	rawResp, _ := json.Marshal(resp)
	var rawMap map[string]any
	_ = json.Unmarshal(rawResp, &rawMap)
	output := extractResponseText(rawMap)

	jsonText := extractJSONBlock(output)
	if jsonText == "" {
		jsonText = output
	}
	var filledTexts []any
	dec := json.NewDecoder(bytes.NewReader([]byte(jsonText)))
	dec.UseNumber()
	if err := dec.Decode(&filledTexts); err != nil {
		return nil, false, nil // 解析失败降级到通用逻辑
	}

	// 按位置把翻译后的 text 写回原 item，path/tag 等字段保持不变
	result := make([]any, len(items))
	for i, item := range items {
		newItem := make(map[string]any, len(item))
		for k, v := range item {
			newItem[k] = v
		}
		if i < len(filledTexts) {
			if s, ok := filledTexts[i].(string); ok && s != "" {
				newItem["text"] = s
			}
		}
		result[i] = newItem
	}
	return result, true, nil
}

func buildGenericAISiteTemplateJSONChunks(value any, path []any, name string, depth int) []aiSiteTemplateJSONChunk {
	if depth > 8 {
		return maybeBuildAISiteTemplateLeafChunk(value, path, name)
	}
	if isAISiteTemplateSmallJSONValue(value) {
		return []aiSiteTemplateJSONChunk{{Name: name, Path: path, Value: value}}
	}

	switch typed := value.(type) {
	case map[string]any:
		keys := make([]string, 0, len(typed))
		for key := range typed {
			if _, skip := aiSiteTemplateLLMSkipKeys[key]; skip {
				continue
			}
			keys = append(keys, key)
		}
		sort.Strings(keys)
		var chunks []aiSiteTemplateJSONChunk
		for _, key := range keys {
			childName := name + "." + key
			chunks = append(chunks, buildGenericAISiteTemplateJSONChunks(typed[key], append(append([]any{}, path...), key), childName, depth+1)...)
		}
		return chunks
	case []any:
		if chunks := buildAISiteTemplateJSONArrayChunks(typed, path, name); len(chunks) > 0 {
			return chunks
		}
		var chunks []aiSiteTemplateJSONChunk
		for i, item := range typed {
			childName := fmt.Sprintf("%s[%d]", name, i)
			chunks = append(chunks, buildGenericAISiteTemplateJSONChunks(item, append(append([]any{}, path...), i), childName, depth+1)...)
		}
		return chunks
	default:
		return maybeBuildAISiteTemplateLeafChunk(value, path, name)
	}
}

func buildAISiteTemplateJSONArrayChunks(items []any, path []any, name string) []aiSiteTemplateJSONChunk {
	if len(items) == 0 || isAISiteTemplateSmallJSONValue(items) {
		return []aiSiteTemplateJSONChunk{{Name: name, Path: path, Value: items}}
	}

	var chunks []aiSiteTemplateJSONChunk
	var batch []any
	batchStart := 0
	flush := func(end int) {
		if len(batch) == 0 {
			return
		}
		chunks = append(chunks, aiSiteTemplateJSONChunk{
			Name:          fmt.Sprintf("%s[%d:%d]", name, batchStart, end),
			Path:          path,
			Value:         append([]any{}, batch...),
			HasArrayRange: true,
			ArrayStart:    batchStart,
			ArrayEnd:      end,
		})
		batch = nil
	}

	for i, item := range items {
		if !isAISiteTemplateSmallJSONValue(item) {
			flush(i)
			childName := fmt.Sprintf("%s[%d]", name, i)
			chunks = append(chunks, buildGenericAISiteTemplateJSONChunks(item, append(append([]any{}, path...), i), childName, 0)...)
			batchStart = i + 1
			continue
		}
		candidate := append(append([]any{}, batch...), item)
		if len(batch) > 0 && !isAISiteTemplateSmallJSONValue(candidate) {
			flush(i)
			batchStart = i
			batch = []any{item}
			continue
		}
		if len(batch) == 0 {
			batchStart = i
		}
		batch = append(batch, item)
	}
	flush(len(items))
	return chunks
}

func maybeBuildAISiteTemplateLeafChunk(value any, path []any, name string) []aiSiteTemplateJSONChunk {
	if isAISiteTemplateSmallJSONValue(value) {
		return []aiSiteTemplateJSONChunk{{Name: name, Path: path, Value: value}}
	}
	return nil
}

func isAISiteTemplateSmallJSONValue(value any) bool {
	raw, err := json.Marshal(value)
	if err != nil {
		return false
	}
	return len(raw) <= aiSiteTemplateChunkMaxChars
}

func isAISiteTemplateEmptyJSONValue(value any) bool {
	switch typed := value.(type) {
	case nil:
		return true
	case string:
		return strings.TrimSpace(typed) == ""
	case []any:
		return len(typed) == 0
	case map[string]any:
		return len(typed) == 0
	default:
		return false
	}
}

func shouldUseAISiteTemplateChunkMultimodal(urls []string, chunkName string, chunkJSON string) bool {
	if !hasAISiteConversationImageURLs(urls) {
		return false
	}
	if len(chunkJSON) > 6000 {
		return false
	}
	name := strings.ToLower(chunkName)
	if strings.Contains(name, "asset") ||
		strings.Contains(name, "image") ||
		strings.Contains(name, "media") ||
		strings.Contains(name, "gallery") ||
		strings.Contains(name, "hero") ||
		strings.Contains(name, "banner") {
		return true
	}
	lowerJSON := strings.ToLower(chunkJSON)
	return strings.Contains(lowerJSON, "image") ||
		strings.Contains(lowerJSON, "img") ||
		strings.Contains(lowerJSON, "photo") ||
		strings.Contains(lowerJSON, "picture") ||
		strings.Contains(lowerJSON, "background")
}

func buildAISiteTemplateFillPrompt(projectContext, chunkName, chunkJSON string, urls []string) string {
	var builder strings.Builder
	builder.WriteString("请根据项目信息填充模板 JSON 片段。必须保持原 JSON 结构、字段名、数组长度和对象层级，除非字段本身是文本、图片、联系方式、导航名称、按钮文案、SEO 信息或业务内容。\n")
	builder.WriteString("只替换 JSON 片段里的业务内容值；不要修改 CSS、选择器、class、id、path、tag、domId、classId、style、styleTokens、cssRules、runtimeData、validation 等结构或样式定位字段。\n")
	builder.WriteString("不要新增解释字段；不要输出 Markdown；不要输出 base64 图片或 data:image；模板自带图片 URL 保持不变。\n")
	builder.WriteString("如果某个字段是空图片占位且没有合适用户图片，可以保持空字符串。\n")
	builder.WriteString("所有文案内容（标题、描述、按钮文字、导航名称等）必须使用中文，不得保留模板原有语言的占位文案。\n")
	if strings.HasPrefix(chunkName, "replaceableData.texts") {
		builder.WriteString("当前片段是页面文本节点列表，每个 item 的 \"text\" 字段都是页面可见文字，必须全部替换为符合项目信息的中文内容，不得保留任何英文原文。\n")
	}
	builder.WriteString("\n")
	builder.WriteString("项目信息：\n")
	builder.WriteString(truncateAISiteTemplateText(projectContext, aiSiteTemplateProjectContextMaxChars))
	if len(compactStrings(urls)) > 0 {
		builder.WriteString("\n\n用户提供的素材 URL：\n")
		for _, u := range compactStrings(urls) {
			builder.WriteString("- ")
			builder.WriteString(u)
			builder.WriteString("\n")
		}
	}
	builder.WriteString("\n\n当前 JSON 片段路径：")
	builder.WriteString(chunkName)
	builder.WriteString("\n当前 JSON 片段：\n")
	builder.WriteString(chunkJSON)
	builder.WriteString("\n\n请只返回填充后的这个 JSON 片段。")
	return builder.String()
}

func buildAISiteTemplateProjectContext(req systemReq.AISiteProjectInfoRequest, projectInfo *systemReq.AISiteProjectInfoResponse) string {
	var builder strings.Builder
	if content := strings.TrimSpace(req.Content); content != "" {
		builder.WriteString("用户原始输入：\n")
		builder.WriteString(content)
		builder.WriteString("\n\n")
	}
	if projectInfo != nil {
		if projectInfo.Content != "" {
			builder.WriteString("项目分析原文：\n")
			builder.WriteString(projectInfo.Content)
			builder.WriteString("\n\n")
		}
		if len(projectInfo.ProjectInfo) > 0 {
			builder.WriteString("结构化项目信息：\n")
			for _, item := range projectInfo.ProjectInfo {
				builder.WriteString("- ")
				builder.WriteString(item.Label)
				builder.WriteString("：")
				builder.WriteString(item.Value)
				builder.WriteString("\n")
			}
		}
		if len(projectInfo.AutoPlan.NavigationItems) > 0 {
			builder.WriteString("\n建议导航：")
			builder.WriteString(strings.Join(projectInfo.AutoPlan.NavigationItems, "、"))
			builder.WriteString("\n")
		}
	}
	return truncateAISiteTemplateText(strings.TrimSpace(builder.String()), aiSiteTemplateProjectContextMaxChars)
}

func truncateAISiteTemplateText(value string, limit int) string {
	value = strings.TrimSpace(value)
	if limit <= 0 || len(value) <= limit {
		return value
	}
	return value[:limit] + "\n...（已截断）"
}

func normalizeAISiteTemplateBase64Images(applicationID uint, value any, cache map[string]string, cacheMu ...*sync.Mutex) (any, error) {
	var mu *sync.Mutex
	if len(cacheMu) > 0 {
		mu = cacheMu[0]
	}
	switch typed := value.(type) {
	case map[string]any:
		for key, item := range typed {
			normalized, err := normalizeAISiteTemplateBase64Images(applicationID, item, cache, mu)
			if err != nil {
				return nil, err
			}
			typed[key] = normalized
		}
		return typed, nil
	case []any:
		for i, item := range typed {
			normalized, err := normalizeAISiteTemplateBase64Images(applicationID, item, cache, mu)
			if err != nil {
				return nil, err
			}
			typed[i] = normalized
		}
		return typed, nil
	case string:
		return replaceAISiteTemplateBase64Images(applicationID, typed, cache, mu)
	default:
		return typed, nil
	}
}

func normalizeAISiteTemplateHTMLBase64Images(applicationID uint, html string, cache map[string]string) (string, error) {
	return replaceAISiteTemplateBase64Images(applicationID, html, cache, nil)
}

func replaceAISiteTemplateBase64Images(applicationID uint, value string, cache map[string]string, mu *sync.Mutex) (string, error) {
	if !strings.Contains(value, "data:image/") || !strings.Contains(value, ";base64,") {
		return value, nil
	}
	var replaceErr error
	result := aiSiteTemplateDataImageRE.ReplaceAllStringFunc(value, func(match string) string {
		if replaceErr != nil {
			return match
		}
		url, err := uploadAISiteTemplateBase64Image(applicationID, match, cache, mu)
		if err != nil {
			replaceErr = err
			return match
		}
		return url
	})
	if replaceErr != nil {
		return "", replaceErr
	}
	return result, nil
}

func uploadAISiteTemplateBase64Image(applicationID uint, dataURI string, cache map[string]string, mu *sync.Mutex) (string, error) {
	if cache == nil {
		cache = make(map[string]string)
	}
	if mu != nil {
		mu.Lock()
		cached := cache[dataURI]
		mu.Unlock()
		if cached != "" {
			return cached, nil
		}
	} else if cached := cache[dataURI]; cached != "" {
		return cached, nil
	}
	matches := aiSiteTemplateDataImageRE.FindStringSubmatch(dataURI)
	if len(matches) != 3 {
		return "", fmt.Errorf("无效的 data:image base64")
	}
	mimeSubType := strings.ToLower(strings.TrimSpace(matches[1]))
	base64Content := removeAISiteTemplateBase64Whitespace(matches[2])
	imageBytes, err := base64.StdEncoding.DecodeString(base64Content)
	if err != nil {
		return "", fmt.Errorf("解析 base64 图片失败: %w", err)
	}
	hash := sha256.Sum256(imageBytes)
	filename := joinOSSPath("template-assets", hex.EncodeToString(hash[:])+"."+aisiteTemplateImageExtension(mimeSubType))
	url, err := uploadAISiteBinaryArtifactToOSS(applicationID, filename, imageBytes)
	if err != nil {
		return "", err
	}
	if mu != nil {
		mu.Lock()
		cache[dataURI] = url
		mu.Unlock()
	} else {
		cache[dataURI] = url
	}
	return url, nil
}

func removeAISiteTemplateBase64Whitespace(value string) string {
	replacer := strings.NewReplacer("\n", "", "\r", "", "\t", "", " ", "")
	return replacer.Replace(value)
}

func aisiteTemplateImageExtension(mimeSubType string) string {
	switch mimeSubType {
	case "jpeg", "jpg":
		return "jpg"
	case "png":
		return "png"
	case "webp":
		return "webp"
	case "gif":
		return "gif"
	case "svg+xml", "svg":
		return "svg"
	default:
		return "img"
	}
}

func renderAISiteTemplateHTML(templateHTML, oldJSONURL, newJSONURL string) string {
	html := templateHTML
	if strings.TrimSpace(oldJSONURL) != "" {
		html = strings.ReplaceAll(html, oldJSONURL, newJSONURL)
	}
	replacements := map[string]string{
		`"index.json"`:   `"` + newJSONURL + `"`,
		`'index.json'`:   `'` + newJSONURL + `'`,
		`"./index.json"`: `"` + newJSONURL + `"`,
		`'./index.json'`: `'` + newJSONURL + `'`,
	}
	for oldValue, newValue := range replacements {
		html = strings.ReplaceAll(html, oldValue, newValue)
	}
	return html
}

func getAISiteTemplateJSONPath(root any, path []any) (any, bool) {
	current := root
	for _, item := range path {
		switch key := item.(type) {
		case string:
			obj, ok := current.(map[string]any)
			if !ok {
				return nil, false
			}
			current, ok = obj[key]
			if !ok {
				return nil, false
			}
		case int:
			arr, ok := current.([]any)
			if !ok || key < 0 || key >= len(arr) {
				return nil, false
			}
			current = arr[key]
		}
	}
	return current, true
}

func setAISiteTemplateJSONPath(root any, path []any, value any) {
	if len(path) == 0 {
		if dst, ok := root.(map[string]any); ok {
			if src, ok := value.(map[string]any); ok {
				for k, v := range src {
					dst[k] = v
				}
			}
		}
		return
	}
	current := root
	for i, item := range path {
		last := i == len(path)-1
		switch key := item.(type) {
		case string:
			obj, ok := current.(map[string]any)
			if !ok {
				return
			}
			if last {
				obj[key] = value
				return
			}
			current = obj[key]
		case int:
			arr, ok := current.([]any)
			if !ok || key < 0 || key >= len(arr) {
				return
			}
			if last {
				arr[key] = value
				return
			}
			current = arr[key]
		}
	}
}

func setAISiteTemplateJSONArrayRange(root any, path []any, start, end int, value any) {
	current, ok := getAISiteTemplateJSONPath(root, path)
	if !ok {
		return
	}
	arr, ok := current.([]any)
	if !ok || start < 0 || end < start || end > len(arr) {
		return
	}
	values, ok := value.([]any)
	if !ok {
		return
	}
	for i := start; i < end && i-start < len(values); i++ {
		arr[i] = values[i-start]
	}
}
