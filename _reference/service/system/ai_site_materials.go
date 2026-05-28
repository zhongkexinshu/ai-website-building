package system

import (
	"archive/zip"
	"bytes"
	"context"
	"encoding/base64"
	"encoding/xml"
	"fmt"
	"image"
	"image/color"
	_ "image/jpeg"
	"image/png"
	"io"
	"mime"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"time"

	systemReq "github.com/flipped-aurora/gin-vue-admin/server/model/system/request"
	arkmodel "github.com/volcengine/volcengine-go-sdk/service/arkruntime/model"
	"github.com/volcengine/volcengine-go-sdk/service/arkruntime/model/responses"
	"golang.org/x/image/draw"
	"golang.org/x/image/font"
	"golang.org/x/image/font/basicfont"
	"golang.org/x/image/math/fixed"
)

const maxAISiteDocumentDownloadBytes = 30 << 20
const maxAISiteExtractedTextRunes = 12000
const maxAISiteEmbeddedImages = 5
const maxAISitePPTSlideImages = 8
const maxAISiteEmbeddedImageBytes = 2 << 20

type aiSiteMaterialKind string

const (
	aiSiteMaterialKindImage   aiSiteMaterialKind = "image"
	aiSiteMaterialKindFile    aiSiteMaterialKind = "file"
	aiSiteMaterialKindLink    aiSiteMaterialKind = "link"
	aiSiteMaterialKindUnknown aiSiteMaterialKind = "unknown"
)

type aiSiteMaterial struct {
	URL      string
	Filename string
	Ext      string
	Kind     aiSiteMaterialKind
}

func buildProjectInfoInput(req systemReq.AISiteProjectInfoRequest) string {
	var builder strings.Builder
	if content := strings.TrimSpace(req.Content); content != "" {
		builder.WriteString("用户输入内容：\n")
		builder.WriteString(content)
	}

	materials := classifyAISiteMaterials(req.Urls)
	if len(materials) > 0 {
		if builder.Len() > 0 {
			builder.WriteString("\n\n")
		}
		builder.WriteString("用户上传/提供的资料清单：\n")
		for idx, material := range materials {
			builder.WriteString("- ")
			builder.WriteString(materialDescriptor(material, idx+1))
			builder.WriteString("\n")
		}
		builder.WriteString("\n请优先读取资料原文和图片内容，再整理项目基本信息、参考网站、页面结构、视觉要求、素材建议和后续 schema.json 需要使用的字段。")
	}

	builder.WriteString("\n\n公司信息优先规则：如果用户输入内容中包含公司名称、官网名称、品牌名称、公司手机号/联系电话、邮箱、地址、联系人等公司信息，后续整理项目资料、生成 PRD、生成 schema.json 时必须优先使用这些用户输入的信息；不得用 URL 页面信息或模型推测信息覆盖用户已明确输入的公司信息。")
	return strings.TrimSpace(builder.String())
}

func buildProjectInfoResponsesInput(ctx context.Context, req systemReq.AISiteProjectInfoRequest) (*responses.ResponsesInput, error) {
	materials := classifyAISiteMaterials(req.Urls)
	if len(materials) == 0 {
		return &responses.ResponsesInput{
			Union: &responses.ResponsesInput_StringValue{
				StringValue: buildProjectInfoInput(req),
			},
		}, nil
	}

	contentItems := make([]*responses.ContentItem, 0, 4+len(materials)*2)
	if content := strings.TrimSpace(req.Content); content != "" {
		contentItems = append(contentItems, textContentItem("用户输入内容：\n"+content))
	}
	contentItems = append(contentItems, textContentItem("下面是用户上传/提供的资料，仅支持 jpeg/jpg/png/doc/docx/ppt/pdf。请优先阅读文件原文与图片内容，提取可用于后续网站分析的信息，包括项目名称、公司信息、主营业务、目标用户、核心功能、参考网站、页面结构、视觉风格、图片风格、素材语义、可放入 schema.json 的字段。"))

	for idx, material := range materials {
		contentItems = append(contentItems, textContentItem(materialInstruction(material, idx+1)))
		switch material.Kind {
		case aiSiteMaterialKindImage:
			urlValue := material.URL
			contentItems = append(contentItems, &responses.ContentItem{
				Union: &responses.ContentItem_Image{
					Image: &responses.ContentItemImage{
						Type:     responses.ContentItemType_input_image,
						Detail:   responses.ContentItemImageDetail_auto.Enum(),
						ImageUrl: &urlValue,
					},
				},
			})
		case aiSiteMaterialKindFile:
			if material.Ext == "pdf" {
				urlValue := material.URL
				contentItems = append(contentItems, &responses.ContentItem{
					Union: &responses.ContentItem_File{
						File: &responses.ContentItemFile{
							Type:    responses.ContentItemType_input_file,
							FileUrl: &urlValue,
						},
					},
				})
				continue
			}

			text, images, err := extractAISiteOfficeMaterial(ctx, material)
			if err != nil {
				return nil, err
			}
			contentItems = append(contentItems, textContentItem(materialDescriptor(material, idx+1)+" 的后端预处理文本如下：\n"+text))
			for imageIndex, imageDataURL := range images {
				contentItems = append(contentItems, textContentItem(fmt.Sprintf("%s 内嵌图片 %d：请识别图片内容，并推荐放到后续 HTML 的哪个 section。", material.Filename, imageIndex+1)))
				imageURL := imageDataURL
				contentItems = append(contentItems, &responses.ContentItem{
					Union: &responses.ContentItem_Image{
						Image: &responses.ContentItemImage{
							Type:     responses.ContentItemType_input_image,
							Detail:   responses.ContentItemImageDetail_auto.Enum(),
							ImageUrl: &imageURL,
						},
					},
				})
			}
		}
	}

	return &responses.ResponsesInput{
		Union: &responses.ResponsesInput_ListValue{
			ListValue: &responses.InputItemList{
				ListValue: []*responses.InputItem{
					{
						Union: &responses.InputItem_EasyMessage{
							EasyMessage: &responses.ItemEasyMessage{
								Type: responses.ItemType_message.Enum(),
								Role: responses.MessageRole_user,
								Content: &responses.MessageContent{
									Union: &responses.MessageContent_ListValue{
										ListValue: &responses.ContentItemList{
											ListValue: contentItems,
										},
									},
								},
							},
						},
					},
				},
			},
		},
	}, nil
}

