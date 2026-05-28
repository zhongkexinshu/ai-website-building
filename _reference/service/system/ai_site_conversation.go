package system

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"time"

	"github.com/flipped-aurora/gin-vue-admin/server/global"
	systemModel "github.com/flipped-aurora/gin-vue-admin/server/model/system"
	systemReq "github.com/flipped-aurora/gin-vue-admin/server/model/system/request"
	"github.com/flipped-aurora/gin-vue-admin/server/utils/upload"
	"github.com/volcengine/volcengine-go-sdk/service/arkruntime"
	arkmodel "github.com/volcengine/volcengine-go-sdk/service/arkruntime/model"
	"github.com/volcengine/volcengine-go-sdk/service/arkruntime/model/responses"
	"github.com/volcengine/volcengine-go-sdk/volcengine"
	"gorm.io/datatypes"
)

const aiSiteConversationModifyTimeout = 8 * time.Minute

var aiSiteConversationCancelers sync.Map

type aiSiteHTMLConversationOutput struct {
	IndexHTML    string          `json:"indexHtml"`
	Schema       json.RawMessage `json:"schema"`
	InputSummary string          `json:"inputSummary"`
}

type aiSiteHTMLSectionConversationOutput struct {
	HTMLFragment  string          `json:"htmlFragment"`
	SchemaSection json.RawMessage `json:"schemaSection"`
	InputSummary  string          `json:"inputSummary"`
}

type aiSiteConversationRunResult struct {
	Output                string
	LLMResponseID         string
	LLMPreviousResponseID string
	LLMModel              string
}

type aiSiteConversationTarget struct {
	SectionID string
	Name      string
	Title     string
	Summary   string
}

func (s *AISiteTaskService) ModifyAISiteConversation(ctx context.Context, req systemReq.AISiteConversationModifyRequest) (systemReq.AISiteConversationModifyResponse, error) {
	if global.GVA_DB == nil {
		return systemReq.AISiteConversationModifyResponse{}, fmt.Errorf("数据库未初始化")
	}
	if req.ID == 0 {
		return systemReq.AISiteConversationModifyResponse{}, fmt.Errorf("id 不能为空")
	}
	typ := strings.ToLower(strings.TrimSpace(req.Type))
	if typ != systemModel.GeoAISiteConversationTypePRD && typ != systemModel.GeoAISiteConversationTypeHTML {
		return systemReq.AISiteConversationModifyResponse{}, fmt.Errorf("type 只能是 prd 或 html")
	}
	input := strings.TrimSpace(req.InputContent)
	if input == "" {
		return systemReq.AISiteConversationModifyResponse{}, fmt.Errorf("inputContent 不能为空")
	}

	var app systemModel.GeoAISiteApplication
	if err := global.GVA_DB.Where("id = ?", req.ID).First(&app).Error; err != nil {
		return systemReq.AISiteConversationModifyResponse{}, fmt.Errorf("查询应用记录失败: %w", err)
	}

	urls := compactStrings(req.URLs)
	previousResponseID := ""
	if !hasAISiteConversationImageURLs(urls) {
		previousResponseID = findLatestAISiteConversationLLMResponseID(ctx, req.ID, typ)
	}
	urlsJSON, err := json.Marshal(urls)
	if err != nil {
		return systemReq.AISiteConversationModifyResponse{}, fmt.Errorf("序列化 urls 失败: %w", err)
	}
	record := systemModel.GeoAISiteConversation{
		ApplicationID:         req.ID,
		Type:                  typ,
		InputContent:          input,
		InputFiles:            datatypes.JSON(urlsJSON),
		URLs:                  datatypes.JSON(urlsJSON),
		InputSummary:          summarizeAISiteConversationInput(input),
		Status:                systemModel.GeoAISiteConversationStatusRunning,
		Message:               "AI修改中",
		LLMPreviousResponseID: previousResponseID,
	}
	if err := global.GVA_DB.Create(&record).Error; err != nil {
		return systemReq.AISiteConversationModifyResponse{}, fmt.Errorf("创建对话记录失败: %w", err)
	}

	go s.runAISiteConversationModification(record.ID, app, typ, input, urls, strings.TrimSpace(req.Model), previousResponseID)

	return systemReq.AISiteConversationModifyResponse{
		ID:                    record.ID,
		ApplicationID:         req.ID,
		Type:                  typ,
		Status:                record.Status,
		Message:               record.Message,
		Done:                  false,
		InputContent:          input,
		URLs:                  urls,
		InputSummary:          record.InputSummary,
		LLMPreviousResponseID: previousResponseID,
		PRDURL:                app.PRDURL,
		HtmlURL:               app.HtmlURL,
		ResultURL:             app.ResultURL,
		SchemaURL:             app.SchemaURL,
	}, nil
}

func (s *AISiteTaskService) runAISiteConversationModification(conversationID uint, app systemModel.GeoAISiteApplication, typ, input string, urls []string, model string, previousResponseID string) {
	runCtx, cancel := context.WithTimeout(context.Background(), aiSiteConversationModifyTimeout)
	aiSiteConversationCancelers.Store(conversationID, cancel)
	defer func() {
		aiSiteConversationCancelers.Delete(conversationID)
		cancel()
	}()

	_ = global.GVA_DB.Model(&systemModel.GeoAISiteConversation{}).
		Where("id = ?", conversationID).
		Updates(map[string]any{
			"status":                   systemModel.GeoAISiteConversationStatusRunning,
			"message":                  "AI修改中",
			"llm_previous_response_id": previousResponseID,
		}).Error

	var result aiSiteConversationRunResult
	var err error
	switch typ {
	case systemModel.GeoAISiteConversationTypePRD:
		result, err = s.modifyAISitePRDByConversation(runCtx, app, input, urls, model, previousResponseID)
	case systemModel.GeoAISiteConversationTypeHTML:
		result, err = s.modifyAISiteHTMLByConversation(runCtx, app, input, urls, model, previousResponseID)
	}
	if err != nil {
		status := systemModel.GeoAISiteConversationStatusFailed
		message := err.Error()
		if errors.Is(runCtx.Err(), context.Canceled) || errors.Is(err, context.Canceled) {
			status = systemModel.GeoAISiteConversationStatusCanceled
			message = "已取消"
		}
		_ = global.GVA_DB.Model(&systemModel.GeoAISiteConversation{}).
			Where("id = ?", conversationID).
			Updates(map[string]any{
				"output_content":           "ERROR: " + err.Error(),
				"output_url":               "",
				"input_summary":            summarizeAISiteConversationInput(input),
				"status":                   status,
				"message":                  message,
				"llm_model":                result.LLMModel,
				"llm_response_id":          result.LLMResponseID,
				"llm_previous_response_id": result.LLMPreviousResponseID,
			}).Error
		return
	}
	if errors.Is(runCtx.Err(), context.Canceled) {
		_ = global.GVA_DB.Model(&systemModel.GeoAISiteConversation{}).
			Where("id = ?", conversationID).
			Updates(map[string]any{
				"output_content":           "ERROR: 已取消",
				"output_url":               "",
				"input_summary":            summarizeAISiteConversationInput(input),
				"status":                   systemModel.GeoAISiteConversationStatusCanceled,
				"message":                  "已取消",
				"llm_model":                result.LLMModel,
				"llm_response_id":          result.LLMResponseID,
				"llm_previous_response_id": result.LLMPreviousResponseID,
			}).Error
		return
	}
	if isAISiteConversationCanceledInDB(conversationID) {
		return
	}
	outputURL, err := saveAISiteConversationOutputJSON(app.ID, conversationID, typ, input, urls, result)
	if err != nil {
		_ = global.GVA_DB.Model(&systemModel.GeoAISiteConversation{}).
			Where("id = ?", conversationID).
			Updates(map[string]any{
				"output_content":           "ERROR: " + err.Error(),
				"output_url":               "",
				"input_summary":            summarizeAISiteConversationInput(input),
				"status":                   systemModel.GeoAISiteConversationStatusFailed,
				"message":                  err.Error(),
				"llm_model":                result.LLMModel,
				"llm_response_id":          result.LLMResponseID,
				"llm_previous_response_id": result.LLMPreviousResponseID,
			}).Error
		return
	}
	if errors.Is(runCtx.Err(), context.Canceled) || isAISiteConversationCanceledInDB(conversationID) {
		return
	}

	_ = global.GVA_DB.Model(&systemModel.GeoAISiteConversation{}).
		Where("id = ?", conversationID).
		Updates(map[string]any{
			"output_content":           outputURL,
			"output_url":               outputURL,
			"input_summary":            summarizeAISiteConversationInput(input),
			"status":                   systemModel.GeoAISiteConversationStatusSucceeded,
			"message":                  "修改成功",
			"llm_model":                result.LLMModel,
			"llm_response_id":          result.LLMResponseID,
			"llm_previous_response_id": result.LLMPreviousResponseID,
		}).Error
}

