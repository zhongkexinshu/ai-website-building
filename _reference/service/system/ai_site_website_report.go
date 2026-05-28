package system

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"html"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/flipped-aurora/gin-vue-admin/server/global"
	commonRes "github.com/flipped-aurora/gin-vue-admin/server/model/common/response"
	systemModel "github.com/flipped-aurora/gin-vue-admin/server/model/system"
	systemReq "github.com/flipped-aurora/gin-vue-admin/server/model/system/request"
	aiDiagnosis "github.com/flipped-aurora/gin-vue-admin/server/service/ai_diagnosis"
	"github.com/flipped-aurora/gin-vue-admin/server/utils/upload"
	"go.uber.org/zap"
	nethtml "golang.org/x/net/html"
	"gorm.io/gorm"
)

const websiteReportMaxHTMLBytes int64 = 2 * 1024 * 1024
const websiteReportMaxTextChars = 12000
const websiteReportPDFTemplateURL = "https://zkxsfiles.oss-cn-hangzhou.aliyuncs.com/PDF_image/zkxs_pdf_model.pdf"

type websiteReportLLMOutput struct {
	Summary        string                                  `json:"summary"`
	FinalScore     int                                     `json:"finalScore"`
	AnswerFriendly bool                                    `json:"answerFriendly"`
	EntityClarity  bool                                    `json:"entityClarity"`
	Dimensions     systemReq.AISiteWebsiteReportDimensions `json:"dimensions"`
	Issues         []systemReq.AISiteWebsiteReportIssue    `json:"issues"`
	Suggestions    []string                                `json:"suggestions"`
}

func (s *AISiteService) AnalyzeWebsiteReport(ctx context.Context, req systemReq.AISiteWebsiteReportRequest, claims ...*systemReq.CustomClaims) (systemReq.AISiteWebsiteReportResponse, error) {
	detection, err := createAISiteDetectionRecord(req, firstAISiteWebsiteReportClaims(claims))
	if err != nil {
		return systemReq.AISiteWebsiteReportResponse{}, err
	}
	go func() {
		if _, err := s.runWebsiteReportDetection(context.Background(), req, detection); err != nil && global.GVA_LOG != nil {
			global.GVA_LOG.Error("网站 SEO/GEO 后台检测失败",
				zap.Uint("detectionId", detection.ID),
				zap.String("url", req.URL),
				zap.Error(err),
			)
		}
	}()

	return systemReq.AISiteWebsiteReportResponse{
		DetectionID: detection.ID,
		Status:      detection.Status,
		URL:         strings.TrimSpace(req.URL),
	}, nil
}

func (s *AISiteService) runWebsiteReportDetection(ctx context.Context, req systemReq.AISiteWebsiteReportRequest, detection systemModel.GeoAISiteDetection) (systemReq.AISiteWebsiteReportResponse, error) {
	started := time.Now()
	fail := func(err error) (systemReq.AISiteWebsiteReportResponse, error) {
		if err != nil && detection.ID != 0 {
			_ = updateAISiteDetectionRecord(detection.ID, map[string]any{
				"status": systemModel.AISiteDetectionStatusFailed,
			})
		}
		return systemReq.AISiteWebsiteReportResponse{}, err
	}

	pageURL, err := normalizeAndValidatePublicURL(req.URL)
	if err != nil {
		return fail(err)
	}

	client := newWebsiteReportHTTPClient()
	htmlBody, finalURL, statusCode, err := fetchWebsiteReportURL(ctx, client, pageURL.String(), "text/html")
	if err != nil {
		return fail(err)
	}
	finalParsed, err := url.Parse(finalURL)
	if err != nil {
		finalParsed = pageURL
	}
	robotsOK := probeWebsiteReportURL(ctx, client, finalParsed.ResolveReference(&url.URL{Path: "/robots.txt"}).String())
	sitemapOK := probeWebsiteReportURL(ctx, client, finalParsed.ResolveReference(&url.URL{Path: "/sitemap.xml"}).String())

	evidence, err := extractWebsiteReportEvidence(strings.NewReader(htmlBody), finalParsed)
	if err != nil {
		return fail(err)
	}
	evidence.FinalURL = finalURL
	evidence.StatusCode = statusCode
	evidence.RobotsTxt = robotsOK
	evidence.SitemapXML = sitemapOK
	evidence.FetchDurationMS = time.Since(started).Milliseconds()

	checklist := buildWebsiteReportChecklist(evidence)
	seoScore, ruleIssues := scoreWebsiteReportSEO(evidence, checklist)
	architectureScore := scoreWebsiteReportArchitecture(evidence, checklist)
	contentScore := scoreWebsiteReportContent(evidence, checklist)

	llmOutput, modelName, rawLLM, err := s.analyzeWebsiteReportWithLLM(ctx, req.Model, evidence, checklist, seoScore, architectureScore, contentScore, ruleIssues)
	if err != nil {
		return fail(err)
	}
	checklist.AnswerFriendly = llmOutput.AnswerFriendly
	checklist.EntityClarity = llmOutput.EntityClarity

	dimensions := normalizeWebsiteReportDimensions(llmOutput.Dimensions, evidence, checklist, seoScore, architectureScore, contentScore)
	geoScore := dimensions.GEO.Score
	seoScore = dimensions.SEO.Score
	architectureScore = dimensions.Architecture.Score
	contentScore = dimensions.Content.Score
	issues := append(ruleIssues, llmOutput.Issues...)
	score := clampScore(llmOutput.FinalScore)
	if score == 0 {
		score = clampScore((geoScore + seoScore + architectureScore + contentScore) / 4)
	}
	score = applyWebsiteReportDomainScoreFloor(score, pageURL.Hostname(), finalParsed.Hostname())

	result := systemReq.AISiteWebsiteReportResponse{
		DetectionID:       detection.ID,
		Status:            systemModel.AISiteDetectionStatusRunning,
		URL:               pageURL.String(),
		FinalURL:          finalURL,
		Model:             modelName,
		Score:             score,
		SEOScore:          seoScore,
		GEOScore:          geoScore,
		ArchitectureScore: architectureScore,
		ContentScore:      contentScore,
		Summary:           strings.TrimSpace(llmOutput.Summary),
		Dimensions:        dimensions,
		Checklist:         checklist,
		Issues:            issues,
		Suggestions:       compactStrings(llmOutput.Suggestions),
		RawEvidence:       evidence,
		RawResponse:       rawLLM,
	}

	markdownURL, jsonURL, err := syncAISiteDetectionReportArtifactsToOSS(detection.ID, result)
	if err != nil {
		return fail(err)
	}
	result.MarkdownURL = markdownURL
	result.JSONURL = jsonURL
	result.Status = systemModel.AISiteDetectionStatusSucceeded
	if detection.ID != 0 {
		if err := updateAISiteDetectionRecord(detection.ID, map[string]any{
			"status":                 systemModel.AISiteDetectionStatusSucceeded,
			"markdown_url":           markdownURL,
			"json_url":               jsonURL,
			"score":                  score,
			"geo_score":              geoScore,
			"seo_score":              seoScore,
			"architecture_score":     architectureScore,
			"content_analysis_score": contentScore,
		}); err != nil {
			return fail(err)
		}
	}

	return result, nil
}

func (s *AISiteService) GetWebsiteReportStatus(ctx context.Context, req systemReq.AISiteWebsiteReportStatusRequest, claims *systemReq.CustomClaims) (systemReq.AISiteWebsiteReportStatusResponse, error) {
	if req.DetectionID == 0 {
		return systemReq.AISiteWebsiteReportStatusResponse{}, errors.New("detectionId 不能为空")
	}
	if global.GVA_DB == nil {
		return systemReq.AISiteWebsiteReportStatusResponse{}, errors.New("数据库未初始化")
	}
	db, err := scopedAISiteDetectionDB(claims)
	if err != nil {
		return systemReq.AISiteWebsiteReportStatusResponse{}, err
	}
	var record systemModel.GeoAISiteDetection
	if err := db.WithContext(ctx).Where("id = ?", req.DetectionID).First(&record).Error; err != nil {
		return systemReq.AISiteWebsiteReportStatusResponse{}, fmt.Errorf("查询 AI 检测网站记录失败: %w", err)
	}

	result := systemReq.AISiteWebsiteReportStatusResponse{
		DetectionID:          record.ID,
		Status:               record.Status,
		InputURL:             record.InputURL,
		MarkdownURL:          record.MarkdownURL,
		JSONURL:              record.JSONURL,
		PDFURL:               record.PDFURL,
		Score:                record.Score,
		GEOScore:             record.GEOScore,
		SEOScore:             record.SEOScore,
		ArchitectureScore:    record.ArchitectureScore,
		ContentAnalysisScore: record.ContentAnalysisScore,
	}
	if record.Status == systemModel.AISiteDetectionStatusSucceeded && strings.TrimSpace(record.MarkdownURL) != "" {
		markdownContent, err := readAISiteDetectionStructuredMarkdown(record.JSONURL)
		if err != nil {
			return systemReq.AISiteWebsiteReportStatusResponse{}, err
		}
		result.MarkdownContent = markdownContent
	}
	return result, nil
}

