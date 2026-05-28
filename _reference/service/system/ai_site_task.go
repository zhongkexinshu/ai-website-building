package system

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/flipped-aurora/gin-vue-admin/server/global"
	systemModel "github.com/flipped-aurora/gin-vue-admin/server/model/system"
	systemReq "github.com/flipped-aurora/gin-vue-admin/server/model/system/request"
	"github.com/google/uuid"
	"go.uber.org/zap"
	"golang.org/x/net/html"
	"gorm.io/datatypes"

	"github.com/flipped-aurora/gin-vue-admin/server/utils/upload"
)

const (
	aiSiteTaskStatusPending   = "pending"
	aiSiteTaskStatusRunning   = "running"
	aiSiteTaskStatusSucceeded = "succeeded"
	aiSiteTaskStatusFailed    = "failed"
)

type AISiteTaskService struct{}

type aiSiteProjectInfoTask struct {
	mu            sync.RWMutex
	TaskID        string
	ApplicationID uint
	Status        string
	Message       string
	BaseInput     string
	Request       systemReq.AISiteProjectInfoRequest
	TemplateID    uint
	Result        *systemReq.AISiteTaskResult
	CreatedAt     time.Time
	UpdatedAt     time.Time
}

var aiSiteTaskStageProgress = map[string]int{
	"project_info": 15,
	"prd":          45,
	"schema":       70,
	"html":         90,
	"website":      100,
}

var aiSiteProjectInfoTasks sync.Map

func (s *AISiteTaskService) CreateAnalyzeProjectInfoTask(req systemReq.AISiteProjectInfoRequest, claims ...*systemReq.CustomClaims) (systemReq.AISiteProjectInfoTaskCreateResponse, error) {
	now := time.Now()
	taskID := uuid.NewString()
	if err := validateAISiteMaterialURLs(req.Urls); err != nil {
		return systemReq.AISiteProjectInfoTaskCreateResponse{}, err
	}
	baseInput := buildProjectInfoInput(req)

	applicationID, err := s.createAISiteApplication(taskID, req, firstAISiteClaims(claims), 0)
	if err != nil {
		return systemReq.AISiteProjectInfoTaskCreateResponse{}, err
	}

	task := &aiSiteProjectInfoTask{
		TaskID:        taskID,
		ApplicationID: applicationID,
		Status:        aiSiteTaskStatusPending,
		Message:       "任务已提交",
		BaseInput:     baseInput,
		Request:       req,
		CreatedAt:     now,
		UpdatedAt:     now,
	}
	aiSiteProjectInfoTasks.Store(taskID, task)

	go s.runAnalyzeProjectInfoTask(taskID)

	return systemReq.AISiteProjectInfoTaskCreateResponse{
		ID:            applicationID,
		TaskID:        taskID,
		Status:        task.Status,
		ApplicationID: applicationID,
		TemplateID:    0,
	}, nil
}

func (s *AISiteTaskService) CreateTemplateWebsiteTask(req systemReq.AISiteTemplateWebsiteCreateRequest, claims ...*systemReq.CustomClaims) (systemReq.AISiteProjectInfoTaskCreateResponse, error) {
	projectReq := systemReq.AISiteProjectInfoRequest{
		Content: strings.TrimSpace(req.Content),
		Urls:    compactStrings(req.Urls),
		Model:   strings.TrimSpace(req.Model),
	}
	if strings.TrimSpace(projectReq.Content) == "" && len(projectReq.Urls) == 0 {
		return systemReq.AISiteProjectInfoTaskCreateResponse{}, fmt.Errorf("content 和 urls 至少填写一项")
	}
	if err := validateAISiteMaterialURLs(projectReq.Urls); err != nil {
		return systemReq.AISiteProjectInfoTaskCreateResponse{}, err
	}
	if err := validateAISiteHTMLTemplateID(req.TemplateID); err != nil {
		return systemReq.AISiteProjectInfoTaskCreateResponse{}, err
	}

	now := time.Now()
	taskID := uuid.NewString()
	baseInput := buildProjectInfoInput(projectReq)
	applicationID, err := s.createAISiteApplication(taskID, projectReq, firstAISiteClaims(claims), req.TemplateID)
	if err != nil {
		return systemReq.AISiteProjectInfoTaskCreateResponse{}, err
	}

	task := &aiSiteProjectInfoTask{
		TaskID:        taskID,
		ApplicationID: applicationID,
		Status:        aiSiteTaskStatusPending,
		Message:       "模板建站任务已提交",
		BaseInput:     baseInput,
		Request:       projectReq,
		TemplateID:    req.TemplateID,
		CreatedAt:     now,
		UpdatedAt:     now,
	}
	aiSiteProjectInfoTasks.Store(taskID, task)
	go s.runAnalyzeProjectInfoTask(taskID)

	return systemReq.AISiteProjectInfoTaskCreateResponse{
		ID:            applicationID,
		TaskID:        taskID,
		Status:        task.Status,
		ApplicationID: applicationID,
		TemplateID:    req.TemplateID,
	}, nil
}

func (s *AISiteTaskService) GetTemplateWebsiteTask(taskID string) (systemReq.AISiteProjectInfoTaskResponse, error) {
	return s.GetAnalyzeProjectInfoTask(taskID)
}

func (s *AISiteTaskService) createAISiteApplication(taskID string, req systemReq.AISiteProjectInfoRequest, claims *systemReq.CustomClaims, templateID uint) (uint, error) {
	if claims == nil || global.GVA_DB == nil {
		return 0, nil
	}
	brandID, err := resolveAISiteBrandID(claims, 0)
	if err != nil {
		return 0, err
	}

	fileList, err := json.Marshal(compactStrings(req.Urls))
	if err != nil {
		return 0, fmt.Errorf("序列化文件列表失败: %w", err)
	}

	item := systemModel.GeoAISiteApplication{
		BrandID:    brandID,
		AgencyID:   claims.BaseClaims.AgencyID,
		OperatorID: claims.BaseClaims.OperatorID,
		UserID:     claims.BaseClaims.ID,
		TemplateID: templateID,
		Status:     systemModel.AISiteApplicationStatusPendingSupplement,
		UserInput:  strings.TrimSpace(req.Content),
		FileList:   datatypes.JSON(fileList),
	}
	if strings.TrimSpace(item.UserInput) == "" {
		item.UserInput = ""
	}

	if err := global.GVA_DB.Create(&item).Error; err != nil {
		return 0, fmt.Errorf("创建AI建站应用记录失败: %w", err)
	}

	if global.GVA_LOG != nil {
		global.GVA_LOG.Info("AI 建站应用记录已创建",
			zap.String("taskId", taskID),
			zap.Uint("applicationId", item.ID),
		)
	}
	return item.ID, nil
}

func firstAISiteClaims(items []*systemReq.CustomClaims) *systemReq.CustomClaims {
	if len(items) == 0 {
		return nil
	}
	return items[0]
}

func (s *AISiteTaskService) GetAISiteApplicationList(req systemReq.AISiteApplicationListRequest, claims *systemReq.CustomClaims) (list []systemReq.AISiteApplicationResponse, total int64, err error) {
	if global.GVA_DB == nil {
		return nil, 0, fmt.Errorf("数据库未初始化")
	}

	db, err := scopedAISiteApplicationDB(claims)
	if err != nil {
		return nil, 0, err
	}
	if req.ID != 0 {
		db = db.Where("id = ?", req.ID)
	}
	if req.TemplateID != 0 {
		db = db.Where("template_id = ?", req.TemplateID)
	}
	if keyword := strings.TrimSpace(req.Keyword); keyword != "" {
		like := "%" + keyword + "%"
		db = db.Where(
			"user_input LIKE ? OR html_url LIKE ? OR result_url LIKE ? OR schema_url LIKE ? OR prd_url LIKE ?",
			like, like, like, like, like,
		)
	}
	if len(req.CreatedAtRange) == 2 && strings.TrimSpace(req.CreatedAtRange[0]) != "" && strings.TrimSpace(req.CreatedAtRange[1]) != "" {
		db = db.Where("created_at BETWEEN ? AND ?", req.CreatedAtRange[0], req.CreatedAtRange[1])
	}

	if err = db.Count(&total).Error; err != nil {
		return nil, 0, err
	}

	var applications []systemModel.GeoAISiteApplication
	if err = db.Order("created_at desc").Scopes(req.PageInfo.Paginate()).Find(&applications).Error; err != nil {
		return nil, 0, err
	}
	list = make([]systemReq.AISiteApplicationResponse, 0, len(applications))
	for _, item := range applications {
		list = append(list, buildAISiteApplicationResponse(item))
	}
	return list, total, nil
}

func (s *AISiteTaskService) GetAISiteApplicationDetail(id uint, claims *systemReq.CustomClaims) (systemReq.AISiteApplicationResponse, error) {
	if global.GVA_DB == nil {
		return systemReq.AISiteApplicationResponse{}, fmt.Errorf("数据库未初始化")
	}
	if id == 0 {
		return systemReq.AISiteApplicationResponse{}, fmt.Errorf("id 不能为空")
	}

	db, err := scopedAISiteApplicationDB(claims)
	if err != nil {
		return systemReq.AISiteApplicationResponse{}, err
	}
	var item systemModel.GeoAISiteApplication
	if err := db.Where("id = ?", id).First(&item).Error; err != nil {
		return systemReq.AISiteApplicationResponse{}, err
	}
	resp := buildAISiteApplicationResponse(item)
	applyAISiteApplicationLiveTaskState(&resp)
	return resp, nil
}

