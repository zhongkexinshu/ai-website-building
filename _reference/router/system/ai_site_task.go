package system

import "github.com/gin-gonic/gin"

type AISiteTaskRouter struct{}

func (a *AISiteTaskRouter) InitAISiteTaskRouter(Router *gin.RouterGroup) {
	aiSiteTaskRouter := Router.Group("aiSiteTask")
	{
		aiSiteTaskRouter.GET("getApplicationList", aiSiteTaskApi.GetAISiteApplicationList)
		aiSiteTaskRouter.GET("getApplicationDetail", aiSiteTaskApi.GetAISiteApplicationDetail)
		aiSiteTaskRouter.POST("createAnalyzeProjectInfoTask", aiSiteTaskApi.CreateAnalyzeProjectInfoTask)
		aiSiteTaskRouter.POST("submitAnalyzeProjectInfoSupplement", aiSiteTaskApi.SubmitAnalyzeProjectInfoSupplement)
		aiSiteTaskRouter.POST("modifyConversation", aiSiteTaskApi.ModifyAISiteConversation)
		aiSiteTaskRouter.GET("getModifyConversationResult", aiSiteTaskApi.GetModifyConversationResult)
		aiSiteTaskRouter.POST("cancelModifyConversation", aiSiteTaskApi.CancelModifyConversation)
		aiSiteTaskRouter.GET("getConversationList", aiSiteTaskApi.GetConversationList)
		aiSiteTaskRouter.GET("getModifyConversationOutput", aiSiteTaskApi.GetModifyConversationOutput)
		aiSiteTaskRouter.POST("saveAnalyzeProjectInfoPRD", aiSiteTaskApi.SaveAnalyzeProjectInfoPRD)
		aiSiteTaskRouter.POST("createGenerateWebsiteFromPRDTask", aiSiteTaskApi.CreateGenerateWebsiteFromPRDTask)
		aiSiteTaskRouter.GET("getAnalyzeProjectInfoPRDStream", aiSiteTaskApi.GetAnalyzeProjectInfoPRDStream)
		aiSiteTaskRouter.GET("getGenerateWebsiteStream", aiSiteTaskApi.GetGenerateWebsiteStream)
		aiSiteTaskRouter.GET("getAnalyzeProjectInfoTask", aiSiteTaskApi.GetAnalyzeProjectInfoTask)
	}
}