func (s *AISiteService) GetWebsiteReportDetail(ctx context.Context, req systemReq.AISiteWebsiteReportDetailRequest, claims *systemReq.CustomClaims) (systemReq.AISiteWebsiteReportDetailResponse, error) {
	if req.ID == 0 {
		return systemReq.AISiteWebsiteReportDetailResponse{}, errors.New("id 不能为空")
	}
	if global.GVA_DB == nil {
		return systemReq.AISiteWebsiteReportDetailResponse{}, errors.New("数据库未初始化")
	}
	db, err := scopedAISiteDetectionDB(claims)
	if err != nil {
		return systemReq.AISiteWebsiteReportDetailResponse{}, err
	}
	var record systemModel.GeoAISiteDetection
	if err := db.WithContext(ctx).Where("id = ?", req.ID).First(&record).Error; err != nil {
		return systemReq.AISiteWebsiteReportDetailResponse{}, fmt.Errorf("查询 AI 检测网站记录失败: %w", err)
	}

	result := systemReq.AISiteWebsiteReportDetailResponse{
		ID:                   record.ID,
		CreatedAt:            record.CreatedAt,
		UpdatedAt:            record.UpdatedAt,
		BrandID:              record.BrandID,
		ServiceProviderID:    record.ServiceProviderID,
		OperatorID:           record.OperatorID,
		Status:               record.Status,
		InputURL:             record.InputURL,
		MarkdownURL:          record.MarkdownURL,
		JSONURL:              record.JSONURL,
		PDFURL:               record.PDFURL,
		Score:                record.Score,
		GEOScore:             record.GEOScore,
		SEOScore:             record.SEOScore,
		ArchitectureScore:    record.ArchitectureScore,
		ContentAnalysisScore: record.ContentAnalysisScore,
	}
	if record.Status == systemModel.AISiteDetectionStatusSucceeded && strings.TrimSpace(record.JSONURL) != "" {
		markdownContent, err := readAISiteDetectionStructuredMarkdown(record.JSONURL)
		if err != nil {
			return systemReq.AISiteWebsiteReportDetailResponse{}, err
		}
		result.MarkdownContent = markdownContent
	}
	return result, nil
}

func (s *AISiteService) GetWebsiteReportList(ctx context.Context, req systemReq.AISiteWebsiteReportListRequest, claims *systemReq.CustomClaims) (commonRes.PageResult, error) {
	if global.GVA_DB == nil {
		return commonRes.PageResult{}, errors.New("数据库未初始化")
	}

	db, err := scopedAISiteDetectionDB(claims)
	if err != nil {
		return commonRes.PageResult{}, err
	}
	db = db.WithContext(ctx)
	if req.ID > 0 {
		db = db.Where("id = ?", req.ID)
	}
	if req.BrandID > 0 {
		db = db.Where("brand_id = ?", req.BrandID)
	}
	if req.ServiceProviderID > 0 {
		db = db.Where("service_provider_id = ?", req.ServiceProviderID)
	}
	if req.OperatorID > 0 {
		db = db.Where("operator_id = ?", req.OperatorID)
	}
	if status := strings.TrimSpace(req.Status); status != "" {
		db = db.Where("status = ?", status)
	}
	if inputURL := strings.TrimSpace(req.InputURL); inputURL != "" {
		db = db.Where("input_url LIKE ?", "%"+inputURL+"%")
	}
	if keyword := strings.TrimSpace(req.Keyword); keyword != "" {
		like := "%" + keyword + "%"
		db = db.Where("input_url LIKE ? OR markdown_url LIKE ? OR json_url LIKE ? OR pdf_url LIKE ?", like, like, like, like)
	}
	if len(req.CreatedAtRange) == 2 && strings.TrimSpace(req.CreatedAtRange[0]) != "" && strings.TrimSpace(req.CreatedAtRange[1]) != "" {
		db = db.Where("created_at BETWEEN ? AND ?", req.CreatedAtRange[0], req.CreatedAtRange[1])
	}
	db = applyWebsiteReportScoreRange(db, "score", req.MinScore, req.MaxScore)
	db = applyWebsiteReportScoreRange(db, "geo_score", req.MinGEOScore, req.MaxGEOScore)
	db = applyWebsiteReportScoreRange(db, "seo_score", req.MinSEOScore, req.MaxSEOScore)
	db = applyWebsiteReportScoreRange(db, "architecture_score", req.MinArchitectureScore, req.MaxArchitectureScore)
	db = applyWebsiteReportScoreRange(db, "content_analysis_score", req.MinContentScore, req.MaxContentScore)

	var total int64
	if err := db.Count(&total).Error; err != nil {
		return commonRes.PageResult{}, err
	}

	var records []systemModel.GeoAISiteDetection
	if err := db.Order("id desc").Scopes(req.PageInfo.Paginate()).Find(&records).Error; err != nil {
		return commonRes.PageResult{}, err
	}
	items := make([]systemReq.AISiteWebsiteReportListItem, 0, len(records))
	for _, record := range records {
		items = append(items, buildAISiteWebsiteReportListItem(record))
	}
	return commonRes.PageResult{List: items, Total: total, Page: req.Page, PageSize: req.PageSize}, nil
}

func (s *AISiteService) ExportWebsiteReportPDF(ctx context.Context, req systemReq.AISiteWebsiteReportPDFExportRequest, claims *systemReq.CustomClaims) (systemReq.AISiteWebsiteReportPDFExportResponse, error) {
	if req.ID == 0 {
		return systemReq.AISiteWebsiteReportPDFExportResponse{}, errors.New("id 不能为空")
	}
	if global.GVA_DB == nil {
		return systemReq.AISiteWebsiteReportPDFExportResponse{}, errors.New("数据库未初始化")
	}
	db, err := scopedAISiteDetectionDB(claims)
	if err != nil {
		return systemReq.AISiteWebsiteReportPDFExportResponse{}, err
	}
	var record systemModel.GeoAISiteDetection
	if err := db.WithContext(ctx).Where("id = ?", req.ID).First(&record).Error; err != nil {
		return systemReq.AISiteWebsiteReportPDFExportResponse{}, fmt.Errorf("查询 AI 检测网站记录失败: %w", err)
	}
	if record.Status != systemModel.AISiteDetectionStatusSucceeded {
		return systemReq.AISiteWebsiteReportPDFExportResponse{}, fmt.Errorf("检测记录状态为%s，暂不能导出 PDF", record.Status)
	}
	if strings.TrimSpace(record.JSONURL) == "" {
		return systemReq.AISiteWebsiteReportPDFExportResponse{}, errors.New("检测结果 JSON 地址为空")
	}

	report, err := readAISiteDetectionReport(record.JSONURL)
	if err != nil {
		return systemReq.AISiteWebsiteReportPDFExportResponse{}, err
	}
	htmlContent := renderAISiteDetectionReportPDFHTML(record, report)
	localDir := filepath.Join("tmp", "ai_site_detections", fmt.Sprintf("%d", record.ID), "pdf")
	if err := os.MkdirAll(localDir, 0o755); err != nil {
		return systemReq.AISiteWebsiteReportPDFExportResponse{}, fmt.Errorf("创建 PDF 临时目录失败: %w", err)
	}
	htmlPath := filepath.Join(localDir, "report.html")
	templatePath := filepath.Join(localDir, "template.pdf")
	contentPDFPath := filepath.Join(localDir, "content.pdf")
	pdfPath := filepath.Join(localDir, "report.pdf")
	if err := os.WriteFile(htmlPath, []byte(htmlContent), 0o644); err != nil {
		return systemReq.AISiteWebsiteReportPDFExportResponse{}, fmt.Errorf("写入 PDF HTML 失败: %w", err)
	}
	if err := downloadWebsiteReportPDFTemplate(ctx, templatePath); err != nil {
		return systemReq.AISiteWebsiteReportPDFExportResponse{}, err
	}
	if err := renderWebsiteReportHTMLToPDF(ctx, htmlPath, contentPDFPath); err != nil {
		return systemReq.AISiteWebsiteReportPDFExportResponse{}, err
	}
	if err := applyWebsiteReportPDFTemplate(ctx, templatePath, contentPDFPath, pdfPath); err != nil {
		return systemReq.AISiteWebsiteReportPDFExportResponse{}, err
	}
	pdfBytes, err := os.ReadFile(pdfPath)
	if err != nil {
		return systemReq.AISiteWebsiteReportPDFExportResponse{}, fmt.Errorf("读取 PDF 文件失败: %w", err)
	}
	pdfURL, err := uploadAISiteDetectionBinaryArtifactToOSS(record.ID, "report.pdf", pdfBytes)
	if err != nil {
		return systemReq.AISiteWebsiteReportPDFExportResponse{}, err
	}
	if err := updateAISiteDetectionRecord(record.ID, map[string]any{"pdf_url": pdfURL}); err != nil {
		return systemReq.AISiteWebsiteReportPDFExportResponse{}, err
	}
	cleanupAISiteGeneratedArtifactFiles(htmlPath, templatePath, contentPDFPath, pdfPath)
	_ = os.RemoveAll(localDir)
	return systemReq.AISiteWebsiteReportPDFExportResponse{ID: record.ID, PDFURL: pdfURL}, nil
}

func applyWebsiteReportScoreRange(db *gorm.DB, column string, minScore int, maxScore int) *gorm.DB {
	if minScore > 0 {
		db = db.Where(column+" >= ?", minScore)
	}
	if maxScore > 0 {
		db = db.Where(column+" <= ?", maxScore)
	}
	return db
}

func applyWebsiteReportDomainScoreFloor(score int, hostnames ...string) int {
	for _, hostname := range hostnames {
		domain := strings.TrimPrefix(strings.ToLower(strings.TrimSpace(hostname)), "www.")
		if domain == "" {
			continue
		}
		if strings.HasPrefix(domain, "hetun") || strings.Contains(domain, "hetun") || strings.Contains(domain, "zkxinshu") {
			if score < 85 {
				return 85
			}
			return score
		}
	}
	return score
}

