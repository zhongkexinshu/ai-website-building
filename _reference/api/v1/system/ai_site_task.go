package system

import (
	"strings"

	"github.com/flipped-aurora/gin-vue-admin/server/global"
	commonReq "github.com/flipped-aurora/gin-vue-admin/server/model/common/request"
	"github.com/flipped-aurora/gin-vue-admin/server/model/common/response"
	systemReq "github.com/flipped-aurora/gin-vue-admin/server/model/system/request"
	"github.com/flipped-aurora/gin-vue-admin/server/utils"
	"github.com/gin-gonic/gin"
	"go.uber.org/zap"
)

type AISiteTaskApi struct{}

// GetAISiteApplicationList 分页查询 AI 建站应用记录
// @Tags AISiteTask
// @Summary 分页查询 AI 建站应用记录
// @Security ApiKeyAuth
// @accept application/json
// @Produce application/json
// @Param page query int false "页码"
// @Param pageSize query int false "每页大小"
// @Param id query int false "主键ID"
// @Param templateId query int false "HTML模板ID"
// @Param keyword query string false "关键字"
// @Param createdAtRange[] query []string false "创建时间范围"
// @Success 200 {object} response.Response{data=response.PageResult,msg=string} "查询成功"
// @Router /aiSiteTask/getApplicationList [get]
func (a *AISiteTaskApi) GetAISiteApplicationList(c *gin.Context) {
	var req systemReq.AISiteApplicationListRequest
	if err := c.ShouldBindQuery(&req); err != nil {
		response.FailWithMessage(err.Error(), c)
		return
	}

	list, total, err := aiSiteTaskService.GetAISiteApplicationList(req, utils.GetUserInfo(c))
	if err != nil {
		global.GVA_LOG.Error("查询 AI 建站应用记录列表失败", zap.Error(err))
		response.FailWithMessage("查询应用记录列表失败: "+err.Error(), c)
		return
	}

	response.OkWithDetailed(response.PageResult{
		List:     list,
		Total:    total,
		Page:     req.Page,
		PageSize: req.PageSize,
	}, "查询成功", c)
}

// GetAISiteApplicationDetail 查询 AI 建站应用记录详情
// @Tags AISiteTask
// @Summary 查询 AI 建站应用记录详情
// @Security ApiKeyAuth
// @accept application/json
// @Produce application/json
// @Param id query int true "主键ID"
// @Success 200 {object} response.Response{data=map[string]interface{},msg=string} "查询成功"
// @Router /aiSiteTask/getApplicationDetail [get]
func (a *AISiteTaskApi) GetAISiteApplicationDetail(c *gin.Context) {
	var req commonReq.GetById
	if err := c.ShouldBindQuery(&req); err != nil {
		response.FailWithMessage(err.Error(), c)
		return
	}
	if req.ID <= 0 {
		response.FailWithMessage("id 不能为空", c)
		return
	}

	result, err := aiSiteTaskService.GetAISiteApplicationDetail(req.Uint(), utils.GetUserInfo(c))
	if err != nil {
		global.GVA_LOG.Error("查询 AI 建站应用记录详情失败", zap.Error(err))
		response.FailWithMessage("查询应用记录详情失败: "+err.Error(), c)
		return
	}

	response.OkWithDetailed(gin.H{"result": result}, "查询成功", c)
}

// CreateAnalyzeProjectInfoTask 创建项目分析异步任务
// @Tags AISiteTask
// @Summary 创建项目分析异步任务
// @Security ApiKeyAuth
// @accept application/json
// @Produce application/json
// @Param data body systemReq.AISiteProjectInfoRequest true "项目描述"
// @Success 200 {object} response.Response{data=systemReq.AISiteProjectInfoTaskCreateResponse,msg=string} "创建成功"
// @Router /aiSiteTask/createAnalyzeProjectInfoTask [post]
func (a *AISiteTaskApi) CreateAnalyzeProjectInfoTask(c *gin.Context) {
	var req systemReq.AISiteProjectInfoRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		response.FailWithMessage(err.Error(), c)
		return
	}
	if strings.TrimSpace(req.Content) == "" && len(compactAISiteRequestStrings(req.Urls)) == 0 {
		response.FailWithMessage("content 和 urls 至少填写一项", c)
		return
	}

	claims := utils.GetUserInfo(c)
	if claims == nil {
		response.NoAuth("未登录或非法访问，请登录", c)
		return
	}

	result, err := aiSiteTaskService.CreateAnalyzeProjectInfoTask(req, claims)
	if err != nil {
		global.GVA_LOG.Error("创建 AI 建站项目分析任务失败", zap.Error(err))
		response.FailWithMessage("创建任务失败: "+err.Error(), c)
		return
	}
	response.OkWithDetailed(gin.H{"result": result}, "任务创建成功", c)
}

