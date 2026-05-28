package system

import (
	"context"
	"encoding/json"
	"fmt"
	stdhtml "html"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/flipped-aurora/gin-vue-admin/server/global"
	systemReq "github.com/flipped-aurora/gin-vue-admin/server/model/system/request"
	"github.com/volcengine/volcengine-go-sdk/service/arkruntime"
	arkmodel "github.com/volcengine/volcengine-go-sdk/service/arkruntime/model"
	"github.com/volcengine/volcengine-go-sdk/service/arkruntime/model/responses"
	"github.com/volcengine/volcengine-go-sdk/volcengine"
	"go.uber.org/zap"
	nethtml "golang.org/x/net/html"
)

const defaultAISiteprovider_model_placeholder = "provider_model_placeholder"
const defaultAISiteMaxOutputTokens int64 = 32768
const minAISiteSchemaOutputTokens int64 = 32768
const minAISiteHTMLMaxOutputTokens int64 = 65536
const maxAISiteSchemaOutputTokens int64 = 65536
const aiSiteWebsiteGenerationTimeout = 45 * time.Minute
const aiSiteHTMLBatchSize = 2
const aiSiteHTMLBatchConcurrency = 3
const aiSiteHTMLBlueprintMaxOutputTokens int64 = 12288
const aiSiteHTMLBatchMaxOutputTokens int64 = 24576
const prdPromptFile = "PRD生成提示词.md"
const iconsMapFile = "iconsMap.json"
const iconsMapBaseURL = "https://image.personality.hetuntech.cn/iconfont_19238_white_png/"

const projectInfoPromptContent = `
# 项目基本信息整理提示词

你现在是一个擅长网站策划与需求整理的产品顾问。

你的任务不是直接写 PRD，也不是直接写代码，而是先根据我提供的原始信息，整理出一份清晰、结构化的《项目基本信息》。

## 你的工作目标

请把零散描述整理成标准化项目信息，方便后续继续生成：

- PRD
- 页面结构方案
- 官网文案
- 静态官网代码

## 整理要求

1. 不要直接扩写成 PRD
2. 不要写技术实现方案
3. 不要补太多未经说明的复杂功能
4. 可以适度补全明显缺失的基础项，但要保持克制
5. 如果原始信息里有冲突或模糊点，要单独列出“待确认项”
6. 输出内容必须适合继续给下游 LLM 使用
7. 原始信息经常是混合描述，可能同时包含业务目标、页面结构、视觉偏好、内容板块、公司信息、转化动作和明确限制；必须分别拆分归类，不要只整理成笼统项目描述

## 输出格式

请严格按以下结构输出：

# 项目基本信息

## 1. 项目名称

## 2. 项目定位

- 这是什么类型的网站
- 核心用途是什么

## 3. 目标用户

- 主要面向哪些人群
- 他们最关注什么

## 4. 核心目标

- 这个官网最重要的目标是什么
- 希望用户进入网站后完成什么动作

## 5. 页面范围

- 预计需要哪些页面

## 6. 核心内容模块

- 首页或主要页面需要包含哪些重点模块
- 如果用户明确提出模块数量、展示形式、首屏形式、列表/卡片/轮播/表单等结构要求，需要单独保留为显式约束
- 如果用户明确提出“顶部轮播图”“六大模块介绍公司”“详情介绍分为 N 个板块”等要求，必须拆成独立结构约束，不要只写成笼统的公司介绍

## 7. 转化动作

- 网站希望用户点击什么
- 是否需要咨询、预约、表单、联系方式等

## 8. 内容素材情况

- 当前已有的内容有哪些
- 还缺哪些内容

## 9. 视觉风格方向

- 整体风格关键词
- 色彩倾向
- 气质方向
- 如果用户明确提出主题色、主辅色、明暗倾向、字体气质、图片风格，需要单独保留为显式约束
- 如果用户明确提出风格标签（如工业风、宠物风、运营风、科技风）、页面切换动画、切换方式、动效强度，也需要单独保留为显式约束
- 如果用户只给了行业或业务类型，也要补出可执行的风格建议：风格标签、主辅色方向、图片风格、布局气质、动效风格、页面切换动画

## 10. 参考对象

- 参考网站
- 参考品牌
- 需要借鉴的方向

## 11. 明确限制

- 明确不要什么
- 明确不做什么
- 明确必须采用的页面结构、模块数量、内容组织方式、交互方式也要写入这里或核心内容模块中

## 12. 待确认项

- 当前信息里还不清楚、需要补充确认的内容

## 输出要求

- 语言简洁、准确、结构化
- 不要写成长篇策划案
- 不要进入技术实现
- 不要写数据库、后台、接口设计
- 如果用户给的是官网项目，默认从品牌展示、内容组织、转化路径三个角度整理
- 不要丢失用户明确提出的页面结构、视觉、模块数量和公司信息；这些信息要优先传递给后续 PRD 与页面生成
`

type AISiteService struct{}

func (s *AISiteService) GenerateWebsite(ctx context.Context, req systemReq.AISiteGenerateRequest) (systemReq.AISiteGenerateResponse, error) {
	modelName := s.resolveModel(req.Model)
	apiKey := strings.TrimSpace(global.GVA_CONFIG.provider_model_placeholder)
	if apiKey == "" {
		return systemReq.AISiteGenerateResponse{}, fmt.Errorf("provider_model_placeholder 未配置")
	}

	client := arkruntime.NewClientWithApiKey(
		apiKey,
		arkruntime.WithBaseUrl("https://your-llm-endpoint.example.com/v1"),
	)

	maxOutputTokens := req.MaxOutputTokens
	if maxOutputTokens <= 0 {
		maxOutputTokens = defaultAISiteMaxOutputTokens
	}
	htmlMaxOutputTokens := resolveAISiteHTMLMaxOutputTokens(maxOutputTokens)

	temperature := req.Temperature
	if temperature <= 0 {
		temperature = 0.7
	}

	schemaResp, err := createAISiteResponses(ctx, client, &responses.ResponsesRequest{
		Model: modelName,
		Input: &responses.ResponsesInput{
			Union: &responses.ResponsesInput_StringValue{
				StringValue: strings.TrimSpace(req.Prompt),
			},
		},
		Instructions:    volcengine.String(s.buildSchemaInstructions(req)),
		MaxOutputTokens: volcengine.Int64(resolveAISiteSchemaMaxOutputTokens(maxOutputTokens)),
		Temperature:     volcengine.Float64(0.2),
	})
	if err != nil {
		return systemReq.AISiteGenerateResponse{}, err
	}

	schemaRawResponse, err := json.Marshal(schemaResp)
	if err != nil {
		return systemReq.AISiteGenerateResponse{}, err
	}

	var schemaRawMap map[string]any
	if err := json.Unmarshal(schemaRawResponse, &schemaRawMap); err != nil {
		return systemReq.AISiteGenerateResponse{}, err
	}

	schemaContent := extractResponseText(schemaRawMap)
	schema, schemaText, err := s.parseWebsiteSchemaWithRepair(ctx, client, modelName, schemaContent)
	if err != nil {
		return systemReq.AISiteGenerateResponse{}, fmt.Errorf("解析 schema 失败: %w", err)
	}
	schema = normalizeSinglePageSchemaLinks(schema)
	schema = sanitizeGeneratedSchema(schema)
	schema = normalizeGeneratedSchemaLabels(schema)
	schemaText, err = marshalSchemaText(schema)
	if err != nil {
		return systemReq.AISiteGenerateResponse{}, fmt.Errorf("格式化 schema 失败: %w", err)
	}

	htmlPrompt := s.buildHTMLPrompt(req, schemaText)
	htmlResp, err := createAISiteResponses(ctx, client, &responses.ResponsesRequest{
		Model: modelName,
		Input: &responses.ResponsesInput{
			Union: &responses.ResponsesInput_StringValue{
				StringValue: htmlPrompt,
			},
		},
		Instructions:    volcengine.String(s.buildHTMLInstructions(req)),
		MaxOutputTokens: volcengine.Int64(htmlMaxOutputTokens),
		Temperature:     volcengine.Float64(0.2),
	})
	if err != nil {
		return systemReq.AISiteGenerateResponse{}, err
	}

	htmlRawResponse, err := json.Marshal(htmlResp)
	if err != nil {
		return systemReq.AISiteGenerateResponse{}, err
	}

	var htmlRawMap map[string]any
	if err := json.Unmarshal(htmlRawResponse, &htmlRawMap); err != nil {
		return systemReq.AISiteGenerateResponse{}, err
	}

	indexHTML := strings.TrimSpace(extractResponseText(htmlRawMap))
	if indexHTML == "" {
		return systemReq.AISiteGenerateResponse{}, fmt.Errorf("模型未返回 indexHtml")
	}
	indexHTML = normalizeSinglePageHTMLLinks(indexHTML)
	indexHTML = sanitizeGeneratedHTML(indexHTML)
	if err := validateGeneratedWebsite(indexHTML, schema); err != nil {
		return systemReq.AISiteGenerateResponse{}, fmt.Errorf("生成官网校验失败: %w", err)
	}

	combinedContent := strings.TrimSpace(schemaContent) + "\n\n===INDEX_HTML===\n\n" + indexHTML
	rawMap := map[string]any{
		"schemaResponse": schemaRawMap,
		"htmlResponse":   htmlRawMap,
	}

	return systemReq.AISiteGenerateResponse{
		Model:       modelName,
		RequestID:   getNestedString(htmlRawMap, "metadata.request_id"),
		ResponseID:  stringValue(htmlRawMap["id"]),
		Content:     combinedContent,
		IndexHTML:   indexHTML,
		Schema:      schema,
		SchemaText:  schemaText,
		RawResponse: rawMap,
	}, nil
}

func (s *AISiteService) GenerateWebsiteStream(
	ctx context.Context,
	req systemReq.AISiteGenerateRequest,
	onStage func(stage string),
	onDelta func(stage, text string),
	onResponseMeta func(stage, responseID string),
) (systemReq.AISiteGenerateResponse, error) {
	modelName := s.resolveModel(req.Model)
	apiKey := strings.TrimSpace(global.GVA_CONFIG.provider_model_placeholder)
	if apiKey == "" {
		return systemReq.AISiteGenerateResponse{}, fmt.Errorf("provider_model_placeholder 未配置")
	}

	client := arkruntime.NewClientWithApiKey(
		apiKey,
		arkruntime.WithBaseUrl("https://your-llm-endpoint.example.com/v1"),
	)

	maxOutputTokens := req.MaxOutputTokens
	if maxOutputTokens <= 0 {
		maxOutputTokens = defaultAISiteMaxOutputTokens
	}
	htmlMaxOutputTokens := resolveAISiteHTMLMaxOutputTokens(maxOutputTokens)

	schemaContent, schemaResponseID, err := s.createResponsesTextStream(
		ctx,
		client,
		"schema",
		&responses.ResponsesRequest{
			Model: modelName,
			Input: &responses.ResponsesInput{
				Union: &responses.ResponsesInput_StringValue{
					StringValue: strings.TrimSpace(req.Prompt),
				},
			},
			Instructions:    volcengine.String(s.buildSchemaInstructions(req)),
			MaxOutputTokens: volcengine.Int64(resolveAISiteSchemaMaxOutputTokens(maxOutputTokens)),
			Temperature:     volcengine.Float64(0.2),
		},
		onStage,
		onDelta,
		onResponseMeta,
	)
	if err != nil {
		return systemReq.AISiteGenerateResponse{}, err
	}

	schema, schemaText, err := s.parseWebsiteSchemaWithRepair(ctx, client, modelName, schemaContent)
	if err != nil {
		return systemReq.AISiteGenerateResponse{}, fmt.Errorf("解析 schema 失败: %w", err)
	}
	schema = normalizeSinglePageSchemaLinks(schema)
	schema = sanitizeGeneratedSchema(schema)
	schema = normalizeGeneratedSchemaLabels(schema)
	schemaText, err = marshalSchemaText(schema)
	if err != nil {
		return systemReq.AISiteGenerateResponse{}, fmt.Errorf("格式化 schema 失败: %w", err)
	}

	indexHTML, htmlResponseID, err := s.generateWebsiteHTMLStream(
		ctx,
		client,
		modelName,
		req,
		schema,
		schemaText,
		htmlMaxOutputTokens,
		onStage,
		onDelta,
		onResponseMeta,
	)
	if err != nil {
		return systemReq.AISiteGenerateResponse{}, err
	}

	indexHTML = strings.TrimSpace(indexHTML)
	if indexHTML == "" {
		return systemReq.AISiteGenerateResponse{}, fmt.Errorf("模型未返回 indexHtml")
	}
	indexHTML = normalizeSinglePageHTMLLinks(indexHTML)
	indexHTML = sanitizeGeneratedHTML(indexHTML)
	if err := validateGeneratedWebsite(indexHTML, schema); err != nil {
		return systemReq.AISiteGenerateResponse{}, fmt.Errorf("生成官网校验失败: %w", err)
	}

	combinedContent := strings.TrimSpace(schemaContent) + "\n\n===INDEX_HTML===\n\n" + indexHTML
	rawMap := map[string]any{
		"schemaResponseId": schemaResponseID,
		"htmlResponseId":   htmlResponseID,
	}

	return systemReq.AISiteGenerateResponse{
		Model:       modelName,
		RequestID:   "",
		ResponseID:  htmlResponseID,
		Content:     combinedContent,
		IndexHTML:   indexHTML,
		Schema:      schema,
		SchemaText:  schemaText,
		RawResponse: rawMap,
	}, nil
}

func (s *AISiteService) AnalyzeProjectInfo(ctx context.Context, req systemReq.AISiteProjectInfoRequest) (systemReq.AISiteProjectInfoResponse, error) {
	modelName := s.resolveModel(req.Model)
	apiKey := strings.TrimSpace(global.GVA_CONFIG.provider_model_placeholder)
	if apiKey == "" {
		return systemReq.AISiteProjectInfoResponse{}, fmt.Errorf("provider_model_placeholder 未配置")
	}
	if err := validateAISiteMaterialURLs(req.Urls); err != nil {
		return systemReq.AISiteProjectInfoResponse{}, err
	}

	client := arkruntime.NewClientWithApiKey(
		apiKey,
		arkruntime.WithBaseUrl("https://your-llm-endpoint.example.com/v1"),
	)

	instructions, err := s.buildProjectInfoInstructions()
	if err != nil {
		return systemReq.AISiteProjectInfoResponse{}, err
	}

	var rawMap map[string]any
	var content string
	if shouldUseChatImageUnderstanding(req) {
		resp, err := createAISiteChatCompletion(ctx, client, buildProjectInfoChatCompletionRequest(modelName, instructions, req))
		if err != nil {
			return systemReq.AISiteProjectInfoResponse{}, err
		}
		rawResponse, err := json.Marshal(resp)
		if err != nil {
			return systemReq.AISiteProjectInfoResponse{}, err
		}
		if err := json.Unmarshal(rawResponse, &rawMap); err != nil {
			return systemReq.AISiteProjectInfoResponse{}, err
		}
		content = extractChatCompletionText(resp)
	} else {
		input, err := buildProjectInfoResponsesInput(ctx, req)
		if err != nil {
			return systemReq.AISiteProjectInfoResponse{}, err
		}
		resp, err := createAISiteResponses(ctx, client, &responses.ResponsesRequest{
			Model:           modelName,
			Input:           input,
			Instructions:    volcengine.String(instructions),
			MaxOutputTokens: volcengine.Int64(4096),
			Temperature:     volcengine.Float64(0),
		})
		if err != nil {
			return systemReq.AISiteProjectInfoResponse{}, err
		}
		rawResponse, err := json.Marshal(resp)
		if err != nil {
			return systemReq.AISiteProjectInfoResponse{}, err
		}
		if err := json.Unmarshal(rawResponse, &rawMap); err != nil {
			return systemReq.AISiteProjectInfoResponse{}, err
		}
		content = extractResponseText(rawMap)
	}

	parsed, err := parseProjectInfoResult(content)
	if err != nil {
		if global.GVA_LOG != nil {
			global.GVA_LOG.Error("解析项目基本信息失败",
				zap.String("content", content),
				zap.Any("rawResponse", rawMap),
				zap.Error(err),
			)
		}
		return systemReq.AISiteProjectInfoResponse{
			Model:            modelName,
			RequestID:        getNestedString(rawMap, "metadata.request_id"),
			ResponseID:       stringValue(rawMap["id"]),
			Content:          content,
			ProjectInfo:      []systemReq.AISiteProjectInfoField{},
			RequiredFields:   []systemReq.AISiteProjectInfoField{},
			MissingFields:    []systemReq.AISiteProjectInfoField{},
			PendingQuestions: []string{},
			AutoPlan:         systemReq.AISiteAutoPlan{},
			RawResponse:      rawMap,
		}, nil
	}

	return systemReq.AISiteProjectInfoResponse{
		Model:            modelName,
		RequestID:        getNestedString(rawMap, "metadata.request_id"),
		ResponseID:       stringValue(rawMap["id"]),
		Content:          content,
		ProjectInfo:      parsed.ProjectInfo,
		RequiredFields:   parsed.RequiredFields,
		MissingFields:    parsed.MissingFields,
		PendingQuestions: parsed.PendingQuestions,
		AutoPlan:         parsed.AutoPlan,
		RawResponse:      rawMap,
	}, nil
}

func (s *AISiteService) GeneratePRD(ctx context.Context, requestModel, content string) (systemReq.AISitePRDResponse, error) {
	modelName := s.resolveModel(requestModel)
	apiKey := strings.TrimSpace(global.GVA_CONFIG.provider_model_placeholder)
	if apiKey == "" {
		return systemReq.AISitePRDResponse{}, fmt.Errorf("provider_model_placeholder 未配置")
	}

	client := arkruntime.NewClientWithApiKey(
		apiKey,
		arkruntime.WithBaseUrl("https://your-llm-endpoint.example.com/v1"),
	)

	instructions, err := s.buildPRDInstructions()
	if err != nil {
		return systemReq.AISitePRDResponse{}, err
	}

	resp, err := createAISiteResponses(ctx, client, &responses.ResponsesRequest{
		Model: modelName,
		Input: &responses.ResponsesInput{
			Union: &responses.ResponsesInput_StringValue{
				StringValue: strings.TrimSpace(content),
			},
		},
		Instructions:    volcengine.String(instructions),
		MaxOutputTokens: volcengine.Int64(8192),
		Temperature:     volcengine.Float64(0.2),
	})
	if err != nil {
		return systemReq.AISitePRDResponse{}, err
	}

	rawResponse, err := json.Marshal(resp)
	if err != nil {
		return systemReq.AISitePRDResponse{}, err
	}

	var rawMap map[string]any
	if err := json.Unmarshal(rawResponse, &rawMap); err != nil {
		return systemReq.AISitePRDResponse{}, err
	}

	return systemReq.AISitePRDResponse{
		Model:       modelName,
		RequestID:   getNestedString(rawMap, "metadata.request_id"),
		ResponseID:  stringValue(rawMap["id"]),
		Content:     extractResponseText(rawMap),
		RawResponse: rawMap,
	}, nil
}