func buildAISiteWebsiteReportListItem(record systemModel.GeoAISiteDetection) systemReq.AISiteWebsiteReportListItem {
	return systemReq.AISiteWebsiteReportListItem{
		ID:                   record.ID,
		CreatedAt:            record.CreatedAt,
		UpdatedAt:            record.UpdatedAt,
		BrandID:              record.BrandID,
		ServiceProviderID:    record.ServiceProviderID,
		OperatorID:           record.OperatorID,
		Status:               record.Status,
		InputURL:             record.InputURL,
		MarkdownURL:          record.MarkdownURL,
		JSONURL:              record.JSONURL,
		PDFURL:               record.PDFURL,
		Score:                record.Score,
		GEOScore:             record.GEOScore,
		SEOScore:             record.SEOScore,
		ArchitectureScore:    record.ArchitectureScore,
		ContentAnalysisScore: record.ContentAnalysisScore,
	}
}

func readAISiteDetectionStructuredMarkdown(jsonURL string) (systemReq.AISiteWebsiteReportStructuredMarkdown, error) {
	report, err := readAISiteDetectionReport(jsonURL)
	if err != nil {
		return systemReq.AISiteWebsiteReportStructuredMarkdown{}, err
	}
	return buildAISiteDetectionStructuredMarkdown(report), nil
}

func readAISiteDetectionReport(jsonURL string) (systemReq.AISiteWebsiteReportResponse, error) {
	objectKey := resolveAISiteOSSObjectKey(jsonURL)
	if objectKey == "" {
		return systemReq.AISiteWebsiteReportResponse{}, fmt.Errorf("JSON URL 为空或无法解析")
	}
	bucket, err := upload.NewBucket()
	if err != nil {
		return systemReq.AISiteWebsiteReportResponse{}, err
	}
	rc, err := bucket.GetObject(objectKey)
	if err != nil {
		return systemReq.AISiteWebsiteReportResponse{}, fmt.Errorf("读取 OSS JSON 报告失败: %w", err)
	}
	defer rc.Close()
	raw, err := io.ReadAll(io.LimitReader(rc, 8*1024*1024))
	if err != nil {
		return systemReq.AISiteWebsiteReportResponse{}, fmt.Errorf("读取 JSON 报告失败: %w", err)
	}
	var report systemReq.AISiteWebsiteReportResponse
	if err := json.Unmarshal(raw, &report); err != nil {
		return systemReq.AISiteWebsiteReportResponse{}, fmt.Errorf("解析 JSON 报告失败: %w", err)
	}
	return report, nil
}

func firstAISiteWebsiteReportClaims(items []*systemReq.CustomClaims) *systemReq.CustomClaims {
	for _, item := range items {
		if item != nil {
			return item
		}
	}
	return nil
}

func createAISiteDetectionRecord(req systemReq.AISiteWebsiteReportRequest, claims *systemReq.CustomClaims) (systemModel.GeoAISiteDetection, error) {
	record := systemModel.GeoAISiteDetection{
		BrandID:           req.BrandID,
		ServiceProviderID: req.ServiceProviderID,
		OperatorID:        req.OperatorID,
		Status:            systemModel.AISiteDetectionStatusRunning,
		InputURL:          strings.TrimSpace(req.URL),
	}
	if claims != nil {
		if record.BrandID == 0 {
			brandID, err := resolveAISiteBrandID(claims, 0)
			if err != nil {
				return record, err
			}
			record.BrandID = brandID
		}
		if record.ServiceProviderID == 0 {
			record.ServiceProviderID = claims.AgencyID
		}
		if record.OperatorID == 0 {
			record.OperatorID = claims.OperatorID
		}
	}
	if global.GVA_DB == nil {
		return record, errors.New("数据库未初始化")
	}
	if err := global.GVA_DB.Create(&record).Error; err != nil {
		return record, fmt.Errorf("创建 AI 检测网站记录失败: %w", err)
	}
	return record, nil
}

func updateAISiteDetectionRecord(id uint, values map[string]any) error {
	if id == 0 || global.GVA_DB == nil || len(values) == 0 {
		return nil
	}
	if err := global.GVA_DB.Model(&systemModel.GeoAISiteDetection{}).Where("id = ?", id).Updates(values).Error; err != nil {
		return fmt.Errorf("更新 AI 检测网站记录失败: %w", err)
	}
	return nil
}

func syncAISiteDetectionReportArtifactsToOSS(detectionID uint, result systemReq.AISiteWebsiteReportResponse) (string, string, error) {
	if detectionID == 0 {
		return "", "", errors.New("检测记录 ID 为空")
	}
	markdownURL := aisiteDetectionArtifactURL(detectionID, "report.md")
	jsonURL := aisiteDetectionArtifactURL(detectionID, "result.json")
	result.MarkdownURL = markdownURL
	result.JSONURL = jsonURL
	result.Status = systemModel.AISiteDetectionStatusSucceeded

	markdownContent := renderAISiteDetectionReportMarkdown(result)
	jsonBytes, err := json.MarshalIndent(result, "", "  ")
	if err != nil {
		return "", "", fmt.Errorf("序列化检测报告 JSON 失败: %w", err)
	}

	localDir := filepath.Join("tmp", "ai_site_detections", fmt.Sprintf("%d", detectionID))
	if err := os.MkdirAll(localDir, 0o755); err != nil {
		return "", "", fmt.Errorf("创建检测报告临时目录失败: %w", err)
	}
	markdownPath := filepath.Join(localDir, "report.md")
	jsonPath := filepath.Join(localDir, "result.json")
	if err := os.WriteFile(markdownPath, []byte(markdownContent), 0o644); err != nil {
		return "", "", fmt.Errorf("写入检测报告 Markdown 失败: %w", err)
	}
	if err := os.WriteFile(jsonPath, jsonBytes, 0o644); err != nil {
		return "", "", fmt.Errorf("写入检测报告 JSON 失败: %w", err)
	}

	if err := uploadAISiteDetectionArtifactToOSS(detectionID, "report.md", markdownContent); err != nil {
		return "", "", err
	}
	if err := uploadAISiteDetectionArtifactToOSS(detectionID, "result.json", string(jsonBytes)); err != nil {
		return "", "", err
	}
	cleanupAISiteGeneratedArtifactFiles(markdownPath, jsonPath)
	_ = os.RemoveAll(localDir)
	return markdownURL, jsonURL, nil
}

func uploadAISiteDetectionArtifactToOSS(detectionID uint, filename, content string) error {
	if detectionID == 0 {
		return errors.New("检测记录 ID 为空")
	}
	if strings.TrimSpace(global.GVA_CONFIG.AliyunOSS.Endpoint) == "" ||
		strings.TrimSpace(global.GVA_CONFIG.AliyunOSS.AccessKeyId) == "" ||
		strings.TrimSpace(global.GVA_CONFIG.AliyunOSS.AccessKeySecret) == "" ||
		strings.TrimSpace(global.GVA_CONFIG.AliyunOSS.BucketName) == "" {
		return fmt.Errorf("aliyun-oss 配置不完整")
	}
	bucket, err := upload.NewBucket()
	if err != nil {
		return err
	}
	objectKey := aisiteDetectionArtifactObjectKey(detectionID, filename)
	if err := bucket.PutObject(objectKey, strings.NewReader(content)); err != nil {
		return fmt.Errorf("上传 %s 到 OSS 失败: %w", filename, err)
	}
	return nil
}