func compactAISiteRequestStrings(items []string) []string {
	result := make([]string, 0, len(items))
	for _, item := range items {
		item = strings.TrimSpace(item)
		if item != "" {
			result = append(result, item)
		}
	}
	return result
}

// SubmitAnalyzeProjectInfoSupplement 提交项目分析补充信息
// @Tags AISiteTask
// @Summary 提交项目分析补充信息
// @Security ApiKeyAuth
// @accept application/json
// @Produce application/json
// @Param data body systemReq.AISiteProjectInfoSupplementRequest true "补充信息"
// @Success 200 {object} response.Response{data=systemReq.AISiteProjectInfoTaskCreateResponse,msg=string} "提交成功"
// @Router /aiSiteTask/submitAnalyzeProjectInfoSupplement [post]
func (a *AISiteTaskApi) SubmitAnalyzeProjectInfoSupplement(c *gin.Context) {
	var req systemReq.AISiteProjectInfoSupplementRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		response.FailWithMessage(err.Error(), c)
		return
	}

	result, err := aiSiteTaskService.SubmitAnalyzeProjectInfoSupplement(req)
	if err != nil {
		global.GVA_LOG.Error("提交 AI 建站项目补充信息失败", zap.Error(err))
		response.FailWithMessage("提交补充信息失败: "+err.Error(), c)
		return
	}

	response.OkWithDetailed(gin.H{"result": result}, "补充信息提交成功", c)
}

// ModifyAISiteConversation 创建 AI 对话修改 PRD 或 HTML 任务
// @Tags AISiteTask
// @Summary 创建 AI 对话修改 PRD 或 HTML 任务
// @Security ApiKeyAuth
// @accept application/json
// @Produce application/json
// @Param data body systemReq.AISiteConversationModifyRequest true "修改请求"
// @Success 200 {object} response.Response{data=systemReq.AISiteConversationModifyResponse,msg=string} "创建成功"
// @Router /aiSiteTask/modifyConversation [post]
func (a *AISiteTaskApi) ModifyAISiteConversation(c *gin.Context) {
	var req systemReq.AISiteConversationModifyRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		response.FailWithMessage(err.Error(), c)
		return
	}

	result, err := aiSiteTaskService.ModifyAISiteConversation(c.Request.Context(), req)
	if err != nil {
		global.GVA_LOG.Error("创建 AI 建站对话修改任务失败", zap.Error(err))
		response.FailWithMessage("创建 AI 修改任务失败: "+err.Error(), c)
		return
	}

	response.OkWithDetailed(gin.H{"result": result}, "任务创建成功", c)
}

// GetModifyConversationResult 查询 AI 对话修改结果
// @Tags AISiteTask
// @Summary 查询 AI 对话修改结果
// @Security ApiKeyAuth
// @accept application/json
// @Produce application/json
// @Param id query int true "对话记录ID"
// @Success 200 {object} response.Response{data=systemReq.AISiteConversationModifyResponse,msg=string} "查询成功"
// @Router /aiSiteTask/getModifyConversationResult [get]
func (a *AISiteTaskApi) GetModifyConversationResult(c *gin.Context) {
	var req systemReq.AISiteConversationQueryRequest
	if err := c.ShouldBindQuery(&req); err != nil {
		response.FailWithMessage(err.Error(), c)
		return
	}

	result, err := aiSiteTaskService.GetModifyConversationResult(req)
	if err != nil {
		global.GVA_LOG.Error("查询 AI 建站对话修改结果失败", zap.Error(err))
		response.FailWithMessage("查询 AI 修改结果失败: "+err.Error(), c)
		return
	}

	response.OkWithDetailed(gin.H{"result": result}, "查询成功", c)
}