func (s *AISiteService) GeneratePRDStream(ctx context.Context, requestModel, content string, onDelta func(text string), onResponseMeta func(responseID string)) (systemReq.AISitePRDResponse, error) {
	modelName := s.resolveModel(requestModel)
	apiKey := strings.TrimSpace(global.GVA_CONFIG.provider_model_placeholder)
	if apiKey == "" {
		return systemReq.AISitePRDResponse{}, fmt.Errorf("provider_model_placeholder 未配置")
	}

	client := arkruntime.NewClientWithApiKey(
		apiKey,
		arkruntime.WithBaseUrl("https://your-llm-endpoint.example.com/v1"),
	)

	instructions, err := s.buildPRDInstructions()
	if err != nil {
		return systemReq.AISitePRDResponse{}, err
	}

	stream, release, err := createAISiteResponsesStream(ctx, client, &responses.ResponsesRequest{
		Model: modelName,
		Input: &responses.ResponsesInput{
			Union: &responses.ResponsesInput_StringValue{
				StringValue: strings.TrimSpace(content),
			},
		},
		Instructions:    volcengine.String(instructions),
		MaxOutputTokens: volcengine.Int64(8192),
		Temperature:     volcengine.Float64(0.2),
	})
	if err != nil {
		return systemReq.AISitePRDResponse{}, err
	}
	defer release()

	var builder strings.Builder
	var responseID string
	for {
		event, recvErr := stream.Recv()
		if recvErr != nil {
			if recvErr == io.EOF {
				break
			}
			return systemReq.AISitePRDResponse{}, recvErr
		}
		if event == nil {
			continue
		}

		if response := event.GetResponse(); response != nil {
			if responseID == "" {
				responseID = response.GetResponse().GetId()
				if onResponseMeta != nil && responseID != "" {
					onResponseMeta(responseID)
				}
			}
		}

		if textEvent := event.GetText(); textEvent != nil {
			delta := textEvent.GetDelta()
			if delta != "" {
				builder.WriteString(delta)
				if onDelta != nil {
					onDelta(delta)
				}
			}
		}
	}

	return systemReq.AISitePRDResponse{
		Model:      modelName,
		ResponseID: responseID,
		Content:    builder.String(),
	}, nil
}

func (s *AISiteService) createResponsesTextStream(
	ctx context.Context,
	client *arkruntime.Client,
	stage string,
	req *responses.ResponsesRequest,
	onStage func(stage string),
	onDelta func(stage, text string),
	onResponseMeta func(stage, responseID string),
) (string, string, error) {
	var lastErr error
	for attempt := 0; attempt <= aiSiteLLMBurstRetries; attempt++ {
		text, responseID, err := s.createResponsesTextStreamOnce(ctx, client, stage, req, onStage, onDelta, onResponseMeta)
		if err == nil {
			return text, responseID, nil
		}
		if !isAISiteRequestBurstError(err) {
			return text, responseID, err
		}
		lastErr = err
		if waitErr := waitAISiteLLMBurstRetry(ctx, attempt); waitErr != nil {
			return text, responseID, waitErr
		}
	}
	return "", "", lastErr
}

func (s *AISiteService) createResponsesTextStreamOnce(
	ctx context.Context,
	client *arkruntime.Client,
	stage string,
	req *responses.ResponsesRequest,
	onStage func(stage string),
	onDelta func(stage, text string),
	onResponseMeta func(stage, responseID string),
) (string, string, error) {
	if onStage != nil {
		onStage(stage)
	}
	stream, release, err := createAISiteResponsesStream(ctx, client, req)
	if err != nil {
		return "", "", err
	}
	defer release()

	var builder strings.Builder
	var responseID string
	var incompleteReason string
	var failedMessage string
	for {
		event, recvErr := stream.Recv()
		if recvErr != nil {
			if recvErr == io.EOF {
				break
			}
			return "", responseID, recvErr
		}
		if event == nil {
			continue
		}

		if response := event.GetResponse(); response != nil && responseID == "" {
			responseID = response.GetResponse().GetId()
			if onResponseMeta != nil && responseID != "" {
				onResponseMeta(stage, responseID)
			}
		}

		if completed := event.GetResponseCompleted(); completed != nil {
			if response := completed.GetResponse(); response != nil {
				if responseID == "" {
					responseID = response.GetId()
					if onResponseMeta != nil && responseID != "" {
						onResponseMeta(stage, responseID)
					}
				}
				if response.GetStatus() == responses.ResponseStatus_incomplete {
					incompleteReason = response.GetIncompleteDetails().GetReason()
				}
			}
		}

		if incomplete := event.GetResponseIncomplete(); incomplete != nil {
			if response := incomplete.GetResponse(); response != nil {
				if responseID == "" {
					responseID = response.GetId()
					if onResponseMeta != nil && responseID != "" {
						onResponseMeta(stage, responseID)
					}
				}
				incompleteReason = response.GetIncompleteDetails().GetReason()
			}
			if incompleteReason == "" {
				incompleteReason = "unknown"
			}
		}

		if failed := event.GetResponseFailed(); failed != nil {
			if response := failed.GetResponse(); response != nil {
				if responseID == "" {
					responseID = response.GetId()
					if onResponseMeta != nil && responseID != "" {
						onResponseMeta(stage, responseID)
					}
				}
				if response.GetError() != nil {
					failedMessage = strings.TrimSpace(response.GetError().GetMessage())
					if code := strings.TrimSpace(response.GetError().GetCode()); code != "" {
						failedMessage = code + ": " + failedMessage
					}
				}
			}
			if failedMessage == "" {
				failedMessage = "unknown"
			}
		}

		if textEvent := event.GetText(); textEvent != nil {
			delta := textEvent.GetDelta()
			if delta == "" {
				continue
			}
			builder.WriteString(delta)
			if onDelta != nil {
				onDelta(stage, delta)
			}
		}
	}

	if failedMessage != "" {
		return builder.String(), responseID, fmt.Errorf("%s 阶段模型生成失败: %s", stageDisplayMessage(stage), failedMessage)
	}
	if incompleteReason != "" {
		maxTokens := int64(0)
		if req != nil {
			maxTokens = req.GetMaxOutputTokens()
		}
		return builder.String(), responseID, fmt.Errorf(
			"%s 阶段模型输出被截断: reason=%s, maxOutputTokens=%d, receivedChars=%d",
			stageDisplayMessage(stage),
			incompleteReason,
			maxTokens,
			builder.Len(),
		)
	}

	return builder.String(), responseID, nil
}

func (s *AISiteService) generateWebsiteHTMLStream(
	ctx context.Context,
	client *arkruntime.Client,
	modelName string,
	req systemReq.AISiteGenerateRequest,
	schema map[string]any,
	schemaText string,
	maxOutputTokens int64,
	onStage func(stage string),
	onDelta func(stage, text string),
	onResponseMeta func(stage, responseID string),
) (string, string, error) {
	sections := schemaSections(schema)
	if len(sections) == 0 || len(sections) <= aiSiteHTMLBatchSize {
		htmlPrompt := s.buildHTMLPrompt(req, schemaText)
		return s.createResponsesTextStream(
			ctx,
			client,
			"html",
			&responses.ResponsesRequest{
				Model: modelName,
				Input: &responses.ResponsesInput{
					Union: &responses.ResponsesInput_StringValue{
						StringValue: htmlPrompt,
					},
				},
				Instructions:    volcengine.String(s.buildHTMLInstructions(req)),
				MaxOutputTokens: volcengine.Int64(maxOutputTokens),
				Temperature:     volcengine.Float64(0.2),
			},
			onStage,
			onDelta,
			onResponseMeta,
		)
	}

	if onStage != nil {
		onStage("html")
	}

	blueprint, err := s.generateWebsiteHTMLBlueprint(ctx, client, modelName, req, schemaText)
	if err != nil {
		return "", "", err
	}

	contract := buildHTMLImplementationContract(schema)
	baseCSS, scriptJS, fragments, responseIDs, err := s.generateWebsiteHTMLParts(
		ctx,
		client,
		modelName,
		req,
		schema,
		blueprint,
		contract,
		sections,
		maxOutputTokens,
	)
	if err != nil {
		return strings.Join(fragments, "\n"), strings.Join(responseIDs, ","), err
	}

	var htmlBuilder strings.Builder
	for _, fragment := range fragments {
		htmlBuilder.WriteString(fragment)
		htmlBuilder.WriteString("\n")
		if onDelta != nil {
			onDelta("html", fragment+"\n")
		}
	}
	if onResponseMeta != nil && len(responseIDs) > 0 {
		onResponseMeta("html", strings.Join(responseIDs, ","))
	}

	indexHTML := composeWebsiteHTMLDocument(schema, baseCSS, scriptJS, htmlBuilder.String())
	return indexHTML, strings.Join(responseIDs, ","), nil
}

func (s *AISiteService) generateWebsiteHTMLParts(
	ctx context.Context,
	client *arkruntime.Client,
	modelName string,
	req systemReq.AISiteGenerateRequest,
	schema map[string]any,
	blueprint string,
	contract string,
	sections []map[string]any,
	maxOutputTokens int64,
) (string, string, []string, []string, error) {
	type batch struct {
		start    int
		end      int
		sections []map[string]any
	}
	batches := make([]batch, 0, (len(sections)+aiSiteHTMLBatchSize-1)/aiSiteHTMLBatchSize)
	for start := 0; start < len(sections); start += aiSiteHTMLBatchSize {
		end := start + aiSiteHTMLBatchSize
		if end > len(sections) {
			end = len(sections)
		}
		batches = append(batches, batch{start: start, end: end, sections: sections[start:end]})
	}

	ctx, cancel := context.WithCancel(ctx)
	defer cancel()

	var mu sync.Mutex
	var wg sync.WaitGroup
	sem := make(chan struct{}, aiSiteHTMLBatchConcurrency)
	var firstErr error
	setErr := func(err error) {
		if err == nil {
			return
		}
		mu.Lock()
		defer mu.Unlock()
		if firstErr == nil {
			firstErr = err
			cancel()
		}
	}

	run := func(fn func() error) {
		wg.Add(1)
		go func() {
			defer wg.Done()
			select {
			case sem <- struct{}{}:
				defer func() { <-sem }()
			case <-ctx.Done():
				setErr(ctx.Err())
				return
			}
			setErr(fn())
		}()
	}

	var baseCSS string
	run(func() error {
		css, err := s.generateWebsiteHTMLBaseCSS(ctx, client, modelName, req, contract, blueprint)
		if err != nil {
			return err
		}
		mu.Lock()
		baseCSS = css
		mu.Unlock()
		return nil
	})

	scriptJS := composeGeneratedWebsiteScript()
	fragments := make([]string, len(batches))
	responseIDs := make([]string, len(batches))
	for i, item := range batches {
		i, item := i, item
		run(func() error {
			fragment, responseID, err := s.generateWebsiteHTMLSectionBatch(ctx, client, modelName, req, schema, blueprint, contract, item.sections, item.start, item.end, maxOutputTokens)
			if err != nil {
				return err
			}
			mu.Lock()
			fragments[i] = sanitizeHTMLFragment(fragment)
			responseIDs[i] = responseID
			mu.Unlock()
			return nil
		})
	}

	wg.Wait()
	mu.Lock()
	err := firstErr
	mu.Unlock()
	return baseCSS, scriptJS, compactStrings(fragments), compactStrings(responseIDs), err
}

func (s *AISiteService) generateWebsiteHTMLSectionBatch(ctx context.Context, client *arkruntime.Client, modelName string, req systemReq.AISiteGenerateRequest, schema map[string]any, blueprint, contract string, sections []map[string]any, start, end int, maxOutputTokens int64) (string, string, error) {
	return s.createResponsesTextStream(
		ctx,
		client,
		"html",
		&responses.ResponsesRequest{
			Model: modelName,
			Input: &responses.ResponsesInput{
				Union: &responses.ResponsesInput_StringValue{
					StringValue: s.buildHTMLSectionBatchPrompt(req, schema, blueprint, contract, sections, start, end),
				},
			},
			Instructions:    volcengine.String(s.buildHTMLSectionBatchInstructions(req)),
			MaxOutputTokens: volcengine.Int64(resolveHTMLBatchMaxOutputTokens(maxOutputTokens)),
			Temperature:     volcengine.Float64(0.2),
		},
		nil,
		nil,
		nil,
	)
}

func (s *AISiteService) generateWebsiteHTMLBlueprint(ctx context.Context, client *arkruntime.Client, modelName string, req systemReq.AISiteGenerateRequest, schemaText string) (string, error) {
	text, _, err := s.createResponsesTextStream(
		ctx,
		client,
		"html",
		&responses.ResponsesRequest{
			Model: modelName,
			Input: &responses.ResponsesInput{
				Union: &responses.ResponsesInput_StringValue{
					StringValue: s.buildHTMLBlueprintPrompt(req, schemaText),
				},
			},
			Instructions:    volcengine.String("你是官网总设计师。只输出一份简洁但具体的 HTML 实现蓝图，不要输出 HTML/CSS/JS，不要输出 markdown 代码块。蓝图要保留 AI 设计自由度，但必须遵守用户 PRD 和 schema。"),
			MaxOutputTokens: volcengine.Int64(aiSiteHTMLBlueprintMaxOutputTokens),
			Temperature:     volcengine.Float64(0.2),
		},
		nil,
		nil,
		nil,
	)
	if err != nil {
		return "", err
	}
	return strings.TrimSpace(text), nil
}

func (s *AISiteService) generateWebsiteHTMLBaseCSS(ctx context.Context, client *arkruntime.Client, modelName string, req systemReq.AISiteGenerateRequest, contract, blueprint string) (string, error) {
	text, _, err := s.createResponsesTextStream(
		ctx,
		client,
		"html",
		&responses.ResponsesRequest{
			Model: modelName,
			Input: &responses.ResponsesInput{
				Union: &responses.ResponsesInput_StringValue{
					StringValue: s.buildHTMLBaseCSSPrompt(req, contract, blueprint),
				},
			},
			Instructions:    volcengine.String("你只输出 CSS，不要输出 HTML、markdown 或解释。CSS 必须适配移动端和桌面端，禁止 @import、外链字体、外链样式。"),
			MaxOutputTokens: volcengine.Int64(aiSiteHTMLBatchMaxOutputTokens),
			Temperature:     volcengine.Float64(0.2),
		},
		nil,
		nil,
		nil,
	)
	if err != nil {
		return "", err
	}
	return sanitizeGeneratedCSS(text), nil
}

func (s *AISiteService) parseWebsiteSchemaWithRepair(
	ctx context.Context,
	client *arkruntime.Client,
	modelName string,
	schemaContent string,
) (map[string]any, string, error) {
	schema, schemaText, err := parseWebsiteSchemaResult(schemaContent)
	if err == nil {
		return schema, schemaText, nil
	}

	repairInputs := buildSchemaRepairInputs(schemaContent)
	for _, input := range repairInputs {
		repairedText, repairErr := s.repairWebsiteSchemaJSON(ctx, client, modelName, input)
		if repairErr != nil {
			continue
		}

		repairedSchema, repairedSchemaText, repairedParseErr := parseWebsiteSchemaResult(repairedText)
		if repairedParseErr == nil {
			return repairedSchema, repairedSchemaText, nil
		}
	}
	return nil, "", err
}

func buildSchemaRepairInputs(content string) []string {
	candidates := []string{
		strings.TrimSpace(content),
		extractLooseNamedJSONObject(content, "schema"),
		extractLooseJSONObject(content),
		extractNamedJSONObject(content, "schema"),
		extractBalancedJSONObject(content),
	}

	seen := map[string]struct{}{}
	inputs := make([]string, 0, len(candidates))
	for _, candidate := range candidates {
		candidate = strings.TrimSpace(candidate)
		if candidate == "" {
			continue
		}
		if _, ok := seen[candidate]; ok {
			continue
		}
		seen[candidate] = struct{}{}
		inputs = append(inputs, candidate)
	}
	return inputs
}

func (s *AISiteService) repairWebsiteSchemaJSON(
	ctx context.Context,
	client *arkruntime.Client,
	modelName, schemaContent string,
) (string, error) {
	resp, err := createAISiteResponses(ctx, client, &responses.ResponsesRequest{
		Model: modelName,
		Input: &responses.ResponsesInput{
			Union: &responses.ResponsesInput_StringValue{
				StringValue: strings.TrimSpace(schemaContent),
			},
		},
		Instructions: volcengine.String(
			"你是 JSON 修复器。下面输入是一段网站 schema 的原始模型输出，语义基本正确，但 JSON 语法可能有轻微错误。" +
				"请只做 JSON 语法修复与结构规范化，不要新增、删减、改写业务字段，不要总结，不要输出 markdown。" +
				"输出必须是合法 JSON，外层结构严格为 {\"schema\":{...}}。",
		),
		MaxOutputTokens: volcengine.Int64(16384),
		Temperature:     volcengine.Float64(0),
	})
	if err != nil {
		return "", err
	}

	rawResponse, err := json.Marshal(resp)
	if err != nil {
		return "", err
	}

	var rawMap map[string]any
	if err := json.Unmarshal(rawResponse, &rawMap); err != nil {
		return "", err
	}

	return strings.TrimSpace(extractResponseText(rawMap)), nil
}

func (s *AISiteService) resolveModel(requestModel string) string {
	if modelName := strings.TrimSpace(requestModel); modelName != "" {
		return modelName
	}
	if endpointID := strings.TrimSpace(global.GVA_CONFIG.provider_model_placeholder); endpointID != "" {
		return endpointID
	}
	if modelName := strings.TrimSpace(global.GVA_CONFIG.provider_model_placeholder); modelName != "" {
		return modelName
	}
	return defaultAISiteprovider_model_placeholder
}

func (s *AISiteService) buildDefaultInstructions(req systemReq.AISiteGenerateRequest) string {
	var builder strings.Builder
	builder.WriteString("你是资深网站策划与建站顾问，需要输出可直接用于网站设计与页面生成的中文方案。")
	if v := strings.TrimSpace(req.BusinessType); v != "" {
		builder.WriteString("\n业务类型：" + v)
	}
	if v := strings.TrimSpace(req.TargetUsers); v != "" {
		builder.WriteString("\n目标用户：" + v)
	}
	if len(req.PageRequirements) > 0 {
		builder.WriteString("\n核心页面：" + strings.Join(compactStrings(req.PageRequirements), "、"))
	}
	if len(req.StyleRequirements) > 0 {
		builder.WriteString("\n风格要求：" + strings.Join(compactStrings(req.StyleRequirements), "、"))
	}
	if v := strings.TrimSpace(req.ExtraRequirements); v != "" {
		builder.WriteString("\n额外要求：" + v)
	}
	builder.WriteString("\n显式约束优先：如果输入内容中包含公司信息、页面结构要求、版块数量要求、首屏形式、视觉偏好、内容模块要求、转化动作等显式约束，生成 schema 和 HTML 时必须优先使用这些用户输入约束，不要用参考 URL 或模型推测信息覆盖。")
	builder.WriteString("\n风格差异化：不要默认输出同一种蓝白商务模板。应根据业务类型、风格标签、图片风格、动效风格、页面切换动画主动拉开差异。")
	builder.WriteString("\n结构落地：如果需求明确写了轮播图、固定板块数量、卡片列表、步骤模块、表单或六大模块介绍公司，schema 和 HTML 必须直接落到这些结构上，不能改写成泛化的段落说明。")
	builder.WriteString("\n图片策略：如果页面需要轮播图、案例图、产品图、场景图或首屏视觉图，必须优先选择与业务类型、行业关键词、产品/服务和目标使用场景高度匹配的公开可访问真实图片 URL；先选行业实物/服务现场/真实应用场景图，其次才选相邻场景图，禁止随便使用通用办公照、抽象科技图、风景图、人物摆拍或与行业无关的图片凑数。图片 URL 必须是浏览器可直接展示的 HTTPS 图片直链，不能是搜索结果页、网页详情页、需要登录/鉴权、防盗链、临时签名、可能过期或禁止跨站展示的链接。")
	builder.WriteString("\n请输出 JSON，对外层结构严格使用 {\"schema\":{...},\"indexHtml\":\"...\"}。schema 里放页面结构化配置，indexHtml 放完整可预览单文件 HTML。不要输出 markdown，不要输出解释。")
	return builder.String()
}