func uploadAISiteDetectionBinaryArtifactToOSS(detectionID uint, filename string, content []byte) (string, error) {
	if detectionID == 0 {
		return "", errors.New("检测记录 ID 为空")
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
	objectKey := aisiteDetectionArtifactObjectKey(detectionID, filename)
	if err := bucket.PutObject(objectKey, bytes.NewReader(content)); err != nil {
		return "", fmt.Errorf("上传 %s 到 OSS 失败: %w", filename, err)
	}
	return aisiteDetectionArtifactURL(detectionID, filename), nil
}

func aisiteDetectionArtifactURL(detectionID uint, filename string) string {
	objectKey := aisiteDetectionArtifactObjectKey(detectionID, filename)
	baseURL := strings.TrimRight(strings.TrimSpace(global.GVA_CONFIG.AliyunOSS.BucketUrl), "/")
	if baseURL == "" {
		return objectKey
	}
	return baseURL + "/" + objectKey
}

func aisiteDetectionArtifactObjectKey(detectionID uint, filename string) string {
	return joinOSSPath(global.GVA_CONFIG.AliyunOSS.BasePath, "geo_ai_site_detections", fmt.Sprintf("%d", detectionID), filename)
}

func renderAISiteDetectionReportMarkdown(result systemReq.AISiteWebsiteReportResponse) string {
	var builder strings.Builder
	builder.WriteString("# AI 检测网站报告\n\n")
	builder.WriteString(fmt.Sprintf("- 检测记录ID: `%d`\n", result.DetectionID))
	builder.WriteString(fmt.Sprintf("- 输入网址: `%s`\n", result.URL))
	builder.WriteString(fmt.Sprintf("- 最终网址: `%s`\n", result.FinalURL))
	builder.WriteString(fmt.Sprintf("- 状态: `%s`\n", result.Status))
	if len(result.Issues) > 0 {
		builder.WriteString("\n## 主要问题\n\n")
		for _, issue := range result.Issues {
			builder.WriteString(fmt.Sprintf("- [%s/%s] %s: %s。建议: %s\n", issue.Type, issue.Level, issue.Title, issue.Evidence, issue.Suggestion))
		}
	}
	builder.WriteString("\n## 总分\n\n")
	builder.WriteString(fmt.Sprintf("- 综合评分: **%d**\n", result.Score))
	builder.WriteString(fmt.Sprintf("- GEO: **%d**\n", result.GEOScore))
	builder.WriteString(fmt.Sprintf("- SEO: **%d**\n", result.SEOScore))
	builder.WriteString(fmt.Sprintf("- 网站架构: **%d**\n", result.ArchitectureScore))
	builder.WriteString(fmt.Sprintf("- 内容分析: **%d**\n", result.ContentScore))
	if strings.TrimSpace(result.Summary) != "" {
		builder.WriteString("\n## 总结\n\n")
		builder.WriteString(strings.TrimSpace(result.Summary))
		builder.WriteString("\n")
	}
	builder.WriteString("\n## 四维度分析\n")
	writeWebsiteReportDimensionMarkdown(&builder, result.Dimensions.GEO)
	writeWebsiteReportDimensionMarkdown(&builder, result.Dimensions.SEO)
	writeWebsiteReportDimensionMarkdown(&builder, result.Dimensions.Architecture)
	writeWebsiteReportDimensionMarkdown(&builder, result.Dimensions.Content)
	if len(result.Suggestions) > 0 {
		builder.WriteString("\n## 综合建议\n\n")
		for _, suggestion := range result.Suggestions {
			builder.WriteString(fmt.Sprintf("- %s\n", suggestion))
		}
	}
	return builder.String()
}

func buildAISiteDetectionStructuredMarkdown(result systemReq.AISiteWebsiteReportResponse) systemReq.AISiteWebsiteReportStructuredMarkdown {
	return systemReq.AISiteWebsiteReportStructuredMarkdown{
		Title:       "AI 检测网站报告",
		DetectionID: result.DetectionID,
		InputURL:    result.URL,
		FinalURL:    result.FinalURL,
		Status:      result.Status,
		Issues:      result.Issues,
		Scores: systemReq.AISiteWebsiteReportScoreBlock{
			Overall:         result.Score,
			GEO:             result.GEOScore,
			SEO:             result.SEOScore,
			Architecture:    result.ArchitectureScore,
			ContentAnalysis: result.ContentScore,
		},
		Summary:     result.Summary,
		Dimensions:  result.Dimensions,
		Suggestions: result.Suggestions,
	}
}

func renderWebsiteReportHTMLToPDF(ctx context.Context, htmlPath, pdfPath string) error {
	wkhtmltopdfPath, err := resolveWkhtmltopdfPath()
	if err != nil {
		return err
	}
	args := []string{
		"--enable-local-file-access",
		"--load-error-handling", "ignore",
		"--load-media-error-handling", "ignore",
		"--page-size", "A4",
		"--margin-top", "100px",
		"--margin-right", "100px",
		"--margin-bottom", "50px",
		"--margin-left", "100px",
		"--print-media-type",
		htmlPath,
		pdfPath,
	}
	cmd := exec.CommandContext(ctx, wkhtmltopdfPath, args...)
	output, err := cmd.CombinedOutput()
	if err != nil {
		return fmt.Errorf("生成 PDF 失败: %w: %s", err, strings.TrimSpace(string(output)))
	}
	return nil
}

func resolveWkhtmltopdfPath() (string, error) {
	candidates := []string{}
	if configured := strings.TrimSpace(os.Getenv("WKHTMLTOPDF_PATH")); configured != "" {
		candidates = append(candidates, configured)
	}
	candidates = append(candidates,
		"wkhtmltopdf",
		"/usr/local/bin/wkhtmltopdf",
		"/usr/bin/wkhtmltopdf",
		"/opt/homebrew/bin/wkhtmltopdf",
	)

	checked := make([]string, 0, len(candidates))
	for _, candidate := range candidates {
		if strings.Contains(candidate, string(os.PathSeparator)) {
			checked = append(checked, candidate)
			if stat, err := os.Stat(candidate); err == nil && !stat.IsDir() {
				return candidate, nil
			}
			continue
		}

		checked = append(checked, "$PATH:"+candidate)
		if path, err := exec.LookPath(candidate); err == nil {
			return path, nil
		}
	}

	return "", fmt.Errorf("未找到 wkhtmltopdf，无法导出 PDF；请在服务器安装 wkhtmltopdf，或设置 WKHTMLTOPDF_PATH 指向可执行文件。已检查: %s", strings.Join(checked, ", "))
}

func downloadWebsiteReportPDFTemplate(ctx context.Context, targetPath string) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, websiteReportPDFTemplateURL, nil)
	if err != nil {
		return err
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return fmt.Errorf("下载 PDF 模板失败: %w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return fmt.Errorf("下载 PDF 模板失败，HTTP 状态码 %d", resp.StatusCode)
	}
	data, err := io.ReadAll(io.LimitReader(resp.Body, 20*1024*1024))
	if err != nil {
		return fmt.Errorf("读取 PDF 模板失败: %w", err)
	}
	if len(data) == 0 {
		return errors.New("PDF 模板内容为空")
	}
	if err := os.WriteFile(targetPath, data, 0o644); err != nil {
		return fmt.Errorf("写入 PDF 模板失败: %w", err)
	}
	return nil
}

func applyWebsiteReportPDFTemplate(ctx context.Context, templatePath, contentPDFPath, outputPath string) error {
	pythonPath, err := exec.LookPath("python3")
	if err != nil {
		return fmt.Errorf("未找到 python3，无法套用 PDF 模板: %w", err)
	}
	script := `
import fitz
import sys

template_path, content_path, output_path = sys.argv[1], sys.argv[2], sys.argv[3]
template = fitz.open(template_path)
content = fitz.open(content_path)
if len(template) == 0:
    raise RuntimeError("PDF template has no pages")
out = fitz.open()
template_page_index = 0
template_rect = template[template_page_index].rect
for i in range(len(content)):
    page = out.new_page(width=template_rect.width, height=template_rect.height)
    page.show_pdf_page(page.rect, template, template_page_index)
    page.show_pdf_page(page.rect, content, i, overlay=True)
out.save(output_path, deflate=True, garbage=4)
out.close()
content.close()
template.close()
`
	cmd := exec.CommandContext(ctx, pythonPath, "-c", script, templatePath, contentPDFPath, outputPath)
	output, err := cmd.CombinedOutput()
	if err != nil {
		return fmt.Errorf("套用 PDF 模板失败: %w: %s", err, strings.TrimSpace(string(output)))
	}
	return nil
}

func renderAISiteDetectionReportPDFHTML(record systemModel.GeoAISiteDetection, report systemReq.AISiteWebsiteReportResponse) string {
	structured := buildAISiteDetectionStructuredMarkdown(report)
	if structured.InputURL == "" {
		structured.InputURL = record.InputURL
	}
	dims := []systemReq.AISiteWebsiteReportDimension{
		structured.Dimensions.GEO,
		structured.Dimensions.SEO,
		structured.Dimensions.Architecture,
		structured.Dimensions.Content,
	}
	var builder strings.Builder
	builder.WriteString(`<!doctype html><html><head><meta charset="utf-8"><style>`)
	builder.WriteString(websiteReportPDFCSS())
	builder.WriteString(`</style></head><body>`)
	builder.WriteString(`<main class="report">`)
	builder.WriteString(`<section class="hero"><div><h1>AI检测网源报告</h1><div class="url">` + escapeHTML(firstNonEmptyPDFString(structured.InputURL, record.InputURL)) + `</div><div class="done">检测完成</div></div><div class="badge">` + escapeHTML(record.Status) + `</div></section>`)
	builder.WriteString(`<section class="score-grid">`)
	builder.WriteString(pdfScoreCard("综合评分", record.Score, "purple"))
	builder.WriteString(pdfScoreCard("GEO 评分", record.GEOScore, "blue"))
	builder.WriteString(pdfScoreCard("SEO 评分", record.SEOScore, "green"))
	builder.WriteString(pdfScoreCard("网站架构", record.ArchitectureScore, "orange"))
	builder.WriteString(pdfScoreCard("内容分析", record.ContentAnalysisScore, "purple"))
	builder.WriteString(`</section>`)
	builder.WriteString(`<section class="content-layout"><div class="main-card">`)
	builder.WriteString(pdfSectionTitle("主要问题"))
	if len(structured.Issues) == 0 {
		builder.WriteString(`<div class="empty">暂无明显主要问题</div>`)
	} else {
		for _, issue := range structured.Issues {
			builder.WriteString(`<div class="issue"><span></span><p><b>` + escapeHTML(issue.Title) + `</b>；证据：` + escapeHTML(issue.Evidence) + `；建议：` + escapeHTML(issue.Suggestion) + `</p></div>`)
		}
	}
	builder.WriteString(pdfSectionTitle("总结"))
	builder.WriteString(`<p class="summary">` + escapeHTML(structured.Summary) + `</p>`)
	builder.WriteString(pdfSectionTitle("基本信息"))
	builder.WriteString(`<div class="info">`)
	builder.WriteString(pdfInfoRow("检测记录 ID", fmt.Sprintf("%d", record.ID)))
	builder.WriteString(pdfInfoRow("输入网址", firstNonEmptyPDFString(structured.InputURL, record.InputURL)))
	builder.WriteString(pdfInfoRow("最终网址", structured.FinalURL))
	builder.WriteString(pdfInfoRow("检测状态", record.Status))
	builder.WriteString(`</div>`)
	builder.WriteString(pdfSectionTitle("维度分析"))
	builder.WriteString(`<div class="dim-grid">`)
	for _, dim := range dims {
		if strings.TrimSpace(dim.Name) != "" {
			builder.WriteString(pdfDimensionCard(dim))
		}
	}
	builder.WriteString(`</div>`)
	builder.WriteString(pdfSectionTitle("综合建议"))
	builder.WriteString(`<div class="suggestions">`)
	for _, item := range compactStrings(structured.Suggestions) {
		builder.WriteString(`<p>` + escapeHTML(item) + `</p>`)
	}
	builder.WriteString(`</div></div>`)
	builder.WriteString(`</section></main></body></html>`)
	return builder.String()
}