func (s *AISiteTaskService) GetModifyConversationResult(req systemReq.AISiteConversationQueryRequest) (systemReq.AISiteConversationModifyResponse, error) {
	if global.GVA_DB == nil {
		return systemReq.AISiteConversationModifyResponse{}, fmt.Errorf("数据库未初始化")
	}
	if req.ID == 0 {
		return systemReq.AISiteConversationModifyResponse{}, fmt.Errorf("id 不能为空")
	}
	var record systemModel.GeoAISiteConversation
	if err := global.GVA_DB.Where("id = ?", req.ID).First(&record).Error; err != nil {
		return systemReq.AISiteConversationModifyResponse{}, fmt.Errorf("查询对话记录失败: %w", err)
	}
	var app systemModel.GeoAISiteApplication
	_ = global.GVA_DB.Where("id = ?", record.ApplicationID).First(&app).Error
	urls := decodeAISiteConversationURLs(record.URLs)
	outputContent := record.OutputContent
	if record.Status == systemModel.GeoAISiteConversationStatusSucceeded && strings.TrimSpace(record.OutputURL) != "" {
		if payload, err := readAISiteConversationOutputPayload(record.OutputURL); err == nil {
			if value, ok := payload["outputContent"].(string); ok && strings.TrimSpace(value) != "" {
				outputContent = value
			}
		}
	}
	if record.Status == systemModel.GeoAISiteConversationStatusSucceeded {
		outputContent = ensureAISiteConversationDetailOutput(record.Type, outputContent, app)
	}
	return systemReq.AISiteConversationModifyResponse{
		ID:                    record.ID,
		ApplicationID:         record.ApplicationID,
		Type:                  record.Type,
		Status:                record.Status,
		Message:               record.Message,
		Done:                  isAISiteConversationDone(record.Status),
		InputContent:          record.InputContent,
		URLs:                  urls,
		OutputContent:         outputContent,
		OutputURL:             record.OutputURL,
		InputSummary:          record.InputSummary,
		LLMResponseID:         record.LLMResponseID,
		LLMPreviousResponseID: record.LLMPreviousResponseID,
		LLMModel:              record.LLMModel,
		PRDURL:                app.PRDURL,
		HtmlURL:               app.HtmlURL,
		ResultURL:             app.ResultURL,
		SchemaURL:             app.SchemaURL,
	}, nil
}

func (s *AISiteTaskService) CancelModifyConversation(req systemReq.AISiteConversationQueryRequest) (systemReq.AISiteConversationModifyResponse, error) {
	if global.GVA_DB == nil {
		return systemReq.AISiteConversationModifyResponse{}, fmt.Errorf("数据库未初始化")
	}
	if req.ID == 0 {
		return systemReq.AISiteConversationModifyResponse{}, fmt.Errorf("id 不能为空")
	}
	var record systemModel.GeoAISiteConversation
	if err := global.GVA_DB.Where("id = ?", req.ID).First(&record).Error; err != nil {
		return systemReq.AISiteConversationModifyResponse{}, fmt.Errorf("查询对话记录失败: %w", err)
	}
	if record.Status == systemModel.GeoAISiteConversationStatusRunning {
		if value, ok := aiSiteConversationCancelers.Load(req.ID); ok {
			if cancel, ok := value.(context.CancelFunc); ok {
				cancel()
			}
		}
		record.Status = systemModel.GeoAISiteConversationStatusCanceled
		record.Message = "已取消"
		record.OutputContent = "ERROR: 已取消"
		record.OutputURL = ""
		if err := global.GVA_DB.Model(&systemModel.GeoAISiteConversation{}).
			Where("id = ?", req.ID).
			Updates(map[string]any{
				"status":         record.Status,
				"message":        record.Message,
				"output_content": record.OutputContent,
				"output_url":     record.OutputURL,
			}).Error; err != nil {
			return systemReq.AISiteConversationModifyResponse{}, fmt.Errorf("更新取消状态失败: %w", err)
		}
	}
	return systemReq.AISiteConversationModifyResponse{
		ID:                    record.ID,
		ApplicationID:         record.ApplicationID,
		Type:                  record.Type,
		Status:                record.Status,
		Message:               record.Message,
		Done:                  isAISiteConversationDone(record.Status),
		InputContent:          record.InputContent,
		URLs:                  decodeAISiteConversationURLs(record.URLs),
		OutputContent:         record.OutputContent,
		OutputURL:             record.OutputURL,
		InputSummary:          record.InputSummary,
		LLMResponseID:         record.LLMResponseID,
		LLMPreviousResponseID: record.LLMPreviousResponseID,
		LLMModel:              record.LLMModel,
	}, nil
}

func isAISiteConversationDone(status string) bool {
	return status == systemModel.GeoAISiteConversationStatusSucceeded ||
		status == systemModel.GeoAISiteConversationStatusFailed ||
		status == systemModel.GeoAISiteConversationStatusCanceled
}

func isAISiteConversationCanceledInDB(conversationID uint) bool {
	if conversationID == 0 || global.GVA_DB == nil {
		return false
	}
	var status string
	if err := global.GVA_DB.Model(&systemModel.GeoAISiteConversation{}).
		Where("id = ?", conversationID).
		Select("status").
		Scan(&status).Error; err != nil {
		return false
	}
	return status == systemModel.GeoAISiteConversationStatusCanceled
}

func (s *AISiteTaskService) GetConversationList(req systemReq.AISiteConversationListRequest) ([]systemReq.AISiteConversationListItem, error) {
	if global.GVA_DB == nil {
		return nil, fmt.Errorf("数据库未初始化")
	}
	if req.ApplicationID == 0 {
		return nil, fmt.Errorf("applicationId 不能为空")
	}
	var records []systemModel.GeoAISiteConversation
	if err := global.GVA_DB.
		Where("application_id = ?", req.ApplicationID).
		Order("id DESC").
		Find(&records).Error; err != nil {
		return nil, fmt.Errorf("查询对话记录失败: %w", err)
	}
	list := make([]systemReq.AISiteConversationListItem, 0, len(records))
	for _, record := range records {
		list = append(list, systemReq.AISiteConversationListItem{
			ID:            record.ID,
			ApplicationID: record.ApplicationID,
			Type:          record.Type,
			Question:      record.InputContent,
			Answer:        buildAISiteConversationBriefAnswer(record),
			URLs:          decodeAISiteConversationURLs(record.URLs),
			Status:        record.Status,
			CreatedAt:     record.CreatedAt.Format(time.RFC3339),
		})
	}
	return list, nil
}

func buildAISiteConversationBriefAnswer(record systemModel.GeoAISiteConversation) string {
	if record.Status == systemModel.GeoAISiteConversationStatusCanceled {
		return "已取消"
	}
	if record.Status == systemModel.GeoAISiteConversationStatusFailed {
		if strings.TrimSpace(record.Message) != "" {
			return truncateAISiteConversationBrief("修改失败："+record.Message, 220)
		}
		return truncateAISiteConversationBrief(record.OutputContent, 220)
	}
	if record.Status == systemModel.GeoAISiteConversationStatusRunning {
		if strings.TrimSpace(record.Message) != "" {
			return record.Message
		}
		return "AI修改中"
	}
	if record.Type == systemModel.GeoAISiteConversationTypeHTML {
		return "HTML 修改成功，完整页面请读取详情接口的 outputContent 或使用 htmlUrl 渲染。"
	}
	answer := ""
	if strings.TrimSpace(record.OutputURL) != "" {
		if payload, err := readAISiteConversationOutputPayload(record.OutputURL); err == nil {
			if value, ok := payload["outputContent"].(string); ok {
				answer = value
			}
		}
	}
	if strings.TrimSpace(answer) == "" {
		answer = record.OutputContent
	}
	return truncateAISiteConversationBrief(answer, 220)
}

