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

type AISiteTemplateApi struct{}

// CreateTemplateWebsiteTask 创建模板建站任务
// @Tags AISiteTemplate
// @Summary 创建模板建站任务
// @Security ApiKeyAuth
// @accept application/json
// @Produce application/json
// @Param data body systemReq.AISiteTemplateWebsiteCreateRequest true "模板建站参数"
// @Success 200 {object} response.Response{data=systemReq.AISiteProjectInfoTaskCreateResponse,msg=string} "创建成功"
// @Router /aiSiteTemplate/createWebsiteTask [post]
func (a *AISiteTemplateApi) CreateTemplateWebsiteTask(c *gin.Context) {
	var req systemReq.AISiteTemplateWebsiteCreateRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		response.FailWithMessage(err.Error(), c)
		return
	}
	if req.TemplateID == 0 {
		response.FailWithMessage("templateId 不能为空", c)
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

	result, err := aiSiteTaskService.CreateTemplateWebsiteTask(req, claims)
	if err != nil {
		global.GVA_LOG.Error("创建模板建站任务失败", zap.Error(err))
		response.FailWithMessage("创建模板建站任务失败: "+err.Error(), c)
		return
	}
	response.OkWithDetailed(gin.H{"result": result}, "任务创建成功", c)
}

// SubmitTemplateWebsiteSupplement 提交模板建站补充信息
// @Tags AISiteTemplate
// @Summary 提交模板建站补充信息
// @Security ApiKeyAuth
// @accept application/json
// @Produce application/json
// @Param data body systemReq.AISiteProjectInfoSupplementRequest true "补充信息"
// @Success 200 {object} response.Response{data=systemReq.AISiteProjectInfoTaskCreateResponse,msg=string} "提交成功"
// @Router /aiSiteTemplate/submitSupplement [post]
func (a *AISiteTemplateApi) SubmitTemplateWebsiteSupplement(c *gin.Context) {
	var req systemReq.AISiteProjectInfoSupplementRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		response.FailWithMessage(err.Error(), c)
		return
	}
	result, err := aiSiteTaskService.SubmitTemplateWebsiteSupplement(req)
	if err != nil {
		global.GVA_LOG.Error("提交模板建站补充信息失败", zap.Error(err))
		response.FailWithMessage("提交模板建站补充信息失败: "+err.Error(), c)
		return
	}
	response.OkWithDetailed(gin.H{"result": result}, "补充信息提交成功", c)
}

// GetTemplateWebsiteTask 查询模板建站任务
// @Tags AISiteTemplate
// @Summary 查询模板建站任务
// @Security ApiKeyAuth
// @Produce application/json
// @Param taskId query string true "任务ID"
// @Success 200 {object} response.Response{data=systemReq.AISiteProjectInfoTaskResponse,msg=string} "查询成功"
// @Router /aiSiteTemplate/getWebsiteTask [get]
func (a *AISiteTemplateApi) GetTemplateWebsiteTask(c *gin.Context) {
	var req systemReq.AISiteTemplateWebsiteTaskQueryRequest
	if err := c.ShouldBindQuery(&req); err != nil {
		response.FailWithMessage(err.Error(), c)
		return
	}
	result, err := aiSiteTaskService.GetTemplateWebsiteTask(req.TaskID)
	if err != nil {
		global.GVA_LOG.Error("查询模板建站任务失败", zap.Error(err))
		response.FailWithMessage("查询模板建站任务失败: "+err.Error(), c)
		return
	}
	response.OkWithDetailed(gin.H{"result": result}, "查询成功", c)
}