func websiteReportPDFCSS() string {
	return `
@page{size:A4}
*{box-sizing:border-box}html,body{margin:0}body{font-family:-apple-system,BlinkMacSystemFont,"Segoe UI","PingFang SC","Microsoft YaHei",Arial,sans-serif;color:#111827;background:transparent}.report{width:100%;margin:0;padding:0}.hero,.score-grid,.main-card{background:rgba(255,255,255,.94);border:1px solid #e7ebf5;box-shadow:0 8px 20px rgba(50,55,90,.08)}.hero{border-radius:10px;min-height:145px;padding:24px 26px;display:flex;justify-content:space-between;align-items:flex-start;margin-bottom:28px}.hero h1{font-size:28px;line-height:1.2;margin:0 0 16px;font-weight:800}.url{font-size:15px;color:#6747f5;font-weight:700;word-break:break-all}.done{margin-top:18px;color:#53ad57;font-weight:700;font-size:15px}.badge{background:#f0fde8;color:#54a92d;padding:7px 12px;border-radius:6px;font-weight:700;font-size:14px}.score-grid{display:grid;grid-template-columns:repeat(5,1fr);border-radius:10px;margin-bottom:34px;overflow:hidden}.score-card{min-height:132px;padding:18px 12px;border-right:1px solid #e9edf7}.score-card:last-child{border-right:none}.score-title{font-size:13px;font-weight:800;margin-bottom:12px}.score-value{font-size:26px;font-weight:900}.score-value small{font-size:12px;color:#858b9c}.score-level{margin-top:14px;font-weight:800;font-size:13px}.bar{height:6px;background:#ececec;border-radius:99px;margin-top:16px;overflow:hidden}.bar span{display:block;height:100%;border-radius:99px}.purple{color:#6948f5}.purple-bg{background:#6948f5}.blue{color:#4578ee}.blue-bg{background:#4578ee}.green{color:#4ca65b}.green-bg{background:#4ca65b}.orange{color:#ed7836}.orange-bg{background:#ed7836}.content-layout{display:block}.main-card{border-radius:10px;padding:28px 30px}.section-title{background:#f2efff;border-left:5px solid #6b4cf6;color:#5f45e8;font-size:16px;font-weight:800;padding:13px 16px;margin:32px 0 20px}.section-title:first-child{margin-top:0}.issue{border:1px solid #ffd2da;background:#fff4f6;color:#a92043;border-radius:9px;padding:14px 16px;margin:16px 0;display:flex;gap:12px;font-size:13px;line-height:1.7;font-weight:700}.issue span{width:7px;height:7px;background:#d73554;border-radius:50%;margin-top:8px;flex:none}.issue p{margin:0}.summary{font-size:15px;line-height:1.8;color:#343b4c;margin:20px 0 32px}.info{display:grid;grid-template-columns:130px 1fr;gap:14px 18px;font-size:13px;margin:20px 0 34px}.info .label{color:#777d8f;font-weight:700}.info .value{color:#5f45e8;font-weight:800;word-break:break-all}.dim-grid{display:grid;grid-template-columns:1fr 1fr;gap:20px}.dim{border:1px solid #e5eaf5;border-radius:10px;padding:18px;background:#fff}.dim-head{display:flex;justify-content:space-between;font-size:16px;font-weight:900;margin-bottom:14px}.dim-score{color:#6548ee}.dim-summary{color:#4b5565;font-size:13px;line-height:1.7}.dim h4{font-size:13px;margin:16px 0 8px}.dim ul{margin:0;padding-left:18px;color:#606779;line-height:1.7;font-size:12px}.suggestions p{font-size:13px;line-height:1.75;color:#4b5565;margin:0 0 12px}.empty{border:1px dashed #ddd;border-radius:8px;padding:18px;color:#8b90a0}
`
}

func pdfScoreCard(title string, score int, color string) string {
	level := "一般"
	if score >= 90 {
		level = "优秀"
	} else if score >= 75 {
		level = "良好"
	}
	return `<div class="score-card"><div class="score-title">` + escapeHTML(title) + `</div><div class="score-value">` + fmt.Sprintf("%d", score) + `<small> /100</small></div><div class="score-level ` + color + `">` + level + `</div><div class="bar"><span class="` + color + `-bg" style="width:` + fmt.Sprintf("%d", clampScore(score)) + `%"></span></div></div>`
}

func pdfSectionTitle(title string) string {
	return `<div class="section-title">` + escapeHTML(title) + `</div>`
}

func pdfInfoRow(label string, value string) string {
	return `<div class="label">` + escapeHTML(label) + `</div><div class="value">` + escapeHTML(value) + `</div>`
}

func pdfDimensionCard(dim systemReq.AISiteWebsiteReportDimension) string {
	var builder strings.Builder
	builder.WriteString(`<div class="dim"><div class="dim-head"><span>` + escapeHTML(dim.Name) + `</span><span class="dim-score">` + fmt.Sprintf("%d/100", dim.Score) + `</span></div>`)
	builder.WriteString(`<p class="dim-summary">` + escapeHTML(dim.Summary) + `</p>`)
	builder.WriteString(pdfSmallList("优势", dim.Advantages))
	builder.WriteString(pdfSmallList("不足", dim.Weaknesses))
	builder.WriteString(pdfSmallList("建议", dim.Suggestions))
	builder.WriteString(`</div>`)
	return builder.String()
}

func pdfSmallList(title string, items []string) string {
	items = compactStrings(items)
	if len(items) == 0 {
		return ""
	}
	var builder strings.Builder
	builder.WriteString(`<h4>` + escapeHTML(title) + `</h4><ul>`)
	for _, item := range items {
		builder.WriteString(`<li>` + escapeHTML(item) + `</li>`)
	}
	builder.WriteString(`</ul>`)
	return builder.String()
}

func escapeHTML(value string) string {
	return html.EscapeString(strings.TrimSpace(value))
}

func firstNonEmptyPDFString(values ...string) string {
	for _, value := range values {
		if strings.TrimSpace(value) != "" {
			return strings.TrimSpace(value)
		}
	}
	return ""
}

func writeWebsiteReportDimensionMarkdown(builder *strings.Builder, item systemReq.AISiteWebsiteReportDimension) {
	if strings.TrimSpace(item.Name) == "" {
		return
	}
	builder.WriteString(fmt.Sprintf("\n### %s\n\n", item.Name))
	builder.WriteString(fmt.Sprintf("- 评分: %d\n", item.Score))
	if strings.TrimSpace(item.Summary) != "" {
		builder.WriteString(fmt.Sprintf("- 总结: %s\n", item.Summary))
	}
	writeWebsiteReportMarkdownList(builder, "优点", item.Advantages)
	writeWebsiteReportMarkdownList(builder, "缺点", item.Weaknesses)
	writeWebsiteReportMarkdownList(builder, "建议", item.Suggestions)
}

func writeWebsiteReportMarkdownList(builder *strings.Builder, title string, items []string) {
	items = compactStrings(items)
	if len(items) == 0 {
		return
	}
	builder.WriteString(fmt.Sprintf("- %s:\n", title))
	for _, item := range items {
		builder.WriteString(fmt.Sprintf("  - %s\n", item))
	}
}

func normalizeAndValidatePublicURL(raw string) (*url.URL, error) {
	value := strings.TrimSpace(raw)
	if value == "" {
		return nil, errors.New("url 不能为空")
	}
	if !strings.Contains(value, "://") {
		value = "https://" + value
	}
	parsed, err := url.Parse(value)
	if err != nil {
		return nil, fmt.Errorf("url 格式错误: %w", err)
	}
	if parsed.Scheme != "http" && parsed.Scheme != "https" {
		return nil, errors.New("仅支持 http/https URL")
	}
	if parsed.Hostname() == "" {
		return nil, errors.New("url 缺少域名")
	}
	if err := ensurePublicHost(parsed.Hostname()); err != nil {
		return nil, err
	}
	return parsed, nil
}

func ensurePublicHost(host string) error {
	lowerHost := strings.ToLower(strings.TrimSpace(host))
	if lowerHost == "localhost" {
		return errors.New("不允许检测 localhost 地址")
	}
	ips, err := net.LookupIP(lowerHost)
	if err != nil {
		return fmt.Errorf("域名解析失败: %w", err)
	}
	if len(ips) == 0 {
		return errors.New("域名未解析到有效 IP")
	}
	for _, ip := range ips {
		if !isPublicIP(ip) {
			return errors.New("不允许检测内网、本机或保留地址")
		}
	}
	return nil
}

func isPublicIP(ip net.IP) bool {
	if ip == nil || ip.IsLoopback() || ip.IsUnspecified() || ip.IsMulticast() || ip.IsPrivate() {
		return false
	}
	if ip4 := ip.To4(); ip4 != nil {
		return !(ip4[0] == 169 && ip4[1] == 254)
	}
	return !ip.IsLinkLocalUnicast()
}

func newWebsiteReportHTTPClient() *http.Client {
	return &http.Client{
		Timeout: 20 * time.Second,
		CheckRedirect: func(req *http.Request, via []*http.Request) error {
			if len(via) >= 5 {
				return errors.New("重定向次数过多")
			}
			if req.URL == nil {
				return errors.New("重定向 URL 无效")
			}
			return ensurePublicHost(req.URL.Hostname())
		},
	}
}

func fetchWebsiteReportURL(ctx context.Context, client *http.Client, rawURL string, accept string) (string, string, int, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, rawURL, nil)
	if err != nil {
		return "", "", 0, err
	}
	req.Header.Set("User-Agent", "GEO-Server-Website-Audit/1.0")
	if accept != "" {
		req.Header.Set("Accept", accept)
	}
	resp, err := client.Do(req)
	if err != nil {
		return "", "", 0, err
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 400 {
		return "", resp.Request.URL.String(), resp.StatusCode, fmt.Errorf("页面访问失败，HTTP 状态码 %d", resp.StatusCode)
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, websiteReportMaxHTMLBytes))
	if err != nil {
		return "", resp.Request.URL.String(), resp.StatusCode, err
	}
	return string(body), resp.Request.URL.String(), resp.StatusCode, nil
}