func (s *AISiteService) buildSchemaInstructions(req systemReq.AISiteGenerateRequest) string {
	instructions := strings.TrimSpace(req.SystemPrompt)
	if instructions == "" {
		instructions = s.buildDefaultInstructions(req)
	}
	return instructions + "\n你现在只需要输出 schema，不要输出 HTML。" +
		"\n【硬性格式约束】" +
		"\n1) 只输出一个 JSON 对象；禁止输出 markdown、代码块、注释、解释文本。" +
		"\n2) 第一字符必须是 { ，最后一个字符必须是 } 。" +
		"\n3) 外层结构严格固定为 {\"schema\":{...}}，不要增加其它外层字段。" +
		"\n4) 所有 key 必须使用双引号；禁止尾逗号；禁止不闭合括号。" +
		"\n5) 不要输出任何示例说明、注意事项、'以下是' 等自然语言。" +
		"\n【内容约束：只允许下面这套字段，不要新增字段，不要省略必填字段】" +
		"\n- 顶层只允许：version, siteInfo, themeConfig, assets, navigation, sections" +
		"\n- version 必须等于 \"2.0.0\"" +
		"\n- siteInfo 只允许：siteName, siteDesc, siteKeywords, contact" +
		"\n- contact 只允许：phone, email, address" +
		"\n- themeConfig 只允许：colors, typography, spacing, layout" +
		"\n- colors 只允许：primary, accent, text, bg" +
		"\n- assets 只允许：icons, images" +
		"\n- assets.images 允许保存公开可访问的图片 URL 或图片 URL 数组，key 可按 sectionId、模块名或用途命名；如果需求涉及轮播图、产品图、案例图、场景图，至少预留 3 张真实图片资源，不要输出占位图" +
		"\n- 图片 URL 必须是浏览器可直接加载展示的 HTTPS 图片直链，优先使用稳定图片 CDN 或公开素材图片直链；禁止输出搜索结果页、网页详情页、带跳转的页面 URL、需要登录/鉴权、防盗链、临时签名、可能过期或禁止跨站展示的链接；禁止输出无法确定可访问性的伪造 URL" +
		"\n- 图片选取必须按行业匹配优先级执行：1) 与 business_type / 行业关键词直接对应的产品实物、服务现场、门店/工厂/设备/案例场景图；2) 与目标用户和使用场景高度相关的场景图；3) 只在没有直接行业图时才使用相邻行业图片。禁止使用与业务无关的通用办公、会议、城市风景、抽象科技背景、随机人物图或纯装饰图" +
		"\n- 每个图片 URL 对应的画面语义必须能解释它服务哪个 section，例如产品图服务 products，案例现场图服务 cases，真实场景图服务 hero/solution；图片主题必须和该 section 的标题、业务文案、目标用户一致，不要为了填满数量随机找图" +
		"\n- navigation 只允许：items；items[*] 只允许：text, link" +
		"\n- sections 必须是非空数组，且必须严格承接 PRD / 原始需求里的页面结构；不要再固定写成通用的 7 段模板" +
		"\n- 如果用户明确要求首页顶部轮播图，首页首屏必须使用真实轮播结构，不要用静态 hero 替代；如需轮播，至少保留 3 个独立 slide/帧数据" +
		"\n- 如果用户明确要求六大模块介绍公司，必须输出 6 个彼此独立、可识别的模块，可以放在一个 section 内的 6 个 elements，也可以拆成 6 个 section，但不能压缩成 1 段泛化文案" +
		"\n- 如果用户明确要求固定数量的板块/卡片/步骤/卖点，则必须按用户指定数量输出对应数量的独立 elements 或 sections，不受默认数量限制" +
		"\n- 每个 section 只允许：id, type, name, title, content, style, elements；不要输出多余字段" +
		"\n- section.id 必须使用短横线风格英文标识，优先复用用户显式要求的语义，例如 home, products, cases, join, about, contact, footer 或其他更贴合业务的 id" +
		"\n- 每个 section 必须包含 content, style, elements；elements 至少 1 项；数量应跟随 PRD 的结构要求，不要机械限制为 1 到 2 项" +
		"\n- 不要把一个 section 拆成很多重复 card；也不要把明确要求的多模块结构合并成一个 card-group 占位元素" +
		"\n- elements[*] 只允许：elementId, kind, content, link, style" +
		"\n- 只要页面里存在可点击卡片、产品卡片、案例卡片、优势卡片、联系方式卡片，每一张 card 都必须拆成独立 element，禁止把多张 card 合并成一个 card-group/card-list/gallery 占位元素" +
		"\n- card 类 element 的 elementId 必须可定位到单卡，例如：product-card-1、product-card-2、case-card-1、feature-card-1" +
		"\n- card 类 element 的 content 必须包含该单张卡片自身可编辑的数据，不要只写“3张卡片展示”这类概述文本" +
		"\n- 如果一个 section 有 3 张产品卡，就输出 3 个独立 elements；如果有 3 个案例，就输出 3 个独立 elements" +
		"\n- 禁止使用 kind=card-group、kind=card-list、kind=gallery 这类聚合占位节点来代替单卡元素" +
		"\n- link 只允许：href, target, unbind；target 只允许 _self 或 _blank" +
		"\n- 不要输出空对象占位字段，除非该字段是必填字段；但必填字段不能缺失" +
		"\n- backgroundImage 优先输出空字符串，不要输出 url(...)、@assets/...、渐变表达式等复杂值" +
		"\n- icon.value 优先输出空字符串，不要输出大段 svg 文本" +
		"\n- 所有字符串保持简短，避免超长描述；每段文案尽量控制在 30 个中文字符以内" +
		"\n- 如果输入 PRD 或用户原始信息中包含公司信息、页面结构要求、版块数量要求、首屏形式、视觉偏好、内容模块要求、转化动作等显式约束，schema 中对应字段必须优先使用这些用户输入约束；不得用参考 URL 或模型推测信息覆盖" +
		"\n- themeConfig 和 section/style 需要明显体现行业风格，不要默认都写成蓝白商务；工业/设备类要更简约硬朗，科技类要更有层次，运营/数据类要更突出数据感，宠物/生活方式类要更温暖柔和" +
		"\n- 如果 PRD 中明确写了页面切换动画、滚动进入动画、轮播切换动画、悬停交互动效，也要在 themeConfig / section style / element style 中体现出可落地的参数或命名，不要空泛描述" +
		"\n- 严禁输出 floating、floating-cta、sticky、sidebar、popup、modal、drawer、toast、banner-extra 等额外区块" +
		"\n【输出模板（字段名必须一致）】" +
		"\n{\"schema\":{\"version\":\"2.0.0\",\"siteInfo\":{\"siteName\":\"...\",\"siteDesc\":\"...\",\"siteKeywords\":[\"...\"],\"contact\":{\"phone\":\"...\",\"email\":\"...\",\"address\":\"...\"}},\"themeConfig\":{\"colors\":{\"primary\":\"#1B2B4B\",\"accent\":\"#FF6B35\",\"text\":\"#333333\",\"bg\":\"#FFFFFF\"},\"typography\":{\"fontFamily\":\"PingFang SC, Microsoft YaHei, sans-serif\",\"h1\":{\"fontSize\":48,\"fontWeight\":700,\"lineHeight\":1.2}},\"spacing\":{\"unit\":8,\"sectionY\":80},\"layout\":{\"contentMaxWidth\":1200}},\"assets\":{\"icons\":{},\"images\":{}},\"navigation\":{\"items\":[{\"text\":\"首页\",\"link\":\"#home\"}]},\"sections\":[{\"id\":\"home\",\"type\":\"hero\",\"name\":\"首屏\",\"title\":\"...\",\"content\":{\"title\":\"...\",\"subtitle\":\"...\"},\"style\":{\"backgroundColor\":\"transparent\",\"backgroundImage\":\"\",\"textColor\":\"#111827\",\"margin\":{\"top\":0,\"right\":0,\"bottom\":0,\"left\":0},\"padding\":{\"top\":0,\"right\":0,\"bottom\":0,\"left\":0}},\"elements\":[{\"elementId\":\"home-title\",\"kind\":\"text\",\"content\":{\"text\":\"...\"},\"link\":{\"href\":\"#home\",\"target\":\"_self\",\"unbind\":false},\"style\":{\"fontFamily\":\"default\",\"fontSize\":18,\"lineHeight\":1.56,\"letterSpacing\":0,\"fontWeight\":700,\"fontStyle\":\"normal\",\"textDecoration\":\"none\",\"textAlign\":\"left\",\"textColor\":\"#111827\",\"backgroundColor\":\"transparent\",\"backgroundImage\":\"\",\"margin\":{\"top\":0,\"right\":0,\"bottom\":0,\"left\":0},\"padding\":{\"top\":0,\"right\":0,\"bottom\":0,\"left\":0},\"border\":{\"width\":0,\"style\":\"solid\",\"color\":\"transparent\",\"radius\":0},\"icon\":{\"enabled\":false,\"type\":\"svg\",\"value\":\"\",\"size\":16,\"color\":\"#111827\",\"position\":\"left\",\"gap\":8}}}]}]}}" +
		"\n【单页链接约束】" +
		"\n- 允许锚点链接（如 #home, #products, #contact）；禁止输出绝对路由（如 /products）。" +
		"\n【禁用项】" +
		"\n- 不要生成 cookie 横幅、隐私政策同意勾选、服务条款、网站地图、隐私弹窗等通用合规模板内容，除非用户明确要求。"
}

func (s *AISiteService) buildHTMLInstructions(req systemReq.AISiteGenerateRequest) string {
	instructions := strings.TrimSpace(req.SystemPrompt)
	if instructions == "" {
		instructions = s.buildDefaultInstructions(req)
	}
	return instructions + "\n你现在只需要输出完整 index.html，不要输出 JSON，不要输出 markdown，不要输出解释。必须严格根据给定 schema 和 PRD 生成，可直接预览，适合 PC 和移动端，文本可检索，招商转化强，SOP 清楚。不要额外生成 cookie 横幅、隐私政策同意勾选、服务条款、网站地图、隐私弹窗等与当前官网无关的合规模板内容，除非 schema 明确要求。所有 href 必须是可用链接：站内锚点只能指向真实存在的 section id，禁止输出 #!、#、javascript:void(0)、空 href 等占位链接；隐私政策、Cookie、服务条款这类非必要页脚链接不要输出，除非 schema 明确要求。严禁输出任何外链脚本、外链样式、外链字体、外链视频、外部 iframe；图片除外，允许并鼓励使用公开可访问的真实图片 URL，只能用于 <img>、<source> 或受控的 CSS background-image。图片必须与业务类型、行业关键词、产品/服务和目标使用场景高度匹配，优先使用行业实物、服务现场、真实应用场景或案例现场图；找不到直接行业图时才可使用相邻场景图。图片 URL 必须是浏览器可直接展示的 HTTPS 图片直链，不能是搜索结果页、网页详情页、需要登录/鉴权、防盗链、临时签名、可能过期或禁止跨站展示的链接；如果无法确信某张图片可访问且贴合主题，就不要使用它。图标必须优先从 iconsMap.json 读取并匹配，使用固定前缀 " + iconsMapBaseURL + " + 文件名 组合成完整 URL，例如 `https://image.personality.hetuntech.cn/iconfont_19238_white_png/002_34452758_business-icon-Big-promotion.png`；这些图标都是白色图标，凡是使用图标的地方，图标所在容器背景必须是深色、品牌色、渐变深色或其他非白色背景，禁止把白色图标放在白底或接近白底上。选择时优先挑与业务语义最接近的图标，不要随机挑图标凑数，不要脱离 iconsMap.json 自行臆造图标文件名。所有样式必须写在单个内联 <style> 中，交互脚本必须写在页面底部单个内联 <script> 中，图标请使用纯 CSS、Unicode 字符、内联 SVG，或来自 iconsMap.json 的公开图标 URL。必须输出从 <!DOCTYPE html> 开始到 </html> 结束的完整文档，禁止省略 </body>、</html>、</script> 等收尾标签。页面结构必须严格承接 schema、PRD 和用户显式约束，尤其是页面区块数量、首屏形式、轮播/卡片/列表/表单等结构要求。若需求要求顶部轮播图，首页首屏必须是可自动播放或可切换的真实轮播，且每一帧都应配相关图片，不得用静态 hero 伪装；若需求要求六大模块介绍公司，必须把六个模块明显呈现出来，不得合并成单段文案。优先控制页面在单文件可完成的范围内，避免为了堆砌复杂装饰导致输出被截断。风格上必须跟随 PRD 里的风格标签、主色/辅色、图片风格、动效风格和页面切换动画，不要所有项目都生成同一种蓝白模板。"
}

func (s *AISiteService) buildHTMLPrompt(req systemReq.AISiteGenerateRequest, schemaText string) string {
	var builder strings.Builder
	builder.WriteString("请根据下面的原始需求、PRD 和 schema 生成完整单文件官网 HTML。")
	builder.WriteString("\n原始需求/PRD 优先级高于泛化模板；如果其中明确要求顶部轮播图、六大模块介绍公司、某种主题色或动效风格，请直接落地，不要自动回退到常见蓝白商务风。")
	if iconsMapContent, err := s.loadIconsMapContent(); err == nil {
		builder.WriteString("\n\niconsMap.json 图标 JSON 数据如下，优先从这里选择图标并用固定前缀组合成完整 URL：\n")
		builder.WriteString(iconsMapContent)
		builder.WriteString("\n\n图标 URL 规则：完整地址 = ")
		builder.WriteString(iconsMapBaseURL)
		builder.WriteString("+ 文件名。例如：")
		builder.WriteString(iconsMapBaseURL)
		builder.WriteString("002_34452758_business-icon-Big-promotion.png")
	}
	builder.WriteString("\n要求：1. 只输出 HTML；2. 内联 style 和必要 script；3. 所有 schema 中的重要业务文本都要落到 HTML；4. 页面需与 schema 结构一致；5. 不允许任何外链脚本、外链样式、外链字体、外链视频、外部 iframe；图片除外，允许使用公开可访问的真实图片 URL，并优先用于轮播图、首屏大图、案例图、产品图和场景图；图片必须先按行业和业务场景匹配，优先选择行业实物、服务现场、真实应用场景、案例现场图，禁止随机使用通用办公、抽象科技、风景、无关人物或纯装饰图片；6. 图片 URL 必须是可直接展示的 HTTPS 图片直链，不能是网页/搜索结果/重定向/鉴权/防盗链/临时签名/可能过期链接，且图片主题必须符合所在区块标题和业务文案；7. 图标若来自 iconsMap.json，必须视为白色图标，所在背景必须不是白色；8. 必须完整闭合所有标签并以 </html> 结束；9. 优先保证页面完整可用，不要为了复杂花哨效果牺牲输出完整性；10. 所有站内锚点链接 href=\"#...\" 只能引用 schema 中已存在的 section.id（以及页面里真实存在的 id），禁止臆造新锚点（例如 #cooperation 这类 schema 未定义 id），禁止输出 #!、#、javascript:void(0)、空 href 等占位链接；11. 必须优先使用 schema.elements[*].style 与 section.style 渲染字体、字号、行高、字间距、文字颜色、背景色、背景图、内外边距、边框、图标；12. 风格必须明显分行业分场景，不要所有项目都渲染成同一套模板；13. 如果 schema 表达了轮播图、六大模块、页面切换动画、滚动进入动画、卡片切换或分屏介绍，请在 HTML 中实现对应的交互和视觉节奏，而不是静态堆叠；14. 如果有轮播图，必须至少渲染 3 张相关图片，并支持自动播放或手动切换。")
	if prompt := strings.TrimSpace(req.Prompt); prompt != "" {
		builder.WriteString("\n\n原始需求与 PRD：\n")
		builder.WriteString(prompt)
	}
	builder.WriteString("\n\nschema 如下：\n")
	builder.WriteString(schemaText)
	return builder.String()
}

func (s *AISiteService) buildHTMLBlueprintPrompt(req systemReq.AISiteGenerateRequest, schemaText string) string {
	var builder strings.Builder
	builder.WriteString("请基于完整 PRD 和 schema 输出一份官网 HTML 实现蓝图。")
	builder.WriteString("\n蓝图用途：后续会按 section 分批生成 HTML 片段，不能再读取完整 PRD，所以这里必须总结清楚整体创意方向。")
	builder.WriteString("\n必须包含：整体视觉概念、信息架构、导航策略、全局布局节奏、色彩和字体策略、图片/图标策略、交互动效、每个 section 的设计意图和关键内容、跨 section 的一致性约束。")
	builder.WriteString("\n不要指定固定模板；只有 PRD 或 schema 明确要求的导航、内容、section 才固定，其余允许自由设计。")
	builder.WriteString("\n输出应简洁，优先结构化条目，控制在可传递给后续批次的长度内。")
	if prompt := strings.TrimSpace(req.Prompt); prompt != "" {
		builder.WriteString("\n\n完整 PRD：\n")
		builder.WriteString(prompt)
	}
	builder.WriteString("\n\nschema：\n")
	builder.WriteString(schemaText)
	return builder.String()
}

func buildHTMLImplementationContract(schema map[string]any) string {
	schema = unwrapWebsiteSchemaRoot(schema)
	sections := schemaSections(schema)
	type sectionContract struct {
		ID       string   `json:"id"`
		Type     string   `json:"type,omitempty"`
		Name     string   `json:"name,omitempty"`
		Title    string   `json:"title,omitempty"`
		Classes  []string `json:"classes,omitempty"`
		Children []string `json:"children,omitempty"`
	}

	contract := map[string]any{
		"siteInfo":    schema["siteInfo"],
		"themeConfig": schema["themeConfig"],
		"navigation":  schema["navigation"],
		"layout": map[string]any{
			"root":            "site-root",
			"section":         "section",
			"container":       "container",
			"card":            "card",
			"button":          "btn",
			"buttonPrimary":   "btn btn-primary",
			"buttonSecondary": "btn btn-secondary",
		},
		"hooks": map[string]any{
			"navToggle":     "navToggle",
			"navMenu":       "navMenu",
			"carouselRoot":  "data-carousel",
			"carouselSlide": "data-slide",
			"countUp":       "data-count",
			"contactForm":   "consultForm",
			"successModal":  "successModal",
			"closeModal":    "closeModal",
		},
	}
	sectionContracts := make([]sectionContract, 0, len(sections))
	for _, section := range sections {
		id := strings.TrimSpace(stringValue(section["id"]))
		if id == "" {
			continue
		}
		sectionContracts = append(sectionContracts, sectionContract{
			ID:      id,
			Type:    strings.TrimSpace(stringValue(section["type"])),
			Name:    strings.TrimSpace(stringValue(section["name"])),
			Title:   strings.TrimSpace(stringValue(section["title"])),
			Classes: []string{"section", "section-" + id},
		})
	}
	contract["sections"] = sectionContracts
	data, err := json.MarshalIndent(contract, "", "  ")
	if err != nil {
		return "{}"
	}
	return string(data)
}