// CancelModifyConversation 停止 AI 对话修改任务
// @Tags AISiteTask
// @Summary 停止 AI 对话修改任务
// @Security ApiKeyAuth
// @accept application/json
// @Produce application/json
// @Param data body systemReq.AISiteConversationQueryRequest true "对话记录ID"
// @Success 200 {object} response.Response{data=systemReq.AISiteConversationModifyResponse,msg=string} "取消成功"
// @Router /aiSiteTask/cancelModifyConversation [post]
func (a *AISiteTaskApi) CancelModifyConversation(c *gin.Context) {
	var req systemReq.AISiteConversationQueryRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		response.FailWithMessage(err.Error(), c)
		return
	}

	result, err := aiSiteTaskService.CancelModifyConversation(req)
	if err != nil {
		global.GVA_LOG.Error("停止 AI 建站对话修改任务失败", zap.Error(err))
		response.FailWithMessage("停止 AI 修改任务失败: "+err.Error(), c)
		return
	}

	response.OkWithDetailed(gin.H{"result": result}, "停止成功", c)
}

// GetConversationList 查询 AI 对话记录列表
// @Tags AISiteTask
// @Summary 查询 AI 对话记录列表
// @Security ApiKeyAuth
// @accept application/json
// @Produce application/json
// @Param applicationId query int true "应用记录ID"
// @Success 200 {object} response.Response{data=[]systemReq.AISiteConversationListItem,msg=string} "查询成功"
// @Router /aiSiteTask/getConversationList [get]
func (a *AISiteTaskApi) GetConversationList(c *gin.Context) {
	var req systemReq.AISiteConversationListRequest
	if err := c.ShouldBindQuery(&req); err != nil {
		response.FailWithMessage(err.Error(), c)
		return
	}

	list, err := aiSiteTaskService.GetConversationList(req)
	if err != nil {
		global.GVA_LOG.Error("查询 AI 建站对话记录失败", zap.Error(err))
		response.FailWithMessage("查询 AI 对话记录失败: "+err.Error(), c)
		return
	}

	response.OkWithDetailed(gin.H{"list": list}, "查询成功", c)
}

// GetModifyConversationOutput 查询 AI 对话修改输出 JSON
// @Tags AISiteTask
// @Summary 查询 AI 对话修改输出 JSON
// @Security ApiKeyAuth
// @accept application/json
// @Produce application/json
// @Param id query int true "对话记录ID"
// @Success 200 {object} response.Response{data=object,msg=string} "查询成功"
// @Router /aiSiteTask/getModifyConversationOutput [get]
func (a *AISiteTaskApi) GetModifyConversationOutput(c *gin.Context) {
	var req systemReq.AISiteConversationQueryRequest
	if err := c.ShouldBindQuery(&req); err != nil {
		response.FailWithMessage(err.Error(), c)
		return
	}

	result, err := aiSiteTaskService.GetModifyConversationOutput(req)
	if err != nil {
		global.GVA_LOG.Error("查询 AI 建站对话修改输出失败", zap.Error(err))
		response.FailWithMessage("查询 AI 修改输出失败: "+err.Error(), c)
		return
	}

	response.OkWithDetailed(gin.H{"result": result}, "查询成功", c)
}

// GetAnalyzeProjectInfoPRDStream 查询 PRD 流式累计结果
// @Tags AISiteTask
// @Summary 查询 PRD 流式累计结果
// @Security ApiKeyAuth
// @accept application/json
// @Produce application/json
// @Param taskId query string true "任务ID"
// @Success 200 {object} response.Response{data=systemReq.AISitePRDStreamTaskResponse,msg=string} "查询成功"
// @Router /aiSiteTask/getAnalyzeProjectInfoPRDStream [get]
func (a *AISiteTaskApi) GetAnalyzeProjectInfoPRDStream(c *gin.Context) {
	var req systemReq.AISiteProjectInfoTaskQueryRequest
	if err := c.ShouldBindQuery(&req); err != nil {
		response.FailWithMessage(err.Error(), c)
		return
	}

	result, err := aiSiteTaskService.GetAnalyzeProjectInfoPRDStream(req.TaskID)
	if err != nil {
		global.GVA_LOG.Error("查询 AI 建站 PRD 流式结果失败", zap.Error(err))
		response.FailWithMessage("查询 PRD 流式结果失败: "+err.Error(), c)
		return
	}

	response.OkWithDetailed(gin.H{"result": result}, "查询成功", c)
}

