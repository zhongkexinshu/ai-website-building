package system

const (
	AISiteDetectionStatusRunning   = "进行中"
	AISiteDetectionStatusSucceeded = "成功"
	AISiteDetectionStatusFailed    = "失败"
)

type GeoAISiteDetection struct {
	GEO_MODEL
	BrandID              uint   `json:"brandId" gorm:"index;comment:品牌商ID"`
	ServiceProviderID    uint   `json:"serviceProviderId" gorm:"index;comment:服务商ID"`
	OperatorID           uint   `json:"operatorId" gorm:"index;comment:运营商ID"`
	Status               string `json:"status" gorm:"size:32;index;not null;default:进行中;comment:状态 进行中/成功/失败"`
	InputURL             string `json:"inputUrl" gorm:"size:1024;not null;default:'';comment:输入网址"`
	MarkdownURL          string `json:"markdownUrl" gorm:"size:1024;not null;default:'';comment:Markdown报告地址"`
	JSONURL              string `json:"jsonUrl" gorm:"size:1024;not null;default:'';comment:JSON结果地址"`
	PDFURL               string `json:"pdfUrl" gorm:"size:1024;not null;default:'';comment:PDF报告地址"`
	Score                int    `json:"score" gorm:"default:0;comment:评分"`
	GEOScore             int    `json:"geoScore" gorm:"column:geo_score;default:0;comment:GEO评分"`
	SEOScore             int    `json:"seoScore" gorm:"column:seo_score;default:0;comment:SEO评分"`
	ArchitectureScore    int    `json:"architectureScore" gorm:"default:0;comment:网站架构评分"`
	ContentAnalysisScore int    `json:"contentAnalysisScore" gorm:"default:0;comment:内容分析评分"`
}

func (GeoAISiteDetection) TableName() string {
	return "geo_ai_site_detections"
}