func (s *AISiteService) buildHTMLBaseCSSPrompt(req systemReq.AISiteGenerateRequest, contract, blueprint string) string {
	var builder strings.Builder
	builder.WriteString("请根据设计蓝图和页面契约生成官网全局 CSS。只输出 CSS，不要输出 <style> 标签。")
	builder.WriteString("\n要求：包含 reset、导航、容器、按钮、表单、卡片、轮播、响应式断点、滚动进入动画基础类。")
	builder.WriteString("\n禁止 @import、外链字体、外链样式。")
	builder.WriteString("\n必须严格匹配页面契约中的 class 和 hook 名称，不能另造一套命名。")
	builder.WriteString("\n页面契约：\n")
	builder.WriteString(contract)
	if blueprint = strings.TrimSpace(blueprint); blueprint != "" {
		builder.WriteString("\n\n设计蓝图：\n")
		builder.WriteString(blueprint)
	}
	return builder.String()
}

func (s *AISiteService) buildHTMLSectionBatchInstructions(req systemReq.AISiteGenerateRequest) string {
	instructions := strings.TrimSpace(req.SystemPrompt)
	if instructions == "" {
		instructions = s.buildDefaultInstructions(req)
	}
	return instructions + "\n你现在只输出 HTML 片段，不要输出完整文档、head、body、style、script、markdown 或解释。每个 section 必须使用 schema 中对应 id，例如 <section id=\"products\" class=\"section section-products\">。片段必须语义化、可直接插入 <main>，所有标签必须完整闭合。禁止外链脚本、外链样式、iframe、video。不要输出 style 属性；所有视觉样式必须依赖契约中的 class 由全局 CSS 承担。图片可以使用 HTTPS 直链。页面色彩必须更丰富，至少形成主色、辅色、强调色、浅背景层和卡片层次，不要把全站渲染成单一蓝白扁平风。若需要在 script 中引用导航高度或其它 CSS 变量，必须先通过 getComputedStyle(document.documentElement) 读取成数值后再参与运算，禁止直接写成 var(--xxx) 这样的非法 JS 表达式。"
}

func (s *AISiteService) buildHTMLSectionBatchPrompt(req systemReq.AISiteGenerateRequest, schema map[string]any, blueprint, contract string, sections []map[string]any, start, end int) string {
	var builder strings.Builder
	builder.WriteString("请为下面这批 schema.sections 生成 HTML 片段。")
	builder.WriteString(fmt.Sprintf("\n当前批次 section 范围：%d-%d。只输出这些 section，不要输出其它 section。", start+1, end))
	builder.WriteString("\n站内链接 href 只能指向 schema 中存在的 section id。")
	builder.WriteString("\n所有 section 必须遵守页面契约中的 class、hook、id 规则，不要自造新的结构命名。")
	builder.WriteString("\n你可以自由设计这批 section 的 HTML 结构和细节，但必须遵守设计蓝图和当前 schema；不要使用固定模板化布局，除非 schema/蓝图明确要求。")
	builder.WriteString("\n如果当前批次包含 contact、consult、form、咨询、留资、表单等 section，必须输出真实 <form id=\"consultForm\"> 节点，并把所有 input/textarea/select/button 放在 form 内；提交按钮必须是 <button type=\"submit\">，不能用 <a> 伪装。")
	if blueprint = strings.TrimSpace(blueprint); blueprint != "" {
		builder.WriteString("\n\n设计蓝图：\n")
		builder.WriteString(blueprint)
	}
	builder.WriteString("\n\n页面契约：\n")
	builder.WriteString(contract)
	siteInfo := map[string]any{}
	if value, ok := schema["siteInfo"].(map[string]any); ok {
		siteInfo = value
	}
	navigation := map[string]any{}
	if value, ok := schema["navigation"].(map[string]any); ok {
		navigation = value
	}
	payload := map[string]any{
		"siteInfo":   siteInfo,
		"navigation": navigation,
		"sections":   sections,
	}
	if data, err := json.MarshalIndent(payload, "", "  "); err == nil {
		builder.WriteString("\n\n本批 schema：\n")
		builder.Write(data)
	}
	return builder.String()
}

func schemaSections(schema map[string]any) []map[string]any {
	schema = unwrapWebsiteSchemaRoot(schema)
	rawSections, ok := schema["sections"].([]any)
	if !ok {
		return nil
	}
	sections := make([]map[string]any, 0, len(rawSections))
	for _, raw := range rawSections {
		section, ok := raw.(map[string]any)
		if ok {
			sections = append(sections, section)
		}
	}
	return sections
}

func resolveHTMLBatchMaxOutputTokens(maxOutputTokens int64) int64 {
	if maxOutputTokens <= 0 {
		return aiSiteHTMLBatchMaxOutputTokens
	}
	return minInt64(maxOutputTokens, aiSiteHTMLBatchMaxOutputTokens)
}

func sanitizeGeneratedCSS(css string) string {
	css = strings.TrimSpace(css)
	css = strings.TrimPrefix(css, "```css")
	css = strings.TrimPrefix(css, "```")
	css = strings.TrimSuffix(css, "```")
	css = strings.ReplaceAll(css, "</style>", "")
	css = strings.ReplaceAll(css, "<style>", "")
	return strings.TrimSpace(css)
}

func sanitizeHTMLFragment(fragment string) string {
	fragment = strings.TrimSpace(fragment)
	fragment = strings.TrimPrefix(fragment, "```html")
	fragment = strings.TrimPrefix(fragment, "```")
	fragment = strings.TrimSuffix(fragment, "```")
	lower := strings.ToLower(fragment)
	if strings.Contains(lower, "<body") {
		if bodyContent := extractTagInnerHTML(fragment, "body"); bodyContent != "" {
			fragment = bodyContent
		}
	}
	fragment = regexp.MustCompile(`(?is)<!doctype[^>]*>`).ReplaceAllString(fragment, "")
	fragment = regexp.MustCompile(`(?is)</?html[^>]*>`).ReplaceAllString(fragment, "")
	fragment = regexp.MustCompile(`(?is)<head[^>]*>.*?</head>`).ReplaceAllString(fragment, "")
	fragment = regexp.MustCompile(`(?is)<(?:nav|header)\b[^>]*(?:id\s*=\s*["']navigation["'][^>]*)?>.*?</(?:nav|header)>`).ReplaceAllString(fragment, "")
	fragment = regexp.MustCompile(`(?is)</?body[^>]*>`).ReplaceAllString(fragment, "")
	fragment = regexp.MustCompile(`(?is)<style[^>]*>.*?</style>`).ReplaceAllString(fragment, "")
	fragment = regexp.MustCompile(`(?is)<script[^>]*>.*?</script>`).ReplaceAllString(fragment, "")
	return strings.TrimSpace(fragment)
}

func extractTagInnerHTML(input, tag string) string {
	lower := strings.ToLower(input)
	start := strings.Index(lower, "<"+tag)
	if start < 0 {
		return ""
	}
	openEnd := strings.Index(lower[start:], ">")
	if openEnd < 0 {
		return ""
	}
	contentStart := start + openEnd + 1
	end := strings.LastIndex(lower, "</"+tag+">")
	if end <= contentStart {
		return ""
	}
	return input[contentStart:end]
}

func composeWebsiteHTMLDocument(schema map[string]any, css, script, body string) string {
	schema = unwrapWebsiteSchemaRoot(schema)
	siteName := "AI 生成官网"
	siteDesc := ""
	if siteInfo, ok := schema["siteInfo"].(map[string]any); ok {
		if value := strings.TrimSpace(stringValue(siteInfo["siteName"])); value != "" {
			siteName = value
		}
		siteDesc = strings.TrimSpace(stringValue(siteInfo["siteDesc"]))
	}

	var builder strings.Builder
	builder.WriteString("<!DOCTYPE html>\n<html lang=\"zh-CN\">\n<head>\n")
	builder.WriteString("  <meta charset=\"UTF-8\">\n")
	builder.WriteString("  <meta name=\"viewport\" content=\"width=device-width, initial-scale=1.0\">\n")
	builder.WriteString("  <title>")
	builder.WriteString(stdhtml.EscapeString(siteName))
	builder.WriteString("</title>\n")
	if siteDesc != "" {
		builder.WriteString("  <meta name=\"description\" content=\"")
		builder.WriteString(stdhtml.EscapeString(siteDesc))
		builder.WriteString("\">\n")
	}
	builder.WriteString("  <style>\n")
	builder.WriteString(defaultGeneratedWebsiteCSS())
	builder.WriteString("\n")
	builder.WriteString(css)
	builder.WriteString("\n")
	builder.WriteString(generatedWebsiteRecoveryCSS())
	builder.WriteString("\n")
	builder.WriteString(generatedWebsiteClassBridgeCSS())
	builder.WriteString("\n")
	builder.WriteString(generatedWebsiteCommonPatternCSS())
	builder.WriteString("\n")
	builder.WriteString(generatedWebsiteRichColorCSS())
	builder.WriteString("\n  </style>\n</head>\n<body>\n")
	builder.WriteString(composeWebsiteNavigation(schema))
	builder.WriteString("\n<main>\n")
	builder.WriteString(body)
	builder.WriteString("\n</main>\n")
	builder.WriteString(`<div id="successModal" class="success-modal" aria-hidden="true"><div class="success-modal-panel"><button id="closeModal" class="success-modal-close" type="button" aria-label="关闭">×</button><div class="success-modal-body"><h3>提交成功</h3><p>我们的客户经理会尽快与您联系。</p></div></div></div>`)
	builder.WriteString(script)
	builder.WriteString("\n</body>\n</html>")
	return builder.String()
}

func composeWebsiteNavigation(schema map[string]any) string {
	navigation, _ := schema["navigation"].(map[string]any)
	items := extractNavigationItems(navigation)
	var builder strings.Builder
	builder.WriteString("<nav id=\"navigation\" class=\"site-nav\"><div class=\"nav-inner\"><a class=\"nav-logo\" href=\"#home\">")
	if siteInfo, ok := schema["siteInfo"].(map[string]any); ok {
		builder.WriteString(stdhtml.EscapeString(defaultString(stringValue(siteInfo["siteName"]), "官网")))
	} else {
		builder.WriteString("官网")
	}
	builder.WriteString("</a><div class=\"nav-links\" id=\"navMenu\">")
	for _, raw := range items {
		item, ok := raw.(map[string]any)
		if !ok {
			continue
		}
		text := strings.TrimSpace(stringValue(item["text"]))
		link := normalizeSinglePageLink(stringValue(item["link"]))
		if text == "" || link == "" {
			continue
		}
		builder.WriteString("<a href=\"")
		builder.WriteString(stdhtml.EscapeString(link))
		builder.WriteString("\">")
		builder.WriteString(stdhtml.EscapeString(text))
		builder.WriteString("</a>")
	}
	builder.WriteString("</div><button id=\"navToggle\" class=\"nav-toggle\" type=\"button\" aria-label=\"切换导航\">☰</button></div></nav>")
	return builder.String()
}

func defaultString(value, fallback string) string {
	if strings.TrimSpace(value) == "" {
		return fallback
	}
	return value
}

func defaultGeneratedWebsiteCSS() string {
	return `*{box-sizing:border-box}html{scroll-behavior:smooth}body{margin:0;font-family:PingFang SC,Microsoft YaHei,sans-serif;color:#1f2937;background:#fff;line-height:1.6}.site-nav{position:sticky;top:0;z-index:1000;background:rgba(255,255,255,.94);backdrop-filter:blur(12px);border-bottom:1px solid #e5e7eb}.nav-inner{max-width:1200px;margin:0 auto;min-height:68px;padding:0 24px;display:flex;align-items:center;justify-content:space-between;gap:24px;position:relative}.nav-logo{font-weight:800;color:#111827;text-decoration:none}.nav-links{display:flex;gap:24px;align-items:center}.nav-links a{color:#374151;text-decoration:none;font-weight:600}.nav-toggle{display:none;border:0;background:#111827;color:#fff;border-radius:6px;width:40px;height:36px}main section{scroll-margin-top:84px}.container{max-width:1200px;margin:0 auto;padding:0 24px}.btn,button[type=submit]{display:inline-flex;align-items:center;justify-content:center;min-height:44px;padding:10px 22px;border-radius:8px;border:0;background:#165DFF;color:#fff;font-weight:700;text-decoration:none;cursor:pointer}.btn-secondary{background:#fff;color:#165DFF;border:1px solid #165DFF}.card{border:1px solid #e5e7eb;border-radius:8px;background:#fff;padding:24px}.grid{display:grid;gap:24px}.fade-in-up{opacity:0;transform:translateY(18px);transition:opacity .5s ease,transform .5s ease}.fade-in-up.active{opacity:1;transform:translateY(0)}img{max-width:100%;height:auto;display:block}form{display:grid;gap:16px}input,textarea,select{width:100%;min-height:44px;border:1px solid #d1d5db;border-radius:8px;padding:10px 12px;font:inherit}.success-modal{position:fixed;inset:0;display:none;align-items:center;justify-content:center;background:rgba(17,24,39,.45);z-index:2000;padding:24px}.success-modal.show{display:flex}.success-modal-panel{position:relative;width:min(420px,100%);background:#fff;border-radius:12px;padding:32px;box-shadow:0 20px 60px rgba(0,0,0,.18)}.success-modal-close{position:absolute;top:12px;right:12px;width:32px;height:32px;border-radius:50%;border:0;background:#f3f4f6;color:#111827;font-size:20px;line-height:1;cursor:pointer}.success-modal-body h3{margin:0 0 12px;font-size:24px;color:#111827}.success-modal-body p{margin:0;color:#4b5563;line-height:1.7}@media(max-width:768px){.nav-links{display:none;position:absolute;left:0;right:0;top:68px;background:#fff;padding:16px 24px;flex-direction:column;align-items:flex-start;border-bottom:1px solid #e5e7eb}.nav-links.active{display:flex}.nav-toggle{display:inline-flex;align-items:center;justify-content:center}.nav-inner{padding:0 16px}.container{padding:0 16px}}`
}

func generatedWebsiteRecoveryCSS() string {
	return `body{overflow-x:hidden;transition:opacity .18s ease,transform .18s ease}body.page-transitioning main{opacity:0;transform:translateY(10px)}.site-nav{position:sticky!important;top:0!important;background:rgba(255,255,255,.96)!important;box-shadow:0 1px 16px rgba(15,23,42,.08);z-index:1200}.site-nav .nav-logo{color:#111827!important}.site-nav .nav-links a{color:#1f2937!important}.site-nav .nav-toggle{color:#fff!important}.section{position:relative!important;padding:80px 0!important}.section-header:not(section),.section-header-group,.section-title{position:static!important;text-align:center;margin:0 auto 48px!important}.section-header:not(section) h2,.section-header-group h2,.section-title{font-size:36px;line-height:1.2;color:#111827;margin:0 0 16px!important}.section-divider,.section-title-divider{display:block;width:56px;height:4px;border-radius:999px;background:#ff7d00;margin:0 auto 16px}.section-intro{max-width:760px;margin:0 auto;color:#4b5563;text-align:center}section#header{display:none!important}.section-home{min-height:calc(100vh - 68px);padding:0!important;background:linear-gradient(135deg,#165dff,#4080ff)!important;color:#fff;overflow:hidden}.hero-content{position:relative;min-height:calc(100vh - 68px);display:grid;align-items:center}.hero-carousel{position:absolute;inset:0;z-index:0}.hero-carousel-track,.hero-carousel-slide{height:100%}.hero-carousel-slide{position:absolute;inset:0;opacity:0;visibility:hidden;transition:opacity .5s ease}.hero-carousel-slide.active{opacity:1;visibility:visible;position:absolute}.hero-carousel-bg{width:100%;height:100%;object-fit:cover}.hero-carousel-overlay{position:absolute;inset:0;background:linear-gradient(90deg,rgba(22,93,255,.88),rgba(22,93,255,.46))}.hero-carousel-caption{position:absolute;left:max(24px,calc((100vw - 1200px)/2 + 24px));bottom:120px;max-width:560px;z-index:2}.hero-carousel-title{font-size:48px;color:#fff;margin:0 0 16px}.hero-carousel-desc{font-size:20px;color:rgba(255,255,255,.92);margin:0 0 28px}.hero-carousel-arrow{position:absolute;top:50%;z-index:5;width:48px;height:48px;border-radius:50%;background:rgba(255,255,255,.88);color:#165dff;display:grid;place-items:center}.hero-carousel-arrow-prev{left:24px}.hero-carousel-arrow-next{right:24px}.hero-carousel-dots{position:absolute;left:50%;bottom:36px;transform:translateX(-50%);display:flex;gap:10px;z-index:5}.hero-carousel-dot{width:10px;height:10px;border-radius:999px;background:rgba(255,255,255,.45)}.hero-carousel-dot.active{width:32px;background:#fff}.hero-main{position:relative;z-index:3;max-width:1200px;margin:0 auto;padding:120px 24px 80px;color:#fff}.hero-main-title{font-size:56px;line-height:1.12;color:#fff;margin:0 0 16px}.hero-main-subtitle{font-size:22px;max-width:680px;margin:0 0 32px;color:rgba(255,255,255,.94)}.hero-main-ctas{display:flex;gap:16px;flex-wrap:wrap}.about-grid{display:grid;grid-template-columns:1fr 1.05fr;gap:56px;align-items:center}.about-image-wrapper img{width:100%;aspect-ratio:4/3;object-fit:cover;border-radius:8px}.about-intro{font-size:17px;color:#374151;margin:0 0 28px}.about-data-grid{display:grid;grid-template-columns:repeat(3,1fr);gap:16px;margin:0 0 28px}.about-data-card{text-align:center}.data-number{display:block;font-size:34px;font-weight:800;color:#165dff}.data-label{color:#4b5563}.strength-card-grid,.solutions-grid,.cases-grid{display:grid;grid-template-columns:repeat(4,minmax(0,1fr));gap:24px}.cases-grid{grid-template-columns:repeat(3,minmax(0,1fr))}.strength-intro{text-align:center;max-width:760px;margin:0 auto 36px;color:#374151}.strength-card{text-align:center}.strength-icon,.card-solution-icon{width:64px;height:64px;border-radius:16px;background:#eef4ff;display:grid;place-items:center;margin:0 auto 20px}.strength-icon svg,.card-solution-icon svg{width:34px;height:34px}.card-solution-img,.case-card-image{width:100%;aspect-ratio:16/10;object-fit:cover;border-radius:8px;margin:0 0 20px}.card-solution-title,.case-card-title,.service-timeline-title{font-size:20px;color:#111827;margin:0 0 10px}.card-solution-subtitle,.case-card-subtitle,.service-timeline-subtitle{color:#4b5563;margin:0 0 20px}.service-timeline{display:grid;grid-template-columns:repeat(4,minmax(0,1fr));gap:24px}.service-timeline-step{text-align:center}.service-timeline-step-icon{width:64px;height:64px;border-radius:50%;background:#fff;box-shadow:0 6px 20px rgba(22,93,255,.12);display:grid;place-items:center;margin:0 auto 18px}.service-timeline-step-icon svg{width:32px;height:32px}.section-cta-group,.strength-cta-wrapper{text-align:center;margin-top:36px}.contact-grid{display:grid;grid-template-columns:1.1fr .9fr;gap:40px;align-items:start}.section-contact{background:linear-gradient(135deg,#165dff,#0f3aaa)!important;color:#fff}.section-contact .section-title,.section-contact h2,.section-contact .section-intro{color:#fff}.contact-promo{text-align:center;color:#ffdebd;font-weight:700;margin:0 0 32px}.contact-form-card{background:rgba(255,255,255,.96)!important;color:#111827}.contact-info-card{color:#fff;padding:24px}.contact-info-item{display:flex;gap:12px;align-items:flex-start;margin:0 0 18px}.section-footer{background:#1b2b4b!important;color:#e5e7eb!important}.footer-grid{display:grid;grid-template-columns:1fr auto;gap:32px;align-items:start}.footer-logo{font-size:24px;font-weight:800;color:#fff}.footer-contact{margin-top:18px;display:flex;flex-wrap:wrap;gap:10px}.footer-contact-link,.footer-policy-link{color:#e5e7eb}.footer-copyright{text-align:center;border-top:1px solid rgba(255,255,255,.12);margin-top:28px;padding-top:24px;color:#cbd5e1}.mobile-floating-cta{display:none}@media(max-width:900px){.about-grid,.contact-grid{grid-template-columns:1fr}.strength-card-grid,.solutions-grid,.service-timeline,.cases-grid{grid-template-columns:repeat(2,minmax(0,1fr))}.hero-main-title{font-size:42px}.hero-carousel-caption{display:none}}@media(max-width:640px){.section{padding:56px 0!important}.strength-card-grid,.solutions-grid,.service-timeline,.cases-grid,.about-data-grid{grid-template-columns:1fr}.hero-main-title{font-size:34px}.hero-main-subtitle{font-size:18px}.hero-carousel-arrow{display:none}.mobile-floating-cta{display:block;position:fixed;left:16px;right:16px;bottom:16px;z-index:1300}.footer-grid{grid-template-columns:1fr}.footer-contact{display:grid}.site-nav .nav-links{display:none}.site-nav .nav-links.active{display:flex}}`
}

