package system

import (
	"strings"

	"gorm.io/datatypes"
	"gorm.io/gorm"
)

const (
	AISiteApplicationStatusPendingSupplement = "PENDING_SUPPLEMENT"
	AISiteApplicationStatusPRDRunning        = "PRD_RUNNING"
	AISiteApplicationStatusWebsiteGenerating = "WEBSITE_GENERATING"
	AISiteApplicationStatusSucceeded         = "SUCCEEDED"
	AISiteApplicationStatusFailed            = "FAILED"
)

type GeoAISiteApplication struct {
	GEO_MODEL
	BrandID    uint           `json:"brandId" gorm:"index;comment:品牌商ID"`
	AgencyID   uint           `json:"agencyId" gorm:"index;comment:代理商ID"`
	OperatorID uint           `json:"operatorId" gorm:"index;comment:运营商ID"`
	UserID     uint           `json:"userId" gorm:"index;comment:创建用户ID"`
	TemplateID uint           `json:"templateId" gorm:"column:template_id;index;not null;default:0;comment:HTML模板ID，0表示非模板建站模式"`
	Status     string         `json:"status" gorm:"size:32;index;not null;default:PENDING_SUPPLEMENT;comment:状态 待补充 PRD进行中 网站生成中 生成成功 生成失败"`
	UserInput  string         `json:"userInput" gorm:"type:text;not null;default:'';comment:用户输入"`
	FileList   datatypes.JSON `json:"fileList" gorm:"type:jsonb;not null;default:'[]';comment:文件列表"`
	HtmlURL    string         `json:"htmlUrl" gorm:"size:1024;not null;default:'';comment:HTML地址"`
	ResultURL  string         `json:"resultUrl" gorm:"size:1024;not null;default:'';comment:结果地址"`
	SchemaURL  string         `json:"schemaUrl" gorm:"size:1024;not null;default:'';comment:Schema地址"`
	PRDURL     string         `json:"prdUrl" gorm:"size:1024;not null;default:'';comment:PRD地址"`
}

func (GeoAISiteApplication) TableName() string {
	return "geo_ai_site_applications"
}

func (g *GeoAISiteApplication) BeforeCreate(_ *gorm.DB) error {
	if len(g.FileList) == 0 || strings.TrimSpace(string(g.FileList)) == "null" {
		g.FileList = datatypes.JSON([]byte("[]"))
	}
	if strings.TrimSpace(g.Status) == "" {
		g.Status = AISiteApplicationStatusPendingSupplement
	}
	return nil
}