func buildProjectInfoChatCompletionRequest(modelName, instructions string, req systemReq.AISiteProjectInfoRequest) arkmodel.CreateChatCompletionRequest {
	materials := classifyAISiteMaterials(req.Urls)
	parts := make([]*arkmodel.ChatCompletionMessageContentPart, 0, len(materials)+3)
	parts = append(parts, &arkmodel.ChatCompletionMessageContentPart{
		Type: arkmodel.ChatCompletionMessageContentPartTypeText,
		Text: strings.TrimSpace(instructions) + "\n\n" + buildProjectInfoInput(req),
	})

	for idx, material := range materials {
		parts = append(parts, &arkmodel.ChatCompletionMessageContentPart{
			Type: arkmodel.ChatCompletionMessageContentPartTypeText,
			Text: materialInstruction(material, idx+1),
		})
		if material.Kind == aiSiteMaterialKindImage {
			parts = append(parts, &arkmodel.ChatCompletionMessageContentPart{
				Type: arkmodel.ChatCompletionMessageContentPartTypeImageURL,
				ImageURL: &arkmodel.ChatMessageImageURL{
					URL:    material.URL,
					Detail: arkmodel.ImageURLDetailAuto,
				},
			})
		}
	}

	maxTokens := 4096
	temperature := float32(0)
	return arkmodel.CreateChatCompletionRequest{
		Model: modelName,
		Messages: []*arkmodel.ChatCompletionMessage{
			{
				Role: arkmodel.ChatMessageRoleUser,
				Content: &arkmodel.ChatCompletionMessageContent{
					ListValue: parts,
				},
			},
		},
		MaxTokens:   &maxTokens,
		Temperature: &temperature,
	}
}

func shouldUseChatImageUnderstanding(req systemReq.AISiteProjectInfoRequest) bool {
	materials := classifyAISiteMaterials(req.Urls)
	if len(materials) == 0 {
		return false
	}
	for _, material := range materials {
		if material.Kind != aiSiteMaterialKindImage {
			return false
		}
	}
	return true
}

func classifyAISiteMaterials(rawURLs []string) []aiSiteMaterial {
	result := make([]aiSiteMaterial, 0, len(rawURLs))
	seen := make(map[string]struct{}, len(rawURLs))
	for _, raw := range rawURLs {
		raw = strings.TrimSpace(raw)
		if raw == "" {
			continue
		}
		if _, ok := seen[raw]; ok {
			continue
		}
		seen[raw] = struct{}{}

		material := aiSiteMaterial{
			URL:      raw,
			Filename: materialTitleFromURL(raw),
			Ext:      strings.ToLower(strings.TrimPrefix(filepath.Ext(materialPathFromURL(raw)), ".")),
			Kind:     aiSiteMaterialKindUnknown,
		}

		switch {
		case isImageURL(material.Ext):
			material.Kind = aiSiteMaterialKindImage
		case isFileURL(material.Ext):
			material.Kind = aiSiteMaterialKindFile
		default:
			material.Kind = aiSiteMaterialKindUnknown
		}

		result = append(result, material)
	}
	return result
}