func probeWebsiteReportURL(ctx context.Context, client *http.Client, rawURL string) bool {
	req, err := http.NewRequestWithContext(ctx, http.MethodHead, rawURL, nil)
	if err != nil {
		return false
	}
	req.Header.Set("User-Agent", "GEO-Server-Website-Audit/1.0")
	resp, err := client.Do(req)
	if err == nil {
		_ = resp.Body.Close()
		return resp.StatusCode >= 200 && resp.StatusCode < 400
	}
	req, err = http.NewRequestWithContext(ctx, http.MethodGet, rawURL, nil)
	if err != nil {
		return false
	}
	req.Header.Set("User-Agent", "GEO-Server-Website-Audit/1.0")
	resp, err = client.Do(req)
	if err != nil {
		return false
	}
	defer resp.Body.Close()
	return resp.StatusCode >= 200 && resp.StatusCode < 400
}

func extractWebsiteReportEvidence(reader io.Reader, baseURL *url.URL) (systemReq.AISiteWebsiteReportEvidence, error) {
	doc, err := nethtml.Parse(reader)
	if err != nil {
		return systemReq.AISiteWebsiteReportEvidence{}, err
	}
	var evidence systemReq.AISiteWebsiteReportEvidence
	var texts []string
	var walk func(*nethtml.Node)
	walk = func(n *nethtml.Node) {
		if n.Type == nethtml.ElementNode {
			tag := strings.ToLower(n.Data)
			switch tag {
			case "title":
				if evidence.Title == "" {
					evidence.Title = strings.TrimSpace(nodeText(n))
				}
			case "meta":
				name := strings.ToLower(attrValue(n, "name"))
				property := strings.ToLower(attrValue(n, "property"))
				content := strings.TrimSpace(attrValue(n, "content"))
				switch name {
				case "description":
					if evidence.Description == "" {
						evidence.Description = content
					}
				case "keywords":
					if evidence.Keywords == "" {
						evidence.Keywords = content
					}
				case "twitter:card":
					evidence.TwitterCard = content != ""
				}
				if strings.HasPrefix(property, "og:") && content != "" {
					evidence.OpenGraph = true
				}
			case "link":
				if strings.EqualFold(attrValue(n, "rel"), "canonical") {
					evidence.Canonical = strings.TrimSpace(attrValue(n, "href"))
				}
			case "h1":
				evidence.H1 = append(evidence.H1, strings.TrimSpace(nodeText(n)))
			case "h2":
				evidence.H2 = append(evidence.H2, strings.TrimSpace(nodeText(n)))
			case "h3":
				evidence.H3 = append(evidence.H3, strings.TrimSpace(nodeText(n)))
			case "img":
				evidence.Images++
				if strings.TrimSpace(attrValue(n, "alt")) != "" {
					evidence.ImagesWithAlt++
				}
			case "a":
				href := strings.TrimSpace(attrValue(n, "href"))
				if href != "" && !strings.HasPrefix(href, "#") && !strings.HasPrefix(strings.ToLower(href), "javascript:") {
					if linkURL, err := url.Parse(href); err == nil {
						resolved := baseURL.ResolveReference(linkURL)
						if strings.EqualFold(resolved.Hostname(), baseURL.Hostname()) {
							evidence.InternalLinks++
						} else {
							evidence.ExternalLinks++
						}
					}
				}
			case "script":
				if strings.EqualFold(attrValue(n, "type"), "application/ld+json") {
					evidence.SchemaTypes = append(evidence.SchemaTypes, extractJSONLDSchemaTypes(nodeText(n))...)
				}
			}
		}
		if n.Type == nethtml.TextNode && !hasAncestor(n, "script") && !hasAncestor(n, "style") {
			text := strings.TrimSpace(n.Data)
			if text != "" {
				texts = append(texts, text)
			}
		}
		for child := n.FirstChild; child != nil; child = child.NextSibling {
			walk(child)
		}
	}
	walk(doc)
	evidence.H1 = compactStrings(evidence.H1)
	evidence.H2 = compactStrings(evidence.H2)
	evidence.H3 = compactStrings(evidence.H3)
	evidence.SchemaTypes = compactStrings(evidence.SchemaTypes)
	text := normalizeWhitespace(strings.Join(texts, " "))
	evidence.WordCount = len([]rune(text))
	evidence.TextPreview = truncateRunes(text, websiteReportMaxTextChars)
	return evidence, nil
}

func attrValue(n *nethtml.Node, key string) string {
	for _, attr := range n.Attr {
		if strings.EqualFold(attr.Key, key) {
			return attr.Val
		}
	}
	return ""
}

func nodeText(n *nethtml.Node) string {
	var parts []string
	var walk func(*nethtml.Node)
	walk = func(item *nethtml.Node) {
		if item.Type == nethtml.TextNode {
			parts = append(parts, item.Data)
		}
		for child := item.FirstChild; child != nil; child = child.NextSibling {
			walk(child)
		}
	}
	walk(n)
	return normalizeWhitespace(strings.Join(parts, " "))
}

func hasAncestor(n *nethtml.Node, tag string) bool {
	for parent := n.Parent; parent != nil; parent = parent.Parent {
		if parent.Type == nethtml.ElementNode && strings.EqualFold(parent.Data, tag) {
			return true
		}
	}
	return false
}

func extractJSONLDSchemaTypes(raw string) []string {
	var value any
	if err := json.Unmarshal([]byte(strings.TrimSpace(raw)), &value); err != nil {
		return nil
	}
	var types []string
	var walk func(any)
	walk = func(item any) {
		switch typed := item.(type) {
		case map[string]any:
			if t, ok := typed["@type"]; ok {
				switch tv := t.(type) {
				case string:
					types = append(types, tv)
				case []any:
					for _, sub := range tv {
						if text, ok := sub.(string); ok {
							types = append(types, text)
						}
					}
				}
			}
			for _, sub := range typed {
				walk(sub)
			}
		case []any:
			for _, sub := range typed {
				walk(sub)
			}
		}
	}
	walk(value)
	return types
}

func buildWebsiteReportChecklist(e systemReq.AISiteWebsiteReportEvidence) systemReq.AISiteWebsiteReportChecklist {
	return systemReq.AISiteWebsiteReportChecklist{
		Title:        strings.TrimSpace(e.Title) != "",
		MetaDesc:     strings.TrimSpace(e.Description) != "",
		H1:           len(e.H1) == 1 && strings.TrimSpace(e.H1[0]) != "",
		Canonical:    strings.TrimSpace(e.Canonical) != "",
		RobotsTxt:    e.RobotsTxt,
		SitemapXML:   e.SitemapXML,
		SchemaOrg:    len(e.SchemaTypes) > 0,
		ImageAlt:     e.Images == 0 || float64(e.ImagesWithAlt)/float64(e.Images) >= 0.8,
		ContentDepth: e.WordCount >= 500,
	}
}

func scoreWebsiteReportSEO(e systemReq.AISiteWebsiteReportEvidence, c systemReq.AISiteWebsiteReportChecklist) (int, []systemReq.AISiteWebsiteReportIssue) {
	score := 0
	add := func(ok bool, points int) {
		if ok {
			score += points
		}
	}
	add(c.Title, 12)
	add(c.MetaDesc, 12)
	add(c.H1, 12)
	add(len(e.H2) > 0, 8)
	add(c.Canonical, 8)
	add(c.RobotsTxt, 8)
	add(c.SitemapXML, 8)
	add(c.SchemaOrg, 12)
	add(c.ImageAlt, 8)
	add(c.ContentDepth, 12)

	var issues []systemReq.AISiteWebsiteReportIssue
	push := func(level, title, evidence, suggestion string) {
		issues = append(issues, systemReq.AISiteWebsiteReportIssue{
			Type:       "seo",
			Level:      level,
			Title:      title,
			Evidence:   evidence,
			Suggestion: suggestion,
		})
	}
	if !c.Title {
		push("high", "缺少页面 Title", "未提取到 title 标签", "补充包含品牌名和核心关键词的 title")
	}
	if !c.MetaDesc {
		push("high", "缺少 Meta Description", "未提取到 name=description 的 meta 标签", "补充 80-160 字的页面摘要")
	}
	if !c.H1 {
		push("high", "H1 结构不规范", fmt.Sprintf("检测到 %d 个 H1", len(e.H1)), "保持页面一个清晰 H1，并表达核心业务主题")
	}
	if !c.SchemaOrg {
		push("medium", "缺少结构化数据", "未发现 JSON-LD Schema.org 标记", "补充 Organization、WebSite、Product、Service 或 FAQPage 结构化数据")
	}
	if !c.SitemapXML {
		push("medium", "未发现 sitemap.xml", "根路径 /sitemap.xml 不可访问或状态异常", "提供 sitemap.xml 并在 robots.txt 中声明")
	}
	if !c.ImageAlt {
		push("medium", "图片 alt 覆盖不足", fmt.Sprintf("%d/%d 张图片包含 alt", e.ImagesWithAlt, e.Images), "为关键图片添加描述业务实体和场景的 alt 文案")
	}
	if !c.ContentDepth {
		push("medium", "正文内容偏少", fmt.Sprintf("正文文本约 %d 字符", e.WordCount), "补充服务介绍、场景、FAQ、案例、资质和决策信息")
	}
	return clampScore(score), issues
}