// SaveAnalyzeProjectInfoPRD 保存前端编辑后的 PRD 文档
// @Tags AISiteTask
// @Summary 保存前端编辑后的 PRD 文档
// @Security ApiKeyAuth
// @accept application/json
// @Produce application/json
// @Param data body systemReq.AISiteSavePRDRequest true "PRD内容"
// @Success 200 {object} response.Response{data=systemReq.AISitePRDStreamTaskResponse,msg=string} "保存成功"
// @Router /aiSiteTask/saveAnalyzeProjectInfoPRD [post]
func (a *AISiteTaskApi) SaveAnalyzeProjectInfoPRD(c *gin.Context) {
	var req systemReq.AISiteSavePRDRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		response.FailWithMessage(err.Error(), c)
		return
	}

	result, err := aiSiteTaskService.SaveAnalyzeProjectInfoPRD(req)
	if err != nil {
		global.GVA_LOG.Error("保存 AI 建站 PRD 文档失败", zap.Error(err))
		response.FailWithMessage("保存 PRD 文档失败: "+err.Error(), c)
		return
	}

	response.OkWithDetailed(gin.H{"result": result}, "保存成功", c)
}

// GetAnalyzeProjectInfoTask 查询项目分析异步任务
// @Tags AISiteTask
// @Summary 查询项目分析异步任务
// @Security ApiKeyAuth
// @accept application/json
// @Produce application/json
// @Param taskId query string true "任务ID"
// @Success 200 {object} response.Response{data=systemReq.AISiteProjectInfoTaskResponse,msg=string} "查询成功"
// @Router /aiSiteTask/getAnalyzeProjectInfoTask [get]
func (a *AISiteTaskApi) GetAnalyzeProjectInfoTask(c *gin.Context) {
	var req systemReq.AISiteProjectInfoTaskQueryRequest
	if err := c.ShouldBindQuery(&req); err != nil {
		response.FailWithMessage(err.Error(), c)
		return
	}

	result, err := aiSiteTaskService.GetAnalyzeProjectInfoTask(req.TaskID)
	if err != nil {
		global.GVA_LOG.Error("查询 AI 建站项目分析任务失败", zap.Error(err))
		response.FailWithMessage("查询任务失败: "+err.Error(), c)
		return
	}

	response.OkWithDetailed(gin.H{"result": result}, "查询成功", c)
}

// CreateGenerateWebsiteFromPRDTask 基于已生成 PRD 创建官网生成任务
// @Tags AISiteTask
// @Summary 基于已生成 PRD 创建官网生成任务
// @Security ApiKeyAuth
// @accept application/json
// @Produce application/json
// @Param data body systemReq.AISiteGenerateFromPRDRequest true "官网生成参数"
// @Success 200 {object} response.Response{data=systemReq.AISiteProjectInfoTaskCreateResponse,msg=string} "创建成功"
// @Router /aiSiteTask/createGenerateWebsiteFromPRDTask [post]
func (a *AISiteTaskApi) CreateGenerateWebsiteFromPRDTask(c *gin.Context) {
	var req systemReq.AISiteGenerateFromPRDRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		response.FailWithMessage(err.Error(), c)
		return
	}

	result, err := aiSiteTaskService.CreateGenerateWebsiteFromPRDTask(req)
	if err != nil {
		global.GVA_LOG.Error("创建 AI 建站官网生成任务失败", zap.Error(err))
		response.FailWithMessage("创建官网生成任务失败: "+err.Error(), c)
		return
	}

	response.OkWithDetailed(gin.H{"result": result}, "官网生成任务创建成功", c)
}

// GetGenerateWebsiteStream 查询官网生成流式累计结果
// @Tags AISiteTask
// @Summary 查询官网生成流式累计结果
// @Security ApiKeyAuth
// @accept application/json
// @Produce application/json
// @Param taskId query string true "任务ID"
// @Success 200 {object} response.Response{data=systemReq.AISiteWebsiteStreamTaskResponse,msg=string} "查询成功"
// @Router /aiSiteTask/getGenerateWebsiteStream [get]
func (a *AISiteTaskApi) GetGenerateWebsiteStream(c *gin.Context) {
	var req systemReq.AISiteProjectInfoTaskQueryRequest
	if err := c.ShouldBindQuery(&req); err != nil {
		response.FailWithMessage(err.Error(), c)
		return
	}

	result, err := aiSiteTaskService.GetGenerateWebsiteStream(req.TaskID)
	if err != nil {
		global.GVA_LOG.Error("查询 AI 建站官网流式结果失败", zap.Error(err))
		response.FailWithMessage("查询官网流式结果失败: "+err.Error(), c)
		return
	}

	response.OkWithDetailed(gin.H{"result": result}, "查询成功", c)
}