func ensureAISiteConversationDetailOutput(typ, outputContent string, app systemModel.GeoAISiteApplication) string {
	switch typ {
	case systemModel.GeoAISiteConversationTypeHTML:
		if ensureAISiteCompleteHTML(outputContent) == nil {
			return outputContent
		}
		if htmlText, err := fetchAISiteURLText(app.HtmlURL); err == nil && ensureAISiteCompleteHTML(htmlText) == nil {
			return htmlText
		}
	case systemModel.GeoAISiteConversationTypePRD:
		if strings.TrimSpace(outputContent) != "" && !looksLikeAISiteURL(outputContent) {
			return outputContent
		}
		if prdText, err := fetchAISiteURLText(app.PRDURL); err == nil && strings.TrimSpace(prdText) != "" {
			return prdText
		}
	}
	return outputContent
}

func looksLikeAISiteURL(value string) bool {
	value = strings.TrimSpace(strings.ToLower(value))
	return strings.HasPrefix(value, "http://") || strings.HasPrefix(value, "https://")
}

func truncateAISiteConversationBrief(text string, limit int) string {
	text = strings.TrimSpace(text)
	if text == "" {
		return ""
	}
	text = strings.Join(strings.Fields(text), " ")
	runes := []rune(text)
	if limit <= 0 || len(runes) <= limit {
		return text
	}
	return string(runes[:limit]) + "..."
}

func findLatestAISiteConversationLLMResponseID(ctx context.Context, applicationID uint, typ string) string {
	if global.GVA_DB == nil {
		return ""
	}
	var previous systemModel.GeoAISiteConversation
	err := global.GVA_DB.WithContext(ctx).
		Where("application_id = ? AND type = ? AND status = ? AND llm_response_id <> ?", applicationID, typ, systemModel.GeoAISiteConversationStatusSucceeded, "").
		Order("id DESC").
		First(&previous).Error
	if err != nil {
		return ""
	}
	return strings.TrimSpace(previous.LLMResponseID)
}

func (s *AISiteTaskService) GetModifyConversationOutput(req systemReq.AISiteConversationQueryRequest) (map[string]any, error) {
	if global.GVA_DB == nil {
		return nil, fmt.Errorf("数据库未初始化")
	}
	if req.ID == 0 {
		return nil, fmt.Errorf("id 不能为空")
	}
	var record systemModel.GeoAISiteConversation
	if err := global.GVA_DB.Where("id = ?", req.ID).First(&record).Error; err != nil {
		return nil, fmt.Errorf("查询对话记录失败: %w", err)
	}
	outputURL := strings.TrimSpace(record.OutputURL)
	if outputURL == "" {
		outputURL = strings.TrimSpace(record.OutputContent)
	}
	return readAISiteConversationOutputPayload(outputURL)
}

func readAISiteConversationOutputPayload(outputURL string) (map[string]any, error) {
	objectKey := resolveAISiteOSSObjectKey(outputURL)
	if objectKey == "" {
		return nil, fmt.Errorf("对话输出文件 URL 为空或无法解析")
	}
	bucket, err := upload.NewBucket()
	if err != nil {
		return nil, err
	}
	rc, err := bucket.GetObject(objectKey)
	if err != nil {
		return nil, fmt.Errorf("读取 OSS 对话输出文件失败: %w", err)
	}
	defer rc.Close()
	raw, err := io.ReadAll(io.LimitReader(rc, 16*1024*1024))
	if err != nil {
		return nil, fmt.Errorf("读取对话输出文件失败: %w", err)
	}
	var payload map[string]any
	if err := json.Unmarshal(raw, &payload); err != nil {
		return nil, fmt.Errorf("解析对话输出 JSON 失败: %w", err)
	}
	return payload, nil
}

func resolveAISiteOSSObjectKey(value string) string {
	value = strings.TrimSpace(value)
	if value == "" {
		return ""
	}
	baseURL := strings.TrimRight(strings.TrimSpace(global.GVA_CONFIG.AliyunOSS.BucketUrl), "/")
	if baseURL != "" && strings.HasPrefix(value, baseURL+"/") {
		return strings.TrimPrefix(value, baseURL+"/")
	}
	if strings.HasPrefix(value, "http://") || strings.HasPrefix(value, "https://") {
		return ""
	}
	return strings.TrimLeft(value, "/")
}

func decodeAISiteConversationURLs(raw datatypes.JSON) []string {
	if len(raw) == 0 {
		return nil
	}
	var urls []string
	if err := json.Unmarshal(raw, &urls); err != nil {
		return nil
	}
	return compactStrings(urls)
}

func saveAISiteConversationOutputJSON(applicationID, conversationID uint, typ, input string, urls []string, result aiSiteConversationRunResult) (string, error) {
	if applicationID == 0 {
		return "", fmt.Errorf("应用记录 ID 为空")
	}
	if conversationID == 0 {
		return "", fmt.Errorf("对话记录 ID 为空")
	}
	payload := map[string]any{
		"applicationId":         applicationID,
		"conversationId":        conversationID,
		"type":                  typ,
		"inputContent":          input,
		"urls":                  urls,
		"outputContent":         result.Output,
		"llmResponseId":         result.LLMResponseID,
		"llmPreviousResponseId": result.LLMPreviousResponseID,
		"llmModel":              result.LLMModel,
		"createdAt":             time.Now().Format(time.RFC3339),
	}
	jsonBytes, err := json.MarshalIndent(payload, "", "  ")
	if err != nil {
		return "", fmt.Errorf("序列化对话输出 JSON 失败: %w", err)
	}

	tmpDir := filepath.Join(os.TempDir(), "geo_ai_site_conversations")
	if err := os.MkdirAll(tmpDir, 0o755); err != nil {
		return "", fmt.Errorf("创建临时目录失败: %w", err)
	}
	filename := fmt.Sprintf("conversation-%d-output.json", conversationID)
	localPath := filepath.Join(tmpDir, filename)
	if err := os.WriteFile(localPath, jsonBytes, 0o644); err != nil {
		return "", fmt.Errorf("写入对话输出 JSON 失败: %w", err)
	}

	remoteURL, err := uploadAISiteArtifactToOSS(applicationID, filename, string(jsonBytes))
	if err != nil {
		return "", err
	}
	if strings.TrimSpace(remoteURL) == "" {
		return "", fmt.Errorf("对话输出 JSON 上传 OSS 后 URL 为空")
	}
	cleanupAISiteGeneratedArtifactFiles(localPath)
	return remoteURL, nil
}

func (s *AISiteTaskService) modifyAISitePRDByConversation(ctx context.Context, app systemModel.GeoAISiteApplication, input string, urls []string, model string, previousResponseID string) (aiSiteConversationRunResult, error) {
	currentPRD, err := fetchAISiteURLText(app.PRDURL)
	if err != nil {
		return aiSiteConversationRunResult{}, fmt.Errorf("读取 PRD URL 失败: %w", err)
	}
	if localResult, ok, err := s.modifyAISitePRDByOutline(ctx, app, currentPRD, input, urls, model, previousResponseID); ok || err != nil {
		return localResult, err
	}
	prompt := buildAISitePRDConversationPrompt(app.PRDURL, currentPRD, input, urls)
	llmResult, err := callAISiteConversationLLM(ctx, model, "你是严谨的 PRD 编辑器。只输出修改后的完整 PRD Markdown，不要输出解释。", prompt, urls, previousResponseID, 24576, 0.2)
	if err != nil {
		return llmResult, err
	}
	output := cleanAISiteLLMMarkdown(llmResult.Output)
	if err := ensureAISiteConversationCompletePRD(output, currentPRD); err != nil {
		retryPrompt := prompt + "\n\n上一次模型返回的 PRD 不完整。请重新输出修改后的完整 PRD Markdown，不要只输出标题、摘要或局部片段，必须保留未要求修改的全部章节。"
		llmResult, err = callAISiteConversationLLM(ctx, model, "你是严谨的 PRD 编辑器。只输出修改后的完整 PRD Markdown，不要输出解释。", retryPrompt, urls, "", 24576, 0.2)
		if err != nil {
			return llmResult, err
		}
		output = cleanAISiteLLMMarkdown(llmResult.Output)
		if err := ensureAISiteConversationCompletePRD(output, currentPRD); err != nil {
			return llmResult, err
		}
	}

	if err := saveAISitePRDForApplication(app.ID, output); err != nil {
		return llmResult, err
	}
	llmResult.Output = output
	return llmResult, nil
}

