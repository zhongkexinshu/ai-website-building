package request

import (
	"time"

	commonReq "github.com/flipped-aurora/gin-vue-admin/server/model/common/request"

	"gorm.io/datatypes"
)

type AISiteGenerateRequest struct {
	Prompt            string   `json:"prompt" binding:"required"`
	SystemPrompt      string   `json:"systemPrompt"`
	BusinessType      string   `json:"businessType"`
	TargetUsers       string   `json:"targetUsers"`
	PageRequirements  []string `json:"pageRequirements"`
	StyleRequirements []string `json:"styleRequirements"`
	ExtraRequirements string   `json:"extraRequirements"`
	Model             string   `json:"model"`
	MaxOutputTokens   int64    `json:"maxOutputTokens"`
	Temperature       float64  `json:"temperature"`
}

type AISiteGenerateResponse struct {
	Model       string                         `json:"model"`
	RequestID   string                         `json:"requestId"`
	ResponseID  string                         `json:"responseId"`
	OutputDir   string                         `json:"outputDir"`
	Content     string                         `json:"content"`
	IndexHTML   string                         `json:"indexHtml"`
	Schema      map[string]any                 `json:"schema"`
	SchemaText  string                         `json:"schemaText"`
	RawResponse any                            `json:"rawResponse"`
	ModuleQueue []AISiteWebsiteModuleQueueItem `json:"moduleQueue,omitempty"`
}

type AISiteProjectInfoRequest struct {
	Content string   `json:"content"`
	Urls    []string `json:"urls"`
	Model   string   `json:"model"`
}

type AISiteTemplateWebsiteCreateRequest struct {
	TemplateID uint     `json:"templateId" binding:"required"`
	Content    string   `json:"content"`
	Urls       []string `json:"urls"`
	Model      string   `json:"model"`
}

type AISiteTemplateWebsiteTaskQueryRequest struct {
	TaskID string `json:"taskId" form:"taskId" binding:"required"`
}

type AISiteWebsiteReportRequest struct {
	URL               string `json:"url" binding:"required"`
	Model             string `json:"model"`
	BrandID           uint   `json:"brandId"`
	ServiceProviderID uint   `json:"serviceProviderId"`
	OperatorID        uint   `json:"operatorId"`
}

type AISiteWebsiteReportIssue struct {
	Type       string `json:"type"`
	Level      string `json:"level"`
	Title      string `json:"title"`
	Evidence   string `json:"evidence"`
	Suggestion string `json:"suggestion"`
}

type AISiteWebsiteReportDimension struct {
	Key         string   `json:"key"`
	Name        string   `json:"name"`
	Score       int      `json:"score"`
	Summary     string   `json:"summary"`
	Advantages  []string `json:"advantages"`
	Weaknesses  []string `json:"weaknesses"`
	Suggestions []string `json:"suggestions"`
}

type AISiteWebsiteReportDimensions struct {
	GEO          AISiteWebsiteReportDimension `json:"geo"`
	SEO          AISiteWebsiteReportDimension `json:"seo"`
	Architecture AISiteWebsiteReportDimension `json:"architecture"`
	Content      AISiteWebsiteReportDimension `json:"content"`
}

type AISiteWebsiteReportEvidence struct {
	FinalURL        string   `json:"finalUrl"`
	StatusCode      int      `json:"statusCode"`
	Title           string   `json:"title"`
	Description     string   `json:"description"`
	Keywords        string   `json:"keywords"`
	Canonical       string   `json:"canonical"`
	H1              []string `json:"h1"`
	H2              []string `json:"h2"`
	H3              []string `json:"h3"`
	Images          int      `json:"images"`
	ImagesWithAlt   int      `json:"imagesWithAlt"`
	InternalLinks   int      `json:"internalLinks"`
	ExternalLinks   int      `json:"externalLinks"`
	SchemaTypes     []string `json:"schemaTypes"`
	OpenGraph       bool     `json:"openGraph"`
	TwitterCard     bool     `json:"twitterCard"`
	RobotsTxt       bool     `json:"robotsTxt"`
	SitemapXML      bool     `json:"sitemapXml"`
	WordCount       int      `json:"wordCount"`
	TextPreview     string   `json:"textPreview"`
	FetchDurationMS int64    `json:"fetchDurationMs"`
}

type AISiteWebsiteReportChecklist struct {
	Title          bool `json:"title"`
	MetaDesc       bool `json:"metaDescription"`
	H1             bool `json:"h1"`
	Canonical      bool `json:"canonical"`
	RobotsTxt      bool `json:"robotsTxt"`
	SitemapXML     bool `json:"sitemap"`
	SchemaOrg      bool `json:"schemaOrg"`
	ImageAlt       bool `json:"imageAlt"`
	ContentDepth   bool `json:"contentDepth"`
	AnswerFriendly bool `json:"answerFriendly"`
	EntityClarity  bool `json:"entityClarity"`
}