func validateAISiteMaterialURLs(rawURLs []string) error {
	for _, material := range classifyAISiteMaterials(rawURLs) {
		if material.Kind == aiSiteMaterialKindUnknown {
			if material.Ext == "" {
				return fmt.Errorf("urls 仅支持 jpeg、jpg、png、doc、docx、ppt、pdf 文件，当前 URL 无法识别文件格式: %s", material.URL)
			}
			return fmt.Errorf("urls 仅支持 jpeg、jpg、png、doc、docx、ppt、pdf 文件，不支持 .%s: %s", material.Ext, material.URL)
		}
	}
	return nil
}

func extractAISiteOfficeMaterial(ctx context.Context, material aiSiteMaterial) (string, []string, error) {
	localPath, cleanup, err := downloadAISiteMaterial(ctx, material)
	if err != nil {
		return "", nil, err
	}
	defer cleanup()

	switch material.Ext {
	case "docx":
		return extractDocxMaterial(localPath)
	case "doc":
		if converted, convertedCleanup, convertErr := convertDocToDocx(ctx, localPath); convertErr == nil {
			defer convertedCleanup()
			return extractDocxMaterial(converted)
		}
		text, err := extractDocTextWithTextutil(ctx, localPath)
		if err != nil {
			return "", nil, err
		}
		return text, nil, nil
	case "ppt":
		text, images, err := extractPPTMaterial(ctx, localPath)
		if err != nil {
			return "", nil, err
		}
		return text, images, nil
	default:
		return "", nil, fmt.Errorf("不支持的文档类型: %s", material.Ext)
	}
}

func downloadAISiteMaterial(ctx context.Context, material aiSiteMaterial) (string, func(), error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, material.URL, nil)
	if err != nil {
		return "", func() {}, fmt.Errorf("创建下载请求失败: %w", err)
	}

	client := &http.Client{Timeout: 60 * time.Second}
	resp, err := client.Do(req)
	if err != nil {
		return "", func() {}, fmt.Errorf("下载资料失败: %w", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return "", func() {}, fmt.Errorf("下载资料失败，状态码=%d: %s", resp.StatusCode, material.URL)
	}

	tmpDir, err := os.MkdirTemp("", "ai-site-material-*")
	if err != nil {
		return "", func() {}, fmt.Errorf("创建临时目录失败: %w", err)
	}

	fileName := material.Filename
	if fileName == "" {
		fileName = "material"
	}
	fileName = sanitizeFileName(fileName)
	if filepath.Ext(fileName) == "" && material.Ext != "" {
		fileName += "." + material.Ext
	}
	localPath := filepath.Join(tmpDir, fileName)

	file, err := os.Create(localPath)
	if err != nil {
		_ = os.RemoveAll(tmpDir)
		return "", func() {}, fmt.Errorf("创建临时文件失败: %w", err)
	}

	limited := io.LimitReader(resp.Body, maxAISiteDocumentDownloadBytes+1)
	written, err := io.Copy(file, limited)
	closeErr := file.Close()
	if err != nil {
		_ = os.RemoveAll(tmpDir)
		return "", func() {}, fmt.Errorf("保存资料失败: %w", err)
	}
	if closeErr != nil {
		_ = os.RemoveAll(tmpDir)
		return "", func() {}, fmt.Errorf("关闭临时文件失败: %w", closeErr)
	}
	if written > maxAISiteDocumentDownloadBytes {
		_ = os.RemoveAll(tmpDir)
		return "", func() {}, fmt.Errorf("资料超过大小限制: %s", material.URL)
	}

	return localPath, func() {
		_ = os.RemoveAll(tmpDir)
	}, nil
}

func extractDocxMaterial(localPath string) (string, []string, error) {
	file, err := os.Open(localPath)
	if err != nil {
		return "", nil, fmt.Errorf("打开 docx 文件失败: %w", err)
	}
	defer file.Close()

	stat, err := file.Stat()
	if err != nil {
		return "", nil, fmt.Errorf("读取 docx 文件信息失败: %w", err)
	}

	readerAt, ok := any(file).(io.ReaderAt)
	if !ok {
		return "", nil, fmt.Errorf("docx 文件不支持随机读取")
	}
	zipReader, err := zip.NewReader(readerAt, stat.Size())
	if err != nil {
		return "", nil, fmt.Errorf("解析 docx 压缩包失败: %w", err)
	}

	text, err := extractDocxTextFromZip(zipReader)
	if err != nil {
		return "", nil, err
	}

	images, err := extractZipImages(zipReader, "word/media/", maxAISiteEmbeddedImages)
	if err != nil {
		return "", nil, err
	}
	return text, images, nil
}

