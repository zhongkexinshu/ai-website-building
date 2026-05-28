package system

import (
	"context"
	"errors"
	"strings"

	"github.com/flipped-aurora/gin-vue-admin/server/global"
	systemModel "github.com/flipped-aurora/gin-vue-admin/server/model/system"
	systemReq "github.com/flipped-aurora/gin-vue-admin/server/model/system/request"
)

func (s *AISiteService) GetHTMLTemplateList(ctx context.Context, req systemReq.AISiteHTMLTemplateListRequest) (list []systemReq.AISiteHTMLTemplateListItem, total int64, err error) {
	if global.GVA_DB == nil {
		return nil, 0, errors.New("数据库未初始化")
	}

	db := global.GVA_DB.WithContext(ctx).Model(&systemModel.GeoHTMLTemplate{})
	if req.ID > 0 {
		db = db.Where("id = ?", req.ID)
	}
	if name := strings.TrimSpace(req.Name); name != "" {
		db = db.Where("name LIKE ?", "%"+name+"%")
	}
	if keyword := strings.TrimSpace(req.Keyword); keyword != "" {
		like := "%" + keyword + "%"
		db = db.Where("name LIKE ? OR html_url LIKE ? OR json_url LIKE ? OR preview_url LIKE ?", like, like, like, like)
	}
	if status := strings.TrimSpace(req.Status); status != "" {
		db = db.Where("status = ?", status)
	}

	if err = db.Count(&total).Error; err != nil {
		return nil, 0, err
	}

	var records []systemModel.GeoHTMLTemplate
	if err = db.Order("id asc").Scopes(req.PageInfo.Paginate()).Find(&records).Error; err != nil {
		return nil, 0, err
	}

	items := make([]systemReq.AISiteHTMLTemplateListItem, 0, len(records))
	for _, record := range records {
		items = append(items, systemReq.AISiteHTMLTemplateListItem{
			ID:         record.ID,
			Name:       record.Name,
			HTMLURL:    record.HTMLURL,
			JSONURL:    record.JSONURL,
			PreviewURL: record.PreviewURL,
			Status:     record.Status,
			CreatedAt:  record.CreatedAt,
			UpdatedAt:  record.UpdatedAt,
		})
	}

	return items, total, nil
}
