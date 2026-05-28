package system

import "github.com/gin-gonic/gin"

type AISiteRouter struct{}

func (a *AISiteRouter) InitAISiteRouter(Router *gin.RouterGroup) {
	aiSiteRouter := Router.Group("aiSite")
	{
		aiSiteRouter.POST("generateWebsite", aiSiteApi.GenerateWebsite)
		aiSiteRouter.POST("analyzeProjectInfo", aiSiteApi.AnalyzeProjectInfo)
		aiSiteRouter.POST("analyzeWebsiteReport", aiSiteApi.AnalyzeWebsiteReport)
		aiSiteRouter.GET("getWebsiteReportStatus", aiSiteApi.GetWebsiteReportStatus)
		aiSiteRouter.GET("getWebsiteReportDetail", aiSiteApi.GetWebsiteReportDetail)
		aiSiteRouter.POST("getWebsiteReportList", aiSiteApi.GetWebsiteReportList)
		aiSiteRouter.POST("exportWebsiteReportPDF", aiSiteApi.ExportWebsiteReportPDF)
		aiSiteRouter.POST("getHtmlTemplateList", aiSiteApi.GetHTMLTemplateList)
	}
}