func extractDocTextWithTextutil(ctx context.Context, localPath string) (string, error) {
	tmpDir, err := os.MkdirTemp("", "ai-site-doc-*")
	if err != nil {
		return "", fmt.Errorf("创建文档临时目录失败: %w", err)
	}
	defer os.RemoveAll(tmpDir)

	outPath := filepath.Join(tmpDir, "document.txt")
	textutilPath, err := exec.LookPath("textutil")
	if err != nil {
		return "", fmt.Errorf("textutil 不可用，无法解析 .doc 文件")
	}

	cmd := exec.CommandContext(ctx, textutilPath, "-convert", "txt", "-output", outPath, localPath)
	output, err := cmd.CombinedOutput()
	if err != nil {
		return "", fmt.Errorf("解析 .doc 文件失败: %w: %s", err, strings.TrimSpace(string(output)))
	}

	content, err := os.ReadFile(outPath)
	if err != nil {
		return "", fmt.Errorf("读取 .doc 转换结果失败: %w", err)
	}
	return trimAISiteText(string(content)), nil
}

func convertDocToDocx(ctx context.Context, localPath string) (string, func(), error) {
	tmpDir, err := os.MkdirTemp("", "ai-site-docx-*")
	if err != nil {
		return "", func() {}, fmt.Errorf("创建 doc 转换目录失败: %w", err)
	}

	textutilPath, err := exec.LookPath("textutil")
	if err != nil {
		_ = os.RemoveAll(tmpDir)
		return "", func() {}, fmt.Errorf("textutil 不可用，无法转换 .doc 文件")
	}

	outputPath := filepath.Join(tmpDir, "converted.docx")
	cmd := exec.CommandContext(ctx, textutilPath, "-convert", "docx", "-output", outputPath, localPath)
	output, err := cmd.CombinedOutput()
	if err != nil {
		_ = os.RemoveAll(tmpDir)
		return "", func() {}, fmt.Errorf("转换 .doc 为 docx 失败: %w: %s", err, strings.TrimSpace(string(output)))
	}
	if _, err := os.Stat(outputPath); err != nil {
		_ = os.RemoveAll(tmpDir)
		return "", func() {}, fmt.Errorf("doc 转换结果不存在: %w", err)
	}
	return outputPath, func() { _ = os.RemoveAll(tmpDir) }, nil
}

func extractPPTMaterial(ctx context.Context, localPath string) (string, []string, error) {
	if isZipLikeFile(localPath) {
		return extractPPTXMaterial(localPath)
	}

	if images, err := convertPPTToImagesWithQuickLook(ctx, localPath); err == nil && len(images) > 0 {
		return "PPT 已转换为图片，已提取为幻灯片预览图。", images, nil
	}

	if images, err := convertPPTToImagesWithSofficeAndPython(ctx, localPath); err == nil && len(images) > 0 {
		return "PPT 已转换为图片，已提取为幻灯片预览图。", images, nil
	}

	return "", nil, fmt.Errorf("PPT 转图片失败，请确认服务器是否具备可用的转换工具")
}

func extractPPTXMaterial(localPath string) (string, []string, error) {
	file, err := os.Open(localPath)
	if err != nil {
		return "", nil, fmt.Errorf("打开 pptx 文件失败: %w", err)
	}
	defer file.Close()

	stat, err := file.Stat()
	if err != nil {
		return "", nil, fmt.Errorf("读取 pptx 文件信息失败: %w", err)
	}

	readerAt, ok := any(file).(io.ReaderAt)
	if !ok {
		return "", nil, fmt.Errorf("pptx 文件不支持随机读取")
	}
	zipReader, err := zip.NewReader(readerAt, stat.Size())
	if err != nil {
		return "", nil, fmt.Errorf("解析 pptx 压缩包失败: %w", err)
	}

	slideNames := make([]string, 0)
	for _, file := range zipReader.File {
		if strings.HasPrefix(file.Name, "ppt/slides/slide") && strings.HasSuffix(file.Name, ".xml") {
			slideNames = append(slideNames, file.Name)
		}
	}
	sort.Strings(slideNames)

	var textParts []string
	var images []string
	for _, slideName := range slideNames {
		slideText, slideImages, err := parsePPTXSlide(zipReader, slideName)
		if err != nil {
			continue
		}
		if strings.TrimSpace(slideText) != "" {
			textParts = append(textParts, slideText)
		}
		if len(slideImages) > 0 {
			images = append(images, slideImages...)
		}
		if len(images) >= maxAISitePPTSlideImages {
			images = images[:maxAISitePPTSlideImages]
			break
		}
	}

	if len(images) == 0 {
		return "", nil, fmt.Errorf("pptx 未提取到有效幻灯片图片")
	}
	return trimAISiteText(strings.Join(textParts, "\n\n")), images, nil
}

