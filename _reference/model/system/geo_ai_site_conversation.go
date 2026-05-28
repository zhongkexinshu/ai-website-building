package system

import (
	"strings"

	"gorm.io/datatypes"
	"gorm.io/gorm"
)

const (
	GeoAISiteConversationTypePRD  = "prd"
	GeoAISiteConversationTypeHTML = "html"

	GeoAISiteConversationStatusRunning   = "running"
	GeoAISiteConversationStatusSucceeded = "succeeded"
	GeoAISiteConversationStatusFailed    = "failed"
	GeoAISiteConversationStatusCanceled  = "canceled"
)

type GeoAISiteConversation struct {
	GEO_MODEL
	ApplicationID         uint           `json:"applicationId" gorm:"index;not null;comment:geo_ai_site_applications表ID"`
	Type                  string         `json:"type" gorm:"size:32;index;not null;comment:类型 prd/html"`
	InputContent          string         `json:"inputContent" gorm:"type:text;not null;default:'';comment:输入内容"`
	InputFiles            datatypes.JSON `json:"inputFiles" gorm:"type:jsonb;not null;default:'[]';comment:输入内容附件，JSON数组"`
	URLs                  datatypes.JSON `json:"urls" gorm:"type:jsonb;not null;default:'[]';comment:用户上传文件或图片URL，JSON数组"`
	OutputContent         string         `json:"outputContent" gorm:"type:text;not null;default:'';comment:输出内容"`
	OutputURL             string         `json:"outputUrl" gorm:"column:output_url;size:1024;not null;default:'';comment:输出结果JSON文件URL"`
	InputSummary          string         `json:"inputSummary" gorm:"type:text;not null;default:'';comment:输入内容概括"`
	Status                string         `json:"status" gorm:"size:32;index;not null;default:running;comment:状态 running/succeeded/failed"`
	Message               string         `json:"message" gorm:"type:text;not null;default:'';comment:状态消息"`
	LLMResponseID         string         `json:"llmResponseId" gorm:"column:llm_response_id;size:255;index;not null;default:'';comment:豆包LLM响应ID"`
	LLMPreviousResponseID string         `json:"llmPreviousResponseId" gorm:"column:llm_previous_response_id;size:255;index;not null;default:'';comment:本轮传给豆包的上一轮响应ID"`
	LLMModel              string         `json:"llmModel" gorm:"column:llm_model;size:255;not null;default:'';comment:本轮调用模型"`
}

func (GeoAISiteConversation) TableName() string {
	return "geo_ai_site_conversations"
}

func (g *GeoAISiteConversation) BeforeCreate(_ *gorm.DB) error {
	g.Type = strings.TrimSpace(g.Type)
	if g.Type == "" {
		g.Type = GeoAISiteConversationTypePRD
	}
	if len(g.InputFiles) == 0 || strings.TrimSpace(string(g.InputFiles)) == "null" {
		g.InputFiles = datatypes.JSON([]byte("[]"))
	}
	if len(g.URLs) == 0 || strings.TrimSpace(string(g.URLs)) == "null" {
		g.URLs = datatypes.JSON([]byte("[]"))
	}
	if strings.TrimSpace(g.Status) == "" {
		g.Status = GeoAISiteConversationStatusRunning
	}
	return nil
}
