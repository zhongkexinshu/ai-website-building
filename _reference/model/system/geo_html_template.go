package system

const (
	HTMLTemplateStatusEnabled  = "可用"
	HTMLTemplateStatusDisabled = "不可用"
)

type GeoHTMLTemplate struct {
	GEO_MODEL
	Name       string `json:"name" gorm:"size:255;not null;default:'';index;comment:模板名称"`
	HTMLURL    string `json:"htmlUrl" gorm:"column:html_url;size:1024;not null;default:'';comment:HTML地址"`
	JSONURL    string `json:"jsonUrl" gorm:"column:json_url;size:1024;not null;default:'';comment:JSON地址"`
	PreviewURL string `json:"previewUrl" gorm:"column:preview_url;size:1024;not null;default:'';comment:预览地址"`
	Status     string `json:"status" gorm:"size:16;index;not null;default:可用;comment:状态 可用/不可用"`
}

func (GeoHTMLTemplate) TableName() string {
	return "geo_html_templates"
}