func generatedWebsiteClassBridgeCSS() string {
	return `.section-header:not(section) p,.section-subtitle{max-width:760px;margin:0 auto;color:#4b5563;text-align:center}.hero-container{position:relative;min-height:calc(100vh - 68px);display:grid;align-items:center}.hero-slide{position:absolute;inset:0;height:100%;opacity:0;visibility:hidden;transition:opacity .5s ease}.hero-slide.active{opacity:1;visibility:visible}.hero-slide-bg{width:100%;height:100%;object-fit:cover}.hero-overlay{position:absolute;inset:0;z-index:1;background:linear-gradient(90deg,rgba(22,93,255,.88),rgba(22,93,255,.46))}.hero-slide-content{position:absolute;left:max(24px,calc((100vw - 1200px)/2 + 24px));bottom:90px;max-width:560px;z-index:2}.hero-slide-title{font-size:40px;color:#fff;margin:0 0 12px}.hero-slide-subtitle{font-size:18px;color:rgba(255,255,255,.92);margin:0}.hero-title{font-size:56px;line-height:1.12;color:#fff;margin:0 0 16px}.hero-subtitle{font-size:22px;max-width:680px;margin:0 0 32px;color:rgba(255,255,255,.94)}.hero-cta-group{display:flex;gap:16px;flex-wrap:wrap}.carousel-btn{position:absolute;top:50%;z-index:5;width:48px;height:48px;border-radius:50%;background:rgba(255,255,255,.88);color:#165dff;display:grid;place-items:center}.carousel-btn-prev{left:24px}.carousel-btn-next{right:24px}.carousel-btn-prev::before{content:"‹";font-size:34px}.carousel-btn-next::before{content:"›";font-size:34px}.carousel-dot{width:10px;height:10px;border-radius:999px;background:rgba(255,255,255,.45)}.carousel-dot.active{width:32px;background:#fff}.about-split,.about-hero,.contact-grid,.contact-wrapper{display:grid;grid-template-columns:1fr 1.05fr;gap:56px;align-items:center}.about-left img,.about-media img,.about-img,.feature-grid img,.product-grid img,.timeline-items img{width:100%;aspect-ratio:4/3;object-fit:cover;border-radius:8px}.about-text{font-size:17px;color:#374151;margin:0 0 28px}.about-data-group,.about-data-grid{display:grid;grid-template-columns:repeat(3,minmax(0,1fr));gap:16px;margin:0 0 28px}.data-card-number,.data-value{display:block;font-size:34px;font-weight:800;color:#165dff}.data-card-desc,.data-label{color:#4b5563}.feature-grid,.product-grid,.products-grid,.service-steps,.timeline-items,.strength-cards{display:grid;grid-template-columns:repeat(4,minmax(0,1fr));gap:24px}.timeline-wrapper{display:grid;gap:24px}.timeline-axis{display:none}.product-card,.service-steps .card,.timeline-item,.feature-grid .card{text-align:center}.timeline-item{position:relative}.card h3{font-size:20px;color:#111827;margin:0 0 10px}.card p{color:#4b5563;margin:0 0 20px}.service-step-number{display:inline-grid;place-items:center;width:52px;height:52px;border-radius:50%;background:#165dff;color:#fff;font-weight:800;margin:0 auto 18px}.section-cta{text-align:center;margin-top:36px}.contact-form-wrapper{background:rgba(255,255,255,.96)!important;color:#111827}.contact-info-wrapper,.contact-info-col{color:#fff;padding:24px;background:rgba(255,255,255,.12)!important;border-color:rgba(255,255,255,.2)!important}.info-label,.contact-info-label{font-weight:700;min-width:88px}.btn-block{width:100%}.footer-wrapper,.footer-main{display:grid;grid-template-columns:1fr auto;gap:32px;align-items:start}.footer-brand{font-size:24px;font-weight:800;color:#fff}.footer-link,.footer-nav a{color:#e5e7eb}.section-footer .footer-content{display:flex;align-items:center;justify-content:space-between;gap:16px;flex-wrap:wrap}.section-footer .footer-logo{color:#fff;font-size:24px;font-weight:800}.section-footer .footer-copyright{margin-top:16px;text-align:center;color:#cbd5e1}@media(max-width:900px){.about-split,.about-hero,.contact-grid,.contact-wrapper{grid-template-columns:1fr}.feature-grid,.product-grid,.products-grid,.service-steps,.timeline-items,.strength-cards{grid-template-columns:repeat(2,minmax(0,1fr))}.hero-title{font-size:42px}.hero-slide-content{display:none}}@media(max-width:640px){.feature-grid,.product-grid,.products-grid,.service-steps,.timeline-items,.strength-cards,.about-data-group,.about-data-grid{grid-template-columns:1fr}.hero-title{font-size:34px}.hero-subtitle{font-size:18px}.carousel-btn{display:none}.footer-wrapper,.footer-main{grid-template-columns:1fr}.section-footer .footer-content{display:grid}}`
}

func generatedWebsiteCommonPatternCSS() string {
	return `.carousel-slides,.hero-carousel-container{position:absolute;inset:0;z-index:0}.carousel-slide,.hero-slide{position:absolute;inset:0;height:100%;opacity:0;visibility:hidden;transition:opacity .55s ease,visibility .55s ease}.carousel-slide.active,.hero-slide.active{opacity:1;visibility:visible}.carousel-slide-background,.hero-slide-bg{position:absolute;inset:0;z-index:0}.carousel-slide-background::after{content:"";position:absolute;inset:0;background:linear-gradient(90deg,rgba(15,58,140,.82),rgba(22,93,255,.48))}.carousel-slide-background img,.hero-slide img{width:100%;height:100%;object-fit:cover}.carousel-slide-content{position:relative;z-index:2;max-width:760px;min-height:calc(100vh - 68px);display:flex;flex-direction:column;justify-content:center;padding:96px 24px;color:#fff}.carousel-slide-content h1{font-size:56px;line-height:1.12;color:#fff;margin:0 0 16px}.carousel-slide-content p{font-size:22px;color:rgba(255,255,255,.94);margin:0 0 28px}.carousel-cta-group{display:flex;gap:16px;flex-wrap:wrap}.carousel-controls,.hero-indicators{position:absolute;left:50%;bottom:36px;transform:translateX(-50%);display:flex;align-items:center;gap:12px;z-index:5}.carousel-arrow{width:42px;height:42px;border-radius:50%;background:rgba(255,255,255,.88);color:#165dff;display:grid;place-items:center}.carousel-arrow-prev::before{content:"‹";font-size:30px}.carousel-arrow-next::before{content:"›";font-size:30px}.carousel-dots,.hero-indicators{display:flex;gap:10px}.carousel-dots button,.hero-indicator{width:10px;height:10px;border-radius:999px;background:rgba(255,255,255,.45)}.carousel-dots button.active,.hero-indicator.active{width:32px;background:#fff}.hero-particle{position:absolute;width:8px;height:8px;border-radius:50%;background:rgba(255,255,255,.15)}.about-hero{display:grid;grid-template-columns:1fr 1.05fr;gap:56px;align-items:center;margin-bottom:36px}.about-hero-left img{width:100%;aspect-ratio:16/10;object-fit:cover;border-radius:8px}.about-hero-right h2{font-size:40px;color:#111827;margin:0 0 12px}.about-subtitle{font-size:20px;color:#374151;margin:0 0 16px}.about-data-grid{display:grid;grid-template-columns:repeat(4,minmax(0,1fr));gap:24px}.about-data-grid .card{text-align:center;min-height:160px;display:flex;flex-direction:column;justify-content:center}.data-value{font-size:38px;font-weight:800;color:#165dff}.cards-grid{display:grid;grid-template-columns:repeat(4,minmax(0,1fr));gap:24px}.card-patent,.card-product{min-height:260px;display:flex;flex-direction:column;align-items:flex-start;justify-content:flex-start}.card-patent-icon,.card-product-icon{width:64px;height:64px;border-radius:16px;background:#eef4ff;display:grid;place-items:center;margin-bottom:20px}.card-title{font-size:22px;color:#111827;margin:0 0 10px}.card-subtitle{font-size:16px;color:#4b5563;margin:0 0 14px}.card-description{font-size:15px;color:#6b7280;margin:0 0 24px}.btn-card{margin-top:auto}.service-step{text-align:center}.service-step-index,.step-number{display:inline-grid;place-items:center;width:52px;height:52px;border-radius:50%;background:#165dff;color:#fff;font-weight:800;margin:0 auto 18px}.timeline-wrapper{display:grid;grid-template-columns:repeat(4,minmax(0,1fr));gap:24px}.timeline-step .card{height:100%;text-align:center}.contact-info-col{color:#fff;padding:24px;background:rgba(255,255,255,.12);border-radius:8px}.contact-info-label{font-weight:700;min-width:88px}.btn-full{width:100%}.footer-main{display:grid;grid-template-columns:1fr auto;gap:32px;align-items:start}.footer-nav{display:flex;flex-wrap:wrap;gap:16px}.footer-nav a{color:#e5e7eb}@media(max-width:900px){.about-hero,.contact-grid{grid-template-columns:1fr}.about-data-grid,.cards-grid,.timeline-wrapper{grid-template-columns:repeat(2,minmax(0,1fr))}.carousel-slide-content h1{font-size:42px}.footer-main{grid-template-columns:1fr}}@media(max-width:640px){.about-data-grid,.cards-grid,.timeline-wrapper{grid-template-columns:1fr}.carousel-slide-content h1{font-size:34px}.carousel-slide-content p{font-size:18px}.carousel-arrow{display:none}.card-patent,.card-product{min-height:auto}}`
}

func generatedWebsiteRichColorCSS() string {
	return `:root{--fresh-blue:#165dff;--fresh-cyan:#00b8d9;--fresh-green:#00b42a;--fresh-mint:#e9fff7;--fresh-yellow:#ffd166;--fresh-orange:#ff7d00;--fresh-ink:#12304a;--fresh-surface:#f7fbff}main{transition:opacity .22s ease,transform .22s ease}.section-about{background:linear-gradient(135deg,#e9fff7 0%,#f7fbff 58%,#fff7e6 100%)!important}.section-strength{background:linear-gradient(180deg,#ffffff 0%,#eef8ff 100%)!important}.section-products{background:linear-gradient(135deg,#f7fbff 0%,#f1fff8 48%,#fff8e8 100%)!important}.section-service{background:linear-gradient(135deg,#ffffff 0%,#f3f0ff 48%,#eafcff 100%)!important}.section-contact{background:linear-gradient(135deg,#12304a 0%,#165dff 45%,#00b8d9 100%)!important}.btn-primary{background:linear-gradient(135deg,var(--fresh-orange),#ffb703)!important;color:#fff!important}.btn-secondary,.btn-outline{background:rgba(255,255,255,.92)!important;color:var(--fresh-blue)!important;border-color:rgba(0,184,217,.35)!important}.card,.product-card,.stat-card,.strength-card,.service-step,.timeline-card{border:1px solid rgba(22,93,255,.08)!important;box-shadow:0 16px 40px rgba(18,48,74,.08)!important}.card:nth-child(3n+1),.product-card:nth-child(3n+1),.stat-card:nth-child(3n+1){background:linear-gradient(180deg,#ffffff 0%,#f0fbff 100%)!important}.card:nth-child(3n+2),.product-card:nth-child(3n+2),.stat-card:nth-child(3n+2){background:linear-gradient(180deg,#ffffff 0%,#f0fff7 100%)!important}.card:nth-child(3n),.product-card:nth-child(3n),.stat-card:nth-child(3n){background:linear-gradient(180deg,#ffffff 0%,#fff8e8 100%)!important}.card-icon-box,.strength-icon,.contact-info-icon,.service-step-number,.timeline-step-icon{background:linear-gradient(135deg,var(--fresh-cyan),var(--fresh-green))!important;color:#fff!important}.card-icon-box{width:64px;height:64px;border-radius:16px;display:grid;place-items:center;overflow:hidden}.card-icon-box svg,.strength-icon svg,.contact-info-icon svg,.service-step-icon svg,.timeline-step-icon svg{width:32px!important;height:32px!important;max-width:32px!important;max-height:32px!important;flex:0 0 auto}.card-icon-box svg{stroke:#fff!important}.card:nth-child(3n) .card-icon-box,.product-card:nth-child(3n) .card-icon-box{background:linear-gradient(135deg,var(--fresh-orange),var(--fresh-yellow))!important}.section-title,.about-title{color:var(--fresh-ink)!important}.text-accent,.stat-tag,.timeline-step-tag{color:var(--fresh-orange)!important}.particle,.hero-particle{background:rgba(255,209,102,.35)!important}.hero-overlay,.carousel-slide-background::after{background:linear-gradient(110deg,rgba(18,48,74,.82),rgba(22,93,255,.58),rgba(0,184,217,.42))!important}`
}

func composeGeneratedWebsiteScript() string {
	return `<script>
const navToggle=document.getElementById('navToggle');
const navMenu=document.getElementById('navMenu');
if(navToggle&&navMenu){navToggle.addEventListener('click',function(){navMenu.classList.toggle('active')})}
const navOffset=parseInt(getComputedStyle(document.documentElement).getPropertyValue('--nav-height'),10)||72;
const transitionLinks=document.querySelectorAll('a[href^="#"]');
const observer=new IntersectionObserver(function(entries){entries.forEach(function(entry){if(entry.isIntersecting){entry.target.classList.add('active')}})},{threshold:.12});
document.querySelectorAll('section,.fade-in-up').forEach(function(el){el.classList.add('fade-in-up');observer.observe(el)});
transitionLinks.forEach(function(link){link.addEventListener('click',function(event){const href=(link.getAttribute('href')||'').trim();if(!href||href==='#'){return}const target=document.querySelector(href);if(!target){return}event.preventDefault();document.body.classList.add('page-transitioning');setTimeout(function(){const top=window.pageYOffset+target.getBoundingClientRect().top-navOffset;window.scrollTo({top:Math.max(0,top),behavior:'smooth'});setTimeout(function(){document.body.classList.remove('page-transitioning')},220)},40)})});
document.querySelectorAll('[data-carousel]').forEach(function(root){const slides=root.querySelectorAll('[data-slide],[data-carousel="slide"]');let i=0;if(!slides.length)return;slides[0].classList.add('active');setInterval(function(){slides[i].classList.remove('active');i=(i+1)%slides.length;slides[i].classList.add('active')},4000)});
document.querySelectorAll('[data-count]').forEach(function(el){const target=parseInt(el.getAttribute('data-count')||'0',10);if(!target)return;let current=0;const duration=2000;const step=Math.max(1,Math.ceil(target/(duration/16)));const timer=setInterval(function(){current+=step;if(current>=target){el.textContent=String(target);clearInterval(timer)}else{el.textContent=String(current)}},16)});
document.querySelectorAll('form#consultForm').forEach(function(form){form.addEventListener('submit',function(e){e.preventDefault();const modal=document.getElementById('successModal');if(modal){modal.classList.add('show')}})});
const closeModal=document.getElementById('closeModal');
if(closeModal){closeModal.addEventListener('click',function(){document.getElementById('successModal')?.classList.remove('show')})}
</script>`
}

func minInt64(a, b int64) int64 {
	if a < b {
		return a
	}
	return b
}

func maxInt64(a, b int64) int64 {
	if a > b {
		return a
	}
	return b
}

func resolveAISiteSchemaMaxOutputTokens(maxOutputTokens int64) int64 {
	return minInt64(maxInt64(maxOutputTokens, minAISiteSchemaOutputTokens), maxAISiteSchemaOutputTokens)
}

func resolveAISiteHTMLMaxOutputTokens(maxOutputTokens int64) int64 {
	return maxInt64(maxOutputTokens, minAISiteHTMLMaxOutputTokens)
}

func compactStrings(items []string) []string {
	result := make([]string, 0, len(items))
	for _, item := range items {
		item = strings.TrimSpace(item)
		if item != "" {
			result = append(result, item)
		}
	}
	return result
}