type AISiteWebsiteReportResponse struct {
	DetectionID       uint                          `json:"detectionId"`
	Status            string                        `json:"status"`
	MarkdownURL       string                        `json:"markdownUrl"`
	JSONURL           string                        `json:"jsonUrl"`
	URL               string                        `json:"url"`
	FinalURL          string                        `json:"finalUrl"`
	Model             string                        `json:"model"`
	Score             int                           `json:"score"`
	SEOScore          int                           `json:"seoScore"`
	GEOScore          int                           `json:"geoScore"`
	ArchitectureScore int                           `json:"architectureScore"`
	ContentScore      int                           `json:"contentScore"`
	Summary           string                        `json:"summary"`
	Dimensions        AISiteWebsiteReportDimensions `json:"dimensions"`
	Checklist         AISiteWebsiteReportChecklist  `json:"checklist"`
	Issues            []AISiteWebsiteReportIssue    `json:"issues"`
	Suggestions       []string                      `json:"suggestions"`
	RawEvidence       AISiteWebsiteReportEvidence   `json:"rawEvidence"`
	RawResponse       any                           `json:"rawResponse,omitempty"`
}

type AISiteWebsiteReportStatusRequest struct {
	DetectionID uint `json:"detectionId" form:"detectionId" binding:"required"`
}

type AISiteWebsiteReportDetailRequest struct {
	ID uint `json:"id" form:"id" binding:"required"`
}

type AISiteWebsiteReportListRequest struct {
	commonReq.PageInfo
	ID                   uint     `json:"id" form:"id"`
	BrandID              uint     `json:"brandId" form:"brandId"`
	ServiceProviderID    uint     `json:"serviceProviderId" form:"serviceProviderId"`
	OperatorID           uint     `json:"operatorId" form:"operatorId"`
	Status               string   `json:"status" form:"status"`
	InputURL             string   `json:"inputUrl" form:"inputUrl"`
	CreatedAtRange       []string `json:"createdAtRange" form:"createdAtRange[]"`
	MinScore             int      `json:"minScore" form:"minScore"`
	MaxScore             int      `json:"maxScore" form:"maxScore"`
	MinGEOScore          int      `json:"minGeoScore" form:"minGeoScore"`
	MaxGEOScore          int      `json:"maxGeoScore" form:"maxGeoScore"`
	MinSEOScore          int      `json:"minSeoScore" form:"minSeoScore"`
	MaxSEOScore          int      `json:"maxSeoScore" form:"maxSeoScore"`
	MinArchitectureScore int      `json:"minArchitectureScore" form:"minArchitectureScore"`
	MaxArchitectureScore int      `json:"maxArchitectureScore" form:"maxArchitectureScore"`
	MinContentScore      int      `json:"minContentScore" form:"minContentScore"`
	MaxContentScore      int      `json:"maxContentScore" form:"maxContentScore"`
}

type AISiteHTMLTemplateListRequest struct {
	commonReq.PageInfo
	ID     uint   `json:"id" form:"id"`
	Name   string `json:"name" form:"name"`
	Status string `json:"status" form:"status"`
}

type AISiteHTMLTemplateListItem struct {
	ID         uint      `json:"id"`
	Name       string    `json:"name"`
	HTMLURL    string    `json:"htmlUrl"`
	JSONURL    string    `json:"jsonUrl"`
	PreviewURL string    `json:"previewUrl"`
	Status     string    `json:"status"`
	CreatedAt  time.Time `json:"createdAt"`
	UpdatedAt  time.Time `json:"updatedAt"`
}

type AISiteWebsiteReportPDFExportRequest struct {
	ID uint `json:"id" form:"id" binding:"required"`
}

type AISiteWebsiteReportStatusResponse struct {
	DetectionID          uint                                  `json:"detectionId"`
	Status               string                                `json:"status"`
	InputURL             string                                `json:"inputUrl"`
	MarkdownURL          string                                `json:"markdownUrl"`
	JSONURL              string                                `json:"jsonUrl"`
	PDFURL               string                                `json:"pdfUrl"`
	MarkdownContent      AISiteWebsiteReportStructuredMarkdown `json:"markdownContent"`
	Score                int                                   `json:"score"`
	GEOScore             int                                   `json:"geoScore"`
	SEOScore             int                                   `json:"seoScore"`
	ArchitectureScore    int                                   `json:"architectureScore"`
	ContentAnalysisScore int                                   `json:"contentAnalysisScore"`
}