func buildAISiteApplicationResponse(item systemModel.GeoAISiteApplication) systemReq.AISiteApplicationResponse {
	return systemReq.AISiteApplicationResponse{
		ID:         item.ID,
		CreatedAt:  item.CreatedAt,
		UpdatedAt:  item.UpdatedAt,
		BrandID:    item.BrandID,
		AgencyID:   item.AgencyID,
		OperatorID: item.OperatorID,
		UserID:     item.UserID,
		TemplateID: item.TemplateID,
		Status:     item.Status,
		UserInput:  item.UserInput,
		FileList:   item.FileList,
		HtmlURL:    item.HtmlURL,
		ResultURL:  item.ResultURL,
		SchemaURL:  item.SchemaURL,
		PRDURL:     item.PRDURL,
	}
}

func applyAISiteApplicationLiveTaskState(resp *systemReq.AISiteApplicationResponse) {
	if resp == nil || resp.ID == 0 {
		return
	}
	aiSiteProjectInfoTasks.Range(func(_, value any) bool {
		task, ok := value.(*aiSiteProjectInfoTask)
		if !ok || task.ApplicationID != resp.ID {
			return true
		}
		task.mu.RLock()
		resp.TaskID = task.TaskID
		resp.Message = task.Message
		if task.Result != nil {
			resp.Stage = task.Result.Stage
		}
		resp.Done = task.Status == aiSiteTaskStatusSucceeded
		task.mu.RUnlock()
		return false
	})
}

func validateAISiteHTMLTemplateID(templateID uint) error {
	if templateID == 0 || global.GVA_DB == nil {
		return nil
	}
	var count int64
	if err := global.GVA_DB.Model(&systemModel.GeoHTMLTemplate{}).
		Where("id = ? AND status = ?", templateID, systemModel.HTMLTemplateStatusEnabled).
		Count(&count).Error; err != nil {
		return fmt.Errorf("校验HTML模板失败: %w", err)
	}
	if count == 0 {
		return fmt.Errorf("模板不存在或不可用: %d", templateID)
	}
	return nil
}

func (s *AISiteTaskService) GetAnalyzeProjectInfoTask(taskID string) (systemReq.AISiteProjectInfoTaskResponse, error) {
	taskValue, ok := aiSiteProjectInfoTasks.Load(taskID)
	if !ok {
		return systemReq.AISiteProjectInfoTaskResponse{}, fmt.Errorf("任务不存在")
	}

	task := taskValue.(*aiSiteProjectInfoTask)
	task.mu.RLock()
	resp := systemReq.AISiteProjectInfoTaskResponse{
		ID:            task.ApplicationID,
		ApplicationID: task.ApplicationID,
		TemplateID:    task.TemplateID,
		TaskID:        task.TaskID,
		Status:        task.Status,
		Msg:           task.Message,
	}
	if task.Result != nil {
		resultCopy := *task.Result
		if task.Result.ProjectInfo != nil {
			projectInfoCopy := *task.Result.ProjectInfo
			resultCopy.ProjectInfo = &projectInfoCopy
		}
		if task.Result.PRD != nil {
			prdCopy := *task.Result.PRD
			resultCopy.PRD = &prdCopy
		}
		if task.Result.Website != nil {
			websiteCopy := *task.Result.Website
			if task.Result.Website.Schema != nil {
				schemaCopy := make(map[string]any, len(task.Result.Website.Schema))
				for key, value := range task.Result.Website.Schema {
					schemaCopy[key] = value
				}
				websiteCopy.Schema = schemaCopy
			}
			resultCopy.Website = &websiteCopy
		}
		resp.Result = &resultCopy
	}
	task.mu.RUnlock()
	return resp, nil
}

func (s *AISiteTaskService) SubmitAnalyzeProjectInfoSupplement(req systemReq.AISiteProjectInfoSupplementRequest) (systemReq.AISiteProjectInfoTaskCreateResponse, error) {
	taskValue, ok := aiSiteProjectInfoTasks.Load(req.TaskID)
	if !ok {
		return systemReq.AISiteProjectInfoTaskCreateResponse{}, fmt.Errorf("任务不存在")
	}

	supplements := normalizeSupplementItems(req.Items)
	if len(supplements) == 0 {
		return systemReq.AISiteProjectInfoTaskCreateResponse{}, fmt.Errorf("补充信息不能为空")
	}

	task := taskValue.(*aiSiteProjectInfoTask)
	task.mu.Lock()
	var projectInfoResult *systemReq.AISiteProjectInfoResponse
	if task.Result != nil {
		projectInfoResult = task.Result.ProjectInfo
	}
	task.Request.Content = buildAnalyzeProjectInfoSupplementContent(task.BaseInput, projectInfoResult, supplements)
	task.Status = aiSiteTaskStatusPending
	task.Message = "补充信息已提交，开始生成PRD"
	task.Result = &systemReq.AISiteTaskResult{
		Stage:       "project_info",
		ProjectInfo: projectInfoResult,
	}
	task.UpdatedAt = time.Now()
	applicationID := task.ApplicationID
	task.mu.Unlock()

	if applicationID != 0 && global.GVA_DB != nil {
		_ = global.GVA_DB.Model(&systemModel.GeoAISiteApplication{}).
			Where("id = ?", applicationID).
			Update("status", systemModel.AISiteApplicationStatusPRDRunning).Error
	}

	go s.runGeneratePRDTask(req.TaskID, supplements)

	return systemReq.AISiteProjectInfoTaskCreateResponse{
		ID:            applicationID,
		TaskID:        req.TaskID,
		Status:        aiSiteTaskStatusPending,
		ApplicationID: applicationID,
		TemplateID:    task.TemplateID,
	}, nil
}

func (s *AISiteTaskService) SubmitTemplateWebsiteSupplement(req systemReq.AISiteProjectInfoSupplementRequest) (systemReq.AISiteProjectInfoTaskCreateResponse, error) {
	taskValue, ok := aiSiteProjectInfoTasks.Load(req.TaskID)
	if !ok {
		return systemReq.AISiteProjectInfoTaskCreateResponse{}, fmt.Errorf("任务不存在")
	}

	supplements := normalizeSupplementItems(req.Items)
	if len(supplements) == 0 {
		return systemReq.AISiteProjectInfoTaskCreateResponse{}, fmt.Errorf("补充信息不能为空")
	}

	task := taskValue.(*aiSiteProjectInfoTask)
	if task.TemplateID == 0 {
		return systemReq.AISiteProjectInfoTaskCreateResponse{}, fmt.Errorf("当前任务不是模板建站任务")
	}

	task.mu.Lock()
	var projectInfoResult *systemReq.AISiteProjectInfoResponse
	if task.Result != nil {
		projectInfoResult = task.Result.ProjectInfo
	}
	task.Request.Content = buildAnalyzeProjectInfoSupplementContent(task.BaseInput, projectInfoResult, supplements)
	task.Status = aiSiteTaskStatusPending
	task.Message = "补充信息已提交，开始模板建站"
	task.Result = &systemReq.AISiteTaskResult{
		Stage:       "project_info",
		ProjectInfo: projectInfoResult,
	}
	task.UpdatedAt = time.Now()
	applicationID := task.ApplicationID
	templateID := task.TemplateID
	task.mu.Unlock()

	if applicationID != 0 && global.GVA_DB != nil {
		_ = global.GVA_DB.Model(&systemModel.GeoAISiteApplication{}).
			Where("id = ?", applicationID).
			Update("status", systemModel.AISiteApplicationStatusWebsiteGenerating).Error
	}

	go s.runTemplateWebsiteTask(req.TaskID)

	return systemReq.AISiteProjectInfoTaskCreateResponse{
		ID:            applicationID,
		TaskID:        req.TaskID,
		Status:        aiSiteTaskStatusPending,
		ApplicationID: applicationID,
		TemplateID:    templateID,
	}, nil
}

func (s *AISiteTaskService) runAnalyzeProjectInfoTask(taskID string) {
	taskValue, ok := aiSiteProjectInfoTasks.Load(taskID)
	if !ok {
		return
	}

	task := taskValue.(*aiSiteProjectInfoTask)
	task.mu.Lock()
	task.Status = aiSiteTaskStatusRunning
	task.Message = "模型处理中"
	task.UpdatedAt = time.Now()
	task.mu.Unlock()

	result, err := (&AISiteService{}).AnalyzeProjectInfo(context.Background(), task.Request)
	if err != nil {
		task.mu.Lock()
		task.Status = aiSiteTaskStatusFailed
		task.Message = err.Error()
		task.UpdatedAt = time.Now()
		task.mu.Unlock()
		if global.GVA_LOG != nil {
			global.GVA_LOG.Error("AI 建站项目分析异步任务失败",
				zap.String("taskId", taskID),
				zap.Error(err),
			)
		}
		return
	}
	task.mu.Lock()
	task.Result = &systemReq.AISiteTaskResult{
		Stage:       "project_info",
		ProjectInfo: &result,
	}
	task.Status = aiSiteTaskStatusSucceeded
	task.Message = "处理成功"
	task.UpdatedAt = time.Now()
	task.mu.Unlock()
}