func parsePPTXSlide(zipReader *zip.Reader, slideName string) (string, []string, error) {
	slideFile := findZipFile(zipReader, slideName)
	if slideFile == nil {
		return "", nil, fmt.Errorf("未找到幻灯片文件: %s", slideName)
	}

	data, err := readZipFile(slideFile)
	if err != nil {
		return "", nil, err
	}

	relationships := map[string]string{}
	relsFile := findZipFile(zipReader, filepath.ToSlash(filepath.Join(filepath.Dir(slideName), "_rels", filepath.Base(slideName)+".rels")))
	if relsFile != nil {
		relsData, err := readZipFile(relsFile)
		if err == nil {
			relationships = parsePPTXRelationships(relsData)
		}
	}

	text, embedIDs := parsePPTXSlideXML(data)
	renderImages := make([]image.Image, 0, 4)
	for _, embedID := range embedIDs {
		target, ok := relationships[embedID]
		if !ok {
			continue
		}
		target = strings.TrimSpace(target)
		if target == "" {
			continue
		}
		targetPath := filepath.ToSlash(filepath.Clean(filepath.Join(filepath.Dir(slideName), target)))
		targetPath = strings.TrimPrefix(targetPath, "./")
		targetPath = strings.TrimPrefix(targetPath, "/")
		if strings.HasPrefix(targetPath, "ppt/") {
			// ok
		} else if strings.HasPrefix(target, "../") {
			targetPath = filepath.ToSlash(filepath.Clean(filepath.Join("ppt/slides", target)))
		}
		imageData, err := readZipFileByName(zipReader, targetPath)
		if err != nil {
			continue
		}
		if len(imageData) > maxAISiteEmbeddedImageBytes {
			continue
		}
		img, _, err := image.Decode(bytes.NewReader(imageData))
		if err != nil {
			continue
		}
		renderImages = append(renderImages, img)
		if len(renderImages) >= 4 {
			break
		}
	}
	preview, err := renderSlidePreviewImage(filepath.Base(slideName), trimAISiteText(text), renderImages)
	if err != nil {
		return trimAISiteText(text), nil, err
	}
	mimeType := mime.TypeByExtension(".png")
	return trimAISiteText(text), []string{buildDataURL(mimeType, preview)}, nil
}

func parsePPTXSlideXML(data []byte) (string, []string) {
	decoder := xml.NewDecoder(strings.NewReader(string(data)))
	var textParts []string
	var embedIDs []string
	var inText bool
	for {
		token, err := decoder.Token()
		if err != nil {
			break
		}
		switch t := token.(type) {
		case xml.StartElement:
			switch t.Name.Local {
			case "t":
				inText = true
			case "br", "p":
				if t.Name.Local == "p" {
					textParts = append(textParts, "\n")
				}
			case "blip":
				for _, attr := range t.Attr {
					if attr.Name.Local == "embed" && strings.TrimSpace(attr.Value) != "" {
						embedIDs = append(embedIDs, strings.TrimSpace(attr.Value))
					}
				}
			}
		case xml.EndElement:
			if t.Name.Local == "t" {
				inText = false
			}
			if t.Name.Local == "p" {
				textParts = append(textParts, "\n")
			}
		case xml.CharData:
			if inText {
				textParts = append(textParts, string(t))
			}
		}
	}
	return trimAISiteText(strings.Join(textParts, "")), uniqueStrings(embedIDs)
}

func parsePPTXRelationships(data []byte) map[string]string {
	decoder := xml.NewDecoder(strings.NewReader(string(data)))
	result := map[string]string{}
	for {
		token, err := decoder.Token()
		if err != nil {
			break
		}
		start, ok := token.(xml.StartElement)
		if !ok || start.Name.Local != "Relationship" {
			continue
		}
		var id, target string
		for _, attr := range start.Attr {
			switch attr.Name.Local {
			case "Id":
				id = strings.TrimSpace(attr.Value)
			case "Target":
				target = strings.TrimSpace(attr.Value)
			}
		}
		if id != "" && target != "" {
			result[id] = target
		}
	}
	return result
}

func convertPPTToImagesWithQuickLook(ctx context.Context, localPath string) ([]string, error) {
	qlmanagePath, err := exec.LookPath("qlmanage")
	if err != nil {
		return nil, err
	}

	tmpDir, err := os.MkdirTemp("", "ai-site-ppt-ql-*")
	if err != nil {
		return nil, err
	}
	defer os.RemoveAll(tmpDir)

	cmd := exec.CommandContext(ctx, qlmanagePath, "-t", "-s", "1600", "-o", tmpDir, localPath)
	if output, err := cmd.CombinedOutput(); err != nil {
		_ = output
		return nil, err
	}
	return collectImageFilesAsDataURLs(tmpDir)
}