func (s *AISiteTaskService) modifyAISitePRDByOutline(ctx context.Context, app systemModel.GeoAISiteApplication, currentPRD, input string, urls []string, model string, previousResponseID string) (aiSiteConversationRunResult, bool, error) {
	outline := buildAISitePRDConversationOutline(currentPRD)
	if len(outline) == 0 && strings.TrimSpace(app.SchemaURL) != "" {
		if schemaText, err := fetchAISiteURLText(app.SchemaURL); err == nil {
			outline = buildAISiteSchemaConversationOutline(schemaText)
		}
	}
	target, ok := matchAISiteConversationTarget(input, outline)
	if !ok || strings.TrimSpace(target.Title) == "" {
		return aiSiteConversationRunResult{}, false, nil
	}
	block, found := extractAISiteMarkdownBlock(currentPRD, target.Title)
	if !found {
		block, found = extractAISiteMarkdownBlock(currentPRD, target.Name)
	}
	if !found {
		return aiSiteConversationRunResult{}, false, nil
	}

	prompt := buildAISitePRDSectionConversationPrompt(app.PRDURL, outline, target, block, input, urls)
	llmResult, err := callAISiteConversationLLM(ctx, model, "你是严谨的 PRD 局部编辑器。只输出修改后的当前 PRD 章节 Markdown，不要输出其它章节，不要解释。", prompt, urls, previousResponseID, 10000, 0.2)
	if err != nil {
		return llmResult, true, err
	}
	section := cleanAISiteLLMMarkdown(llmResult.Output)
	if err := ensureAISiteConversationPRDSection(section, target); err != nil {
		return llmResult, true, err
	}
	output, err := replaceAISiteMarkdownBlock(currentPRD, target.Title, section)
	if err != nil {
		output, err = replaceAISiteMarkdownBlock(currentPRD, target.Name, section)
	}
	if err != nil {
		return llmResult, true, err
	}
	if err := ensureAISiteConversationCompletePRD(output, currentPRD); err != nil {
		return llmResult, true, err
	}
	if err := saveAISitePRDForApplication(app.ID, output); err != nil {
		return llmResult, true, err
	}
	llmResult.Output = output
	return llmResult, true, nil
}

func ensureAISiteConversationCompletePRD(output, currentPRD string) error {
	trimmed := strings.TrimSpace(output)
	if trimmed == "" {
		return fmt.Errorf("LLM 返回 PRD 为空")
	}
	outputLen := len([]rune(trimmed))
	if outputLen < 800 {
		return fmt.Errorf("LLM 返回 PRD 过短，疑似只返回了局部内容")
	}
	currentLen := len([]rune(strings.TrimSpace(currentPRD)))
	if currentLen > 1200 && outputLen < currentLen/3 {
		return fmt.Errorf("LLM 返回 PRD 明显短于原文，疑似未返回完整文档")
	}
	headingCount := 0
	for _, line := range strings.Split(trimmed, "\n") {
		line = strings.TrimSpace(line)
		if strings.HasPrefix(line, "#") {
			headingCount++
		}
	}
	if headingCount < 3 {
		return fmt.Errorf("LLM 返回 PRD 缺少 Markdown 章节，疑似不是完整 PRD")
	}
	return nil
}

func (s *AISiteTaskService) modifyAISiteHTMLByConversation(ctx context.Context, app systemModel.GeoAISiteApplication, input string, urls []string, model string, previousResponseID string) (aiSiteConversationRunResult, error) {
	currentHTML, err := fetchAISiteURLText(app.HtmlURL)
	if err != nil {
		return aiSiteConversationRunResult{}, fmt.Errorf("读取 HTML URL 失败: %w", err)
	}
	currentSchema := ""
	if strings.TrimSpace(app.SchemaURL) != "" {
		currentSchema, _ = fetchAISiteURLText(app.SchemaURL)
	}
	currentResult := ""
	if strings.TrimSpace(app.ResultURL) != "" {
		currentResult, _ = fetchAISiteURLText(app.ResultURL)
	}
	if localResult, ok, err := s.modifyAISiteHTMLByOutline(ctx, app, currentHTML, currentSchema, currentResult, input, urls, model, previousResponseID); ok || err != nil {
		return localResult, err
	}
	prompt := buildAISiteHTMLConversationPrompt(app.HtmlURL, app.SchemaURL, app.ResultURL, currentHTML, currentSchema, currentResult, input, urls)
	llmResult, err := callAISiteConversationLLM(ctx, model, "你是严格的 JSON 生成器。只输出合法 JSON，不要输出 markdown，不要解释。", prompt, urls, previousResponseID, 65536, 0.15)
	if err != nil {
		return llmResult, err
	}
	output, err := parseAISiteHTMLConversationOutput(llmResult.Output, currentSchema)
	if err != nil {
		return llmResult, err
	}
	indexHTML := sanitizeGeneratedHTML(normalizeSinglePageHTMLLinks(output.IndexHTML))
	if err := ensureAISiteCompleteHTML(indexHTML); err != nil {
		return llmResult, err
	}
	schemaText := strings.TrimSpace(string(output.Schema))
	if schemaText == "" || schemaText == "null" {
		schemaText = strings.TrimSpace(currentSchema)
	}
	var schemaMap map[string]any
	if strings.TrimSpace(schemaText) != "" {
		_ = json.Unmarshal([]byte(schemaText), &schemaMap)
	}
	if schemaMap != nil {
		_ = validateGeneratedWebsite(indexHTML, schemaMap)
	}
	if err := saveAISiteWebsiteForApplication(app.ID, indexHTML, schemaText, schemaMap, currentResult); err != nil {
		return llmResult, err
	}
	llmResult.Output = indexHTML
	return llmResult, nil
}

func (s *AISiteTaskService) modifyAISiteHTMLByOutline(ctx context.Context, app systemModel.GeoAISiteApplication, currentHTML, currentSchema, currentResult, input string, urls []string, model string, previousResponseID string) (aiSiteConversationRunResult, bool, error) {
	schemaMap, schemaText := parseAISiteConversationSchema(currentSchema)
	if schemaMap == nil {
		return aiSiteConversationRunResult{}, false, nil
	}
	outline := buildAISiteSchemaConversationOutline(schemaText)
	target, ok := matchAISiteConversationTarget(input, outline)
	if !ok || strings.TrimSpace(target.SectionID) == "" {
		return aiSiteConversationRunResult{}, false, nil
	}
	sectionHTML, found := extractAISiteHTMLBlockByID(currentHTML, target.SectionID)
	if !found {
		return aiSiteConversationRunResult{}, false, nil
	}
	sectionSchema, found := findAISiteSchemaSection(schemaMap, target.SectionID)
	if !found {
		return aiSiteConversationRunResult{}, false, nil
	}

	prompt := buildAISiteHTMLSectionConversationPrompt(app.HtmlURL, outline, target, sectionSchema, sectionHTML, input, urls)
	llmResult, err := callAISiteConversationLLM(ctx, model, "你是严格的 JSON 生成器。只输出合法 JSON，不要输出 markdown，不要解释。", prompt, urls, previousResponseID, 14000, 0.15)
	if err != nil {
		return llmResult, true, err
	}
	output, err := parseAISiteHTMLSectionConversationOutput(llmResult.Output)
	if err != nil {
		return llmResult, true, err
	}
	fragment := sanitizeHTMLFragment(output.HTMLFragment)
	if err := ensureAISiteConversationHTMLFragment(fragment, target.SectionID); err != nil {
		return llmResult, true, err
	}
	indexHTML, err := replaceAISiteHTMLBlockByID(currentHTML, target.SectionID, fragment)
	if err != nil {
		return llmResult, true, err
	}
	schemaText = strings.TrimSpace(currentSchema)
	if len(output.SchemaSection) > 0 && strings.TrimSpace(string(output.SchemaSection)) != "null" {
		var sectionMap map[string]any
		if err := json.Unmarshal(output.SchemaSection, &sectionMap); err == nil && len(sectionMap) > 0 {
			sectionMap["id"] = target.SectionID
			schemaMap = replaceAISiteSchemaSection(schemaMap, target.SectionID, sectionMap)
			if raw, err := json.MarshalIndent(schemaMap, "", "  "); err == nil {
				schemaText = string(raw)
			}
		}
	}
	if err := ensureAISiteCompleteHTML(indexHTML); err != nil {
		return llmResult, true, err
	}
	if err := validateGeneratedWebsite(indexHTML, schemaMap); err != nil {
		return llmResult, true, err
	}
	if err := saveAISiteWebsiteForApplication(app.ID, indexHTML, schemaText, schemaMap, currentResult); err != nil {
		return llmResult, true, err
	}
	llmResult.Output = indexHTML
	return llmResult, true, nil
}