func normalizeSupplementItems(items []systemReq.AISiteProjectInfoSupplementItem) []systemReq.AISiteProjectInfoSupplementItem {
	allowed := map[string]struct{}{
		"project_name":     {},
		"business_type":    {},
		"target_users":     {},
		"core_functions":   {},
		"navigation_items": {},
		"module_tabs":      {},
		"theme_color":      {},
		"references":       {},
	}
	result := make([]systemReq.AISiteProjectInfoSupplementItem, 0, len(items))
	seen := make(map[string]struct{}, len(items))
	for _, item := range items {
		item.Key = normalizeAISiteSupplementKey(item.Key)
		item.Value = strings.TrimSpace(item.Value)
		item.Values = compactStrings(item.Values)
		if item.Key == "" {
			continue
		}
		if _, ok := allowed[item.Key]; !ok {
			continue
		}
		if item.Value == "" && len(item.Values) == 0 {
			continue
		}
		if item.Value == "" && len(item.Values) > 0 {
			item.Value = strings.Join(item.Values, "、")
		}
		if _, exists := seen[item.Key]; exists {
			continue
		}
		seen[item.Key] = struct{}{}
		result = append(result, item)
	}
	return result
}

func normalizeAISiteSupplementKey(key string) string {
	key = strings.TrimSpace(key)
	switch key {
	case "projectName":
		return "project_name"
	case "businessType":
		return "business_type"
	case "targetUsers":
		return "target_users"
	case "coreFunctions":
		return "core_functions"
	case "navigationItems":
		return "navigation_items"
	case "moduleTabs":
		return "module_tabs"
	case "themeColor":
		return "theme_color"
	default:
		return key
	}
}

func buildAnalyzeProjectInfoSupplementContent(baseInput string, result *systemReq.AISiteProjectInfoResponse, items []systemReq.AISiteProjectInfoSupplementItem) string {
	var builder strings.Builder
	builder.WriteString(strings.TrimSpace(baseInput))

	if result != nil {
		existing := summarizeExistingProjectInfo(result.ProjectInfo)
		if existing != "" {
			builder.WriteString("\n\n当前已整理出的项目信息：\n")
			builder.WriteString(existing)
		}
	}

	builder.WriteString("\n\n用户补充确认的信息：\n")
	for _, item := range items {
		builder.WriteString("- ")
		builder.WriteString(mapSupplementKeyToLabel(item.Key))
		builder.WriteString("：")
		builder.WriteString(item.Value)
		builder.WriteString("\n")
	}
	return strings.TrimSpace(builder.String())
}

func (s *AISiteTaskService) runGeneratePRDTask(taskID string, items []systemReq.AISiteProjectInfoSupplementItem) {
	taskValue, ok := aiSiteProjectInfoTasks.Load(taskID)
	if !ok {
		return
	}

	task := taskValue.(*aiSiteProjectInfoTask)
	task.mu.Lock()
	task.Status = aiSiteTaskStatusRunning
	task.Message = "PRD生成中"
	task.UpdatedAt = time.Now()
	baseInput := task.BaseInput
	var projectInfoResult *systemReq.AISiteProjectInfoResponse
	if task.Result != nil {
		projectInfoResult = task.Result.ProjectInfo
	}
	outputDir, err := ensureGeneratedWebsiteArtifactsDir(taskID, task.ApplicationID)
	if err != nil && global.GVA_LOG != nil {
		global.GVA_LOG.Warn("AI 建站 PRD 输出目录创建失败",
			zap.String("taskId", taskID),
			zap.Error(err),
		)
		outputDir = ""
	}
	task.Result = &systemReq.AISiteTaskResult{
		Stage:       "prd",
		ProjectInfo: projectInfoResult,
		PRD: &systemReq.AISitePRDResponse{
			OutputDir: outputDir,
		},
	}
	task.mu.Unlock()

	prdPrompt := buildPRDGenerationInput(baseInput, projectInfoResult, items)
	prdResult, err := (&AISiteService{}).GeneratePRDStream(
		context.Background(),
		task.Request.Model,
		prdPrompt,
		func(text string) {
			task.mu.Lock()
			if task.Result != nil && task.Result.PRD != nil {
				task.Result.PRD.Content += text
			}
			task.UpdatedAt = time.Now()
			task.mu.Unlock()
		},
		func(responseID string) {
			task.mu.Lock()
			if task.Result != nil && task.Result.PRD != nil {
				task.Result.PRD.ResponseID = responseID
			}
			task.UpdatedAt = time.Now()
			task.mu.Unlock()
		},
	)
	if err != nil {
		errMessage := err.Error()
		if errors.Is(err, context.DeadlineExceeded) {
			errMessage = fmt.Sprintf("官网生成超过%d分钟仍未完成，请稍后重试或减少页面内容复杂度", int(aiSiteWebsiteGenerationTimeout/time.Minute))
		}
		task.mu.Lock()
		task.Status = aiSiteTaskStatusFailed
		task.Message = errMessage
		task.UpdatedAt = time.Now()
		applicationID := task.ApplicationID
		task.mu.Unlock()
		if applicationID != 0 && global.GVA_DB != nil {
			_ = global.GVA_DB.Model(&systemModel.GeoAISiteApplication{}).
				Where("id = ?", applicationID).
				Update("status", systemModel.AISiteApplicationStatusFailed).Error
		}
		if outputDir != "" {
			if syncErr := s.syncPRDMarkdownArtifact(taskID, outputDir, applicationID, task.snapshotResult(), false); syncErr != nil && global.GVA_LOG != nil {
				global.GVA_LOG.Warn("AI 建站 PRD 失败后同步失败",
					zap.String("taskId", taskID),
					zap.Error(syncErr),
				)
			}
		}
		if global.GVA_LOG != nil {
			global.GVA_LOG.Error("AI 建站 PRD 异步任务失败",
				zap.String("taskId", taskID),
				zap.Error(err),
			)
		}
		return
	}
	prdResult.Content = ensureAISitePRDModuleTemplateSelections(prdResult.Content)

	task.mu.Lock()
	task.Result = &systemReq.AISiteTaskResult{
		Stage:       "prd",
		ProjectInfo: projectInfoResult,
		PRD:         &prdResult,
	}
	if task.Result.PRD != nil && strings.TrimSpace(task.Result.PRD.OutputDir) == "" {
		task.Result.PRD.OutputDir = outputDir
	}
	if outputDir != "" {
		task.mu.Unlock()
		if syncErr := s.syncPRDMarkdownArtifact(taskID, outputDir, task.ApplicationID, task.snapshotResult(), true); syncErr != nil && global.GVA_LOG != nil {
			global.GVA_LOG.Warn("AI 建站 PRD 完成后同步失败",
				zap.String("taskId", taskID),
				zap.Error(syncErr),
			)
		}
		task.mu.Lock()
	}
	task.Status = aiSiteTaskStatusSucceeded
	task.Message = "PRD生成成功"
	task.UpdatedAt = time.Now()
	task.mu.Unlock()
}

func (s *AISiteTaskService) GetAnalyzeProjectInfoPRDStream(taskID string) (systemReq.AISitePRDStreamTaskResponse, error) {
	taskValue, ok := aiSiteProjectInfoTasks.Load(taskID)
	if !ok {
		return systemReq.AISitePRDStreamTaskResponse{}, fmt.Errorf("任务不存在")
	}

	task := taskValue.(*aiSiteProjectInfoTask)
	task.mu.RLock()
	defer task.mu.RUnlock()

	resp := systemReq.AISitePRDStreamTaskResponse{
		ID:            task.ApplicationID,
		ApplicationID: task.ApplicationID,
		TaskID:        task.TaskID,
		Status:        task.Status,
		Msg:           task.Message,
	}
	if task.Result != nil {
		resp.Stage = task.Result.Stage
		if task.Result.PRD != nil {
			resp.Content = task.Result.PRD.Content
			resp.ResponseID = task.Result.PRD.ResponseID
		}
	}
	resp.Done = task.Status == aiSiteTaskStatusSucceeded && resp.Stage == "prd"
	return resp, nil
}

