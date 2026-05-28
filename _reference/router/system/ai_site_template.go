package system

import "github.com/gin-gonic/gin"

type AISiteTemplateRouter struct{}

func (a *AISiteTemplateRouter) InitAISiteTemplateRouter(Router *gin.RouterGroup) {
	aiSiteTemplateRouter := Router.Group("aiSiteTemplate")
	{
		aiSiteTemplateRouter.POST("createWebsiteTask", aiSiteTemplateApi.CreateTemplateWebsiteTask)
		aiSiteTemplateRouter.POST("submitSupplement", aiSiteTemplateApi.SubmitTemplateWebsiteSupplement)
		aiSiteTemplateRouter.GET("getWebsiteTask", aiSiteTemplateApi.GetTemplateWebsiteTask)
	}
}