func convertPPTToImagesWithSofficeAndPython(ctx context.Context, localPath string) ([]string, error) {
	sofficePath, err := exec.LookPath("soffice")
	if err != nil {
		return nil, err
	}
	pythonPath, err := exec.LookPath("python3")
	if err != nil {
		return nil, err
	}

	tmpDir, err := os.MkdirTemp("", "ai-site-ppt-*")
	if err != nil {
		return nil, err
	}
	defer os.RemoveAll(tmpDir)

	cmd := exec.CommandContext(ctx, sofficePath, "--headless", "--convert-to", "pdf", "--outdir", tmpDir, localPath)
	if output, err := cmd.CombinedOutput(); err != nil {
		_ = output
		return nil, err
	}

	base := strings.TrimSuffix(filepath.Base(localPath), filepath.Ext(localPath))
	pdfPath := filepath.Join(tmpDir, base+".pdf")
	if _, err := os.Stat(pdfPath); err != nil {
		return nil, err
	}

	script := `
import sys, fitz, os, tempfile
pdf_path = sys.argv[1]
out_dir = sys.argv[2]
doc = fitz.open(pdf_path)
for i, page in enumerate(doc):
    pix = page.get_pixmap(matrix=fitz.Matrix(2, 2), alpha=False)
    out = os.path.join(out_dir, f"page-{i+1}.png")
    pix.save(out)
`
	renderDir := filepath.Join(tmpDir, "rendered")
	if err := os.MkdirAll(renderDir, 0o755); err != nil {
		return nil, err
	}
	cmd = exec.CommandContext(ctx, pythonPath, "-c", script, pdfPath, renderDir)
	if output, err := cmd.CombinedOutput(); err != nil {
		_ = output
		return nil, err
	}

	return collectImageFilesAsDataURLs(renderDir)
}

func collectImageFilesAsDataURLs(dir string) ([]string, error) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil, err
	}
	sort.Slice(entries, func(i, j int) bool {
		return entries[i].Name() < entries[j].Name()
	})

	result := make([]string, 0, len(entries))
	for _, entry := range entries {
		if entry.IsDir() {
			continue
		}
		path := filepath.Join(dir, entry.Name())
		data, err := os.ReadFile(path)
		if err != nil {
			continue
		}
		mimeType := mime.TypeByExtension(strings.ToLower(filepath.Ext(entry.Name())))
		if mimeType == "" {
			mimeType = http.DetectContentType(data)
		}
		result = append(result, buildDataURL(mimeType, data))
	}
	return result, nil
}

func extractDocxTextFromZip(zipReader *zip.Reader) (string, error) {
	var builder strings.Builder
	for _, name := range []string{"word/document.xml", "word/header1.xml", "word/footer1.xml"} {
		file := findZipFile(zipReader, name)
		if file == nil {
			continue
		}
		data, err := readZipFile(file)
		if err != nil {
			continue
		}
		builder.WriteString(extractWordXMLText(data))
		builder.WriteString("\n")
	}
	text := trimAISiteText(builder.String())
	if text == "" {
		return "", fmt.Errorf("docx 未提取到有效文本")
	}
	return text, nil
}

func extractWordXMLText(data []byte) string {
	decoder := xml.NewDecoder(strings.NewReader(string(data)))
	var parts []string
	var inText bool
	for {
		token, err := decoder.Token()
		if err != nil {
			break
		}
		switch t := token.(type) {
		case xml.StartElement:
			switch t.Name.Local {
			case "t":
				inText = true
			case "br", "p":
				if t.Name.Local == "p" {
					parts = append(parts, "\n")
				}
			}
		case xml.EndElement:
			if t.Name.Local == "t" {
				inText = false
			}
			if t.Name.Local == "p" {
				parts = append(parts, "\n")
			}
		case xml.CharData:
			if inText {
				parts = append(parts, string(t))
			}
		}
	}
	return strings.Join(parts, "")
}

func extractZipImages(zipReader *zip.Reader, prefix string, limit int) ([]string, error) {
	if limit <= 0 {
		return nil, nil
	}
	result := make([]string, 0, limit)
	for _, file := range zipReader.File {
		if !strings.HasPrefix(file.Name, prefix) {
			continue
		}
		ext := strings.ToLower(filepath.Ext(file.Name))
		if !isImageURL(strings.TrimPrefix(ext, ".")) {
			continue
		}
		data, err := readZipFile(file)
		if err != nil {
			continue
		}
		if len(data) > maxAISiteEmbeddedImageBytes {
			continue
		}
		mimeType := mime.TypeByExtension(ext)
		if mimeType == "" {
			mimeType = http.DetectContentType(data)
		}
		result = append(result, buildDataURL(mimeType, data))
		if len(result) >= limit {
			break
		}
	}
	return result, nil
}