func (s *AISiteTaskService) SaveAnalyzeProjectInfoPRD(req systemReq.AISiteSavePRDRequest) (systemReq.AISitePRDStreamTaskResponse, error) {
	taskID := strings.TrimSpace(req.TaskID)
	applicationID := req.ID
	prdContent := strings.TrimSpace(req.PRD)
	if prdContent == "" {
		prdContent = strings.TrimSpace(req.Content)
	}
	if applicationID == 0 && taskID == "" {
		return systemReq.AISitePRDStreamTaskResponse{}, fmt.Errorf("id 不能为空")
	}
	if prdContent == "" {
		return systemReq.AISitePRDStreamTaskResponse{}, fmt.Errorf("prd 不能为空")
	}
	if applicationID != 0 {
		if err := validateAISiteApplicationExists(applicationID); err != nil {
			return systemReq.AISitePRDStreamTaskResponse{}, err
		}
	}

	task, ok := findAISiteProjectInfoTaskForPRDSave(taskID, applicationID)
	if !ok {
		if taskID == "" {
			taskID = fmt.Sprintf("application-%d", applicationID)
		}
		task = &aiSiteProjectInfoTask{
			TaskID:        taskID,
			Status:        aiSiteTaskStatusPending,
			Message:       "根据保存PRD请求恢复任务",
			BaseInput:     "",
			ApplicationID: applicationID,
			Request: systemReq.AISiteProjectInfoRequest{
				Content: "",
			},
			CreatedAt: time.Now(),
			UpdatedAt: time.Now(),
		}
		aiSiteProjectInfoTasks.Store(taskID, task)
	}
	if applicationID == 0 {
		applicationID = task.ApplicationID
	}
	if taskID == "" {
		taskID = task.TaskID
	}

	task.mu.Lock()
	if applicationID != 0 {
		task.ApplicationID = applicationID
	}
	if task.Result == nil {
		task.Result = &systemReq.AISiteTaskResult{}
	}
	task.Result.Stage = "prd"
	if task.Result.PRD == nil {
		task.Result.PRD = &systemReq.AISitePRDResponse{}
	}
	task.Result.PRD.Content = prdContent
	task.Status = aiSiteTaskStatusSucceeded
	task.Message = "PRD文档保存成功"
	task.UpdatedAt = time.Now()
	outputDir := strings.TrimSpace(task.Result.PRD.OutputDir)
	applicationID = task.ApplicationID
	task.mu.Unlock()

	if outputDir == "" {
		var err error
		outputDir, err = ensureGeneratedWebsiteArtifactsDir(taskID, applicationID)
		if err != nil {
			return systemReq.AISitePRDStreamTaskResponse{}, err
		}
		task.mu.Lock()
		if task.Result != nil && task.Result.PRD != nil {
			task.Result.PRD.OutputDir = outputDir
		}
		task.mu.Unlock()
	}

	snapshot := task.snapshotResult()
	if err := persistAISitePRDArtifactSnapshot(taskID, outputDir, snapshot); err != nil {
		return systemReq.AISitePRDStreamTaskResponse{}, err
	}
	if syncErr := syncAISitePRDArtifactToOSS(applicationID, prdContent); syncErr != nil {
		if global.GVA_LOG != nil {
			global.GVA_LOG.Warn("AI 建站 PRD 保存后同步 OSS 失败",
				zap.String("taskId", taskID),
				zap.Error(syncErr),
			)
		}
	} else if shouldCleanupAISiteGeneratedArtifactsAfterOSS(applicationID) {
		cleanupAISiteGeneratedArtifactFiles(filepath.Join(outputDir, "prd.md"))
	}
	if applicationID != 0 && global.GVA_DB != nil {
		_ = global.GVA_DB.Model(&systemModel.GeoAISiteApplication{}).
			Where("id = ?", applicationID).
			Update("status", systemModel.AISiteApplicationStatusPRDRunning).Error
	}

	return systemReq.AISitePRDStreamTaskResponse{
		ID:            applicationID,
		ApplicationID: applicationID,
		TaskID:        taskID,
		Status:        aiSiteTaskStatusSucceeded,
		Stage:         "prd",
		Msg:           "PRD文档保存成功",
		Content:       prdContent,
		Done:          true,
		ResponseID:    snapshotPRDResponseID(snapshot),
	}, nil
}

func (s *AISiteTaskService) CreateGenerateWebsiteFromPRDTask(req systemReq.AISiteGenerateFromPRDRequest) (systemReq.AISiteProjectInfoTaskCreateResponse, error) {
	taskValue, ok := aiSiteProjectInfoTasks.Load(req.TaskID)
	if !ok {
		return systemReq.AISiteProjectInfoTaskCreateResponse{}, fmt.Errorf("任务不存在")
	}

	task := taskValue.(*aiSiteProjectInfoTask)
	task.mu.Lock()
	if task.Result == nil || task.Result.PRD == nil || strings.TrimSpace(task.Result.PRD.Content) == "" {
		task.mu.Unlock()
		return systemReq.AISiteProjectInfoTaskCreateResponse{}, fmt.Errorf("PRD 尚未生成完成")
	}

	if strings.TrimSpace(req.Model) != "" {
		task.Request.Model = strings.TrimSpace(req.Model)
	}
	task.Status = aiSiteTaskStatusPending
	task.Message = "开始根据PRD生成官网"
	task.Result.Stage = "prd"
	task.Result.Website = &systemReq.AISiteGenerateResponse{}
	if task.Result.PRD != nil && strings.TrimSpace(task.Result.PRD.OutputDir) != "" {
		task.Result.Website.OutputDir = task.Result.PRD.OutputDir
	}
	task.UpdatedAt = time.Now()
	applicationID := task.ApplicationID
	task.mu.Unlock()

	if applicationID != 0 && global.GVA_DB != nil {
		_ = global.GVA_DB.Model(&systemModel.GeoAISiteApplication{}).
			Where("id = ?", applicationID).
			Update("status", systemModel.AISiteApplicationStatusWebsiteGenerating).Error
	}

	go s.runGenerateWebsiteTask(req.TaskID, req)

	return systemReq.AISiteProjectInfoTaskCreateResponse{
		ID:            task.ApplicationID,
		TaskID:        req.TaskID,
		Status:        aiSiteTaskStatusPending,
		ApplicationID: task.ApplicationID,
		TemplateID:    task.TemplateID,
	}, nil
}