type AISiteWebsiteReportDetailResponse struct {
	ID                   uint                                  `json:"id"`
	CreatedAt            time.Time                             `json:"createdAt"`
	UpdatedAt            time.Time                             `json:"updatedAt"`
	BrandID              uint                                  `json:"brandId"`
	ServiceProviderID    uint                                  `json:"serviceProviderId"`
	OperatorID           uint                                  `json:"operatorId"`
	Status               string                                `json:"status"`
	InputURL             string                                `json:"inputUrl"`
	MarkdownURL          string                                `json:"markdownUrl"`
	JSONURL              string                                `json:"jsonUrl"`
	PDFURL               string                                `json:"pdfUrl"`
	MarkdownContent      AISiteWebsiteReportStructuredMarkdown `json:"markdownContent"`
	Score                int                                   `json:"score"`
	GEOScore             int                                   `json:"geoScore"`
	SEOScore             int                                   `json:"seoScore"`
	ArchitectureScore    int                                   `json:"architectureScore"`
	ContentAnalysisScore int                                   `json:"contentAnalysisScore"`
}

type AISiteWebsiteReportListItem struct {
	ID                   uint      `json:"id"`
	CreatedAt            time.Time `json:"createdAt"`
	UpdatedAt            time.Time `json:"updatedAt"`
	BrandID              uint      `json:"brandId"`
	ServiceProviderID    uint      `json:"serviceProviderId"`
	OperatorID           uint      `json:"operatorId"`
	Status               string    `json:"status"`
	InputURL             string    `json:"inputUrl"`
	MarkdownURL          string    `json:"markdownUrl"`
	JSONURL              string    `json:"jsonUrl"`
	PDFURL               string    `json:"pdfUrl"`
	Score                int       `json:"score"`
	GEOScore             int       `json:"geoScore"`
	SEOScore             int       `json:"seoScore"`
	ArchitectureScore    int       `json:"architectureScore"`
	ContentAnalysisScore int       `json:"contentAnalysisScore"`
}

type AISiteWebsiteReportPDFExportResponse struct {
	ID     uint   `json:"id"`
	PDFURL string `json:"pdfUrl"`
}

type AISiteWebsiteReportStructuredMarkdown struct {
	Title       string                        `json:"title"`
	DetectionID uint                          `json:"detectionId"`
	InputURL    string                        `json:"inputUrl"`
	FinalURL    string                        `json:"finalUrl"`
	Status      string                        `json:"status"`
	Issues      []AISiteWebsiteReportIssue    `json:"issues"`
	Scores      AISiteWebsiteReportScoreBlock `json:"scores"`
	Summary     string                        `json:"summary"`
	Dimensions  AISiteWebsiteReportDimensions `json:"dimensions"`
	Suggestions []string                      `json:"suggestions"`
}

type AISiteWebsiteReportScoreBlock struct {
	Overall         int `json:"overall"`
	GEO             int `json:"geo"`
	SEO             int `json:"seo"`
	Architecture    int `json:"architecture"`
	ContentAnalysis int `json:"contentAnalysis"`
}

type AISiteApplicationListRequest struct {
	commonReq.PageInfo
	ID             uint     `json:"id" form:"id"`
	TemplateID     uint     `json:"templateId" form:"templateId"`
	CreatedAtRange []string `json:"createdAtRange" form:"createdAtRange[]"`
}

type AISiteProjectInfoTaskQueryRequest struct {
	TaskID string `json:"taskId" form:"taskId" binding:"required"`
}

type AISiteSavePRDRequest struct {
	ID      uint   `json:"id"`
	TaskID  string `json:"taskId"`
	PRD     string `json:"prd"`
	Content string `json:"content"`
}

type AISiteConversationModifyRequest struct {
	ID           uint     `json:"id" binding:"required"`
	Type         string   `json:"type" binding:"required"`
	InputContent string   `json:"inputContent" binding:"required"`
	URLs         []string `json:"urls"`
	Model        string   `json:"model"`
}

type AISiteConversationQueryRequest struct {
	ID uint `json:"id" form:"id" binding:"required"`
}

type AISiteConversationListRequest struct {
	ApplicationID uint `json:"applicationId" form:"applicationId" binding:"required"`
}

