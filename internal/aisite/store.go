package aisite

import (
	"fmt"
	"html/template"
	"strings"
	"sync"
	"time"
)

type Store struct {
	mu    sync.RWMutex
	seq   int
	sites map[string]Site
}

func NewStore() *Store {
	return &Store{sites: map[string]Site{}}
}

func (s *Store) Generate(req GenerateRequest) Site {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.seq++
	id := fmt.Sprintf("site-%06d", s.seq)
	if len(req.Sections) == 0 {
		req.Sections = []string{"首屏展示", "服务介绍", "核心优势", "案例展示", "联系我们"}
	}
	schema := PageSchema{Title: req.ProjectName, Sections: req.Sections, CTA: "预约咨询"}
	item := Site{
		ID: id, ProjectName: req.ProjectName, Schema: schema,
		PRDMarkdown: buildPRD(req, schema), HTML: buildHTML(schema), CreatedAt: time.Now(),
	}
	s.sites[id] = item
	return item
}

func (s *Store) List() []Site {
	s.mu.RLock()
	defer s.mu.RUnlock()
	items := make([]Site, 0, len(s.sites))
	for _, item := range s.sites {
		items = append(items, item)
	}
	return items
}

func buildPRD(req GenerateRequest, schema PageSchema) string {
	return fmt.Sprintf("# %s 官网 PRD\n\n## 行业\n%s\n\n## 目标\n%s\n\n## 页面模块\n- %s\n", req.ProjectName, req.Industry, req.Goal, strings.Join(schema.Sections, "\n- "))
}

func buildHTML(schema PageSchema) string {
	var b strings.Builder
	b.WriteString("<!doctype html><html><head><meta charset=\"utf-8\"><title>")
	b.WriteString(template.HTMLEscapeString(schema.Title))
	b.WriteString("</title></head><body>")
	b.WriteString("<header><h1>" + template.HTMLEscapeString(schema.Title) + "</h1></header><main>")
	for _, section := range schema.Sections {
		b.WriteString("<section><h2>" + template.HTMLEscapeString(section) + "</h2><p>这里接入模型生成后的模块文案与结构。</p></section>")
	}
	b.WriteString("<button>" + template.HTMLEscapeString(schema.CTA) + "</button></main></body></html>")
	return b.String()
}