func callAISiteConversationLLM(ctx context.Context, requestModel, instructions, prompt string, urls []string, previousResponseID string, maxTokens int64, temperature float64) (aiSiteConversationRunResult, error) {
	if hasAISiteConversationImageURLs(urls) {
		return callAISiteConversationMultimodalLLM(ctx, requestModel, instructions, prompt, urls, previousResponseID, maxTokens, temperature)
	}
	apiKey := strings.TrimSpace(global.GVA_CONFIG.provider_model_placeholder)
	if apiKey == "" {
		return aiSiteConversationRunResult{}, fmt.Errorf("provider_model_placeholder 未配置")
	}
	modelName := (&AISiteService{}).resolveModel(requestModel)
	client := arkruntime.NewClientWithApiKey(apiKey, arkruntime.WithBaseUrl("https://your-llm-endpoint.example.com/v1"))
	req := &responses.ResponsesRequest{
		Model: modelName,
		Input: &responses.ResponsesInput{
			Union: &responses.ResponsesInput_StringValue{
				StringValue: prompt,
			},
		},
		Instructions:    volcengine.String(instructions),
		MaxOutputTokens: volcengine.Int64(maxTokens),
		Store:           volcengine.Bool(true),
		Temperature:     volcengine.Float64(temperature),
	}
	previousResponseID = strings.TrimSpace(previousResponseID)
	if previousResponseID != "" {
		req.PreviousResponseId = volcengine.String(previousResponseID)
	}
	resp, err := createAISiteResponses(ctx, client, req)
	if err != nil {
		if previousResponseID != "" {
			req.PreviousResponseId = nil
			resp, err = createAISiteResponses(ctx, client, req)
		}
		if err != nil {
			return aiSiteConversationRunResult{LLMModel: modelName, LLMPreviousResponseID: previousResponseID}, err
		}
		previousResponseID = ""
	}
	rawResponse, err := json.Marshal(resp)
	if err != nil {
		return aiSiteConversationRunResult{LLMModel: modelName, LLMResponseID: resp.GetId(), LLMPreviousResponseID: previousResponseID}, err
	}
	var rawMap map[string]any
	if err := json.Unmarshal(rawResponse, &rawMap); err != nil {
		return aiSiteConversationRunResult{LLMModel: modelName, LLMResponseID: resp.GetId(), LLMPreviousResponseID: previousResponseID}, err
	}
	text := strings.TrimSpace(extractResponseText(rawMap))
	if text == "" {
		return aiSiteConversationRunResult{LLMModel: modelName, LLMResponseID: resp.GetId(), LLMPreviousResponseID: previousResponseID}, fmt.Errorf("LLM 返回空内容")
	}
	return aiSiteConversationRunResult{
		Output:                text,
		LLMResponseID:         resp.GetId(),
		LLMPreviousResponseID: previousResponseID,
		LLMModel:              modelName,
	}, nil
}

func callAISiteConversationMultimodalLLM(ctx context.Context, requestModel, instructions, prompt string, urls []string, previousResponseID string, maxTokens int64, temperature float64) (aiSiteConversationRunResult, error) {
	apiKey := strings.TrimSpace(global.GVA_CONFIG.provider_model_placeholder)
	if apiKey == "" {
		return aiSiteConversationRunResult{}, fmt.Errorf("provider_model_placeholder 未配置")
	}
	modelName := (&AISiteService{}).resolveModel(requestModel)
	client := arkruntime.NewClientWithApiKey(apiKey, arkruntime.WithBaseUrl("https://your-llm-endpoint.example.com/v1"))

	materials := classifyAISiteMaterials(urls)
	parts := make([]*arkmodel.ChatCompletionMessageContentPart, 0, len(materials)*2+1)
	parts = append(parts, &arkmodel.ChatCompletionMessageContentPart{
		Type: arkmodel.ChatCompletionMessageContentPartTypeText,
		Text: strings.TrimSpace(instructions) + "\n\n" + strings.TrimSpace(prompt) + "\n\n注意：下面的图片 URL 已作为多模态图片输入提供给你，请直接理解图片内容，并把图片中的产品、布局、文案、视觉风格或素材信息用于本轮修改。",
	})
	for idx, material := range materials {
		parts = append(parts, &arkmodel.ChatCompletionMessageContentPart{
			Type: arkmodel.ChatCompletionMessageContentPartTypeText,
			Text: materialInstruction(material, idx+1),
		})
		if material.Kind == aiSiteMaterialKindImage {
			parts = append(parts, &arkmodel.ChatCompletionMessageContentPart{
				Type: arkmodel.ChatCompletionMessageContentPartTypeImageURL,
				ImageURL: &arkmodel.ChatMessageImageURL{
					URL:    material.URL,
					Detail: arkmodel.ImageURLDetailAuto,
				},
			})
		}
	}

	maxTokensInt := int(maxTokens)
	temperature32 := float32(temperature)
	resp, err := createAISiteChatCompletion(ctx, client, arkmodel.CreateChatCompletionRequest{
		Model: modelName,
		Messages: []*arkmodel.ChatCompletionMessage{
			{
				Role: arkmodel.ChatMessageRoleUser,
				Content: &arkmodel.ChatCompletionMessageContent{
					ListValue: parts,
				},
			},
		},
		MaxTokens:   &maxTokensInt,
		Temperature: &temperature32,
	})
	if err != nil {
		return aiSiteConversationRunResult{LLMModel: modelName, LLMPreviousResponseID: strings.TrimSpace(previousResponseID)}, err
	}
	text := strings.TrimSpace(extractChatCompletionText(resp))
	if text == "" {
		return aiSiteConversationRunResult{LLMModel: modelName, LLMResponseID: resp.ID, LLMPreviousResponseID: strings.TrimSpace(previousResponseID)}, fmt.Errorf("LLM 返回空内容")
	}
	return aiSiteConversationRunResult{
		Output:                text,
		LLMResponseID:         resp.ID,
		LLMPreviousResponseID: "",
		LLMModel:              modelName,
	}, nil
}

func hasAISiteConversationImageURLs(urls []string) bool {
	for _, material := range classifyAISiteMaterials(urls) {
		if material.Kind == aiSiteMaterialKindImage {
			return true
		}
	}
	return false
}

func parseAISiteConversationSchema(schemaText string) (map[string]any, string) {
	schemaText = strings.TrimSpace(schemaText)
	if schemaText == "" {
		return nil, ""
	}
	var schema map[string]any
	if err := json.Unmarshal([]byte(schemaText), &schema); err != nil {
		return nil, schemaText
	}
	schema = unwrapWebsiteSchemaRoot(schema)
	if len(schema) == 0 {
		return nil, schemaText
	}
	raw, err := json.MarshalIndent(schema, "", "  ")
	if err != nil {
		return schema, schemaText
	}
	return schema, string(raw)
}

func buildAISiteSchemaConversationOutline(schemaText string) []aiSiteConversationTarget {
	schema, _ := parseAISiteConversationSchema(schemaText)
	if schema == nil {
		return nil
	}
	sections := schemaSections(schema)
	outline := make([]aiSiteConversationTarget, 0, len(sections))
	for _, section := range sections {
		id := strings.TrimSpace(stringValue(section["id"]))
		if id == "" {
			continue
		}
		name := strings.TrimSpace(stringValue(section["name"]))
		title := strings.TrimSpace(stringValue(section["title"]))
		raw, _ := json.Marshal(section)
		outline = append(outline, aiSiteConversationTarget{
			SectionID: id,
			Name:      name,
			Title:     title,
			Summary:   truncateAISiteConversationText(string(raw), 420),
		})
	}
	return outline
}

func buildAISitePRDConversationOutline(prd string) []aiSiteConversationTarget {
	headings := parseAISiteMarkdownHeadings(prd)
	outline := make([]aiSiteConversationTarget, 0, len(headings))
	for _, heading := range headings {
		if heading.Level > 3 {
			continue
		}
		block, found := extractAISiteMarkdownBlock(prd, heading.Title)
		summary := ""
		if found {
			summary = truncateAISiteConversationText(block, 360)
		}
		outline = append(outline, aiSiteConversationTarget{
			Name:    heading.Title,
			Title:   heading.Title,
			Summary: summary,
		})
	}
	return outline
}

