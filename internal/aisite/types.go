package aisite

import "time"

type GenerateRequest struct {
	ProjectName string   `json:"projectName"`
	Industry    string   `json:"industry"`
	Goal        string   `json:"goal"`
	Sections    []string `json:"sections"`
}

type Site struct {
	ID          string    `json:"id"`
	ProjectName string   `json:"projectName"`
	PRDMarkdown string    `json:"prdMarkdown"`
	Schema      PageSchema `json:"schema"`
	HTML        string    `json:"html"`
	CreatedAt   time.Time `json:"createdAt"`
}

type PageSchema struct {
	Title    string   `json:"title"`
	Sections []string `json:"sections"`
	CTA      string   `json:"cta"`
}
