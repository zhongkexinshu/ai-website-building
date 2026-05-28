package system

import (
	"strings"

	"github.com/flipped-aurora/gin-vue-admin/server/global"
	"github.com/flipped-aurora/gin-vue-admin/server/model/common/response"
	systemReq "github.com/flipped-aurora/gin-vue-admin/server/model/system/request"
	"github.com/flipped-aurora/gin-vue-admin/server/utils"
	"github.com/gin-gonic/gin"
	"go.uber.org/zap"
)

type AISiteApi struct{}

// GenerateWebsite 生成 AI 建站内容
// @Tags AISite
// @Summary AI 建站生成
// @Security ApiKeyAuth
// @accept application/json
// @Produce application/json
// @Param data body systemReq.AISiteGenerateRequest true "生成参数"
// @Success 200 {object} response.Response{data=systemReq.AISiteGenerateResponse,msg=string} "生成成功"
// @Router /aiSite/generateWebsite [post]
func (a *AISiteApi) GenerateWebsite(c *gin.Context) {
	var req systemReq.AISiteGenerateRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		response.FailWithMessage(err.Error(), c)
		return
	}

	result, err := aiSiteService.GenerateWebsite(c.Request.Context(), req)
	if err != nil {
		global.GVA_LOG.Error("AI 建站生成失败", zap.Error(err))
		response.FailWithMessage("AI 建站生成失败: "+err.Error(), c)
		return
	}

	response.OkWithDetailed(gin.H{"result": result}, "生成成功", c)
}

// AnalyzeProjectInfo 整理项目基本信息并识别缺失项
// @Tags AISite
// @Summary 项目基本信息整理
// @Security ApiKeyAuth
// @accept application/json
// @Produce application/json
// @Param data body systemReq.AISiteProjectInfoRequest true "原始项目描述"
// @Success 200 {object} response.Response{data=systemReq.AISiteProjectInfoResponse,msg=string} "分析成功"
// @Router /aiSite/analyzeProjectInfo [post]
func (a *AISiteApi) AnalyzeProjectInfo(c *gin.Context) {
	var req systemReq.AISiteProjectInfoRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		response.FailWithMessage(err.Error(), c)
		return
	}
	if strings.TrimSpace(req.Content) == "" && len(compactAISiteRequestStrings(req.Urls)) == 0 {
		response.FailWithMessage("content 和 urls 至少填写一项", c)
		return
	}

	result, err := aiSiteService.AnalyzeProjectInfo(c.Request.Context(), req)
	if err != nil {
		global.GVA_LOG.Error("项目基本信息整理失败", zap.Error(err))
		response.FailWithMessage("项目基本信息整理失败: "+err.Error(), c)
		return
	}

	response.OkWithDetailed(gin.H{"result": result}, "分析成功", c)
}

// AnalyzeWebsiteReport 检测网站 SEO/GEO 质量
// @Tags AISite
// @Summary AI 网站 SEO/GEO 检测报告
// @Security ApiKeyAuth
// @accept application/json
// @Produce application/json
// @Param data body systemReq.AISiteWebsiteReportRequest true "网站URL"
// @Success 200 {object} response.Response{data=systemReq.AISiteWebsiteReportResponse,msg=string} "检测成功"
// @Router /aiSite/analyzeWebsiteReport [post]
func (a *AISiteApi) AnalyzeWebsiteReport(c *gin.Context) {
	var req systemReq.AISiteWebsiteReportRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		response.FailWithMessage(err.Error(), c)
		return
	}
	if strings.TrimSpace(req.URL) == "" {
		response.FailWithMessage("url 不能为空", c)
		return
	}

	result, err := aiSiteService.AnalyzeWebsiteReport(c.Request.Context(), req, utils.GetUserInfo(c))
	if err != nil {
		global.GVA_LOG.Error("网站 SEO/GEO 检测失败", zap.Error(err))
		response.FailWithMessage("网站 SEO/GEO 检测失败: "+err.Error(), c)
		return
	}

	response.OkWithDetailed(gin.H{"result": result}, "检测任务已提交", c)
}

// GetWebsiteReportStatus 查询网站 SEO/GEO 检测状态
// @Tags AISite
// @Summary 查询 AI 网站 SEO/GEO 检测报告状态
// @Security ApiKeyAuth
// @Produce application/json
// @Param detectionId query uint true "检测记录ID"
// @Success 200 {object} response.Response{data=systemReq.AISiteWebsiteReportStatusResponse,msg=string} "查询成功"
// @Router /aiSite/getWebsiteReportStatus [get]
func (a *AISiteApi) GetWebsiteReportStatus(c *gin.Context) {
	var req systemReq.AISiteWebsiteReportStatusRequest
	if err := c.ShouldBindQuery(&req); err != nil {
		response.FailWithMessage(err.Error(), c)
		return
	}

	result, err := aiSiteService.GetWebsiteReportStatus(c.Request.Context(), req, utils.GetUserInfo(c))
	if err != nil {
		global.GVA_LOG.Error("查询网站 SEO/GEO 检测状态失败", zap.Error(err))
		response.FailWithMessage("查询网站 SEO/GEO 检测状态失败: "+err.Error(), c)
		return
	}

	response.OkWithDetailed(gin.H{"result": result}, "查询成功", c)
}