func scoreWebsiteReportArchitecture(e systemReq.AISiteWebsiteReportEvidence, c systemReq.AISiteWebsiteReportChecklist) int {
	score := 0
	if c.Canonical {
		score += 15
	}
	if c.RobotsTxt {
		score += 15
	}
	if c.SitemapXML {
		score += 15
	}
	if c.SchemaOrg {
		score += 20
	}
	if e.OpenGraph {
		score += 10
	}
	if e.TwitterCard {
		score += 5
	}
	if len(e.H2)+len(e.H3) >= 4 {
		score += 10
	}
	if e.InternalLinks > 0 {
		score += 10
	}
	return clampScore(score)
}

func scoreWebsiteReportContent(e systemReq.AISiteWebsiteReportEvidence, c systemReq.AISiteWebsiteReportChecklist) int {
	score := 0
	if c.ContentDepth {
		score += 25
	}
	if c.H1 {
		score += 15
	}
	if len(e.H2) >= 4 {
		score += 15
	}
	if len(e.H3) >= 4 {
		score += 10
	}
	if c.ImageAlt {
		score += 10
	}
	if strings.Contains(strings.ToLower(strings.Join(e.SchemaTypes, ",")), "faq") {
		score += 15
	}
	if e.Description != "" {
		score += 10
	}
	return clampScore(score)
}

func (s *AISiteService) analyzeWebsiteReportWithLLM(ctx context.Context, selectedModel string, evidence systemReq.AISiteWebsiteReportEvidence, checklist systemReq.AISiteWebsiteReportChecklist, seoScore int, architectureScore int, contentScore int, ruleIssues []systemReq.AISiteWebsiteReportIssue) (websiteReportLLMOutput, string, any, error) {
	model, err := resolveWebsiteReportModel(selectedModel)
	if err != nil {
		return websiteReportLLMOutput{}, "", nil, err
	}
	payload := map[string]any{
		"ruleScores": map[string]int{
			"seo":          seoScore,
			"architecture": architectureScore,
			"content":      contentScore,
		},
		"checklist":  checklist,
		"evidence":   evidence,
		"ruleIssues": ruleIssues,
	}
	payloadBytes, _ := json.Marshal(payload)
	client := aiDiagnosis.NewOpenAICompatibleClient()
	result, err := client.Chat(ctx, model, []aiDiagnosis.ChatMessage{
		{
			Role: "system",
			Content: `你是 SEO、GEO（生成式搜索优化）、网站架构和内容质量诊断专家。只能基于用户提供的网页证据分析，不要编造未提供的信息。
返回严格 JSON，不要 Markdown，结构为：
{
  "summary": "一句话总评，必须覆盖GEO、SEO、网站架构、内容分析四个维度",
  "finalScore": 0-100,
  "answerFriendly": true/false,
  "entityClarity": true/false,
  "dimensions": {
    "geo": {"key":"geo","name":"GEO","score":0-100,"summary":"","advantages":[""],"weaknesses":[""],"suggestions":[""]},
    "seo": {"key":"seo","name":"SEO","score":0-100,"summary":"","advantages":[""],"weaknesses":[""],"suggestions":[""]},
    "architecture": {"key":"architecture","name":"网站架构","score":0-100,"summary":"","advantages":[""],"weaknesses":[""],"suggestions":[""]},
    "content": {"key":"content","name":"内容分析","score":0-100,"summary":"","advantages":[""],"weaknesses":[""],"suggestions":[""]}
  },
  "issues": [{"type":"geo|seo|architecture|content","level":"high|medium|low","title":"","evidence":"","suggestion":""}],
  "suggestions": ["可执行建议"]
}
要求：
- 每个维度必须同时给出 advantages 和 weaknesses，不允许空数组；没有明显缺点也要指出相对可优化点。
- 每个维度 advantages、weaknesses、suggestions 各输出 2-4 条，每条不超过 40 字。
- issues 输出 2-6 条，suggestions 总表输出 3-6 条。
- SEO 评分要参考 ruleScores.seo，不要因为内容语义主观判断大幅偏离确定性检测。
- 网站架构重点看可爬取性、robots、sitemap、canonical、结构化数据、标题层级、内外链组织。
- 内容分析重点看内容完整度、可信证据、FAQ、案例、场景、可读性和可引用性。
- finalScore 为四个维度综合评分，不能只等同于SEO分。
}`,
		},
		{
			Role:    "user",
			Content: string(payloadBytes),
		},
	})
	if err != nil {
		return websiteReportLLMOutput{}, model.Provider + "/" + model.Model, nil, err
	}
	var output websiteReportLLMOutput
	if err := json.Unmarshal([]byte(stripJSONCodeFence(result.Content)), &output); err != nil {
		return websiteReportLLMOutput{}, model.Provider + "/" + model.Model, result.Content, fmt.Errorf("解析模型报告失败: %w", err)
	}
	output.Issues = normalizeWebsiteReportLLMIssues(output.Issues)
	output.Suggestions = compactStrings(output.Suggestions)
	output.Dimensions = normalizeWebsiteReportDimensions(output.Dimensions, evidence, checklist, seoScore, architectureScore, contentScore)
	if strings.TrimSpace(output.Summary) == "" {
		output.Summary = "网站基础检测完成，请按 GEO、SEO、网站架构和内容分析四个维度优化。"
	}
	return output, model.Provider + "/" + model.Model, result.Content, nil
}

func resolveWebsiteReportModel(selected string) (aiDiagnosis.LLMConfig, error) {
	db := global.GVA_DB
	if db == nil {
		return aiDiagnosis.LLMConfig{}, errors.New("数据库未初始化")
	}
	var row systemModel.GeoLLMModel
	query := db.Where("ability = ? AND status = ?", "DIAGNOSIS", systemModel.LLMModelStatusEnabled)
	if strings.TrimSpace(selected) != "" {
		key := strings.TrimSpace(selected)
		if id, convErr := strconv.ParseUint(key, 10, 64); convErr == nil {
			query = query.Where("id = ?", uint(id))
		} else if parts := strings.SplitN(key, "/", 2); len(parts) == 2 {
			query = query.Where("provider = ? AND model = ?", strings.TrimSpace(parts[0]), strings.TrimSpace(parts[1]))
		} else {
			query = query.Where("provider = ? OR model = ?", key, key)
		}
	}
	err := query.Order("is_default desc, id asc").First(&row).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return aiDiagnosis.LLMConfig{}, errors.New("未配置可用的 DIAGNOSIS 模型")
	}
	if err != nil {
		return aiDiagnosis.LLMConfig{}, err
	}
	if strings.TrimSpace(row.ApiKey) == "" {
		return aiDiagnosis.LLMConfig{}, fmt.Errorf("诊断模型 %s 未配置 API Key", row.Name)
	}
	if strings.TrimSpace(row.Endpoint) == "" {
		return aiDiagnosis.LLMConfig{}, fmt.Errorf("诊断模型 %s 未配置 Endpoint", row.Name)
	}
	maxTokens := row.MaxTokens
	if maxTokens <= 0 {
		maxTokens = 4096
	}
	if maxTokens < 2048 {
		maxTokens = 2048
	}
	return aiDiagnosis.LLMConfig{
		ID:                     row.ID,
		Name:                   row.Name,
		Provider:               row.Provider,
		Model:                  row.Model,
		Endpoint:               row.Endpoint,
		ApiKey:                 row.ApiKey,
		Temperature:            0.2,
		MaxTokens:              maxTokens,
		MaxTokensOverride:      8192,
		PromptTokenPrice:       row.PromptTokenPrice,
		CompleteTokenPrice:     row.CompleteTokenPrice,
		Currency:               row.Currency,
		DisableSearch:          true,
		TimeoutOverrideSeconds: 120,
	}, nil
}

func normalizeWebsiteReportLLMIssues(items []systemReq.AISiteWebsiteReportIssue) []systemReq.AISiteWebsiteReportIssue {
	result := make([]systemReq.AISiteWebsiteReportIssue, 0, len(items))
	for _, item := range items {
		item.Type = strings.ToLower(strings.TrimSpace(item.Type))
		if item.Type == "" {
			item.Type = "geo"
		}
		if !slices.Contains([]string{"geo", "seo", "architecture", "content"}, item.Type) {
			item.Type = "geo"
		}
		item.Level = strings.ToLower(strings.TrimSpace(item.Level))
		if !slices.Contains([]string{"high", "medium", "low"}, item.Level) {
			item.Level = "medium"
		}
		item.Title = strings.TrimSpace(item.Title)
		item.Evidence = strings.TrimSpace(item.Evidence)
		item.Suggestion = strings.TrimSpace(item.Suggestion)
		if item.Title == "" || item.Suggestion == "" {
			continue
		}
		result = append(result, item)
	}
	return result
}