func readZipFile(file *zip.File) ([]byte, error) {
	rc, err := file.Open()
	if err != nil {
		return nil, err
	}
	defer rc.Close()
	return io.ReadAll(io.LimitReader(rc, maxAISiteDocumentDownloadBytes))
}

func readZipFileByName(zipReader *zip.Reader, name string) ([]byte, error) {
	file := findZipFile(zipReader, name)
	if file == nil {
		return nil, fmt.Errorf("未找到文件: %s", name)
	}
	return readZipFile(file)
}

func findZipFile(zipReader *zip.Reader, name string) *zip.File {
	for _, file := range zipReader.File {
		if filepath.ToSlash(file.Name) == filepath.ToSlash(name) {
			return file
		}
	}
	return nil
}

func buildDataURL(mimeType string, data []byte) string {
	if strings.TrimSpace(mimeType) == "" {
		mimeType = http.DetectContentType(data)
	}
	return fmt.Sprintf("data:%s;base64,%s", mimeType, base64.StdEncoding.EncodeToString(data))
}

func trimAISiteText(text string) string {
	text = strings.TrimSpace(text)
	if text == "" {
		return ""
	}
	runes := []rune(text)
	if len(runes) > maxAISiteExtractedTextRunes {
		runes = runes[:maxAISiteExtractedTextRunes]
	}
	return strings.TrimSpace(string(runes))
}

func uniqueStrings(items []string) []string {
	seen := make(map[string]struct{}, len(items))
	result := make([]string, 0, len(items))
	for _, item := range items {
		item = strings.TrimSpace(item)
		if item == "" {
			continue
		}
		if _, ok := seen[item]; ok {
			continue
		}
		seen[item] = struct{}{}
		result = append(result, item)
	}
	return result
}

func isZipLikeFile(localPath string) bool {
	file, err := os.Open(localPath)
	if err != nil {
		return false
	}
	defer file.Close()

	header := make([]byte, 4)
	if _, err := io.ReadFull(file, header); err != nil {
		return false
	}
	return string(header) == "PK\x03\x04"
}

func sanitizeFileName(name string) string {
	name = strings.TrimSpace(name)
	if name == "" {
		return "material"
	}
	name = regexp.MustCompile(`[^\pL\pN._-]+`).ReplaceAllString(name, "_")
	name = strings.Trim(name, "._-")
	if name == "" {
		return "material"
	}
	return name
}

func renderSlidePreviewImage(title, body string, images []image.Image) ([]byte, error) {
	canvas := image.NewRGBA(image.Rect(0, 0, 1280, 720))
	background := color.RGBA{255, 255, 255, 255}
	border := color.RGBA{230, 230, 230, 255}
	for y := 0; y < 720; y++ {
		for x := 0; x < 1280; x++ {
			canvas.Set(x, y, background)
		}
	}
	for x := 0; x < 1280; x++ {
		canvas.Set(x, 0, border)
		canvas.Set(x, 719, border)
	}
	for y := 0; y < 720; y++ {
		canvas.Set(0, y, border)
		canvas.Set(1279, y, border)
	}

	face := basicfont.Face7x13
	drawer := &font.Drawer{
		Dst:  canvas,
		Src:  image.NewUniform(color.Black),
		Face: face,
	}
	drawer.Dot = fixed.P(40, 48)
	if strings.TrimSpace(title) != "" {
		drawer.DrawString(trimASCIIText(title, 72))
	}
	drawer.Dot = fixed.P(40, 88)
	for _, line := range wrapTextForPreview(body, 90) {
		drawer.DrawString(line)
		drawer.Dot.Y += fixed.I(18)
	}

	if len(images) > 0 {
		slotW := 280
		slotH := 180
		startX := 40
		startY := 360
		for idx, img := range images {
			if idx >= 4 {
				break
			}
			x := startX + (idx%2)*(slotW+24)
			y := startY + (idx/2)*(slotH+24)
			drawImageCover(canvas, image.Rect(x, y, x+slotW, y+slotH), img)
		}
	}

	var raw bytes.Buffer
	writer := &raw
	if err := png.Encode(writer, canvas); err != nil {
		return nil, err
	}
	return raw.Bytes(), nil
}

func drawImageCover(dst *image.RGBA, rect image.Rectangle, src image.Image) {
	if src == nil {
		return
	}
	if rect.Empty() {
		return
	}
	draw.CatmullRom.Scale(dst, rect, src, src.Bounds(), draw.Over, nil)
}

func trimASCIIText(text string, limit int) string {
	if limit <= 0 {
		return ""
	}
	runes := []rune(text)
	if len(runes) > limit {
		runes = runes[:limit]
	}
	return string(runes)
}