func matchAISiteConversationTarget(input string, outline []aiSiteConversationTarget) (aiSiteConversationTarget, bool) {
	input = strings.TrimSpace(input)
	if input == "" || len(outline) == 0 || isAISiteGlobalConversationRequest(input) {
		return aiSiteConversationTarget{}, false
	}
	bestScore := 0
	var best aiSiteConversationTarget
	for _, target := range outline {
		score := scoreAISiteConversationTarget(input, target)
		if score > bestScore {
			bestScore = score
			best = target
		}
	}
	if bestScore < 3 {
		return aiSiteConversationTarget{}, false
	}
	return best, true
}

func isAISiteGlobalConversationRequest(input string) bool {
	for _, keyword := range []string{"全站", "整站", "整个网站", "所有模块", "全部模块", "全局", "导航", "菜单", "顶部", "页脚", "底部"} {
		if strings.Contains(input, keyword) {
			return true
		}
	}
	if hasAISiteConversationModuleKeyword(input) {
		return false
	}
	for _, keyword := range []string{"主题色", "颜色", "配色", "字体", "整体", "全部", "所有"} {
		if strings.Contains(input, keyword) {
			return true
		}
	}
	return false
}

func scoreAISiteConversationTarget(input string, target aiSiteConversationTarget) int {
	combined := strings.ToLower(strings.Join([]string{target.SectionID, target.Name, target.Title, target.Summary}, " "))
	score := 0
	for _, field := range []string{target.SectionID, target.Name, target.Title} {
		field = strings.TrimSpace(field)
		if field == "" {
			continue
		}
		if strings.Contains(input, field) || strings.Contains(strings.ToLower(input), strings.ToLower(field)) {
			score += 8
		}
	}
	for _, token := range aisiteConversationKeywordsForTarget(target) {
		if strings.Contains(input, token) && strings.Contains(combined, strings.ToLower(token)) {
			score += 3
		}
	}
	for _, group := range [][]string{
		{"首页", "首屏", "hero", "banner"},
		{"产品", "服务", "业务", "方案", "解决方案", "招商", "加盟", "合作"},
		{"优势", "核心", "能力", "亮点", "价值"},
		{"案例", "客户", "行业", "成功"},
		{"关于", "公司", "企业", "介绍", "我们"},
		{"联系", "咨询", "表单", "电话", "地址", "邮箱"},
	} {
		inputHit := false
		targetHit := false
		for _, token := range group {
			if strings.Contains(input, token) {
				inputHit = true
			}
			if strings.Contains(combined, strings.ToLower(token)) {
				targetHit = true
			}
		}
		if inputHit && targetHit {
			score += 4
		}
	}
	return score
}

func hasAISiteConversationModuleKeyword(input string) bool {
	for _, group := range [][]string{
		{"首页", "首屏", "hero", "banner"},
		{"产品", "服务", "业务", "方案", "解决方案", "招商", "加盟", "合作"},
		{"优势", "核心", "能力", "亮点", "价值"},
		{"案例", "客户", "行业", "成功"},
		{"关于", "公司", "企业", "介绍", "我们"},
		{"联系", "咨询", "表单", "电话", "地址", "邮箱"},
	} {
		for _, token := range group {
			if strings.Contains(input, token) {
				return true
			}
		}
	}
	return false
}

func aisiteConversationKeywordsForTarget(target aiSiteConversationTarget) []string {
	text := strings.ToLower(strings.Join([]string{target.SectionID, target.Name, target.Title}, " "))
	keywords := []string{}
	switch {
	case strings.Contains(text, "home") || strings.Contains(text, "hero") || strings.Contains(text, "首页") || strings.Contains(text, "首屏"):
		keywords = append(keywords, "首页", "首屏", "hero", "banner")
	case strings.Contains(text, "product") || strings.Contains(text, "service") || strings.Contains(text, "solution") || strings.Contains(text, "产品") || strings.Contains(text, "服务") || strings.Contains(text, "方案"):
		keywords = append(keywords, "产品", "服务", "业务", "方案", "解决方案", "招商", "加盟", "合作")
	case strings.Contains(text, "advantage") || strings.Contains(text, "strength") || strings.Contains(text, "优势") || strings.Contains(text, "核心"):
		keywords = append(keywords, "优势", "核心", "能力", "亮点", "价值")
	case strings.Contains(text, "case") || strings.Contains(text, "案例"):
		keywords = append(keywords, "案例", "客户", "行业", "成功")
	case strings.Contains(text, "about") || strings.Contains(text, "关于"):
		keywords = append(keywords, "关于", "公司", "企业", "介绍", "我们")
	case strings.Contains(text, "contact") || strings.Contains(text, "联系"):
		keywords = append(keywords, "联系", "咨询", "表单", "电话", "地址", "邮箱")
	}
	return keywords
}

func buildAISitePRDConversationPrompt(prdURL, currentPRD, input string, urls []string) string {
	var b strings.Builder
	b.WriteString("PRD 文件 URL：\n")
	b.WriteString(prdURL)
	b.WriteString("\n\n当前 PRD 完整内容：\n")
	b.WriteString(currentPRD)
	b.WriteString("\n\n用户本轮修改要求：\n")
	b.WriteString(input)
	if len(urls) > 0 {
		b.WriteString("\n\n用户上传文件或图片 URL：\n")
		b.WriteString(strings.Join(urls, "\n"))
	}
	b.WriteString("\n\n请结合用户修改要求和上传 URL，对当前 PRD 做局部或整体修订。必须输出修改后的完整 PRD Markdown，保留未要求修改的章节。")
	return b.String()
}

func buildAISitePRDSectionConversationPrompt(prdURL string, outline []aiSiteConversationTarget, target aiSiteConversationTarget, currentSection, input string, urls []string) string {
	var b strings.Builder
	outlineJSON, _ := json.MarshalIndent(outline, "", "  ")
	b.WriteString("PRD 文件 URL：\n")
	b.WriteString(prdURL)
	b.WriteString("\n\n当前 PRD 大纲：\n")
	b.Write(outlineJSON)
	b.WriteString("\n\n命中的目标章节：\n")
	b.WriteString(target.Title)
	b.WriteString("\n\n当前目标章节完整内容：\n")
	b.WriteString(currentSection)
	b.WriteString("\n\n用户本轮修改要求：\n")
	b.WriteString(input)
	if len(urls) > 0 {
		b.WriteString("\n\n用户上传文件或图片 URL：\n")
		b.WriteString(strings.Join(urls, "\n"))
	}
	b.WriteString("\n\n请只修改目标章节并输出修改后的完整章节 Markdown，必须保留章节标题，不要输出其它章节，不要解释。")
	return b.String()
}

func buildAISiteHTMLConversationPrompt(htmlURL, schemaURL, resultURL, currentHTML, currentSchema, currentResult, input string, urls []string) string {
	var b strings.Builder
	b.WriteString("当前 HTML URL：\n")
	b.WriteString(htmlURL)
	b.WriteString("\nSchema URL：\n")
	b.WriteString(schemaURL)
	b.WriteString("\nResult URL：\n")
	b.WriteString(resultURL)
	b.WriteString("\n\n当前 index.html 完整内容：\n")
	b.WriteString(currentHTML)
	b.WriteString("\n\n当前 schema.json 内容：\n")
	b.WriteString(currentSchema)
	b.WriteString("\n\n当前 result.json 内容：\n")
	b.WriteString(truncateAISiteConversationText(currentResult, 24000))
	b.WriteString("\n\n用户本轮修改要求：\n")
	b.WriteString(input)
	if len(urls) > 0 {
		b.WriteString("\n\n用户上传文件或图片 URL：\n")
		b.WriteString(strings.Join(urls, "\n"))
	}
	b.WriteString(`

请按用户要求修改页面。必须保证：
1. indexHtml 是完整 HTML 文档，从 <!DOCTYPE html> 到 </html>，不能省略 </body>、</html>、</script>。
2. 保留页面原有必要交互和响应式能力，不能输出片段。
3. 如果修改了页面结构、文案、图片、模块、导航或表单，schema 必须同步更新，保证 schema 与 HTML 内容一致。
4. 输出必须是合法 JSON，结构如下：
{"indexHtml":"完整 HTML 字符串","schema":{...更新后的 schema 对象...},"inputSummary":"本轮用户输入概括"}
`)
	return b.String()
}