func (s *AISiteService) buildProjectInfoInstructions() (string, error) {
	promptContent := strings.TrimSpace(projectInfoPromptContent)
	if promptContent == "" {
		return "", fmt.Errorf("项目基本信息提示词为空")
	}

	var builder strings.Builder
	builder.WriteString("你现在是一个擅长网站策划与需求整理的产品顾问。\n")
	builder.WriteString("请严格参考下面的提示词文档来整理项目信息，并识别缺失信息。\n\n")
	builder.WriteString("参考文档如下：\n")
	builder.WriteString(promptContent)
	builder.WriteString("\n\n")
	builder.WriteString("你必须输出 JSON，不要输出 markdown，不要输出解释，不要使用代码块。\n")
	builder.WriteString("输出必须是单个 JSON 对象，第一字符必须是 {，最后一个字符必须是 }。\n")
	builder.WriteString("JSON 结构必须为：")
	builder.WriteString(`{"projectInfo":[{"key":"project_name","label":"项目名称","value":"...","missing":false,"description":"..."}],"requiredFields":[{"key":"module_tabs","label":"模块 Tab 选择","value":"","missing":true,"description":"前端读取 autoPlan.moduleTabs 展示 8 个模块 Tab，只有 03/04/05 可修改或新增自定义导航内容"},{"key":"navigation_items","label":"导航栏选择","value":"","missing":true,"description":"前端读取 autoPlan.navigationItems 展示最终导航栏"}],"missingFields":[{"key":"module_tabs","label":"模块 Tab 选择","value":"","missing":true,"description":"需要用户确认 03/04/05 是否修改为自定义导航内容"},{"key":"references","label":"参考网站","value":"","missing":true,"description":"选填，可填写参考网站或竞品网站"}],"pendingQuestions":["问题1","问题2"],"autoPlan":{"projectPositioning":"...","pageScope":["首页"],"coreModules":["产品服务","核心优势","案例展示"],"navigationItems":["首页","产品服务","核心优势","案例展示","关于我们","联系我们"],"moduleTabs":[{"index":"01","module":"01-顶部导航","tabName":"顶部导航","defaultTabName":"顶部导航","editable":false,"locked":true,"selected":true,"custom":false,"description":"固定模块"},{"index":"03","module":"03-产品或服务介绍","tabName":"产品服务","defaultTabName":"产品服务","editable":true,"locked":false,"selected":true,"custom":false,"templateModules":["03-产品或服务介绍","04-核心优势","05-案例展示"],"description":"前端允许用户修改或替换为自定义导航内容"}],"visualStyle":["科技感","专业可信"],"contentSuggestions":["品牌 slogan","业务介绍"],"functionOptions":[{"key":"product_showcase","label":"产品展示","description":"展示主营产品或服务"}]},"summary":"整理后的简短总结"}`)
	builder.WriteString("\n")
	builder.WriteString("要求：\n")
	builder.WriteString("1. 前端首轮只采集最少信息，requiredFields / missingFields 只允许出现这几个 key：project_name, business_type, target_users, core_functions, module_tabs, navigation_items, theme_color, references。references 是选填项，但必须返回给前端用于用户填写参考网站或竞品网站；module_tabs 和 navigation_items 必须返回给前端用于用户选择导航栏展示内容。\n")
	builder.WriteString("2. projectInfo 用来返回当前已识别的结构化信息，必须兼容原有 key，并尽量细分用户 content 中的混合信息。建议优先包含：project_name, business_type, target_users, core_functions, references；如原文出现，也可以增加 company_name, website_name, brand_name, company_phone, company_email, company_address, contact_person, business_goal, page_structure_requirement, content_module_requirement, visual_requirement, conversion_requirement, content_topic, section_count_requirement, visual_style, color_direction, motion_style, transition_style, image_style, explicit_constraints 等通用细分 key。\n")
	builder.WriteString("3. business_type、target_users 这两个字段即使仍需要用户确认，也要尽量根据上下文给出建议值，前端可以直接展示建议值供用户修改确认。\n")
	builder.WriteString("4. 页面范围、核心内容模块、视觉风格、内容素材建议优先放进 autoPlan；但 module_tabs 和 navigation_items 必须同时放进 requiredFields / missingFields 作为前端确认入口，value 可以为空，结构化数据以 autoPlan.moduleTabs / autoPlan.navigationItems 为准。\n")
	builder.WriteString("5. autoPlan.functionOptions 必须输出恰好 5 个适合该官网的核心功能规划选项，供前端多选，也要适合用户追加自定义输入。\n")
	builder.WriteString("6. autoPlan.moduleTabs 必须强制输出 8 个模块 tab 给前端展示，顺序固定为 01-顶部导航、02-首屏展示、03-产品或服务介绍、04-核心优势、05-案例展示、06-关于我们、07-联系我们、08-页脚。每项必须包含 index、module、tabName、defaultTabName、editable、locked、selected、custom、templateModules、description。\n")
	builder.WriteString("7. moduleTabs 中只有 03、04、05 三个模块 editable=true、locked=false，允许前端让用户修改 tabName 或新增自定义导航内容；01、02、06、07、08 必须 editable=false、locked=true，不允许前端修改。03/04/05 的 templateModules 必须是 [\"03-产品或服务介绍\",\"04-核心优势\",\"05-案例展示\"]，表示如果用户新增自定义导航栏内容，后续由 LLM 从这三个模块模板中选择最合适的模板生成内容。\n")
	builder.WriteString("8. autoPlan.navigationItems 仍需输出给旧前端兼容，必须从 moduleTabs 中可作为页面导航的 tabName 派生，建议为：首页、产品服务、核心优势、案例展示、关于我们、联系我们。\n")
	builder.WriteString("9. value 一律转成字符串；数组字段输出字符串数组；没把握的内容不要编造。\n")
	builder.WriteString("10. pendingQuestions 只保留真正影响后续方案生成的少量追问，不要输出明确限制、待确认项这类宽泛栏目。\n")
	builder.WriteString("11. 如果用户输入内容中出现公司名称、官网名称、品牌名称、手机号、电话、邮箱、地址、联系人等公司信息，必须把这些信息作为最高优先级事实写入 projectInfo；不得用参考 URL 或模型推测信息覆盖用户已明确输入的信息。\n")
	builder.WriteString("12. 注意 content 往往是混合描述，既有业务目标，也有页面结构、视觉偏好、内容模块、转化动作、公司信息等多种要求；必须分别识别并归类，不要只抽取项目名称和主营业务。\n")
	builder.WriteString("13. 视觉相关信息必须细分成风格类型、主辅色、图片风格、动效风格、页面切换动画、布局气质等多个维度，不要只给一个笼统的“科技感/高级感”结论。\n")
	builder.WriteString("14. 如果输入中包含图片资料，必须理解图片内容，并在 projectInfo 中输出 image_materials / image_placement_suggestions 等字段，说明图片包含的信息以及推荐放在后续 HTML 的哪个 section。\n")
	builder.WriteString("15. 如果输入中包含 Word、PPT、PDF、Excel、文本等文档资料，必须优先读取文件内的信息，提取公司信息、产品服务、案例数据、页面结构、视觉要求、联系方式和后续 schema.json 可用字段；如果文档中包含图片，也要整理图片含义和推荐页面位置。\n")
	return builder.String(), nil
}

func (s *AISiteService) buildPRDInstructions() (string, error) {
	promptPath, err := resolvePromptPath(prdPromptFile)
	if err != nil {
		return "", err
	}

	promptContentBytes, err := os.ReadFile(promptPath)
	if err != nil {
		return "", fmt.Errorf("读取 PRD 提示词文件失败: %w", err)
	}

	promptContent := strings.TrimSpace(string(promptContentBytes))
	if promptContent == "" {
		return "", fmt.Errorf("PRD 提示词为空")
	}

	var builder strings.Builder
	builder.WriteString("你现在是一位资深的官网产品经理与策划顾问。\n")
	builder.WriteString("请严格参考下面的 PRD 提示词文档，基于用户原始描述、已整理的项目基本信息和补充确认信息，生成一份完整 PRD。\n\n")
	builder.WriteString("参考文档如下：\n")
	builder.WriteString(promptContent)
	builder.WriteString("\n\n")
	builder.WriteString("输出要求：\n")
	builder.WriteString("1. 输出 Markdown 正文，不要输出 JSON，不要输出解释前言。\n")
	builder.WriteString("2. 如果用户已经补充确认了主营业务、目标用户、核心功能规划，必须优先使用这些补充信息。\n")
	builder.WriteString("3. 如果用户未补充参考网站，也可以继续生成，不要把 references 当作阻塞项。\n")
	builder.WriteString("4. 页面结构、导航、核心模块可参考前面整理阶段已有的建议方案继续扩写。\n")
	builder.WriteString("5. 如果用户原始输入或补充信息中包含公司名称、官网名称、品牌名称、公司手机号/联系电话、邮箱、地址、联系人等公司信息，PRD 中必须优先保留并明确标注这些用户输入的公司信息；不要用参考 URL 或模型推测信息替换。\n")
	builder.WriteString("6. 如果项目基本信息里已经提炼出页面结构要求、版块数量要求、首屏形式、视觉偏好、内容模块要求、转化动作等显式约束，PRD 必须把它们转成可执行的首页区块、功能拆分、页面结构和视觉策略，不要丢失或泛化。\n")
	builder.WriteString("7. 参考优先：如果用户输入中包含参考网址、竞品网址或希望模仿的网站，PRD 必须优先提炼这些网站的排版骨架、导航组织、首屏形式、区块顺序、CTA 布局、视觉节奏和交互方式，并转写为可执行的排版约束；但公司事实、联系方式和业务信息仍以用户输入为最高优先级，不得被参考网址覆盖。\n")
	builder.WriteString("8. 行业参考：如果用户没有提供参考网址，PRD 必须根据行业、业务类型、目标用户和转化目标，选择同类行业中成熟优质官网的常见排版范式作为参考方向，并明确写出“行业参考排版策略”；参考的是信息架构、视觉节奏、转化触点和模块组织，不得抄袭具体文案、图片、Logo、商标或未经证实的数据。\n")
	builder.WriteString("9. PRD 必须写入差异化网站风格策略：根据业务类型选择风格标签、色彩体系、图片风格、布局气质、动效类型和页面/区块切换动画。不要所有业务都使用同一种蓝白商务风。\n")
	builder.WriteString("10. 如果原始信息明确要求顶部轮播图、六大模块介绍公司、表单、卡片、分板块展开等结构，PRD 必须在“页面结构”章节写成明确的可执行要求，不允许只写成泛化描述。\n")
	builder.WriteString("11. 如果用户希望后续生成静态官网，PRD 还要明确指出哪些模块必须做成真实交互（例如轮播切换、悬停切换、滚动进入、页面过渡动画），并给出视觉策略约束。\n")
	builder.WriteString("12. 如果项目基本信息中包含“前端确认用 8 个模块 Tab”或用户补充了“模块 Tab 选择/module_tabs/moduleTabs”，PRD 的页面结构和导航命名必须沿用用户最终确认的 tabName；01、02、06、07、08 是固定模块不得改名，03、04、05 是可编辑核心内容模块，可承载用户自定义导航栏内容。若用户新增自定义导航内容，PRD 必须分析它最适合归入 03-产品或服务介绍、04-核心优势、05-案例展示中的哪一类，并在对应模块内容要求里写清楚。\n")
	builder.WriteString("13. 如果输入中提供了“可选官网模块模板库摘要”，PRD 必须新增《模块模板选择》章节，严格为 01 到 08 八个模块各选择一个最适合当前 PRD 的模板名称；模板名称必须完全来自模板库摘要。该章节还要写清每个模板的大致整体色调、排版布局和选择理由。后续 HTML 生成会按这些模板名称读取完整版模板文件，所以不能缺项、不能改名、不能只写随机选择。\n")
	builder.WriteString("14. 对 03/04/05 的自定义 Tab，模板选择不能随机：必须由 LLM 根据自定义 Tab 语义在 03-产品或服务介绍、04-核心优势、05-案例展示三个模块模板池内选择最合适的一类和具体模板。例如“发展历史”通常更接近案例/历程展示，“服务保障”通常更接近核心优势，“产品服务/方案”通常更接近产品或服务介绍；最终仍要保持 8 个模块都返回模板名称。\n")
	return builder.String(), nil
}

func resolvePromptPath(filename string) (string, error) {
	if _, currentFile, _, ok := runtime.Caller(0); ok {
		projectRoot := filepath.Clean(filepath.Join(filepath.Dir(currentFile), "..", ".."))
		candidate := filepath.Join(projectRoot, filename)
		if _, err := os.Stat(candidate); err == nil {
			return candidate, nil
		}
	}

	if _, err := os.Stat(filename); err == nil {
		return filename, nil
	}

	return "", fmt.Errorf("未找到提示词文件: %s", filename)
}

func (s *AISiteService) loadIconsMapContent() (string, error) {
	path, err := resolvePromptPath(iconsMapFile)
	if err != nil {
		return "", err
	}

	contentBytes, err := os.ReadFile(path)
	if err != nil {
		return "", fmt.Errorf("读取 iconsMap JSON 文件失败: %w", err)
	}

	content := strings.TrimSpace(string(contentBytes))
	if content == "" {
		return "", fmt.Errorf("iconsMap JSON 文件为空")
	}

	return content, nil
}

func extractResponseText(raw map[string]any) string {
	output, ok := raw["output"].([]any)
	if !ok {
		return ""
	}

	var parts []string
	for _, item := range output {
		itemMap, ok := item.(map[string]any)
		if !ok {
			continue
		}
		content, ok := itemMap["content"].([]any)
		if !ok {
			continue
		}
		for _, contentItem := range content {
			contentMap, ok := contentItem.(map[string]any)
			if !ok {
				continue
			}
			switch textValue := contentMap["text"].(type) {
			case string:
				text := strings.TrimSpace(textValue)
				if text != "" {
					parts = append(parts, text)
				}
			case map[string]any:
				text := strings.TrimSpace(stringValue(textValue["text"]))
				if text != "" {
					parts = append(parts, text)
				}
			}
		}
	}

	return strings.Join(parts, "\n\n")
}

func extractChatCompletionText(resp arkmodel.ChatCompletionResponse) string {
	var parts []string
	for _, choice := range resp.Choices {
		if choice == nil || choice.Message.Content == nil {
			continue
		}
		if choice.Message.Content.StringValue != nil {
			text := strings.TrimSpace(*choice.Message.Content.StringValue)
			if text != "" {
				parts = append(parts, text)
			}
			continue
		}
		for _, item := range choice.Message.Content.ListValue {
			if item == nil {
				continue
			}
			text := strings.TrimSpace(item.Text)
			if text != "" {
				parts = append(parts, text)
			}
		}
	}
	return strings.Join(parts, "\n\n")
}

func parseWebsiteGenerationResult(content string) (string, map[string]any, string) {
	content = strings.TrimSpace(content)
	if content == "" {
		return "", map[string]any{}, ""
	}

	jsonText := extractJSONBlock(content)
	if jsonText != "" {
		var payload struct {
			Schema    map[string]any `json:"schema"`
			IndexHTML string         `json:"indexHtml"`
		}
		if err := json.Unmarshal([]byte(jsonText), &payload); err == nil {
			schema := payload.Schema
			if schema == nil {
				schema = map[string]any{}
			}
			schemaBytes, _ := json.MarshalIndent(schema, "", "  ")
			return strings.TrimSpace(payload.IndexHTML), schema, string(schemaBytes)
		}
	}

	if strings.Contains(strings.ToLower(content), "<!doctype html") || strings.Contains(strings.ToLower(content), "<html") {
		return content, map[string]any{}, ""
	}

	return "", map[string]any{}, ""
}

func parseWebsiteSchemaResult(content string) (map[string]any, string, error) {
	trimmed := strings.TrimSpace(content)
	candidates := buildSchemaParseCandidates(trimmed)
	for _, candidate := range candidates {
		schema, schemaText, err := parseDirectSchemaObject(candidate)
		if err == nil {
			return schema, schemaText, nil
		}
	}
	return nil, "", fmt.Errorf("模型未返回有效 schema JSON")
}

func buildSchemaParseCandidates(content string) []string {
	content = strings.TrimSpace(content)
	if content == "" {
		return nil
	}

	raw := []string{
		content,
		extractJSONBlock(content),
		extractNamedJSONObject(content, "schema"),
		extractBalancedJSONObject(content),
		extractLooseNamedJSONObject(content, "schema"),
		extractLooseJSONObject(content),
	}

	if jsonBlock := strings.TrimSpace(extractJSONBlock(content)); jsonBlock != "" {
		raw = append(raw, extractNamedJSONObject(jsonBlock, "schema"))
	}

	seen := map[string]struct{}{}
	candidates := make([]string, 0, len(raw))
	for _, item := range raw {
		item = strings.TrimSpace(item)
		if item == "" {
			continue
		}
		item = repairCommonJSONIssues(item)
		if _, ok := seen[item]; ok {
			continue
		}
		seen[item] = struct{}{}
		candidates = append(candidates, item)
	}
	return candidates
}

func extractLooseNamedJSONObject(content, fieldName string) string {
	pattern := fmt.Sprintf(`"%s"`, fieldName)
	index := strings.Index(content, pattern)
	if index < 0 {
		return ""
	}
	remainder := content[index+len(pattern):]
	objectStart := strings.Index(remainder, "{")
	if objectStart < 0 {
		return ""
	}
	return extractLooseJSONObject(remainder[objectStart:])
}

func extractLooseJSONObject(content string) string {
	start := strings.Index(content, "{")
	if start < 0 {
		return ""
	}
	content = content[start:]

	depth := 0
	inString := false
	escaped := false
	var builder strings.Builder
	closed := false

	for _, ch := range content {
		builder.WriteRune(ch)

		if inString {
			if escaped {
				escaped = false
				continue
			}
			if ch == '\\' {
				escaped = true
				continue
			}
			if ch == '"' {
				inString = false
			}
			continue
		}

		if ch == '"' {
			inString = true
			continue
		}
		if ch == '{' {
			depth++
			continue
		}
		if ch == '}' {
			if depth > 0 {
				depth--
			}
			if depth == 0 {
				closed = true
				break
			}
		}
	}

	result := strings.TrimSpace(builder.String())
	if result == "" {
		return ""
	}
	if !closed && depth > 0 {
		result += strings.Repeat("}", depth)
	}
	return result
}

func parseDirectSchemaObject(content string) (map[string]any, string, error) {
	content = repairCommonJSONIssues(strings.TrimSpace(content))
	if content == "" {
		return nil, "", fmt.Errorf("schema 为空")
	}

	var payload struct {
		Schema map[string]any `json:"schema"`
	}
	if err := json.Unmarshal([]byte(content), &payload); err == nil && len(payload.Schema) > 0 {
		schemaBytes, marshalErr := json.MarshalIndent(payload.Schema, "", "  ")
		if marshalErr != nil {
			return nil, "", marshalErr
		}
		return payload.Schema, string(schemaBytes), nil
	}

	var schema map[string]any
	if err := json.Unmarshal([]byte(content), &schema); err != nil {
		return nil, "", err
	}
	if len(schema) == 0 {
		return nil, "", fmt.Errorf("schema 为空")
	}

	if inner, ok := schema["schema"].(map[string]any); ok && len(inner) > 0 {
		schema = inner
	}

	schemaBytes, err := json.MarshalIndent(schema, "", "  ")
	if err != nil {
		return nil, "", err
	}
	return schema, string(schemaBytes), nil
}

func repairCommonJSONIssues(content string) string {
	content = strings.TrimSpace(content)
	if content == "" {
		return content
	}

	replacer := strings.NewReplacer(
		",]", "]",
		",}", "}",
		"}{", "},{",
	)
	content = replacer.Replace(content)

	for {
		trimmed := strings.TrimSpace(content)
		if strings.HasSuffix(trimmed, "}}}") {
			content = strings.TrimSuffix(trimmed, "}") + "\n"
			continue
		}
		break
	}

	return strings.TrimSpace(balanceJSONDelimiters(content))
}

func balanceJSONDelimiters(content string) string {
	if strings.TrimSpace(content) == "" {
		return content
	}

	var builder strings.Builder
	closers := make([]byte, 0, 32)
	inString := false
	escaped := false

	for i := 0; i < len(content); i++ {
		ch := content[i]

		if inString {
			builder.WriteByte(ch)
			if escaped {
				escaped = false
				continue
			}
			if ch == '\\' {
				escaped = true
				continue
			}
			if ch == '"' {
				inString = false
			}
			continue
		}

		switch ch {
		case '"':
			builder.WriteByte(ch)
			inString = true
		case '{':
			builder.WriteByte(ch)
			closers = append(closers, '}')
		case '[':
			builder.WriteByte(ch)
			closers = append(closers, ']')
		case '}', ']':
			// Heal mid-stream malformed JSON by auto-inserting the
			// missing closer(s) before consuming the current close token.
			for len(closers) > 0 && closers[len(closers)-1] != ch {
				builder.WriteByte(closers[len(closers)-1])
				closers = closers[:len(closers)-1]
			}
			if len(closers) == 0 {
				continue
			}
			builder.WriteByte(ch)
			closers = closers[:len(closers)-1]
		case ',':
			// If the next token starts a new object in an array but the
			// current object was not closed, insert the missing `}` first.
			next := nextNonSpaceByte(content, i+1)
			if next == '{' && len(closers) > 1 && closers[len(closers)-1] == '}' {
				for len(closers) > 0 && closers[len(closers)-1] == '}' && containsByte(closers, ']') {
					builder.WriteByte('}')
					closers = closers[:len(closers)-1]
				}
			}
			builder.WriteByte(ch)
		default:
			builder.WriteByte(ch)
		}
	}

	for i := len(closers) - 1; i >= 0; i-- {
		builder.WriteByte(closers[i])
	}
	return builder.String()
}