// GetWebsiteReportDetail 根据 ID 查询网站 SEO/GEO 检测详情
// @Tags AISite
// @Summary 查询 AI 网站 SEO/GEO 检测报告详情
// @Security ApiKeyAuth
// @Produce application/json
// @Param id query uint true "检测记录ID"
// @Success 200 {object} response.Response{data=systemReq.AISiteWebsiteReportDetailResponse,msg=string} "查询成功"
// @Router /aiSite/getWebsiteReportDetail [get]
func (a *AISiteApi) GetWebsiteReportDetail(c *gin.Context) {
	var req systemReq.AISiteWebsiteReportDetailRequest
	if err := c.ShouldBindQuery(&req); err != nil {
		response.FailWithMessage(err.Error(), c)
		return
	}

	result, err := aiSiteService.GetWebsiteReportDetail(c.Request.Context(), req, utils.GetUserInfo(c))
	if err != nil {
		global.GVA_LOG.Error("查询网站 SEO/GEO 检测详情失败", zap.Error(err))
		response.FailWithMessage("查询网站 SEO/GEO 检测详情失败: "+err.Error(), c)
		return
	}

	response.OkWithDetailed(gin.H{"result": result}, "查询成功", c)
}

// GetWebsiteReportList 查询网站 SEO/GEO 检测列表
// @Tags AISite
// @Summary 查询 AI 网站 SEO/GEO 检测报告列表
// @Security ApiKeyAuth
// @accept application/json
// @Produce application/json
// @Param data body systemReq.AISiteWebsiteReportListRequest true "分页查询参数"
// @Success 200 {object} response.Response{data=response.PageResult,msg=string} "查询成功"
// @Router /aiSite/getWebsiteReportList [post]
func (a *AISiteApi) GetWebsiteReportList(c *gin.Context) {
	var req systemReq.AISiteWebsiteReportListRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		response.FailWithMessage(err.Error(), c)
		return
	}

	result, err := aiSiteService.GetWebsiteReportList(c.Request.Context(), req, utils.GetUserInfo(c))
	if err != nil {
		global.GVA_LOG.Error("查询网站 SEO/GEO 检测列表失败", zap.Error(err))
		response.FailWithMessage("查询网站 SEO/GEO 检测列表失败: "+err.Error(), c)
		return
	}

	response.OkWithDetailed(result, "查询成功", c)
}

// GetHTMLTemplateList 查询 HTML 模板列表
// @Tags AISite
// @Summary 查询 AI 建站 HTML 模板列表
// @Security ApiKeyAuth
// @accept application/json
// @Produce application/json
// @Param data body systemReq.AISiteHTMLTemplateListRequest true "分页查询参数"
// @Success 200 {object} response.Response{data=response.PageResult,msg=string} "查询成功"
// @Router /aiSite/getHtmlTemplateList [post]
func (a *AISiteApi) GetHTMLTemplateList(c *gin.Context) {
	var req systemReq.AISiteHTMLTemplateListRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		response.FailWithMessage(err.Error(), c)
		return
	}
	if err := utils.Verify(req.PageInfo, utils.PageInfoVerify); err != nil {
		response.FailWithMessage(err.Error(), c)
		return
	}

	list, total, err := aiSiteService.GetHTMLTemplateList(c.Request.Context(), req)
	if err != nil {
		global.GVA_LOG.Error("查询 HTML 模板列表失败", zap.Error(err))
		response.FailWithMessage("查询 HTML 模板列表失败: "+err.Error(), c)
		return
	}

	response.OkWithDetailed(response.PageResult{
		List:     list,
		Total:    total,
		Page:     req.Page,
		PageSize: req.PageSize,
	}, "查询成功", c)
}

// ExportWebsiteReportPDF 导出网站 SEO/GEO 检测 PDF
// @Tags AISite
// @Summary 导出 AI 网站 SEO/GEO 检测报告 PDF
// @Security ApiKeyAuth
// @accept application/json
// @Produce application/json
// @Param data body systemReq.AISiteWebsiteReportPDFExportRequest true "检测记录ID"
// @Success 200 {object} response.Response{data=systemReq.AISiteWebsiteReportPDFExportResponse,msg=string} "导出成功"
// @Router /aiSite/exportWebsiteReportPDF [post]
func (a *AISiteApi) ExportWebsiteReportPDF(c *gin.Context) {
	var req systemReq.AISiteWebsiteReportPDFExportRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		response.FailWithMessage(err.Error(), c)
		return
	}

	result, err := aiSiteService.ExportWebsiteReportPDF(c.Request.Context(), req, utils.GetUserInfo(c))
	if err != nil {
		global.GVA_LOG.Error("导出网站 SEO/GEO 检测 PDF 失败", zap.Error(err))
		response.FailWithMessage("导出网站 SEO/GEO 检测 PDF 失败: "+err.Error(), c)
		return
	}

	response.OkWithDetailed(gin.H{"result": result}, "导出成功", c)
}