func wrapTextForPreview(text string, maxLen int) []string {
	text = strings.TrimSpace(text)
	if text == "" {
		return nil
	}
	lines := strings.Split(text, "\n")
	var result []string
	for _, line := range lines {
		line = strings.TrimSpace(line)
		if line == "" {
			result = append(result, "")
			continue
		}
		runes := []rune(line)
		for len(runes) > maxLen {
			result = append(result, string(runes[:maxLen]))
			runes = runes[maxLen:]
		}
		result = append(result, string(runes))
	}
	return result
}

func materialDescriptor(material aiSiteMaterial, index int) string {
	kindLabel := mapMaterialKindLabel(material.Kind)
	filename := strings.TrimSpace(material.Filename)
	if filename == "" {
		filename = "未命名资料"
	}
	return strings.TrimSpace(strings.Join([]string{
		"资料" + intToString(index),
		"类型=" + kindLabel,
		"文件名=" + filename,
		"URL=" + material.URL,
	}, "；"))
}

func materialInstruction(material aiSiteMaterial, index int) string {
	switch material.Kind {
	case aiSiteMaterialKindImage:
		return materialDescriptor(material, index) + "。这是图片资料，请识别图片中的产品、场景、文字、品牌元素、人物/设备/空间信息，并推荐适合放入后续 HTML 页面的哪个 section，例如 hero、products、cases、about、contact 或素材库。"
	case aiSiteMaterialKindFile:
		switch strings.ToLower(material.Ext) {
		case "doc", "docx":
			return materialDescriptor(material, index) + "。这是 Word 文档资料，已经先提取出正文文本和内嵌图片，请优先阅读文本内容，再结合图片内容理解公司信息、产品服务、案例数据、视觉要求、页面结构、联系方式和可直接进入 schema.json 的字段。"
		case "ppt":
			return materialDescriptor(material, index) + "。这是 PPT 资料，已经按幻灯片转换成图片，请优先理解每一页的图文信息、版式结构、标题、卖点和案例内容，再整理成后续 PRD / schema.json 需要的字段。"
		case "pdf":
			return materialDescriptor(material, index) + "。这是 PDF 资料，会直接交给模型理解，请优先从原文件中抽取公司信息、产品服务、案例数据、视觉要求、页面结构、联系方式和可直接进入 schema.json 的字段；如 PDF 中包含图片，也要一并理解其含义。"
		default:
			return materialDescriptor(material, index) + "。这是文档资料，请优先读取文件内容，提取公司信息、产品服务、案例数据、视觉要求、页面结构、联系方式和可直接进入 schema.json 的字段。"
		}
	case aiSiteMaterialKindLink:
		return materialDescriptor(material, index) + "。这是参考链接或网页资料，请提取可参考的网站结构、视觉风格、产品信息和可借鉴模块，但不得覆盖用户明确输入的公司信息。"
	default:
		return materialDescriptor(material, index) + "。请尝试读取并判断资料类型，提取对后续 PRD、schema.json 和 HTML 页面生成有用的信息。"
	}
}

func textContentItem(text string) *responses.ContentItem {
	return &responses.ContentItem{
		Union: &responses.ContentItem_Text{
			Text: &responses.ContentItemText{
				Type: responses.ContentItemType_input_text,
				Text: strings.TrimSpace(text),
			},
		},
	}
}

func materialTitleFromURL(raw string) string {
	materialPath := materialPathFromURL(raw)
	if materialPath == "" {
		return strings.TrimSpace(raw)
	}
	name := path.Base(materialPath)
	if name == "." || name == "/" || name == "" {
		return strings.TrimSpace(raw)
	}
	if decoded, err := url.PathUnescape(name); err == nil && strings.TrimSpace(decoded) != "" {
		return decoded
	}
	return name
}

func materialPathFromURL(raw string) string {
	parsed, err := url.Parse(strings.TrimSpace(raw))
	if err == nil && parsed.Path != "" {
		return parsed.Path
	}
	return strings.TrimSpace(raw)
}

func isImageURL(ext string) bool {
	switch strings.ToLower(ext) {
	case "jpg", "jpeg", "jpge", "png":
		return true
	default:
		return false
	}
}

func isFileURL(ext string) bool {
	switch strings.ToLower(ext) {
	case "pdf", "doc", "docx", "ppt":
		return true
	default:
		return false
	}
}

func mapMaterialKindLabel(kind aiSiteMaterialKind) string {
	switch kind {
	case aiSiteMaterialKindImage:
		return "图片"
	case aiSiteMaterialKindFile:
		return "文档"
	case aiSiteMaterialKindLink:
		return "参考链接"
	default:
		return "未知资料"
	}
}

func intToString(value int) string {
	if value <= 0 {
		return "0"
	}
	var buf [20]byte
	i := len(buf)
	for value > 0 {
		i--
		buf[i] = byte('0' + value%10)
		value /= 10
	}
	return string(buf[i:])
}