func nextNonSpaceByte(content string, start int) byte {
	for i := start; i < len(content); i++ {
		switch content[i] {
		case ' ', '\n', '\r', '\t':
			continue
		default:
			return content[i]
		}
	}
	return 0
}

func containsByte(items []byte, target byte) bool {
	for _, item := range items {
		if item == target {
			return true
		}
	}
	return false
}

func marshalSchemaText(schema map[string]any) (string, error) {
	schemaBytes, err := json.MarshalIndent(schema, "", "  ")
	if err != nil {
		return "", err
	}
	return string(schemaBytes), nil
}

func normalizeSinglePageSchemaLinks(schema map[string]any) map[string]any {
	return normalizeSinglePageValue(schema).(map[string]any)
}

func normalizeSinglePageValue(value any) any {
	switch v := value.(type) {
	case map[string]any:
		for key, item := range v {
			if key == "link" {
				if linkMap, ok := item.(map[string]any); ok {
					if href := strings.TrimSpace(stringValue(linkMap["href"])); href != "" {
						v[key] = normalizeSinglePageLink(href)
						continue
					}
				}
				if text, ok := item.(string); ok {
					v[key] = normalizeSinglePageLink(text)
					continue
				}
			}
			v[key] = normalizeSinglePageValue(item)
		}
		return v
	case []any:
		for i, item := range v {
			v[i] = normalizeSinglePageValue(item)
		}
		return v
	default:
		return value
	}
}

var singlePageHrefDoubleQuotePattern = regexp.MustCompile(`href\s*=\s*"([^"]+)"`)
var singlePageHrefSingleQuotePattern = regexp.MustCompile(`href\s*=\s*'([^']+)'`)
var privacyPolicyLabelPattern = regexp.MustCompile(`(?s)<label class="privacy-policy">.*?</label>`)
var privacyBannerPattern = regexp.MustCompile(`(?s)<!-- Privacy Banner -->.*?</div>\s*`)
var footerBottomLinksPattern = regexp.MustCompile(`(?s)<div class="footer-bottom-links">.*?</div>`)
var footerOpenTagPattern = regexp.MustCompile(`(?i)<footer(\s[^>]*)?>`)
var footerIDPattern = regexp.MustCompile(`(?i)\bid\s*=\s*["']footer["']`)

func normalizeSinglePageHTMLLinks(html string) string {
	html = singlePageHrefDoubleQuotePattern.ReplaceAllStringFunc(html, func(match string) string {
		submatches := singlePageHrefDoubleQuotePattern.FindStringSubmatch(match)
		if len(submatches) != 2 {
			return match
		}
		return `href="` + normalizeSinglePageLink(submatches[1]) + `"`
	})
	return singlePageHrefSingleQuotePattern.ReplaceAllStringFunc(html, func(match string) string {
		submatches := singlePageHrefSingleQuotePattern.FindStringSubmatch(match)
		if len(submatches) != 2 {
			return match
		}
		return `href='` + normalizeSinglePageLink(submatches[1]) + `'`
	})
}

func sanitizeGeneratedHTML(html string) string {
	html = privacyPolicyLabelPattern.ReplaceAllString(html, "")
	html = privacyBannerPattern.ReplaceAllString(html, "")
	html = footerBottomLinksPattern.ReplaceAllString(html, "")
	html = ensureSemanticFooterID(html)
	html = ensureGeneratedConsultForm(html)
	return html
}

func ensureSemanticFooterID(html string) string {
	if footerIDPattern.MatchString(html) {
		return html
	}
	return footerOpenTagPattern.ReplaceAllStringFunc(html, func(match string) string {
		if strings.HasPrefix(strings.ToLower(match), "<footer ") {
			return strings.TrimSuffix(match, ">") + ` id="footer">`
		}
		return `<footer id="footer">`
	})
}

func ensureGeneratedConsultForm(html string) string {
	if strings.Contains(strings.ToLower(html), "<form") {
		return html
	}
	for _, id := range []string{"consult-form", "contact-form", "contact", "consult"} {
		updated := wrapSectionControlsWithForm(html, id)
		if updated != html {
			return updated
		}
	}
	return html
}

func wrapSectionControlsWithForm(input, sectionID string) string {
	openPattern := fmt.Sprintf(`(?is)<section\b[^>]*\bid\s*=\s*["']%s["'][^>]*>`, regexp.QuoteMeta(sectionID))
	openRe := regexp.MustCompile(openPattern)
	loc := openRe.FindStringIndex(input)
	if loc == nil {
		return input
	}
	closeStart := findMatchingClosingTag(input, loc[1], "section")
	if closeStart < 0 {
		return input
	}
	section := input[loc[0] : closeStart+len("</section>")]
	if !regexp.MustCompile(`(?is)<(?:input|textarea|select)\b`).MatchString(section) {
		return input
	}
	innerStart := loc[1] - loc[0]
	innerEnd := len(section) - len("</section>")
	inner := section[innerStart:innerEnd]
	inner = regexp.MustCompile(`(?is)<a\b([^>]*)id\s*=\s*["']form-submit["']([^>]*)>(.*?)</a>`).ReplaceAllString(inner, `<button id="form-submit" type="submit"$1$2>$3</button>`)
	inner = regexp.MustCompile(`(?is)<a\b([^>]*)>(\s*提交[^<]*|\s*获取[^<]*|\s*立即[^<]*)</a>`).ReplaceAllString(inner, `<button type="submit"$1>$2</button>`)
	wrapped := section[:innerStart] + `<form id="consultForm">` + inner + `</form>` + section[innerEnd:]
	return input[:loc[0]] + wrapped + input[closeStart+len("</section>"):]
}

func findMatchingClosingTag(input string, contentStart int, tag string) int {
	lower := strings.ToLower(input)
	openRe := regexp.MustCompile(`(?is)<` + regexp.QuoteMeta(tag) + `\b[^>]*>`)
	closeToken := "</" + strings.ToLower(tag) + ">"
	pos := contentStart
	depth := 1
	for {
		nextOpen := openRe.FindStringIndex(lower[pos:])
		nextClose := strings.Index(lower[pos:], closeToken)
		if nextClose < 0 {
			return -1
		}
		if nextOpen != nil && nextOpen[0] < nextClose {
			depth++
			pos += nextOpen[1]
			continue
		}
		depth--
		closeAbs := pos + nextClose
		if depth == 0 {
			return closeAbs
		}
		pos = closeAbs + len(closeToken)
	}
}

func normalizeSinglePageLink(link string) string {
	link = strings.TrimSpace(link)
	if link == "" {
		return link
	}
	if strings.HasPrefix(link, "map[") && strings.Contains(link, "href:") {
		hrefStart := strings.Index(link, "href:")
		href := strings.TrimSpace(link[hrefStart+len("href:"):])
		if hrefEnd := strings.IndexAny(href, " ]"); hrefEnd >= 0 {
			href = href[:hrefEnd]
		}
		if href != "" {
			return normalizeSinglePageLink(href)
		}
	}
	if link == "#" {
		return "#home"
	}
	if strings.HasPrefix(link, "#") {
		switch strings.ToLower(link) {
		case "#!", "#/":
			return "#footer"
		case "#hero":
			return "#home"
		case "#consult-form":
			return "#contact"
		case "#franchise-advantages":
			return "#join"
		case "#privacy", "#privacy-policy", "#terms", "#service-terms", "#cookie", "#cookies":
			return "#footer"
		default:
			return link
		}
	}
	if strings.HasPrefix(link, "javascript:") || strings.HasPrefix(link, "tel:") || strings.HasPrefix(link, "mailto:") || strings.HasPrefix(link, "http://") || strings.HasPrefix(link, "https://") {
		return link
	}

	switch link {
	case "/":
		return "#home"
	case "/products", "/products/comprehensive", "/products/cold", "/products/warm", "/products/coffee", "/products/blind-box":
		return "#products"
	case "/franchise", "/franchise/policy", "/franchise/support", "/franchise/process", "/franchise/faq":
		return "#join"
	case "/cases":
		return "#cases"
	case "/about", "/about/brand", "/about/history", "/about/qualifications":
		return "#about"
	case "/contact":
		return "#contact"
	case "/privacy", "/terms", "/sitemap":
		return "#footer"
	default:
		return link
	}
}

func sanitizeGeneratedSchema(schema map[string]any) map[string]any {
	if modals, ok := schema["modals"].(map[string]any); ok {
		delete(modals, "privacy")
		if len(modals) == 0 {
			delete(schema, "modals")
		}
	}

	if sections, ok := schema["sections"].([]any); ok {
		for _, section := range sections {
			sectionMap, ok := section.(map[string]any)
			if !ok {
				continue
			}
			if form, ok := sectionMap["form"].(map[string]any); ok {
				delete(form, "privacyPolicy")
			}
			if bottomBar, ok := sectionMap["bottomBar"].(map[string]any); ok {
				delete(bottomBar, "links")
			}
		}
	}

	normalizeGeneratedSchemaSectionIDs(schema)
	return schema
}

func normalizeGeneratedSchemaSectionIDs(schema map[string]any) {
	sections, ok := schema["sections"].([]any)
	if !ok {
		return
	}

	used := map[string]int{}
	for index, section := range sections {
		sectionMap, ok := section.(map[string]any)
		if !ok {
			continue
		}

		id := normalizeSectionID(stringValue(sectionMap["id"]))
		if id == "" {
			id = inferSectionID(sectionMap, index)
		}
		if id == "" {
			id = fmt.Sprintf("section-%d", index+1)
		}

		used[id]++
		if used[id] > 1 {
			id = fmt.Sprintf("%s-%d", id, used[id])
		}
		sectionMap["id"] = id
	}
}

func inferSectionID(section map[string]any, index int) string {
	sectionType := strings.ToLower(strings.TrimSpace(stringValue(section["type"])))
	name := strings.ToLower(strings.TrimSpace(stringValue(section["name"])))
	title := strings.ToLower(strings.TrimSpace(stringValue(section["title"])))
	combined := sectionType + " " + name + " " + title

	switch {
	case index == 0 || strings.Contains(combined, "hero") || strings.Contains(combined, "banner") || strings.Contains(combined, "首屏") || strings.Contains(combined, "首页"):
		return "home"
	case strings.Contains(combined, "product") || strings.Contains(combined, "产品"):
		return "products"
	case strings.Contains(combined, "case") || strings.Contains(combined, "案例"):
		return "cases"
	case strings.Contains(combined, "solution") || strings.Contains(combined, "scene") || strings.Contains(combined, "方案") || strings.Contains(combined, "场景"):
		return "solutions"
	case strings.Contains(combined, "join") || strings.Contains(combined, "franchise") || strings.Contains(combined, "招商") || strings.Contains(combined, "加盟") || strings.Contains(combined, "合作"):
		return "join"
	case strings.Contains(combined, "about") || strings.Contains(combined, "company") || strings.Contains(combined, "企业") || strings.Contains(combined, "关于"):
		return "about"
	case strings.Contains(combined, "service") || strings.Contains(combined, "support") || strings.Contains(combined, "售后") || strings.Contains(combined, "服务"):
		return "service"
	case strings.Contains(combined, "faq") || strings.Contains(combined, "问题"):
		return "faq"
	case strings.Contains(combined, "contact") || strings.Contains(combined, "form") || strings.Contains(combined, "咨询") || strings.Contains(combined, "表单") || strings.Contains(combined, "联系"):
		return "contact"
	case strings.Contains(combined, "footer") || strings.Contains(combined, "页脚"):
		return "footer"
	default:
		return normalizeSectionID(sectionType)
	}
}

func normalizeSectionID(value string) string {
	value = strings.TrimSpace(value)
	if value == "" {
		return ""
	}

	var builder strings.Builder
	lastDash := false
	for _, r := range strings.ToLower(value) {
		switch {
		case r >= 'a' && r <= 'z':
			builder.WriteRune(r)
			lastDash = false
		case r >= '0' && r <= '9':
			builder.WriteRune(r)
			lastDash = false
		case r == '-' || r == '_' || r == ' ':
			if !lastDash && builder.Len() > 0 {
				builder.WriteByte('-')
				lastDash = true
			}
		}
	}
	return strings.Trim(builder.String(), "-")
}

func normalizeGeneratedSchemaLabels(schema map[string]any) map[string]any {
	sections, ok := schema["sections"].([]any)
	if !ok {
		return schema
	}

	for _, section := range sections {
		sectionMap, ok := section.(map[string]any)
		if !ok {
			continue
		}
		if strings.ToLower(strings.TrimSpace(stringValue(sectionMap["type"]))) != "hero" {
			continue
		}

		name := strings.ToLower(strings.TrimSpace(stringValue(sectionMap["name"])))
		if name == "" {
			continue
		}
		if strings.Contains(name, "轮播") || strings.Contains(name, "carousel") || strings.Contains(name, "banner") {
			sectionMap["name"] = "首屏区"
		}
	}

	return schema
}

func validateGeneratedWebsite(indexHTML string, schema map[string]any) error {
	if strings.TrimSpace(indexHTML) == "" {
		return fmt.Errorf("indexHtml 为空")
	}
	if len(schema) == 0 {
		return fmt.Errorf("schema 为空")
	}

	lowerHTML := strings.ToLower(indexHTML)
	if !strings.Contains(lowerHTML, "<!doctype html") {
		return fmt.Errorf("缺少 <!DOCTYPE html>")
	}
	if !strings.Contains(lowerHTML, "<html") || !strings.Contains(lowerHTML, "</html>") {
		return fmt.Errorf("html 标签不完整")
	}
	if !strings.Contains(lowerHTML, "<body") || !strings.Contains(lowerHTML, "</body>") {
		return fmt.Errorf("body 标签不完整")
	}
	if !strings.Contains(lowerHTML, "<style") || !strings.Contains(lowerHTML, "</style>") {
		return fmt.Errorf("缺少完整的内联 style")
	}
	if !strings.Contains(lowerHTML, "</script>") {
		return fmt.Errorf("script 标签不完整")
	}
	if strings.Contains(lowerHTML, "<script src=") {
		return fmt.Errorf("不允许外链 script")
	}
	if strings.Contains(lowerHTML, `<link rel="stylesheet"`) {
		return fmt.Errorf("不允许外链 stylesheet")
	}

	root, err := nethtml.Parse(strings.NewReader(indexHTML))
	if err != nil {
		return fmt.Errorf("html 解析失败: %w", err)
	}

	idSet := collectHTMLAttributeValues(root, "id")
	if !hasAnyHTMLID(idSet, "navigation", "navbar", "nav") && !hasHTMLElement(root, "nav") {
		return fmt.Errorf("缺少导航节点")
	}
	if !hasAnyHTMLID(idSet, "consultForm", "contactForm", "contact-form", "contact") && !hasHTMLElement(root, "form") {
		if !schemaHasAnySection(schema, func(section map[string]any) bool {
			id := strings.TrimSpace(stringValue(section["id"]))
			sectionType := strings.TrimSpace(stringValue(section["type"]))
			return id == "consultForm" ||
				id == "contactForm" ||
				id == "contact-form" ||
				id == "contact" ||
				sectionType == "contact" ||
				sectionType == "form"
		}) {
			return fmt.Errorf("缺少咨询表单节点")
		}
	}

	hrefs := collectHTMLAttributeList(root, "href")
	for _, href := range hrefs {
		trimmedHref := strings.TrimSpace(href)
		if strings.HasPrefix(trimmedHref, "/") {
			return fmt.Errorf("html 仍包含绝对单页路由: %s", trimmedHref)
		}
		normalized := normalizeSinglePageLink(href)
		if strings.HasPrefix(normalized, "#") {
			targetID := strings.TrimPrefix(normalized, "#")
			if targetID == "" {
				return fmt.Errorf("存在空锚点链接")
			}
			if !hasEquivalentAnchorTarget(idSet, targetID) {
				return fmt.Errorf("链接目标缺失: %s", normalized)
			}
		}
	}

	jsIDs := extractHTMLGetElementByIDs(indexHTML)
	for _, id := range jsIDs {
		if _, ok := idSet[id]; !ok {
			return fmt.Errorf("脚本引用的 DOM 节点不存在: %s", id)
		}
	}

	if err := validateSchemaAgainstHTML(schema, idSet); err != nil {
		return err
	}

	return nil
}

func validateSchemaAgainstHTML(schema map[string]any, idSet map[string]struct{}) error {
	schema = unwrapWebsiteSchemaRoot(schema)

	if strings.Contains(mustMarshalSchemaText(schema), `"link": "/`) {
		return fmt.Errorf("schema 仍包含绝对单页路由")
	}

	navigation, ok := schema["navigation"].(map[string]any)
	if ok {
		menus := extractNavigationItems(navigation)
		if len(menus) > 0 {
			for _, menu := range menus {
				menuMap, ok := menu.(map[string]any)
				if !ok {
					continue
				}
				link := strings.TrimSpace(stringValue(menuMap["link"]))
				if strings.HasPrefix(link, "#") {
					targetID := strings.TrimPrefix(link, "#")
					if !hasEquivalentAnchorTarget(idSet, targetID) {
						return fmt.Errorf("schema 导航锚点缺失: %s", link)
					}
				}
			}
		}
	}

	sections, ok := schema["sections"].([]any)
	if !ok || len(sections) == 0 {
		return fmt.Errorf("schema.sections 为空")
	}
	for _, section := range sections {
		sectionMap, ok := section.(map[string]any)
		if !ok {
			continue
		}
		id := strings.TrimSpace(stringValue(sectionMap["id"]))
		if id == "" {
			return fmt.Errorf("schema section 缺少 id")
		}
		if _, ok := idSet[id]; !ok && !isOptionalSchemaSection(sectionMap) {
			return fmt.Errorf("schema section 未落到 HTML: %s", id)
		}
	}

	return nil
}

func unwrapWebsiteSchemaRoot(schema map[string]any) map[string]any {
	if len(schema) == 1 {
		if inner, ok := schema["schema"].(map[string]any); ok && len(inner) > 0 {
			return inner
		}
	}
	return schema
}

func hasEquivalentAnchorTarget(idSet map[string]struct{}, targetID string) bool {
	if _, ok := idSet[targetID]; ok {
		return true
	}

	aliasGroups := [][]string{
		{"hero", "home", "top", "banner"},
		{"strength", "core-strength", "patent-strength", "patents", "qualification", "qualifications", "technology", "tech-strength"},
		{"team", "team-intro", "rd-team", "research-team"},
		{"products", "product", "product-grid", "product-list", "product-section", "advantages", "feature-section", "solution", "solutions", "solution-scene", "scene", "scenes", "service-system", "service"},
		{"consult-form", "consultForm", "contact", "contact-form", "contactForm", "cooperation"},
		{"franchise-advantages", "join", "franchise"},
		{"footer", "about"},
	}

	for _, group := range aliasGroups {
		if !containsString(group, targetID) {
			continue
		}
		for _, candidate := range group {
			if _, ok := idSet[candidate]; ok {
				return true
			}
		}
	}

	return false
}

func containsString(items []string, target string) bool {
	for _, item := range items {
		if item == target {
			return true
		}
	}
	return false
}

func isOptionalSchemaSection(section map[string]any) bool {
	id := strings.TrimSpace(stringValue(section["id"]))
	sectionType := strings.TrimSpace(stringValue(section["type"]))

	switch id {
	case "partners", "partner-logos", "partner-wall", "timeline", "footer-links":
		return true
	}

	switch sectionType {
	case "partner-logo-wall", "logo-wall", "timeline", "footer-links":
		return true
	}

	return false
}