func (s *AISiteTaskService) runGenerateWebsiteTask(taskID string, req systemReq.AISiteGenerateFromPRDRequest) {
	taskValue, ok := aiSiteProjectInfoTasks.Load(taskID)
	if !ok {
		return
	}

	task := taskValue.(*aiSiteProjectInfoTask)
	task.mu.Lock()
	task.Status = aiSiteTaskStatusRunning
	task.Message = "schema生成中"
	task.UpdatedAt = time.Now()
	prdContent := ""
	if task.Result != nil && task.Result.PRD != nil {
		prdContent = task.Result.PRD.Content
	}
	baseInput := task.BaseInput
	if task.Result == nil {
		task.Result = &systemReq.AISiteTaskResult{}
	}
	if task.Result.Website == nil {
		task.Result.Website = &systemReq.AISiteGenerateResponse{}
	}
	task.mu.Unlock()

	outputDir := ""
	var initErr error
	task.mu.RLock()
	if task.Result != nil && task.Result.PRD != nil {
		outputDir = strings.TrimSpace(task.Result.PRD.OutputDir)
	}
	task.mu.RUnlock()
	if outputDir == "" {
		outputDir, initErr = ensureGeneratedWebsiteArtifactsDir(taskID, task.ApplicationID)
	} else {
		initErr = nil
	}
	if initErr == nil {
		task.mu.Lock()
		task.Result.Website.OutputDir = outputDir
		task.UpdatedAt = time.Now()
		task.mu.Unlock()
		_ = persistGeneratedWebsiteArtifactsSnapshot(taskID, outputDir, task.snapshotResult())
	}

	generateReq := systemReq.AISiteGenerateRequest{
		Prompt:          buildWebsiteGenerationPrompt(prdContent, baseInput),
		Model:           strings.TrimSpace(req.Model),
		MaxOutputTokens: req.MaxOutputTokens,
		Temperature:     req.Temperature,
	}

	ctx, cancel := context.WithTimeout(context.Background(), aiSiteWebsiteGenerationTimeout)
	defer cancel()

	result, err := (&AISiteService{}).GenerateWebsiteByModuleQueue(
		ctx,
		prdContent,
		baseInput,
		generateReq,
		aiSiteModuleQueueCallbacks{
			OnModuleStart: func(item systemReq.AISiteWebsiteModuleQueueItem) {
				task.mu.Lock()
				task.Message = item.Message
				if task.Result == nil {
					task.Result = &systemReq.AISiteTaskResult{}
				}
				task.Result.Stage = "module_" + item.Index
				if task.Result.Website == nil {
					task.Result.Website = &systemReq.AISiteGenerateResponse{}
				}
				task.Result.Website.ModuleQueue = upsertAISiteModuleQueueItem(task.Result.Website.ModuleQueue, item)
				task.UpdatedAt = time.Now()
				task.mu.Unlock()
				if outputDir != "" {
					_ = persistGeneratedWebsiteArtifactsSnapshot(taskID, outputDir, task.snapshotResult())
				}
			},
			OnModuleRetry: func(item systemReq.AISiteWebsiteModuleQueueItem, attempt int) {
				task.mu.Lock()
				if task.Result == nil {
					task.Result = &systemReq.AISiteTaskResult{}
				}
				task.Result.Stage = "module_" + item.Index
				if task.Result.Website == nil {
					task.Result.Website = &systemReq.AISiteGenerateResponse{}
				}
				task.Message = item.Message
				task.Result.Website.ModuleQueue = upsertAISiteModuleQueueItem(task.Result.Website.ModuleQueue, item)
				task.UpdatedAt = time.Now()
				task.mu.Unlock()
				if outputDir != "" {
					_ = persistGeneratedWebsiteArtifactsSnapshot(taskID, outputDir, task.snapshotResult())
				}
			},
			OnModuleFinish: func(item systemReq.AISiteWebsiteModuleQueueItem, schema *aiSiteModuleSiteSchema) {
				task.mu.Lock()
				if task.Result == nil {
					task.Result = &systemReq.AISiteTaskResult{}
				}
				if item.Status == "success" {
					task.Result.Stage = "module_done_" + item.Index
				} else {
					task.Result.Stage = "module_" + item.Index
				}
				if task.Result.Website == nil {
					task.Result.Website = &systemReq.AISiteGenerateResponse{}
				}
				task.Message = item.Message
				task.Result.Website.ModuleQueue = upsertAISiteModuleQueueItem(task.Result.Website.ModuleQueue, item)
				if schema != nil {
					if schemaMap, schemaText, schemaErr := aiSiteModuleSchemaToMapText(*schema); schemaErr == nil {
						task.Result.Website.Schema = schemaMap
						task.Result.Website.SchemaText = schemaText
					}
				}
				task.UpdatedAt = time.Now()
				task.mu.Unlock()
				if outputDir != "" {
					_ = persistGeneratedWebsiteArtifactsSnapshot(taskID, outputDir, task.snapshotResult())
				}
			},
			OnRenderStarted: func(queue []systemReq.AISiteWebsiteModuleQueueItem, schema *aiSiteModuleSiteSchema) {
				task.mu.Lock()
				if task.Result == nil {
					task.Result = &systemReq.AISiteTaskResult{}
				}
				task.Result.Stage = "render"
				if task.Result.Website == nil {
					task.Result.Website = &systemReq.AISiteGenerateResponse{}
				}
				task.Message = "按模块样式渲染官网页面中"
				task.Result.Website.ModuleQueue = queue
				if schema != nil {
					if schemaMap, schemaText, schemaErr := aiSiteModuleSchemaToMapText(*schema); schemaErr == nil {
						task.Result.Website.Schema = schemaMap
						task.Result.Website.SchemaText = schemaText
					}
				}
				task.UpdatedAt = time.Now()
				task.mu.Unlock()
				if outputDir != "" {
					_ = persistGeneratedWebsiteArtifactsSnapshot(taskID, outputDir, task.snapshotResult())
				}
			},
		},
	)
	if err != nil {
		task.mu.Lock()
		task.Status = aiSiteTaskStatusFailed
		task.Message = err.Error()
		task.UpdatedAt = time.Now()
		applicationID := task.ApplicationID
		task.mu.Unlock()
		if applicationID != 0 && global.GVA_DB != nil {
			_ = global.GVA_DB.Model(&systemModel.GeoAISiteApplication{}).
				Where("id = ?", applicationID).
				Update("status", systemModel.AISiteApplicationStatusFailed).Error
		}
		if outputDir != "" {
			_ = persistGeneratedWebsiteArtifactsSnapshot(taskID, outputDir, task.snapshotResult())
			if syncErr := syncGeneratedWebsiteArtifactsSnapshotToOSS(taskID, outputDir, task.snapshotResult()); syncErr != nil && global.GVA_LOG != nil {
				global.GVA_LOG.Warn("AI 建站官网生成失败后同步失败",
					zap.String("taskId", taskID),
					zap.Error(syncErr),
				)
			}
		}
		if global.GVA_LOG != nil {
			global.GVA_LOG.Error("AI 建站官网生成异步任务失败",
				zap.String("taskId", taskID),
				zap.Error(err),
			)
		}
		return
	}

	task.mu.Lock()
	if task.Result == nil {
		task.Result = &systemReq.AISiteTaskResult{}
	}
	task.Result.Stage = "website"
	task.Result.Website = &result
	if strings.TrimSpace(task.Result.Website.OutputDir) == "" {
		task.Result.Website.OutputDir = outputDir
	}
	outputDir, writeErr := saveGeneratedWebsiteArtifacts(taskID, task.Result)
	if writeErr != nil {
		task.Status = aiSiteTaskStatusFailed
		task.Message = fmt.Sprintf("官网生成成功但落盘失败: %v", writeErr)
		task.UpdatedAt = time.Now()
		task.mu.Unlock()
		if global.GVA_LOG != nil {
			global.GVA_LOG.Error("AI 建站官网生成结果落盘失败",
				zap.String("taskId", taskID),
				zap.Error(writeErr),
			)
		}
		return
	}
	task.Result.Website.OutputDir = outputDir
	applicationID := task.ApplicationID
	task.mu.Unlock()
	if syncErr := syncGeneratedWebsiteArtifactsSnapshotToOSS(taskID, outputDir, task.snapshotResult()); syncErr != nil {
		task.mu.Lock()
		task.Status = aiSiteTaskStatusFailed
		task.Message = fmt.Sprintf("官网生成成功但同步文件URL失败: %v", syncErr)
		task.UpdatedAt = time.Now()
		task.mu.Unlock()
		if applicationID != 0 && global.GVA_DB != nil {
			_ = global.GVA_DB.Model(&systemModel.GeoAISiteApplication{}).
				Where("id = ?", applicationID).
				Update("status", systemModel.AISiteApplicationStatusFailed).Error
		}
		if global.GVA_LOG != nil {
			global.GVA_LOG.Error("AI 建站官网生成完成后同步失败",
				zap.String("taskId", taskID),
				zap.Error(syncErr),
			)
		}
		return
	}
	if shouldCleanupAISiteGeneratedArtifactsAfterOSS(applicationID) {
		cleanupAISiteGeneratedArtifactFiles(
			filepath.Join(outputDir, "index.html"),
			filepath.Join(outputDir, "schema.json"),
			filepath.Join(outputDir, "result.json"),
			filepath.Join(outputDir, "prd.md"),
		)
	}
	task.mu.Lock()
	task.Status = aiSiteTaskStatusSucceeded
	task.Message = "官网生成成功"
	task.UpdatedAt = time.Now()
	task.mu.Unlock()
	if applicationID != 0 && global.GVA_DB != nil {
		_ = global.GVA_DB.Model(&systemModel.GeoAISiteApplication{}).
			Where("id = ?", applicationID).
			Update("status", systemModel.AISiteApplicationStatusSucceeded).Error
	}
	if global.GVA_LOG != nil {
		global.GVA_LOG.Info("AI 建站官网生成结果已落盘",
			zap.String("taskId", taskID),
			zap.String("outputDir", outputDir),
		)
	}
}

func (task *aiSiteProjectInfoTask) snapshotResult() *systemReq.AISiteTaskResult {
	task.mu.RLock()
	defer task.mu.RUnlock()

	result := &systemReq.AISiteTaskResult{}
	if task.Result != nil {
		result.Stage = task.Result.Stage
		if task.Result.ProjectInfo != nil {
			projectInfoCopy := *task.Result.ProjectInfo
			result.ProjectInfo = &projectInfoCopy
		}
		if task.Result.PRD != nil {
			prdCopy := *task.Result.PRD
			result.PRD = &prdCopy
		}
		if task.Result.Website != nil {
			websiteCopy := *task.Result.Website
			if task.Result.Website.Schema != nil {
				schemaCopy := make(map[string]any, len(task.Result.Website.Schema))
				for key, value := range task.Result.Website.Schema {
					schemaCopy[key] = value
				}
				websiteCopy.Schema = schemaCopy
			}
			websiteCopy.ModuleQueue = append([]systemReq.AISiteWebsiteModuleQueueItem(nil), task.Result.Website.ModuleQueue...)
			result.Website = &websiteCopy
		}
	}
	return result
}

func upsertAISiteModuleQueueItem(queue []systemReq.AISiteWebsiteModuleQueueItem, item systemReq.AISiteWebsiteModuleQueueItem) []systemReq.AISiteWebsiteModuleQueueItem {
	for i := range queue {
		if queue[i].Index == item.Index {
			queue[i] = item
			return queue
		}
	}
	return append(queue, item)
}

func saveGeneratedWebsiteArtifacts(taskID string, result *systemReq.AISiteTaskResult) (string, error) {
	if result == nil || result.Website == nil {
		return "", fmt.Errorf("结果为空")
	}

	runDir := strings.TrimSpace(result.Website.OutputDir)
	if runDir == "" {
		var err error
		runDir, err = ensureGeneratedWebsiteArtifactsDir(taskID, lookupAISiteApplicationID(taskID))
		if err != nil {
			return "", err
		}
		result.Website.OutputDir = runDir
	}

	if err := persistGeneratedWebsiteArtifactsSnapshot(taskID, runDir, result); err != nil {
		return "", err
	}
	return runDir, nil
}

func ensureGeneratedWebsiteArtifactsDir(taskID string, applicationID uint) (string, error) {
	baseDir := filepath.Join("service", "system", "testdata", "geo_ai_site_applications")
	folderName := fmt.Sprintf("%d", applicationID)
	if applicationID == 0 {
		folderName = sanitizeTaskIDForPath(taskID)
	}
	runDir := filepath.Join(baseDir, folderName)
	if err := os.MkdirAll(runDir, 0o755); err != nil {
		return "", fmt.Errorf("创建目录失败: %w", err)
	}
	return runDir, nil
}