type AISiteApplicationResponse struct {
	ID         uint           `json:"id"`
	CreatedAt  time.Time      `json:"createdAt"`
	UpdatedAt  time.Time      `json:"updatedAt"`
	TaskID     string         `json:"taskId,omitempty"`
	BrandID    uint           `json:"brandId"`
	AgencyID   uint           `json:"agencyId"`
	OperatorID uint           `json:"operatorId"`
	UserID     uint           `json:"userId"`
	TemplateID uint           `json:"templateId"`
	Status     string         `json:"status"`
	Stage      string         `json:"stage,omitempty"`
	Message    string         `json:"message,omitempty"`
	Done       bool           `json:"done"`
	UserInput  string         `json:"userInput"`
	FileList   datatypes.JSON `json:"fileList"`
	HtmlURL    string         `json:"htmlUrl"`
	ResultURL  string         `json:"resultUrl"`
	SchemaURL  string         `json:"schemaUrl"`
	PRDURL     string         `json:"prdUrl"`
}

type AISiteConversationModifyResponse struct {
	ID                    uint     `json:"id"`
	ApplicationID         uint     `json:"applicationId"`
	Type                  string   `json:"type"`
	Status                string   `json:"status"`
	Message               string   `json:"message"`
	Done                  bool     `json:"done"`
	InputContent          string   `json:"inputContent"`
	URLs                  []string `json:"urls"`
	OutputContent         string   `json:"outputContent"`
	OutputURL             string   `json:"outputUrl"`
	InputSummary          string   `json:"inputSummary"`
	LLMResponseID         string   `json:"llmResponseId"`
	LLMPreviousResponseID string   `json:"llmPreviousResponseId"`
	LLMModel              string   `json:"llmModel"`
	PRDURL                string   `json:"prdUrl,omitempty"`
	HtmlURL               string   `json:"htmlUrl,omitempty"`
	ResultURL             string   `json:"resultUrl,omitempty"`
	SchemaURL             string   `json:"schemaUrl,omitempty"`
}

type AISiteConversationListItem struct {
	ID            uint     `json:"id"`
	ApplicationID uint     `json:"applicationId"`
	Type          string   `json:"type"`
	Question      string   `json:"question"`
	Answer        string   `json:"answer"`
	URLs          []string `json:"urls"`
	Status        string   `json:"status"`
	CreatedAt     string   `json:"createdAt"`
}

type AISitePRDStreamTaskResponse struct {
	ID            uint   `json:"id,omitempty"`
	ApplicationID uint   `json:"applicationId,omitempty"`
	TaskID        string `json:"taskId"`
	Status        string `json:"status"`
	Stage         string `json:"stage"`
	Msg           string `json:"msg"`
	Content       string `json:"content"`
	Done          bool   `json:"done"`
	ResponseID    string `json:"responseId"`
}

type AISiteGenerateFromPRDRequest struct {
	TaskID          string  `json:"taskId" binding:"required"`
	Model           string  `json:"model"`
	MaxOutputTokens int64   `json:"maxOutputTokens"`
	Temperature     float64 `json:"temperature"`
}

type AISiteWebsiteStreamTaskResponse struct {
	ID            uint                           `json:"id,omitempty"`
	ApplicationID uint                           `json:"applicationId,omitempty"`
	TaskID        string                         `json:"taskId"`
	Status        string                         `json:"status"`
	Stage         string                         `json:"stage"`
	Msg           string                         `json:"msg"`
	Progress      int                            `json:"progress"`
	HtmlURL       string                         `json:"htmlUrl,omitempty"`
	ResultURL     string                         `json:"resultUrl,omitempty"`
	SchemaURL     string                         `json:"schemaUrl,omitempty"`
	PRDURL        string                         `json:"prdUrl,omitempty"`
	SchemaText    string                         `json:"schemaText"`
	IndexHTML     string                         `json:"indexHtml"`
	ResponseID    string                         `json:"responseId"`
	Schema        map[string]any                 `json:"schema,omitempty"`
	ModuleQueue   []AISiteWebsiteModuleQueueItem `json:"moduleQueue,omitempty"`
	Debug         *AISiteWebsiteDebugInfo        `json:"debug,omitempty"`
	Done          bool                           `json:"done"`
}

type AISiteWebsiteModuleStyleSource struct {
	Module string `json:"module"`
	File   string `json:"file"`
	Title  string `json:"title"`
	SHA1   string `json:"sha1"`
}

type AISiteWebsiteModuleQueueItem struct {
	Index       string                         `json:"index"`
	Module      string                         `json:"module"`
	Status      string                         `json:"status"`
	Message     string                         `json:"message"`
	StyleSource AISiteWebsiteModuleStyleSource `json:"styleSource"`
	StartedAt   string                         `json:"startedAt"`
	FinishedAt  string                         `json:"finishedAt"`
	DurationMS  int64                          `json:"durationMs"`
	DurationUS  int64                          `json:"durationUs"`
}