func buildAISiteHTMLSectionConversationPrompt(htmlURL string, outline []aiSiteConversationTarget, target aiSiteConversationTarget, sectionSchema map[string]any, sectionHTML, input string, urls []string) string {
	var b strings.Builder
	outlineJSON, _ := json.MarshalIndent(outline, "", "  ")
	sectionSchemaJSON, _ := json.MarshalIndent(sectionSchema, "", "  ")
	b.WriteString("当前 HTML URL：\n")
	b.WriteString(htmlURL)
	b.WriteString("\n\n当前页面模块大纲：\n")
	b.Write(outlineJSON)
	b.WriteString("\n\n命中的目标 sectionId：\n")
	b.WriteString(target.SectionID)
	b.WriteString("\n\n目标 section schema：\n")
	b.Write(sectionSchemaJSON)
	b.WriteString("\n\n目标 section HTML：\n")
	b.WriteString(sectionHTML)
	b.WriteString("\n\n用户本轮修改要求：\n")
	b.WriteString(input)
	if len(urls) > 0 {
		b.WriteString("\n\n用户上传文件或图片 URL：\n")
		b.WriteString(strings.Join(urls, "\n"))
	}
	b.WriteString(`

请只修改目标 section，不要修改其它模块。
必须输出合法 JSON，结构如下：
{"htmlFragment":"完整的目标 <section id=\"...\">...</section> HTML 字符串","schemaSection":{...更新后的当前 section schema...},"inputSummary":"本轮用户输入概括"}
要求：
1. htmlFragment 必须保留相同的 section id。
2. htmlFragment 只能是目标 section，不要输出完整 HTML、head、body、style、script。
3. 所有标签必须闭合。
4. 如果改了文案、结构、图片或按钮，schemaSection 必须同步更新。
`)
	return b.String()
}

type aiSiteMarkdownHeading struct {
	Level int
	Title string
	Start int
	End   int
}

func parseAISiteMarkdownHeadings(markdown string) []aiSiteMarkdownHeading {
	lines := strings.Split(markdown, "\n")
	headings := make([]aiSiteMarkdownHeading, 0, 16)
	offset := 0
	for _, line := range lines {
		trimmed := strings.TrimSpace(line)
		if strings.HasPrefix(trimmed, "#") {
			level := 0
			for level < len(trimmed) && trimmed[level] == '#' {
				level++
			}
			title := strings.TrimSpace(strings.TrimLeft(trimmed[level:], " \t"))
			if title != "" {
				headings = append(headings, aiSiteMarkdownHeading{Level: level, Title: title, Start: offset})
			}
		}
		offset += len(line) + 1
	}
	for i := range headings {
		if i+1 < len(headings) {
			headings[i].End = headings[i+1].Start
		} else {
			headings[i].End = len(markdown)
		}
	}
	return headings
}

func extractAISiteMarkdownBlock(markdown, heading string) (string, bool) {
	start, end, ok := findAISiteMarkdownBlockRange(markdown, heading)
	if !ok {
		return "", false
	}
	return strings.TrimSpace(markdown[start:end]), true
}

func findAISiteMarkdownBlockRange(markdown, heading string) (int, int, bool) {
	normalizedHeading := normalizeAISiteConversationText(heading)
	headings := parseAISiteMarkdownHeadings(markdown)
	for i, item := range headings {
		current := normalizeAISiteConversationText(item.Title)
		if current == "" {
			continue
		}
		if strings.Contains(current, normalizedHeading) || strings.Contains(normalizedHeading, current) {
			end := len(markdown)
			for _, next := range headings[i+1:] {
				if next.Level <= item.Level {
					end = next.Start
					break
				}
			}
			return item.Start, end, true
		}
	}
	return 0, 0, false
}

func replaceAISiteMarkdownBlock(markdown, heading, replacement string) (string, error) {
	start, end, ok := findAISiteMarkdownBlockRange(markdown, heading)
	if !ok {
		return "", fmt.Errorf("未找到 PRD 章节: %s", heading)
	}
	return strings.TrimSpace(markdown[:start]) + "\n\n" + strings.TrimSpace(replacement) + "\n\n" + strings.TrimSpace(markdown[end:]), nil
}

func ensureAISiteConversationPRDSection(section string, target aiSiteConversationTarget) error {
	section = strings.TrimSpace(section)
	if section == "" {
		return fmt.Errorf("LLM 未返回可用 PRD 章节")
	}
	if !strings.Contains(section, "#") {
		return fmt.Errorf("LLM 返回的 PRD 章节缺少标题")
	}
	if len([]rune(section)) < 120 {
		return fmt.Errorf("LLM 返回的 PRD 章节过短")
	}
	return nil
}

func ensureAISiteConversationHTMLFragment(fragment, sectionID string) error {
	fragment = strings.TrimSpace(fragment)
	if fragment == "" {
		return fmt.Errorf("LLM 未返回可用 HTML 片段")
	}
	if !strings.Contains(fragment, "<") || !strings.Contains(fragment, ">") {
		return fmt.Errorf("LLM 返回的 HTML 片段不完整")
	}
	if !strings.Contains(strings.ToLower(fragment), `id="`+strings.ToLower(sectionID)+`"`) && !strings.Contains(strings.ToLower(fragment), `id='`+strings.ToLower(sectionID)+`'`) {
		return fmt.Errorf("HTML 片段缺少目标 section id: %s", sectionID)
	}
	return nil
}

func normalizeAISiteConversationText(text string) string {
	text = strings.ToLower(strings.TrimSpace(text))
	text = strings.ReplaceAll(text, " ", "")
	text = strings.ReplaceAll(text, "　", "")
	text = strings.ReplaceAll(text, "_", "")
	text = strings.ReplaceAll(text, "-", "")
	return text
}

func extractAISiteHTMLBlockByID(htmlText, sectionID string) (string, bool) {
	start, end, ok := findAISiteHTMLBlockRangeByID(htmlText, sectionID)
	if !ok {
		return "", false
	}
	return strings.TrimSpace(htmlText[start:end]), true
}

func findAISiteHTMLBlockRangeByID(htmlText, sectionID string) (int, int, bool) {
	if strings.TrimSpace(htmlText) == "" || strings.TrimSpace(sectionID) == "" {
		return 0, 0, false
	}
	pattern := regexp.MustCompile(`(?is)<([a-z][a-z0-9:-]*)\b[^>]*\bid\s*=\s*["']` + regexp.QuoteMeta(sectionID) + `["'][^>]*>`)
	loc := pattern.FindStringIndex(htmlText)
	if loc == nil {
		return 0, 0, false
	}
	openTag := pattern.FindStringSubmatch(htmlText[loc[0]:loc[1]])
	if len(openTag) < 2 {
		return 0, 0, false
	}
	tagName := strings.ToLower(openTag[1])
	closePattern := regexp.MustCompile(`(?is)</?` + regexp.QuoteMeta(tagName) + `\b[^>]*>`)
	matches := closePattern.FindAllStringIndex(htmlText[loc[1]:], -1)
	depth := 1
	for _, match := range matches {
		token := htmlText[loc[1]+match[0] : loc[1]+match[1]]
		lower := strings.ToLower(token)
		if strings.HasPrefix(lower, "</") {
			depth--
			if depth == 0 {
				return loc[0], loc[1] + match[1], true
			}
			continue
		}
		if !strings.HasSuffix(lower, "/>") {
			depth++
		}
	}
	return 0, 0, false
}

func replaceAISiteHTMLBlockByID(htmlText, sectionID, replacement string) (string, error) {
	start, end, ok := findAISiteHTMLBlockRangeByID(htmlText, sectionID)
	if !ok {
		return "", fmt.Errorf("未找到目标 section: %s", sectionID)
	}
	return strings.TrimSpace(htmlText[:start]) + "\n" + strings.TrimSpace(replacement) + "\n" + strings.TrimSpace(htmlText[end:]), nil
}

func findAISiteSchemaSection(schema map[string]any, sectionID string) (map[string]any, bool) {
	sections, ok := schema["sections"].([]any)
	if !ok {
		return nil, false
	}
	for _, raw := range sections {
		section, ok := raw.(map[string]any)
		if !ok {
			continue
		}
		if strings.TrimSpace(stringValue(section["id"])) == sectionID {
			return section, true
		}
	}
	return nil, false
}