func persistGeneratedWebsiteArtifactsSnapshot(taskID, runDir string, result *systemReq.AISiteTaskResult) error {
	if strings.TrimSpace(runDir) == "" {
		return fmt.Errorf("输出目录为空")
	}
	if err := os.MkdirAll(runDir, 0o755); err != nil {
		return fmt.Errorf("创建输出目录失败: %w", err)
	}

	schemaText := ""
	indexHTML := ""
	responseID := ""
	prdContent := ""
	prdResponseID := ""
	prdOutputDir := ""
	var schema map[string]any
	var moduleQueue []systemReq.AISiteWebsiteModuleQueueItem
	stage := ""
	if result != nil {
		stage = result.Stage
		if result.PRD != nil {
			prdContent = result.PRD.Content
			prdResponseID = result.PRD.ResponseID
			prdOutputDir = result.PRD.OutputDir
		}
		if result.Website != nil {
			schemaText = result.Website.SchemaText
			indexHTML = result.Website.IndexHTML
			responseID = result.Website.ResponseID
			schema = result.Website.Schema
			moduleQueue = result.Website.ModuleQueue
		}
	}

	if err := os.WriteFile(filepath.Join(runDir, "schema.json"), []byte(schemaText), 0o644); err != nil {
		return fmt.Errorf("写入 schema.json 失败: %w", err)
	}
	if err := os.WriteFile(filepath.Join(runDir, "index.html"), []byte(indexHTML), 0o644); err != nil {
		return fmt.Errorf("写入 index.html 失败: %w", err)
	}
	payload := map[string]any{
		"taskId":    taskID,
		"stage":     stage,
		"outputDir": runDir,
		"prd": map[string]any{
			"content":    prdContent,
			"responseId": prdResponseID,
			"outputDir":  prdOutputDir,
		},
		"website": map[string]any{
			"schemaText":  resultWebsiteString(schemaText),
			"schema":      schema,
			"indexHtml":   resultWebsiteString(indexHTML),
			"responseId":  responseID,
			"moduleQueue": moduleQueue,
		},
	}
	jsonBytes, err := json.MarshalIndent(payload, "", "  ")
	if err != nil {
		return fmt.Errorf("序列化 result.json 失败: %w", err)
	}
	if err := os.WriteFile(filepath.Join(runDir, "result.json"), jsonBytes, 0o644); err != nil {
		return fmt.Errorf("写入 result.json 失败: %w", err)
	}

	return nil
}

func persistAISitePRDArtifactSnapshot(taskID, runDir string, result *systemReq.AISiteTaskResult) error {
	if strings.TrimSpace(runDir) == "" {
		return fmt.Errorf("输出目录为空")
	}
	if result == nil || result.PRD == nil || strings.TrimSpace(result.PRD.Content) == "" {
		return fmt.Errorf("PRD 内容为空")
	}
	if err := os.MkdirAll(runDir, 0o755); err != nil {
		return fmt.Errorf("创建目录失败: %w", err)
	}

	prdContent := result.PRD.Content
	if err := os.WriteFile(filepath.Join(runDir, "prd.md"), []byte(prdContent), 0o644); err != nil {
		return fmt.Errorf("写入 prd.md 失败: %w", err)
	}

	resultPath := filepath.Join(runDir, "result.json")
	payload := map[string]any{}
	if data, err := os.ReadFile(resultPath); err == nil && len(data) > 0 {
		_ = json.Unmarshal(data, &payload)
	}
	payload["taskId"] = taskID
	payload["stage"] = "prd"
	payload["outputDir"] = runDir
	payload["prd"] = map[string]any{
		"content":    prdContent,
		"responseId": result.PRD.ResponseID,
		"outputDir":  result.PRD.OutputDir,
	}
	if _, ok := payload["website"]; !ok {
		payload["website"] = map[string]any{}
	}
	jsonBytes, err := json.MarshalIndent(payload, "", "  ")
	if err != nil {
		return fmt.Errorf("序列化 result.json 失败: %w", err)
	}
	if err := os.WriteFile(resultPath, jsonBytes, 0o644); err != nil {
		return fmt.Errorf("写入 result.json 失败: %w", err)
	}
	return nil
}

func syncAISitePRDArtifactToOSS(applicationID uint, prdContent string) error {
	if applicationID == 0 || strings.TrimSpace(prdContent) == "" {
		return nil
	}
	remoteURL, err := uploadAISiteArtifactToOSS(applicationID, "prd.md", prdContent)
	if err != nil {
		return err
	}
	if remoteURL != "" {
		cleanupAISiteGeneratedArtifactFiles(filepath.Join("service", "system", "testdata", "geo_ai_site_applications", fmt.Sprintf("%d", applicationID), "prd.md"))
	}
	if remoteURL == "" || global.GVA_DB == nil {
		return nil
	}
	if err := global.GVA_DB.Model(&systemModel.GeoAISiteApplication{}).
		Where("id = ?", applicationID).
		Update("prd_url", remoteURL).Error; err != nil {
		return fmt.Errorf("更新 prd_url 失败: %w", err)
	}
	return nil
}

func snapshotPRDResponseID(result *systemReq.AISiteTaskResult) string {
	if result == nil || result.PRD == nil {
		return ""
	}
	return result.PRD.ResponseID
}

func syncGeneratedWebsiteArtifactsSnapshotToOSS(taskID, runDir string, result *systemReq.AISiteTaskResult) error {
	applicationID := lookupAISiteApplicationID(taskID)
	if applicationID == 0 {
		return nil
	}
	if result == nil {
		return nil
	}

	schemaText := ""
	indexHTML := ""
	prdContent := ""
	if result.PRD != nil {
		prdContent = result.PRD.Content
	}
	if result.Website != nil {
		schemaText = result.Website.SchemaText
		indexHTML = result.Website.IndexHTML
	}

	resultJSON := ""
	if strings.TrimSpace(runDir) != "" {
		if data, err := os.ReadFile(filepath.Join(runDir, "result.json")); err == nil {
			resultJSON = string(data)
		}
	}
	return syncAISiteWebsiteArtifactsToOSS(applicationID, result, schemaText, indexHTML, prdContent, resultJSON)
}

func lookupAISiteApplicationID(taskID string) uint {
	taskValue, ok := aiSiteProjectInfoTasks.Load(taskID)
	if !ok {
		return 0
	}
	task, ok := taskValue.(*aiSiteProjectInfoTask)
	if !ok || task == nil {
		return 0
	}
	return task.ApplicationID
}

func findAISiteProjectInfoTaskForPRDSave(taskID string, applicationID uint) (*aiSiteProjectInfoTask, bool) {
	if taskID != "" {
		if taskValue, ok := aiSiteProjectInfoTasks.Load(taskID); ok {
			if task, ok := taskValue.(*aiSiteProjectInfoTask); ok && task != nil {
				return task, true
			}
		}
	}
	if applicationID == 0 {
		return nil, false
	}
	var found *aiSiteProjectInfoTask
	aiSiteProjectInfoTasks.Range(func(_, value any) bool {
		task, ok := value.(*aiSiteProjectInfoTask)
		if !ok || task == nil {
			return true
		}
		if task.ApplicationID == applicationID {
			found = task
			return false
		}
		return true
	})
	if found != nil {
		return found, true
	}
	return nil, false
}

func validateAISiteApplicationExists(applicationID uint) error {
	if applicationID == 0 || global.GVA_DB == nil {
		return nil
	}
	var count int64
	if err := global.GVA_DB.Model(&systemModel.GeoAISiteApplication{}).
		Where("id = ?", applicationID).
		Count(&count).Error; err != nil {
		return fmt.Errorf("查询应用记录失败: %w", err)
	}
	if count == 0 {
		return fmt.Errorf("应用记录不存在")
	}
	return nil
}

func (s *AISiteTaskService) syncPRDMarkdownArtifact(taskID, runDir string, applicationID uint, result *systemReq.AISiteTaskResult, final bool) error {
	if result == nil || result.PRD == nil {
		return nil
	}
	prdContent := result.PRD.Content
	if strings.TrimSpace(prdContent) == "" {
		return nil
	}

	if strings.TrimSpace(runDir) == "" {
		return fmt.Errorf("输出目录为空")
	}

	localPath := filepath.Join(runDir, "prd.md")
	if err := os.WriteFile(localPath, []byte(prdContent), 0o644); err != nil {
		return fmt.Errorf("写入 prd.md 失败: %w", err)
	}

	remoteURL, err := uploadAISiteArtifactToOSS(applicationID, "prd.md", prdContent)
	if err != nil {
		return err
	}
	if remoteURL != "" && applicationID != 0 && global.GVA_DB != nil {
		if dbErr := global.GVA_DB.Model(&systemModel.GeoAISiteApplication{}).Where("id = ?", applicationID).Update("prd_url", remoteURL).Error; dbErr != nil {
			return fmt.Errorf("更新 prd_url 失败: %w", dbErr)
		}
	}

	if final && remoteURL != "" {
		cleanupAISiteGeneratedArtifactFiles(localPath)
	}
	return nil
}

func syncAISiteWebsiteArtifactsToOSS(applicationID uint, result *systemReq.AISiteTaskResult, schemaText, indexHTML, prdContent, resultJSON string) error {
	if applicationID == 0 {
		return nil
	}
	if result == nil {
		return nil
	}

	if err := uploadAndSaveAISiteArtifactURL(applicationID, "schema.json", "schema_url", schemaText); err != nil {
		return err
	}
	if err := uploadAndSaveAISiteArtifactURL(applicationID, "index.html", "html_url", indexHTML); err != nil {
		return err
	}
	if err := uploadAndSaveAISiteArtifactURL(applicationID, "result.json", "result_url", resultJSON); err != nil {
		return err
	}
	if err := uploadAndSaveAISiteArtifactURL(applicationID, "prd.md", "prd_url", prdContent); err != nil {
		return err
	}
	return nil
}