type AISiteWebsiteDebugInfo struct {
	HTMLLength         int      `json:"htmlLength"`
	SchemaLength       int      `json:"schemaLength"`
	HasDoctype         bool     `json:"hasDoctype"`
	HasClosingHTML     bool     `json:"hasClosingHtml"`
	HasClosingBody     bool     `json:"hasClosingBody"`
	HasClosingScript   bool     `json:"hasClosingScript"`
	HasForm            bool     `json:"hasForm"`
	HasNav             bool     `json:"hasNav"`
	Hrefs              []string `json:"hrefs,omitempty"`
	IDs                []string `json:"ids,omitempty"`
	AbsoluteRouteHrefs []string `json:"absoluteRouteHrefs,omitempty"`
}

type AISiteProjectInfoSupplementItem struct {
	Key    string   `json:"key"`
	Value  string   `json:"value"`
	Values []string `json:"values"`
}

type AISiteProjectInfoSupplementRequest struct {
	TaskID string                            `json:"taskId" binding:"required"`
	Items  []AISiteProjectInfoSupplementItem `json:"items" binding:"required"`
}

type AISiteProjectInfoField struct {
	Key         string `json:"key"`
	Label       string `json:"label"`
	Value       string `json:"value"`
	Missing     bool   `json:"missing"`
	Description string `json:"description"`
}

type AISiteOptionItem struct {
	Key         string `json:"key"`
	Label       string `json:"label"`
	Description string `json:"description"`
}

type AISiteModuleTabItem struct {
	Index           string   `json:"index"`
	Module          string   `json:"module"`
	TabName         string   `json:"tabName"`
	DefaultTabName  string   `json:"defaultTabName"`
	Editable        bool     `json:"editable"`
	Locked          bool     `json:"locked"`
	Selected        bool     `json:"selected"`
	Custom          bool     `json:"custom"`
	TemplateModules []string `json:"templateModules,omitempty"`
	Description     string   `json:"description"`
}

type AISiteAutoPlan struct {
	ProjectPositioning string                `json:"projectPositioning"`
	PageScope          []string              `json:"pageScope"`
	CoreModules        []string              `json:"coreModules"`
	NavigationItems    []string              `json:"navigationItems"`
	ModuleTabs         []AISiteModuleTabItem `json:"moduleTabs"`
	VisualStyle        []string              `json:"visualStyle"`
	ContentSuggestions []string              `json:"contentSuggestions"`
	FunctionOptions    []AISiteOptionItem    `json:"functionOptions"`
}

type AISiteProjectInfoTaskCreateResponse struct {
	ID            uint   `json:"id,omitempty"`
	TaskID        string `json:"taskId"`
	Status        string `json:"status"`
	ApplicationID uint   `json:"applicationId,omitempty"`
	TemplateID    uint   `json:"templateId"`
}

type AISitePRDResponse struct {
	Model       string `json:"model"`
	RequestID   string `json:"requestId"`
	ResponseID  string `json:"responseId"`
	OutputDir   string `json:"outputDir"`
	Content     string `json:"content"`
	RawResponse any    `json:"rawResponse"`
}

type AISiteTaskResult struct {
	Stage       string                     `json:"stage"`
	ProjectInfo *AISiteProjectInfoResponse `json:"projectInfo,omitempty"`
	PRD         *AISitePRDResponse         `json:"prd,omitempty"`
	Website     *AISiteGenerateResponse    `json:"website,omitempty"`
}

type AISiteProjectInfoTaskResponse struct {
	ID            uint              `json:"id,omitempty"`
	ApplicationID uint              `json:"applicationId,omitempty"`
	TemplateID    uint              `json:"templateId"`
	TaskID        string            `json:"taskId"`
	Status        string            `json:"status"`
	Msg           string            `json:"msg"`
	Result        *AISiteTaskResult `json:"result,omitempty"`
}

type AISiteProjectInfoResponse struct {
	Model            string                   `json:"model"`
	RequestID        string                   `json:"requestId"`
	ResponseID       string                   `json:"responseId"`
	Content          string                   `json:"content"`
	ProjectInfo      []AISiteProjectInfoField `json:"projectInfo"`
	RequiredFields   []AISiteProjectInfoField `json:"requiredFields"`
	MissingFields    []AISiteProjectInfoField `json:"missingFields"`
	PendingQuestions []string                 `json:"pendingQuestions"`
	AutoPlan         AISiteAutoPlan           `json:"autoPlan"`
	RawResponse      any                      `json:"rawResponse"`
}