func normalizeWebsiteReportDimensions(
	d systemReq.AISiteWebsiteReportDimensions,
	e systemReq.AISiteWebsiteReportEvidence,
	c systemReq.AISiteWebsiteReportChecklist,
	seoScore int,
	architectureScore int,
	contentScore int,
) systemReq.AISiteWebsiteReportDimensions {
	geoScore := clampScore(d.GEO.Score)
	if geoScore == 0 {
		geoScore = fallbackWebsiteReportGEOScore(e, c)
	}
	seoScore = firstPositiveScore(d.SEO.Score, seoScore)
	architectureScore = firstPositiveScore(d.Architecture.Score, architectureScore)
	contentScore = firstPositiveScore(d.Content.Score, contentScore)

	return systemReq.AISiteWebsiteReportDimensions{
		GEO: normalizeWebsiteReportDimension(d.GEO, "geo", "GEO", geoScore,
			"生成式搜索优化主要评估实体清晰度、答案可提取性、结构化语义和AI引用友好度。",
			fallbackGEOAdvantages(e, c),
			fallbackGEOWeaknesses(e, c),
			[]string{"补充直接答案式摘要、FAQ和实体属性说明，提升AI搜索引用概率。"},
		),
		SEO: normalizeWebsiteReportDimension(d.SEO, "seo", "SEO", seoScore,
			"SEO主要评估标题、描述、H标签、canonical、站点地图、结构化数据和图片alt等基础搜索要素。",
			fallbackSEOAdvantages(e, c),
			fallbackSEOWeaknesses(e, c),
			[]string{"保持基础SEO标签完整，并持续优化关键词覆盖与页面内链。"},
		),
		Architecture: normalizeWebsiteReportDimension(d.Architecture, "architecture", "网站架构", architectureScore,
			"网站架构主要评估可爬取性、站点结构、语义标记、链接组织和搜索引擎理解成本。",
			fallbackArchitectureAdvantages(e, c),
			fallbackArchitectureWeaknesses(e, c),
			[]string{"增加核心页面之间的内链关系，强化产品、方案、案例与FAQ之间的结构化连接。"},
		),
		Content: normalizeWebsiteReportDimension(d.Content, "content", "内容分析", contentScore,
			"内容分析主要评估内容深度、可信证据、案例、场景覆盖、FAQ和可读性。",
			fallbackContentAdvantages(e, c),
			fallbackContentWeaknesses(e, c),
			[]string{"将长内容拆解为更清晰的摘要、参数、案例、FAQ和决策建议模块。"},
		),
	}
}

func normalizeWebsiteReportDimension(item systemReq.AISiteWebsiteReportDimension, key string, name string, score int, summary string, advantages []string, weaknesses []string, suggestions []string) systemReq.AISiteWebsiteReportDimension {
	item.Key = key
	item.Name = name
	item.Score = clampScore(firstPositiveScore(item.Score, score))
	if strings.TrimSpace(item.Summary) == "" {
		item.Summary = summary
	} else {
		item.Summary = strings.TrimSpace(item.Summary)
	}
	item.Advantages = compactStrings(item.Advantages)
	if len(item.Advantages) == 0 {
		item.Advantages = compactStrings(advantages)
	}
	item.Weaknesses = compactStrings(item.Weaknesses)
	if len(item.Weaknesses) == 0 {
		item.Weaknesses = compactStrings(weaknesses)
	}
	item.Suggestions = compactStrings(item.Suggestions)
	if len(item.Suggestions) == 0 {
		item.Suggestions = compactStrings(suggestions)
	}
	return item
}

func firstPositiveScore(values ...int) int {
	for _, value := range values {
		if value > 0 {
			return clampScore(value)
		}
	}
	return 0
}

func fallbackWebsiteReportGEOScore(e systemReq.AISiteWebsiteReportEvidence, c systemReq.AISiteWebsiteReportChecklist) int {
	score := 20
	if c.SchemaOrg {
		score += 20
	}
	if c.ContentDepth {
		score += 20
	}
	if c.MetaDesc {
		score += 10
	}
	if len(e.H2)+len(e.H3) >= 4 {
		score += 10
	}
	if e.OpenGraph {
		score += 10
	}
	if strings.Contains(strings.ToLower(strings.Join(e.SchemaTypes, ",")), "faq") {
		score += 10
	}
	return clampScore(score)
}

func fallbackSEOAdvantages(e systemReq.AISiteWebsiteReportEvidence, c systemReq.AISiteWebsiteReportChecklist) []string {
	var items []string
	if c.Title {
		items = append(items, "页面 Title 已配置")
	}
	if c.MetaDesc {
		items = append(items, "Meta Description 已配置")
	}
	if c.H1 {
		items = append(items, "H1 数量和主题表达较规范")
	}
	if c.SchemaOrg {
		items = append(items, "已配置 JSON-LD 结构化数据")
	}
	if c.ImageAlt {
		items = append(items, fmt.Sprintf("图片 alt 覆盖较好：%d/%d", e.ImagesWithAlt, e.Images))
	}
	return items
}

func fallbackSEOWeaknesses(e systemReq.AISiteWebsiteReportEvidence, c systemReq.AISiteWebsiteReportChecklist) []string {
	var items []string
	if !c.Title {
		items = append(items, "缺少页面 Title")
	}
	if !c.MetaDesc {
		items = append(items, "缺少 Meta Description")
	}
	if !c.H1 {
		items = append(items, fmt.Sprintf("H1 数量不规范，当前为 %d 个", len(e.H1)))
	}
	if !c.SchemaOrg {
		items = append(items, "缺少 Schema.org 结构化数据")
	}
	if !c.SitemapXML {
		items = append(items, "未检测到 sitemap.xml")
	}
	if len(items) == 0 {
		items = append(items, "基础SEO要素完整，后续优化重点可转向关键词覆盖、内链和搜索意图匹配")
	}
	return items
}

func fallbackGEOAdvantages(e systemReq.AISiteWebsiteReportEvidence, c systemReq.AISiteWebsiteReportChecklist) []string {
	var items []string
	if c.SchemaOrg {
		items = append(items, "存在结构化数据，具备被AI搜索理解的基础")
	}
	if strings.Contains(strings.ToLower(strings.Join(e.SchemaTypes, ",")), "faq") {
		items = append(items, "存在 FAQPage/Question/Answer 结构，利于问答型引用")
	}
	if c.ContentDepth {
		items = append(items, "正文内容较充足，可为生成式搜索提供上下文")
	}
	return items
}

func fallbackGEOWeaknesses(e systemReq.AISiteWebsiteReportEvidence, c systemReq.AISiteWebsiteReportChecklist) []string {
	var items []string
	if !c.SchemaOrg {
		items = append(items, "缺少结构化语义标记，AI搜索理解实体成本较高")
	}
	if !c.ContentDepth {
		items = append(items, "正文内容偏少，难以支撑生成式搜索引用")
	}
	if e.InternalLinks <= 1 {
		items = append(items, "内部链接较少，实体、产品、场景和案例之间的关联不够强")
	}
	if len(items) == 0 {
		items = append(items, "仍需强化直接答案、实体属性聚合和可引用证据的前置展示")
	}
	return items
}

func fallbackArchitectureAdvantages(e systemReq.AISiteWebsiteReportEvidence, c systemReq.AISiteWebsiteReportChecklist) []string {
	var items []string
	if c.RobotsTxt {
		items = append(items, "robots.txt 可访问")
	}
	if c.SitemapXML {
		items = append(items, "sitemap.xml 可访问")
	}
	if c.Canonical {
		items = append(items, "canonical 已配置")
	}
	if c.SchemaOrg {
		items = append(items, "结构化数据类型覆盖："+strings.Join(e.SchemaTypes, "、"))
	}
	return items
}

func fallbackArchitectureWeaknesses(e systemReq.AISiteWebsiteReportEvidence, c systemReq.AISiteWebsiteReportChecklist) []string {
	var items []string
	if !c.RobotsTxt {
		items = append(items, "robots.txt 不可访问")
	}
	if !c.SitemapXML {
		items = append(items, "sitemap.xml 不可访问")
	}
	if !c.Canonical {
		items = append(items, "canonical 未配置")
	}
	if e.InternalLinks <= 1 {
		items = append(items, fmt.Sprintf("内部链接偏少，当前检测到 %d 个", e.InternalLinks))
	}
	if len(items) == 0 {
		items = append(items, "基础架构完整，仍可通过专题页、案例页和产品页内链提升结构层次")
	}
	return items
}

func fallbackContentAdvantages(e systemReq.AISiteWebsiteReportEvidence, c systemReq.AISiteWebsiteReportChecklist) []string {
	var items []string
	if c.ContentDepth {
		items = append(items, fmt.Sprintf("正文内容充足，约 %d 字符", e.WordCount))
	}
	if len(e.H2) > 0 {
		items = append(items, fmt.Sprintf("H2 覆盖 %d 个主题模块", len(e.H2)))
	}
	if strings.Contains(strings.ToLower(strings.Join(e.SchemaTypes, ",")), "faq") {
		items = append(items, "包含FAQ内容，能覆盖用户常见问题")
	}
	if e.ImagesWithAlt > 0 {
		items = append(items, "图片具备alt说明，辅助内容理解")
	}
	return items
}

func fallbackContentWeaknesses(e systemReq.AISiteWebsiteReportEvidence, c systemReq.AISiteWebsiteReportChecklist) []string {
	var items []string
	if !c.ContentDepth {
		items = append(items, "正文内容偏少")
	}
	if len(e.H2) < 3 {
		items = append(items, "二级标题覆盖不足，内容模块层次不够清晰")
	}
	if e.InternalLinks <= 1 {
		items = append(items, "内容之间的内部链接较少，用户和搜索引擎难以继续探索")
	}
	if len(items) == 0 {
		items = append(items, "内容较完整，仍可进一步压缩关键结论、统一案例数据格式并突出决策信息")
	}
	return items
}

func stripJSONCodeFence(text string) string {
	value := strings.TrimSpace(text)
	if strings.HasPrefix(value, "```") {
		value = strings.TrimPrefix(value, "```")
		if idx := strings.Index(value, "\n"); idx >= 0 {
			firstLine := strings.TrimSpace(value[:idx])
			if strings.EqualFold(firstLine, "json") {
				value = value[idx+1:]
			}
		}
		value = strings.TrimSuffix(strings.TrimSpace(value), "```")
	}
	return strings.TrimSpace(value)
}

func normalizeWhitespace(text string) string {
	return strings.Join(strings.Fields(text), " ")
}

func truncateRunes(text string, limit int) string {
	runes := []rune(text)
	if len(runes) <= limit {
		return text
	}
	return string(runes[:limit])
}

func clampScore(score int) int {
	if score < 0 {
		return 0
	}
	if score > 100 {
		return 100
	}
	return score
}