func extractNavigationItems(navigation map[string]any) []any {
	for _, key := range []string{"menus", "items", "links", "navItems", "navigationItems"} {
		items, ok := navigation[key].([]any)
		if ok && len(items) > 0 {
			return items
		}
	}
	return nil
}

func hasAnyHTMLID(idSet map[string]struct{}, candidates ...string) bool {
	for _, id := range candidates {
		if _, ok := idSet[id]; ok {
			return true
		}
	}
	return false
}

func schemaHasAnySectionID(schema map[string]any, candidates ...string) bool {
	return schemaHasAnySection(schema, func(section map[string]any) bool {
		id := strings.TrimSpace(stringValue(section["id"]))
		for _, candidate := range candidates {
			if id == candidate {
				return true
			}
		}
		return false
	})
}

func schemaHasAnySection(schema map[string]any, predicate func(section map[string]any) bool) bool {
	sections, ok := schema["sections"].([]any)
	if !ok {
		return false
	}

	for _, section := range sections {
		sectionMap, ok := section.(map[string]any)
		if !ok {
			continue
		}
		if predicate(sectionMap) {
			return true
		}
	}
	return false
}

func collectHTMLAttributeValues(root *nethtml.Node, attrName string) map[string]struct{} {
	values := map[string]struct{}{}
	var walk func(*nethtml.Node)
	walk = func(node *nethtml.Node) {
		if node == nil {
			return
		}
		for _, attr := range node.Attr {
			if attr.Key == attrName {
				value := strings.TrimSpace(attr.Val)
				if value != "" {
					values[value] = struct{}{}
				}
			}
		}
		for child := node.FirstChild; child != nil; child = child.NextSibling {
			walk(child)
		}
	}
	walk(root)
	return values
}

func hasHTMLElement(root *nethtml.Node, tagName string) bool {
	var walk func(*nethtml.Node) bool
	walk = func(node *nethtml.Node) bool {
		if node == nil {
			return false
		}
		if node.Type == nethtml.ElementNode && strings.EqualFold(node.Data, tagName) {
			return true
		}
		for child := node.FirstChild; child != nil; child = child.NextSibling {
			if walk(child) {
				return true
			}
		}
		return false
	}
	return walk(root)
}

func collectHTMLAttributeList(root *nethtml.Node, attrName string) []string {
	var values []string
	var walk func(*nethtml.Node)
	walk = func(node *nethtml.Node) {
		if node == nil {
			return
		}
		for _, attr := range node.Attr {
			if attr.Key == attrName {
				value := strings.TrimSpace(attr.Val)
				if value != "" {
					values = append(values, value)
				}
			}
		}
		for child := node.FirstChild; child != nil; child = child.NextSibling {
			walk(child)
		}
	}
	walk(root)
	return values
}

var htmlGetElementByIDPattern = regexp.MustCompile(`getElementById\(\s*['"]([^'"]+)['"]\s*\)`)

func extractHTMLGetElementByIDs(indexHTML string) []string {
	matches := htmlGetElementByIDPattern.FindAllStringSubmatch(indexHTML, -1)
	if len(matches) == 0 {
		return nil
	}

	ids := make([]string, 0, len(matches))
	seen := map[string]struct{}{}
	for _, match := range matches {
		if len(match) != 2 {
			continue
		}
		id := strings.TrimSpace(match[1])
		if id == "" {
			continue
		}
		if _, ok := seen[id]; ok {
			continue
		}
		seen[id] = struct{}{}
		ids = append(ids, id)
	}
	slices.Sort(ids)
	return ids
}

func mustMarshalSchemaText(schema map[string]any) string {
	text, err := marshalSchemaText(schema)
	if err != nil {
		return ""
	}
	return text
}

func getNestedString(data map[string]any, path string) string {
	current := any(data)
	for _, key := range strings.Split(path, ".") {
		next, ok := current.(map[string]any)
		if !ok {
			return ""
		}
		current, ok = next[key]
		if !ok {
			return ""
		}
	}
	return stringValue(current)
}

func stringValue(value any) string {
	switch v := value.(type) {
	case string:
		return v
	case map[string]any:
		if href := strings.TrimSpace(stringValue(v["href"])); href != "" {
			return href
		}
		if text := strings.TrimSpace(stringValue(v["text"])); text != "" {
			return text
		}
		return ""
	case nil:
		return ""
	default:
		return fmt.Sprintf("%v", value)
	}
}

type projectInfoParseResult struct {
	ProjectInfo      []systemReq.AISiteProjectInfoField
	RequiredFields   []systemReq.AISiteProjectInfoField
	MissingFields    []systemReq.AISiteProjectInfoField
	PendingQuestions []string
	AutoPlan         systemReq.AISiteAutoPlan
}

func parseProjectInfoResult(content string) (projectInfoParseResult, error) {
	jsonText := extractJSONBlock(content)
	if jsonText == "" {
		return projectInfoParseResult{}, fmt.Errorf("模型未返回有效 JSON")
	}

	var payload struct {
		ProjectInfo      []systemReq.AISiteProjectInfoField `json:"projectInfo"`
		RequiredFields   []systemReq.AISiteProjectInfoField `json:"requiredFields"`
		MissingFields    []systemReq.AISiteProjectInfoField `json:"missingFields"`
		PendingQuestions []string                           `json:"pendingQuestions"`
		AutoPlan         systemReq.AISiteAutoPlan           `json:"autoPlan"`
	}
	if err := json.Unmarshal([]byte(jsonText), &payload); err != nil {
		return projectInfoParseResult{}, fmt.Errorf("解析模型 JSON 失败: %w", err)
	}

	projectInfo := normalizeProjectInfoFields(payload.ProjectInfo)
	autoPlan := normalizeAutoPlan(payload.AutoPlan)
	requiredFields := normalizeRequiredFields(payload.RequiredFields, payload.MissingFields, projectInfo, autoPlan)
	missingFields := normalizeMissingFields(requiredFields)

	return projectInfoParseResult{
		ProjectInfo:      projectInfo,
		RequiredFields:   requiredFields,
		MissingFields:    missingFields,
		PendingQuestions: compactStrings(payload.PendingQuestions),
		AutoPlan:         autoPlan,
	}, nil
}

func extractJSONBlock(content string) string {
	content = strings.TrimSpace(content)
	if content == "" {
		return ""
	}
	if strings.HasPrefix(content, "```") {
		content = strings.TrimPrefix(content, "```json")
		content = strings.TrimPrefix(content, "```")
		content = strings.TrimSuffix(content, "```")
		content = strings.TrimSpace(content)
	}

	if block := extractBalancedJSONObject(content); block != "" {
		return block
	}

	start := strings.Index(content, "{")
	end := strings.LastIndex(content, "}")
	if start == -1 || end == -1 || end < start {
		return ""
	}
	return strings.TrimSpace(content[start : end+1])
}

func extractBalancedJSONObject(content string) string {
	start := strings.Index(content, "{")
	if start == -1 {
		return ""
	}

	depth := 0
	inString := false
	escaped := false
	for i := start; i < len(content); i++ {
		ch := content[i]
		if inString {
			if escaped {
				escaped = false
				continue
			}
			if ch == '\\' {
				escaped = true
				continue
			}
			if ch == '"' {
				inString = false
			}
			continue
		}

		switch ch {
		case '"':
			inString = true
		case '{':
			depth++
		case '}':
			depth--
			if depth == 0 {
				return strings.TrimSpace(content[start : i+1])
			}
			if depth < 0 {
				return ""
			}
		}
	}

	return ""
}

func extractNamedJSONObject(content, fieldName string) string {
	matchIndexes := regexp.MustCompile(`(?i)(?:"` + regexp.QuoteMeta(fieldName) + `"|` + regexp.QuoteMeta(fieldName) + `)\s*:`).FindStringIndex(content)
	if len(matchIndexes) != 2 {
		return ""
	}

	remainder := content[matchIndexes[1]:]
	objectStart := strings.Index(remainder, "{")
	if objectStart == -1 {
		return ""
	}

	return extractBalancedJSONObject(remainder[objectStart:])
}

func normalizeProjectInfoFields(fields []systemReq.AISiteProjectInfoField) []systemReq.AISiteProjectInfoField {
	result := make([]systemReq.AISiteProjectInfoField, 0, len(fields))
	seen := make(map[string]struct{}, len(fields))
	for _, field := range fields {
		field.Key = strings.TrimSpace(field.Key)
		if field.Key == "" {
			continue
		}
		if _, exists := seen[field.Key]; exists {
			continue
		}
		field.Label = strings.TrimSpace(field.Label)
		field.Value = strings.TrimSpace(field.Value)
		field.Description = strings.TrimSpace(field.Description)
		if field.Missing && field.Value != "" {
			field.Missing = false
		}
		seen[field.Key] = struct{}{}
		result = append(result, field)
	}
	return result
}

func normalizeRequiredFields(requiredFields, rawMissingFields, projectInfo []systemReq.AISiteProjectInfoField, autoPlan systemReq.AISiteAutoPlan) []systemReq.AISiteProjectInfoField {
	allowed := map[string]struct{}{
		"project_name":     {},
		"business_type":    {},
		"target_users":     {},
		"core_functions":   {},
		"module_tabs":      {},
		"navigation_items": {},
		"theme_color":      {},
		"references":       {},
	}
	result := make([]systemReq.AISiteProjectInfoField, 0, len(requiredFields)+len(rawMissingFields)+len(projectInfo))
	seen := make(map[string]struct{}, len(requiredFields)+len(rawMissingFields)+len(projectInfo))

	appendField := func(field systemReq.AISiteProjectInfoField) {
		field.Key = strings.TrimSpace(field.Key)
		if field.Key == "" {
			return
		}
		if _, ok := allowed[field.Key]; !ok {
			return
		}
		if _, exists := seen[field.Key]; exists {
			return
		}
		field.Label = strings.TrimSpace(field.Label)
		field.Value = strings.TrimSpace(field.Value)
		field.Description = strings.TrimSpace(field.Description)
		field.Missing = true
		seen[field.Key] = struct{}{}
		result = append(result, field)
	}

	for _, field := range requiredFields {
		appendField(field)
	}
	for _, field := range rawMissingFields {
		appendField(field)
	}
	for _, field := range projectInfo {
		if field.Missing || strings.TrimSpace(field.Key) == "references" {
			appendField(field)
		}
	}

	if _, ok := seen["module_tabs"]; !ok {
		appendField(systemReq.AISiteProjectInfoField{
			Key:         "module_tabs",
			Label:       "模块 Tab 选择",
			Value:       formatAISiteModuleTabsForRequiredField(autoPlan.ModuleTabs),
			Missing:     true,
			Description: "前端读取 autoPlan.moduleTabs 展示 8 个模块 Tab；只有 03/04/05 可修改或新增自定义导航内容，其余模块固定",
		})
	}

	if _, ok := seen["navigation_items"]; !ok {
		appendField(systemReq.AISiteProjectInfoField{
			Key:         "navigation_items",
			Label:       "导航栏选择",
			Value:       strings.Join(autoPlan.NavigationItems, "、"),
			Missing:     true,
			Description: "前端读取 autoPlan.navigationItems 展示最终导航栏；导航顺序必须和 8 个模块 Tab 中的可导航模块一致",
		})
	}

	if _, ok := seen["references"]; !ok {
		appendField(systemReq.AISiteProjectInfoField{
			Key:         "references",
			Label:       "参考网站",
			Value:       "",
			Missing:     true,
			Description: "选填，可填写参考网站、竞品网站或希望模仿的网站，用于辅助后续 PRD 和页面生成",
		})
	}

	return result
}

func formatAISiteModuleTabsForRequiredField(tabs []systemReq.AISiteModuleTabItem) string {
	parts := make([]string, 0, len(tabs))
	for _, tab := range tabs {
		if strings.TrimSpace(tab.Index) == "" || strings.TrimSpace(tab.TabName) == "" {
			continue
		}
		status := "固定"
		if tab.Editable {
			status = "可编辑"
		}
		parts = append(parts, fmt.Sprintf("%s %s=%s（%s）", strings.TrimSpace(tab.Index), strings.TrimSpace(tab.Module), strings.TrimSpace(tab.TabName), status))
	}
	return strings.Join(parts, "；")
}

func normalizeMissingFields(requiredFields []systemReq.AISiteProjectInfoField) []systemReq.AISiteProjectInfoField {
	result := make([]systemReq.AISiteProjectInfoField, 0, len(requiredFields))
	result = append(result, requiredFields...)
	return result
}

func normalizeAutoPlan(plan systemReq.AISiteAutoPlan) systemReq.AISiteAutoPlan {
	plan.ProjectPositioning = strings.TrimSpace(plan.ProjectPositioning)
	plan.PageScope = compactStrings(plan.PageScope)
	plan.CoreModules = compactStrings(plan.CoreModules)
	plan.NavigationItems = compactStrings(plan.NavigationItems)
	plan.ModuleTabs = normalizeAISiteModuleTabs(plan.ModuleTabs, plan.NavigationItems, plan.CoreModules)
	plan.NavigationItems = navigationItemsFromAISiteModuleTabs(plan.ModuleTabs)
	plan.VisualStyle = compactStrings(plan.VisualStyle)
	plan.ContentSuggestions = compactStrings(plan.ContentSuggestions)
	plan.FunctionOptions = normalizeOptionItems(plan.FunctionOptions)
	if len(plan.FunctionOptions) > 5 {
		plan.FunctionOptions = plan.FunctionOptions[:5]
	}
	return plan
}

func normalizeAISiteModuleTabs(raw []systemReq.AISiteModuleTabItem, navigationItems []string, coreModules []string) []systemReq.AISiteModuleTabItem {
	defaults := defaultAISiteModuleTabs()
	byModule := map[string]systemReq.AISiteModuleTabItem{}
	byIndex := map[string]systemReq.AISiteModuleTabItem{}
	for _, item := range raw {
		item.Index = strings.TrimSpace(item.Index)
		item.Module = strings.TrimSpace(item.Module)
		item.TabName = strings.TrimSpace(item.TabName)
		item.DefaultTabName = strings.TrimSpace(item.DefaultTabName)
		item.Description = strings.TrimSpace(item.Description)
		item.TemplateModules = compactStrings(item.TemplateModules)
		if item.Module != "" {
			byModule[item.Module] = item
		}
		if item.Index != "" {
			byIndex[item.Index] = item
		}
	}

	for i := range defaults {
		item := defaults[i]
		if override, ok := byModule[item.Module]; ok {
			item.TabName = firstNonEmptyString(override.TabName, item.TabName)
			item.Selected = override.Selected || item.Selected
			item.Custom = override.Custom
			item.Description = firstNonEmptyString(override.Description, item.Description)
		} else if override, ok := byIndex[item.Index]; ok {
			item.TabName = firstNonEmptyString(override.TabName, item.TabName)
			item.Selected = override.Selected || item.Selected
			item.Custom = override.Custom
			item.Description = firstNonEmptyString(override.Description, item.Description)
		}
		item.DefaultTabName = defaults[i].DefaultTabName
		item.Editable = item.Index == "03" || item.Index == "04" || item.Index == "05"
		item.Locked = !item.Editable
		if item.Editable {
			item.TemplateModules = []string{"03-产品或服务介绍", "04-核心优势", "05-案例展示"}
		} else {
			item.TemplateModules = nil
			item.Custom = false
		}
		defaults[i] = item
	}

	editableIndexes := []int{2, 3, 4}
	candidates := append([]string{}, navigationItems...)
	candidates = append(candidates, coreModules...)
	seen := map[string]struct{}{}
	var editableNames []string
	for _, candidate := range candidates {
		name := strings.TrimSpace(candidate)
		if name == "" {
			continue
		}
		if isFixedAISiteModuleTabName(name) {
			continue
		}
		if _, ok := seen[name]; ok {
			continue
		}
		seen[name] = struct{}{}
		editableNames = append(editableNames, name)
	}
	for i, name := range editableNames {
		if i >= len(editableIndexes) {
			break
		}
		idx := editableIndexes[i]
		defaults[idx].TabName = name
		defaults[idx].Custom = name != defaults[idx].DefaultTabName
	}

	return defaults
}

func defaultAISiteModuleTabs() []systemReq.AISiteModuleTabItem {
	return []systemReq.AISiteModuleTabItem{
		{Index: "01", Module: "01-顶部导航", TabName: "顶部导航", DefaultTabName: "顶部导航", Editable: false, Locked: true, Selected: true, Description: "固定顶部导航模块"},
		{Index: "02", Module: "02-首屏展示", TabName: "首页", DefaultTabName: "首页", Editable: false, Locked: true, Selected: true, Description: "固定首页首屏模块"},
		{Index: "03", Module: "03-产品或服务介绍", TabName: "产品服务", DefaultTabName: "产品服务", Editable: true, Locked: false, Selected: true, TemplateModules: []string{"03-产品或服务介绍", "04-核心优势", "05-案例展示"}, Description: "可编辑核心内容模块，可承载用户自定义导航内容"},
		{Index: "04", Module: "04-核心优势", TabName: "核心优势", DefaultTabName: "核心优势", Editable: true, Locked: false, Selected: true, TemplateModules: []string{"03-产品或服务介绍", "04-核心优势", "05-案例展示"}, Description: "可编辑核心内容模块，可承载用户自定义导航内容"},
		{Index: "05", Module: "05-案例展示", TabName: "案例展示", DefaultTabName: "案例展示", Editable: true, Locked: false, Selected: true, TemplateModules: []string{"03-产品或服务介绍", "04-核心优势", "05-案例展示"}, Description: "可编辑核心内容模块，可承载用户自定义导航内容"},
		{Index: "06", Module: "06-关于我们", TabName: "关于我们", DefaultTabName: "关于我们", Editable: false, Locked: true, Selected: true, Description: "固定关于我们模块"},
		{Index: "07", Module: "07-联系我们", TabName: "联系我们", DefaultTabName: "联系我们", Editable: false, Locked: true, Selected: true, Description: "固定联系我们模块"},
		{Index: "08", Module: "08-页脚", TabName: "页脚", DefaultTabName: "页脚", Editable: false, Locked: true, Selected: true, Description: "固定页脚模块"},
	}
}

func navigationItemsFromAISiteModuleTabs(tabs []systemReq.AISiteModuleTabItem) []string {
	var items []string
	for _, tab := range tabs {
		switch tab.Index {
		case "02", "03", "04", "05", "06", "07":
			if tab.Selected && strings.TrimSpace(tab.TabName) != "" {
				items = append(items, strings.TrimSpace(tab.TabName))
			}
		}
	}
	return items
}

func isFixedAISiteModuleTabName(name string) bool {
	for _, fixed := range []string{"顶部导航", "首页", "关于我们", "联系我们", "页脚"} {
		if name == fixed {
			return true
		}
	}
	return false
}

func firstNonEmptyString(values ...string) string {
	for _, value := range values {
		if strings.TrimSpace(value) != "" {
			return strings.TrimSpace(value)
		}
	}
	return ""
}

func normalizeOptionItems(items []systemReq.AISiteOptionItem) []systemReq.AISiteOptionItem {
	result := make([]systemReq.AISiteOptionItem, 0, len(items))
	seen := make(map[string]struct{}, len(items))
	for _, item := range items {
		item.Key = strings.TrimSpace(item.Key)
		item.Label = strings.TrimSpace(item.Label)
		item.Description = strings.TrimSpace(item.Description)
		if item.Key == "" || item.Label == "" {
			continue
		}
		if _, exists := seen[item.Key]; exists {
			continue
		}
		seen[item.Key] = struct{}{}
		result = append(result, item)
	}
	return result
}