func uploadAndSaveAISiteArtifactURL(applicationID uint, filename, columnName, content string) error {
	if applicationID == 0 || strings.TrimSpace(content) == "" {
		return nil
	}
	remoteURL, err := uploadAISiteArtifactToOSS(applicationID, filename, content)
	if err != nil {
		return err
	}
	if remoteURL == "" || global.GVA_DB == nil {
		return nil
	}
	if err := global.GVA_DB.Model(&systemModel.GeoAISiteApplication{}).
		Where("id = ?", applicationID).
		Update(columnName, remoteURL).Error; err != nil {
		return fmt.Errorf("更新 %s 失败: %w", columnName, err)
	}
	return nil
}

func uploadAISiteArtifactToOSS(applicationID uint, filename, content string) (string, error) {
	if applicationID == 0 {
		return "", nil
	}
	if strings.TrimSpace(global.GVA_CONFIG.AliyunOSS.Endpoint) == "" ||
		strings.TrimSpace(global.GVA_CONFIG.AliyunOSS.AccessKeyId) == "" ||
		strings.TrimSpace(global.GVA_CONFIG.AliyunOSS.AccessKeySecret) == "" ||
		strings.TrimSpace(global.GVA_CONFIG.AliyunOSS.BucketName) == "" {
		return "", fmt.Errorf("aliyun-oss 配置不完整")
	}
	bucket, err := upload.NewBucket()
	if err != nil {
		return "", err
	}

	objectKey := joinOSSPath(global.GVA_CONFIG.AliyunOSS.BasePath, "geo_ai_site_applications", fmt.Sprintf("%d", applicationID), filename)
	if err := bucket.PutObject(objectKey, strings.NewReader(content)); err != nil {
		return "", fmt.Errorf("上传 %s 到 OSS 失败: %w", filename, err)
	}

	baseURL := strings.TrimRight(strings.TrimSpace(global.GVA_CONFIG.AliyunOSS.BucketUrl), "/")
	if baseURL == "" {
		return objectKey, nil
	}
	return baseURL + "/" + objectKey, nil
}

func uploadAISiteBinaryArtifactToOSS(applicationID uint, filename string, content []byte) (string, error) {
	if applicationID == 0 {
		return "", nil
	}
	if strings.TrimSpace(global.GVA_CONFIG.AliyunOSS.Endpoint) == "" ||
		strings.TrimSpace(global.GVA_CONFIG.AliyunOSS.AccessKeyId) == "" ||
		strings.TrimSpace(global.GVA_CONFIG.AliyunOSS.AccessKeySecret) == "" ||
		strings.TrimSpace(global.GVA_CONFIG.AliyunOSS.BucketName) == "" {
		return "", fmt.Errorf("aliyun-oss 配置不完整")
	}
	bucket, err := upload.NewBucket()
	if err != nil {
		return "", err
	}

	objectKey := joinOSSPath(global.GVA_CONFIG.AliyunOSS.BasePath, "geo_ai_site_applications", fmt.Sprintf("%d", applicationID), filename)
	if err := bucket.PutObject(objectKey, bytes.NewReader(content)); err != nil {
		return "", fmt.Errorf("上传 %s 到 OSS 失败: %w", filename, err)
	}

	baseURL := strings.TrimRight(strings.TrimSpace(global.GVA_CONFIG.AliyunOSS.BucketUrl), "/")
	if baseURL == "" {
		return objectKey, nil
	}
	return baseURL + "/" + objectKey, nil
}

func cleanupAISiteGeneratedArtifactFiles(paths ...string) {
	for _, path := range paths {
		path = strings.TrimSpace(path)
		if path == "" {
			continue
		}
		if err := os.Remove(path); err != nil && !os.IsNotExist(err) && global.GVA_LOG != nil {
			global.GVA_LOG.Warn("删除 AI 建站本地文件失败",
				zap.String("path", path),
				zap.Error(err),
			)
		}
	}
}

func shouldCleanupAISiteGeneratedArtifactsAfterOSS(applicationID uint) bool {
	if applicationID == 0 {
		return false
	}
	if strings.TrimSpace(global.GVA_CONFIG.AliyunOSS.Endpoint) == "" ||
		strings.TrimSpace(global.GVA_CONFIG.AliyunOSS.AccessKeyId) == "" ||
		strings.TrimSpace(global.GVA_CONFIG.AliyunOSS.AccessKeySecret) == "" ||
		strings.TrimSpace(global.GVA_CONFIG.AliyunOSS.BucketName) == "" {
		return false
	}
	return true
}

func joinOSSPath(parts ...string) string {
	cleaned := make([]string, 0, len(parts))
	for _, part := range parts {
		part = strings.Trim(strings.TrimSpace(part), "/")
		if part != "" {
			cleaned = append(cleaned, part)
		}
	}
	return strings.Join(cleaned, "/")
}

func resultWebsiteString(value string) string {
	return value
}

func sanitizeTaskIDForPath(taskID string) string {
	taskID = strings.TrimSpace(taskID)
	if taskID == "" {
		return "unknown_task"
	}
	replacer := strings.NewReplacer("/", "_", "\\", "_", " ", "_", ":", "_")
	return replacer.Replace(taskID)
}

func (s *AISiteTaskService) GetGenerateWebsiteStream(taskID string) (systemReq.AISiteWebsiteStreamTaskResponse, error) {
	taskValue, ok := aiSiteProjectInfoTasks.Load(taskID)
	if !ok {
		return systemReq.AISiteWebsiteStreamTaskResponse{}, fmt.Errorf("任务不存在")
	}

	task := taskValue.(*aiSiteProjectInfoTask)
	task.mu.RLock()
	defer task.mu.RUnlock()

	resp := systemReq.AISiteWebsiteStreamTaskResponse{
		ID:            task.ApplicationID,
		ApplicationID: task.ApplicationID,
		TaskID:        task.TaskID,
		Status:        task.Status,
		Msg:           task.Message,
		Progress:      resolveTaskProgress(task.Status, task.Result),
	}
	applicationID := task.ApplicationID

	if task.Result != nil {
		resp.Stage = task.Result.Stage
		if task.Result.Website != nil {
			resp.SchemaText = task.Result.Website.SchemaText
			resp.IndexHTML = task.Result.Website.IndexHTML
			resp.ResponseID = task.Result.Website.ResponseID
			resp.Schema = task.Result.Website.Schema
			resp.ModuleQueue = append([]systemReq.AISiteWebsiteModuleQueueItem(nil), task.Result.Website.ModuleQueue...)
			resp.Debug = buildWebsiteDebugInfo(task.Result.Website.SchemaText, task.Result.Website.IndexHTML)
		}
	}

	resp.Done = task.Status == aiSiteTaskStatusSucceeded && resp.Stage == "website"
	if applicationID != 0 {
		resp.HtmlURL, resp.ResultURL, resp.SchemaURL, resp.PRDURL = lookupAISiteArtifactURLs(applicationID)
	}
	return resp, nil
}

func lookupAISiteArtifactURLs(applicationID uint) (htmlURL, resultURL, schemaURL, prdURL string) {
	if applicationID == 0 || global.GVA_DB == nil {
		return "", "", "", ""
	}

	var item systemModel.GeoAISiteApplication
	if err := global.GVA_DB.
		Select("html_url", "result_url", "schema_url", "prd_url").
		Where("id = ?", applicationID).
		First(&item).Error; err != nil {
		return "", "", "", ""
	}

	return item.HtmlURL, item.ResultURL, item.SchemaURL, item.PRDURL
}

func buildWebsiteDebugInfo(schemaText, indexHTML string) *systemReq.AISiteWebsiteDebugInfo {
	debug := &systemReq.AISiteWebsiteDebugInfo{
		HTMLLength:       len(indexHTML),
		SchemaLength:     len(schemaText),
		HasDoctype:       strings.Contains(strings.ToLower(indexHTML), "<!doctype html"),
		HasClosingHTML:   strings.Contains(strings.ToLower(indexHTML), "</html>"),
		HasClosingBody:   strings.Contains(strings.ToLower(indexHTML), "</body>"),
		HasClosingScript: strings.Contains(strings.ToLower(indexHTML), "</script>"),
	}

	if strings.TrimSpace(indexHTML) == "" {
		return debug
	}

	root, err := html.Parse(strings.NewReader(indexHTML))
	if err != nil {
		return debug
	}

	debug.HasForm = hasHTMLElement(root, "form")
	debug.HasNav = hasHTMLElement(root, "nav")

	idSet := collectHTMLAttributeValues(root, "id")
	debug.IDs = sortedSetKeys(idSet)

	hrefs := collectHTMLAttributeList(root, "href")
	debug.Hrefs = uniqueSortedStrings(hrefs)

	absoluteRouteSet := make(map[string]struct{})
	for _, href := range hrefs {
		trimmed := strings.TrimSpace(href)
		if strings.HasPrefix(trimmed, "/") {
			absoluteRouteSet[trimmed] = struct{}{}
		}
	}
	debug.AbsoluteRouteHrefs = sortedSetKeys(absoluteRouteSet)
	return debug
}

func sortedSetKeys(set map[string]struct{}) []string {
	if len(set) == 0 {
		return nil
	}
	items := make([]string, 0, len(set))
	for key := range set {
		items = append(items, key)
	}
	sort.Strings(items)
	return items
}

func uniqueSortedStrings(items []string) []string {
	if len(items) == 0 {
		return nil
	}
	set := make(map[string]struct{}, len(items))
	for _, item := range items {
		trimmed := strings.TrimSpace(item)
		if trimmed == "" {
			continue
		}
		set[trimmed] = struct{}{}
	}
	return sortedSetKeys(set)
}