func replaceAISiteSchemaSection(schema map[string]any, sectionID string, replacement map[string]any) map[string]any {
	sections, ok := schema["sections"].([]any)
	if !ok {
		return schema
	}
	for i, raw := range sections {
		section, ok := raw.(map[string]any)
		if !ok {
			continue
		}
		if strings.TrimSpace(stringValue(section["id"])) == sectionID {
			sections[i] = replacement
			schema["sections"] = sections
			return schema
		}
	}
	return schema
}

func parseAISiteHTMLSectionConversationOutput(raw string) (aiSiteHTMLSectionConversationOutput, error) {
	jsonText := extractJSONBlock(raw)
	if jsonText == "" {
		return aiSiteHTMLSectionConversationOutput{}, fmt.Errorf("LLM 未返回合法 JSON")
	}
	var output aiSiteHTMLSectionConversationOutput
	if err := json.Unmarshal([]byte(jsonText), &output); err != nil {
		return aiSiteHTMLSectionConversationOutput{}, fmt.Errorf("解析 HTML 局部修改 JSON 失败: %w", err)
	}
	if strings.TrimSpace(output.HTMLFragment) == "" {
		return aiSiteHTMLSectionConversationOutput{}, fmt.Errorf("LLM 未返回 htmlFragment")
	}
	return output, nil
}

func parseAISiteHTMLConversationOutput(raw, fallbackSchema string) (aiSiteHTMLConversationOutput, error) {
	jsonText := extractJSONBlock(raw)
	if jsonText != "" {
		var output aiSiteHTMLConversationOutput
		if err := json.Unmarshal([]byte(jsonText), &output); err != nil {
			return aiSiteHTMLConversationOutput{}, fmt.Errorf("解析 HTML 修改 JSON 失败: %w", err)
		}
		if strings.TrimSpace(output.IndexHTML) == "" {
			return aiSiteHTMLConversationOutput{}, fmt.Errorf("LLM 未返回 indexHtml")
		}
		if len(output.Schema) == 0 && strings.TrimSpace(fallbackSchema) != "" {
			output.Schema = json.RawMessage(fallbackSchema)
		}
		return output, nil
	}
	htmlText := cleanAISiteLLMHTML(raw)
	if strings.TrimSpace(htmlText) == "" {
		return aiSiteHTMLConversationOutput{}, fmt.Errorf("LLM 未返回可用 HTML")
	}
	return aiSiteHTMLConversationOutput{IndexHTML: htmlText, Schema: json.RawMessage(fallbackSchema)}, nil
}

func fetchAISiteURLText(url string) (string, error) {
	url = strings.TrimSpace(url)
	if url == "" {
		return "", fmt.Errorf("URL 为空")
	}
	client := &http.Client{Timeout: 60 * time.Second}
	resp, err := client.Get(url)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return "", fmt.Errorf("HTTP %d", resp.StatusCode)
	}
	raw, err := io.ReadAll(io.LimitReader(resp.Body, 12*1024*1024))
	if err != nil {
		return "", err
	}
	return string(raw), nil
}

func saveAISitePRDForApplication(applicationID uint, prdContent string) error {
	if applicationID == 0 {
		return fmt.Errorf("应用记录 ID 为空")
	}
	runDir, err := ensureGeneratedWebsiteArtifactsDir(fmt.Sprintf("application-%d", applicationID), applicationID)
	if err != nil {
		return err
	}
	result := &systemReq.AISiteTaskResult{
		Stage: "prd",
		PRD: &systemReq.AISitePRDResponse{
			Content:   prdContent,
			OutputDir: runDir,
		},
	}
	if err := persistAISitePRDArtifactSnapshot(fmt.Sprintf("application-%d", applicationID), runDir, result); err != nil {
		return err
	}
	if err := syncAISitePRDArtifactToOSS(applicationID, prdContent); err != nil {
		return err
	}
	if shouldCleanupAISiteGeneratedArtifactsAfterOSS(applicationID) {
		cleanupAISiteGeneratedArtifactFiles(filepath.Join(runDir, "prd.md"))
	}
	return nil
}

func saveAISiteWebsiteForApplication(applicationID uint, indexHTML, schemaText string, schemaMap map[string]any, currentResult string) error {
	if applicationID == 0 {
		return fmt.Errorf("应用记录 ID 为空")
	}
	if schemaText == "" && schemaMap != nil {
		raw, _ := json.MarshalIndent(schemaMap, "", "  ")
		schemaText = string(raw)
	}
	resultJSON, err := buildAISiteConversationResultJSON(applicationID, indexHTML, schemaText, schemaMap, currentResult)
	if err != nil {
		return err
	}
	runDir, err := ensureGeneratedWebsiteArtifactsDir(fmt.Sprintf("application-%d", applicationID), applicationID)
	if err == nil {
		_ = os.WriteFile(filepath.Join(runDir, "index.html"), []byte(indexHTML), 0o644)
		_ = os.WriteFile(filepath.Join(runDir, "schema.json"), []byte(schemaText), 0o644)
		_ = os.WriteFile(filepath.Join(runDir, "result.json"), []byte(resultJSON), 0o644)
	}
	if err := uploadAndSaveAISiteArtifactURL(applicationID, "index.html", "html_url", indexHTML); err != nil {
		return err
	}
	if err := uploadAndSaveAISiteArtifactURL(applicationID, "schema.json", "schema_url", schemaText); err != nil {
		return err
	}
	if err := uploadAndSaveAISiteArtifactURL(applicationID, "result.json", "result_url", resultJSON); err != nil {
		return err
	}
	if shouldCleanupAISiteGeneratedArtifactsAfterOSS(applicationID) && strings.TrimSpace(runDir) != "" {
		cleanupAISiteGeneratedArtifactFiles(
			filepath.Join(runDir, "index.html"),
			filepath.Join(runDir, "schema.json"),
			filepath.Join(runDir, "result.json"),
		)
	}
	return nil
}

func buildAISiteConversationResultJSON(applicationID uint, indexHTML, schemaText string, schemaMap map[string]any, currentResult string) (string, error) {
	payload := map[string]any{}
	if strings.TrimSpace(currentResult) != "" {
		_ = json.Unmarshal([]byte(currentResult), &payload)
	}
	payload["stage"] = "website"
	payload["outputDir"] = filepath.Join("service", "system", "testdata", "geo_ai_site_applications", fmt.Sprintf("%d", applicationID))
	website, _ := payload["website"].(map[string]any)
	if website == nil {
		website = map[string]any{}
	}
	website["schemaText"] = schemaText
	website["schema"] = schemaMap
	website["indexHtml"] = indexHTML
	payload["website"] = website
	raw, err := json.MarshalIndent(payload, "", "  ")
	if err != nil {
		return "", fmt.Errorf("序列化 result.json 失败: %w", err)
	}
	return string(raw), nil
}

func ensureAISiteCompleteHTML(indexHTML string) error {
	lower := strings.ToLower(indexHTML)
	if !strings.Contains(lower, "<!doctype html") {
		return fmt.Errorf("HTML 缺少 <!DOCTYPE html>")
	}
	for _, token := range []string{"</html>", "</body>"} {
		if !strings.Contains(lower, token) {
			return fmt.Errorf("HTML 缺少 %s", token)
		}
	}
	if strings.Count(lower, "<script") != strings.Count(lower, "</script>") {
		return fmt.Errorf("HTML script 标签未闭合")
	}
	return nil
}

func cleanAISiteLLMMarkdown(text string) string {
	text = strings.TrimSpace(text)
	text = strings.TrimPrefix(text, "```markdown")
	text = strings.TrimPrefix(text, "```md")
	text = strings.TrimPrefix(text, "```")
	text = strings.TrimSuffix(text, "```")
	return strings.TrimSpace(text)
}

func cleanAISiteLLMHTML(text string) string {
	text = strings.TrimSpace(text)
	if idx := strings.Index(strings.ToLower(text), "<!doctype html"); idx >= 0 {
		text = text[idx:]
	}
	text = strings.TrimPrefix(text, "```html")
	text = strings.TrimPrefix(text, "```")
	text = strings.TrimSuffix(text, "```")
	return strings.TrimSpace(text)
}

func summarizeAISiteConversationInput(input string) string {
	input = strings.Join(strings.Fields(strings.TrimSpace(input)), " ")
	return truncateAISiteConversationText(input, 200)
}

func truncateAISiteConversationText(text string, limit int) string {
	runes := []rune(strings.TrimSpace(text))
	if limit <= 0 || len(runes) <= limit {
		return string(runes)
	}
	return string(runes[:limit])
}
