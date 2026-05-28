package system

import (
	"strings"
	"testing"

	systemReq "github.com/flipped-aurora/gin-vue-admin/server/model/system/request"
)

func TestNormalizeAutoPlanReturnsEightModuleTabs(t *testing.T) {
	plan := normalizeAutoPlan(systemReq.AISiteAutoPlan{})
	if len(plan.ModuleTabs) != 8 {
		t.Fatalf("expected 8 module tabs, got %d: %+v", len(plan.ModuleTabs), plan.ModuleTabs)
	}
	for _, tab := range plan.ModuleTabs {
		editable := tab.Index == "03" || tab.Index == "04" || tab.Index == "05"
		if tab.Editable != editable {
			t.Fatalf("tab %s editable=%v, expected %v", tab.Index, tab.Editable, editable)
		}
		if tab.Locked == editable {
			t.Fatalf("tab %s locked=%v, expected %v", tab.Index, tab.Locked, !editable)
		}
		if editable && len(tab.TemplateModules) != 3 {
			t.Fatalf("editable tab %s missing template module candidates: %+v", tab.Index, tab.TemplateModules)
		}
		if !editable && len(tab.TemplateModules) != 0 {
			t.Fatalf("locked tab %s should not expose template modules: %+v", tab.Index, tab.TemplateModules)
		}
	}
	expectedNav := []string{"首页", "产品服务", "核心优势", "案例展示", "关于我们", "联系我们"}
	if len(plan.NavigationItems) != len(expectedNav) {
		t.Fatalf("expected nav %v, got %v", expectedNav, plan.NavigationItems)
	}
	for i := range expectedNav {
		if plan.NavigationItems[i] != expectedNav[i] {
			t.Fatalf("unexpected nav at %d: got %s, expected %s", i, plan.NavigationItems[i], expectedNav[i])
		}
	}
}

func TestNormalizeAutoPlanMapsCustomNavigationToEditableTabs(t *testing.T) {
	plan := normalizeAutoPlan(systemReq.AISiteAutoPlan{
		NavigationItems: []string{"首页", "招商方案", "服务保障", "客户案例", "关于我们", "联系我们"},
	})
	expectedTabs := map[string]string{
		"03": "招商方案",
		"04": "服务保障",
		"05": "客户案例",
	}
	for _, tab := range plan.ModuleTabs {
		if expected, ok := expectedTabs[tab.Index]; ok {
			if tab.TabName != expected {
				t.Fatalf("tab %s name=%s, expected %s", tab.Index, tab.TabName, expected)
			}
			if !tab.Custom {
				t.Fatalf("tab %s should be marked custom: %+v", tab.Index, tab)
			}
		}
	}
	expectedNav := []string{"首页", "招商方案", "服务保障", "客户案例", "关于我们", "联系我们"}
	for i := range expectedNav {
		if plan.NavigationItems[i] != expectedNav[i] {
			t.Fatalf("unexpected nav at %d: got %s, expected %s", i, plan.NavigationItems[i], expectedNav[i])
		}
	}
}

func TestNormalizeSupplementItemsKeepsNavigationAndThemeInputs(t *testing.T) {
	items := normalizeSupplementItems([]systemReq.AISiteProjectInfoSupplementItem{
		{Key: "navigationItems", Values: []string{"首页", "招商方案", "服务保障", "客户案例", "关于我们", "联系我们"}},
		{Key: "moduleTabs", Values: []string{"顶部导航", "首页", "产品服务", "核心优势", "案例展示", "发展历史", "关于我们", "联系我们", "页脚"}},
		{Key: "themeColor", Value: "主色 #123456，强调色 #FF6B35"},
		{Key: "unknown", Value: "should drop"},
	})
	if len(items) != 3 {
		t.Fatalf("expected 3 supplement items, got %d: %+v", len(items), items)
	}
	expectedKeys := []string{"navigation_items", "module_tabs", "theme_color"}
	for i := range expectedKeys {
		if items[i].Key != expectedKeys[i] {
			t.Fatalf("unexpected key at %d: got %s, expected %s", i, items[i].Key, expectedKeys[i])
		}
		if items[i].Value == "" {
			t.Fatalf("expected value for item %s: %+v", items[i].Key, items[i])
		}
	}
}

func TestBuildPRDGenerationInputIncludesCustomModuleTabTemplateRule(t *testing.T) {
	input := buildPRDGenerationInput("测试官网", &systemReq.AISiteProjectInfoResponse{
		AutoPlan: systemReq.AISiteAutoPlan{
			ModuleTabs:      defaultAISiteModuleTabs(),
			NavigationItems: []string{"首页", "产品服务", "核心优势", "案例展示", "关于我们", "联系我们"},
		},
	}, []systemReq.AISiteProjectInfoSupplementItem{
		{Key: "module_tabs", Value: "顶部导航、首页、产品服务、核心优势、案例展示、发展历史、关于我们、联系我们、页脚"},
	})
	for _, expected := range []string{
		"用户最终确认的模块 Tab / 导航命名",
		"发展历史",
		"只允许映射到 03-产品或服务介绍、04-核心优势、05-案例展示",
		"LLM 根据自定义 Tab 的语义",
		"不能把自定义 Tab 映射到 01/02/06/07/08",
	} {
		if !strings.Contains(input, expected) {
			t.Fatalf("expected %q in PRD input", expected)
		}
	}
}

func TestParseProjectInfoResultAddsModuleTabsToRequiredFields(t *testing.T) {
	result, err := parseProjectInfoResult(`{
		"projectInfo":[{"key":"project_name","label":"项目名称","value":"测试官网","missing":false,"description":""}],
		"requiredFields":[{"key":"target_users","label":"目标用户","value":"","missing":true,"description":""}],
		"missingFields":[],
		"pendingQuestions":[],
		"autoPlan":{
			"navigationItems":["首页","招商方案","服务保障","客户案例","关于我们","联系我们"],
			"moduleTabs":[
				{"index":"03","module":"03-产品或服务介绍","tabName":"招商方案","editable":true,"locked":false,"selected":true},
				{"index":"04","module":"04-核心优势","tabName":"服务保障","editable":true,"locked":false,"selected":true},
				{"index":"05","module":"05-案例展示","tabName":"客户案例","editable":true,"locked":false,"selected":true}
			]
		}
	}`)
	if err != nil {
		t.Fatalf("parseProjectInfoResult() error = %v", err)
	}
	required := map[string]systemReq.AISiteProjectInfoField{}
	for _, field := range result.RequiredFields {
		required[field.Key] = field
	}
	for _, key := range []string{"module_tabs", "navigation_items"} {
		if _, ok := required[key]; !ok {
			t.Fatalf("expected required field %s in %+v", key, result.RequiredFields)
		}
		if strings.TrimSpace(required[key].Value) == "" {
			t.Fatalf("expected required field %s to contain value: %+v", key, required[key])
		}
	}
	if len(result.AutoPlan.ModuleTabs) != 8 {
		t.Fatalf("expected 8 normalized module tabs, got %d: %+v", len(result.AutoPlan.ModuleTabs), result.AutoPlan.ModuleTabs)
	}
}