func resolveTaskProgress(status string, result *systemReq.AISiteTaskResult) int {
	if status == aiSiteTaskStatusSucceeded && result != nil {
		if result.Stage == "website" {
			return 100
		}
	}
	if result == nil {
		if status == aiSiteTaskStatusPending {
			return 0
		}
		return 5
	}
	if progress, ok := aiSiteTaskStageProgress[result.Stage]; ok {
		return progress
	}
	if progress := resolveAISiteModuleQueueProgress(result.Stage); progress > 0 {
		return progress
	}
	return 0
}

func stageDisplayMessage(stage string) string {
	switch stage {
	case "schema":
		return "schema生成中"
	case "html":
		return "官网页面生成中"
	case "website":
		return "官网生成完成"
	case "render":
		return "按模块样式渲染官网页面中"
	default:
		if progress := resolveAISiteModuleQueueProgress(stage); progress > 0 {
			return "官网模块生成中"
		}
		return "任务执行中"
	}
}

func buildPRDGenerationInput(baseInput string, result *systemReq.AISiteProjectInfoResponse, items []systemReq.AISiteProjectInfoSupplementItem) string {
	var builder strings.Builder
	builder.WriteString("原始项目描述：\n")
	builder.WriteString(strings.TrimSpace(baseInput))
	builder.WriteString("\n\n公司信息优先规则：如果原始项目描述或用户补充确认信息中包含公司名称、官网名称、品牌名称、公司手机号/联系电话、邮箱、地址、联系人等公司信息，生成 PRD 时必须优先使用这些用户输入的信息，并要求后续 schema.json 的 siteInfo/contact 继续沿用；不得用参考 URL 或模型推测信息覆盖。")

	if result != nil {
		builder.WriteString("\n\n已整理的项目基本信息：\n")
		if summary := summarizeExistingProjectInfo(result.ProjectInfo); summary != "" {
			builder.WriteString(summary)
			builder.WriteString("\n")
		}
		if len(result.AutoPlan.NavigationItems) > 0 {
			builder.WriteString("- 建议导航栏：")
			builder.WriteString(strings.Join(result.AutoPlan.NavigationItems, "、"))
			builder.WriteString("\n")
		}
		if len(result.AutoPlan.ModuleTabs) > 0 {
			builder.WriteString("- 前端确认用 8 个模块 Tab：\n")
			for _, tab := range result.AutoPlan.ModuleTabs {
				builder.WriteString("  - ")
				builder.WriteString(tab.Index)
				builder.WriteString(" ")
				builder.WriteString(tab.Module)
				builder.WriteString("：")
				builder.WriteString(tab.TabName)
				if tab.Editable {
					builder.WriteString("（可编辑，可承载用户自定义导航内容；自定义内容后续只能从 03/04/05 模板中选择合适模板生成）")
				} else {
					builder.WriteString("（固定，不允许修改）")
				}
				builder.WriteString("\n")
			}
		}
		if len(result.AutoPlan.CoreModules) > 0 {
			builder.WriteString("- 建议核心模块：")
			builder.WriteString(strings.Join(result.AutoPlan.CoreModules, "、"))
			builder.WriteString("\n")
		}
		if len(result.AutoPlan.VisualStyle) > 0 {
			builder.WriteString("- 建议视觉风格：")
			builder.WriteString(strings.Join(result.AutoPlan.VisualStyle, "、"))
			builder.WriteString("\n")
		}
		if len(result.AutoPlan.ContentSuggestions) > 0 {
			builder.WriteString("- 内容建议：")
			builder.WriteString(strings.Join(result.AutoPlan.ContentSuggestions, "、"))
			builder.WriteString("\n")
		}
	}

	if len(items) > 0 {
		builder.WriteString("\n用户补充确认的信息：\n")
		for _, item := range items {
			builder.WriteString("- ")
			builder.WriteString(mapSupplementKeyToLabel(item.Key))
			builder.WriteString("：")
			builder.WriteString(item.Value)
			builder.WriteString("\n")
		}
		if moduleTabs := findAISiteSupplementValue(items, "module_tabs"); moduleTabs != "" {
			builder.WriteString("\n用户最终确认的模块 Tab / 导航命名：\n")
			builder.WriteString(moduleTabs)
			builder.WriteString("\n")
			builder.WriteString("处理规则：如果这里包含不同于默认值的自定义 Tab 名称，只允许映射到 03-产品或服务介绍、04-核心优势、05-案例展示 三个可编辑核心模块；PRD 必须让 LLM 根据自定义 Tab 的语义，判断最适合使用 03/04/05 中哪一类模块承载，并在《模块模板选择》中为对应模块选择最合适的模板名称。\n")
		}
	}

	if templateSummary := buildAISiteModuleTemplateSummaryForPRD(resolveAISiteModulePromptRoot()); templateSummary != "" {
		builder.WriteString("\n\n可选官网模块模板库摘要（只用于 PRD 阶段选择模板，不是完整 HTML 生成提示词）：\n")
		builder.WriteString(templateSummary)
		builder.WriteString("\n\n请在 PRD 中新增一个独立章节《模块模板选择》，必须按下面格式返回 8 行，每个模块只能选择一个模板名称，模板名称必须完全来自上方模板库摘要，不要自行改名：\n")
		builder.WriteString("- 01-顶部导航：模板名称\n")
		builder.WriteString("- 02-首屏展示：模板名称\n")
		builder.WriteString("- 03-产品或服务介绍：模板名称\n")
		builder.WriteString("- 04-核心优势：模板名称\n")
		builder.WriteString("- 05-案例展示：模板名称\n")
		builder.WriteString("- 06-关于我们：模板名称\n")
		builder.WriteString("- 07-联系我们：模板名称\n")
		builder.WriteString("- 08-页脚：模板名称\n")
		builder.WriteString("每一行后面可以补充选择理由、整体色调和排版布局说明，但冒号后的第一个模板名称必须精确可解析。\n")
		builder.WriteString("如果用户确认的 03/04/05 Tab 名称是自定义内容，例如“发展历史”“案例方案”“服务保障”，必须先判断它更适合产品/服务介绍、核心优势还是案例展示，再只能从对应的 03/04/05 模板库中选择一个最合适的模板生成该内容；不能把自定义 Tab 映射到 01/02/06/07/08。\n")
	}

	return strings.TrimSpace(builder.String())
}

func findAISiteSupplementValue(items []systemReq.AISiteProjectInfoSupplementItem, key string) string {
	for _, item := range items {
		if item.Key == key {
			return strings.TrimSpace(item.Value)
		}
	}
	return ""
}

func buildWebsiteGenerationPrompt(prdContent, baseInput string) string {
	var builder strings.Builder
	if input := strings.TrimSpace(baseInput); input != "" {
		builder.WriteString("用户原始输入与上传资料：\n")
		builder.WriteString(input)
		builder.WriteString("\n\n公司信息优先规则：如果用户原始输入中包含公司名称、官网名称、品牌名称、公司手机号/联系电话、邮箱、地址、联系人等公司信息，生成 schema.json 时必须优先使用这些用户输入的信息，尤其是 schema.siteInfo.siteName 与 schema.siteInfo.contact；不得用参考 URL 或模型推测信息覆盖。\n\n")
	}
	builder.WriteString("PRD如下：\n")
	builder.WriteString(strings.TrimSpace(prdContent))
	return strings.TrimSpace(builder.String())
}

func summarizeExistingProjectInfo(fields []systemReq.AISiteProjectInfoField) string {
	var lines []string
	for _, field := range fields {
		key := strings.TrimSpace(field.Key)
		value := strings.TrimSpace(field.Value)
		if key == "" || value == "" {
			continue
		}
		lines = append(lines, fmt.Sprintf("- %s：%s", mapSupplementKeyToLabel(key), value))
	}
	return strings.Join(lines, "\n")
}

func mapSupplementKeyToLabel(key string) string {
	switch key {
	case "project_name":
		return "项目名称"
	case "business_type":
		return "主营业务"
	case "target_users":
		return "目标用户"
	case "core_functions":
		return "核心功能规划"
	case "navigation_items":
		return "导航栏选择"
	case "module_tabs":
		return "模块 Tab 选择"
	case "references":
		return "参考网站"
	case "company_name":
		return "公司名称"
	case "website_name":
		return "官网名称"
	case "brand_name":
		return "品牌名称"
	case "company_phone":
		return "公司电话"
	case "company_email":
		return "公司邮箱"
	case "company_address":
		return "公司地址"
	case "contact_person":
		return "联系人"
	case "theme_color":
		return "主题色"
	case "page_structure":
		return "页面结构要求"
	case "hero_requirement":
		return "首屏要求"
	case "carousel_requirement":
		return "轮播图要求"
	case "section_count_requirement":
		return "板块数量要求"
	case "content_sections":
		return "内容板块"
	case "visual_style_requirement":
		return "视觉风格要求"
	case "visual_style":
		return "视觉风格"
	case "color_direction":
		return "色彩方向"
	case "motion_style":
		return "动效风格"
	case "transition_style":
		return "切换动画"
	case "image_style":
		return "图片风格"
	case "layout_tone":
		return "布局气质"
	case "style_tags":
		return "风格标签"
	case "interaction_requirement":
		return "交互组件要求"
	case "conversion_action":
		return "转化动作"
	case "explicit_constraints":
		return "明确限制"
	default:
		return key
	}
}
