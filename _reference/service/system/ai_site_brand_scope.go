package system

import (
	"errors"

	"github.com/flipped-aurora/gin-vue-admin/server/global"
	systemModel "github.com/flipped-aurora/gin-vue-admin/server/model/system"
	systemReq "github.com/flipped-aurora/gin-vue-admin/server/model/system/request"
	"gorm.io/gorm"
)

func resolveAISiteBrandID(claims *systemReq.CustomClaims, requestedBrandID uint) (uint, error) {
	if claims == nil {
		if requestedBrandID > 0 {
			return requestedBrandID, nil
		}
		return 0, nil
	}
	if claims.OperatorID > 0 && claims.OrgType == systemModel.OrgTypeOperator {
		if requestedBrandID > 0 {
			var count int64
			if err := global.GVA_DB.Model(&systemModel.GeoOptimizationBrand{}).
				Where("operator_id = ? AND id = ? AND status = ?", claims.OperatorID, requestedBrandID, 1).
				Count(&count).Error; err != nil {
				return 0, err
			}
			if count == 0 {
				return 0, errors.New("品牌资产不存在或已停用")
			}
			return requestedBrandID, nil
		}
		var context systemModel.GeoOperatorBrandContext
		err := global.GVA_DB.
			Where("operator_id = ? AND user_id = ?", claims.OperatorID, claims.BaseClaims.ID).
			First(&context).Error
		if err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				return 0, errors.New("请先选择品牌资产")
			}
			return 0, err
		}
		if context.CurrentBrandID == 0 {
			return 0, errors.New("请先选择品牌资产")
		}
		var count int64
		if err := global.GVA_DB.Model(&systemModel.GeoOptimizationBrand{}).
			Where("operator_id = ? AND id = ? AND status = ?", claims.OperatorID, context.CurrentBrandID, 1).
			Count(&count).Error; err != nil {
			return 0, err
		}
		if count == 0 {
			return 0, errors.New("当前品牌资产不存在或已停用")
		}
		return context.CurrentBrandID, nil
	}
	if requestedBrandID > 0 {
		return requestedBrandID, nil
	}
	if claims.BrandID > 0 {
		return claims.BrandID, nil
	}
	return 0, nil
}

func scopedAISiteApplicationDB(claims *systemReq.CustomClaims) (*gorm.DB, error) {
	db := global.GVA_DB.Model(&systemModel.GeoAISiteApplication{})
	if claims == nil {
		return db, nil
	}
	if claims.OperatorID > 0 && claims.OrgType == systemModel.OrgTypeOperator {
		brandID, err := resolveAISiteBrandID(claims, 0)
		if err != nil {
			return nil, err
		}
		return db.Where("operator_id = ? AND brand_id = ?", claims.OperatorID, brandID), nil
	}
	if claims.AgencyID > 0 {
		return db.Where("agency_id = ?", claims.AgencyID), nil
	}
	if claims.BrandID > 0 {
		return db.Where("brand_id = ?", claims.BrandID), nil
	}
	return db, nil
}

func scopedAISiteDetectionDB(claims *systemReq.CustomClaims) (*gorm.DB, error) {
	db := global.GVA_DB.Model(&systemModel.GeoAISiteDetection{})
	if claims == nil {
		return db, nil
	}
	if claims.OperatorID > 0 && claims.OrgType == systemModel.OrgTypeOperator {
		brandID, err := resolveAISiteBrandID(claims, 0)
		if err != nil {
			return nil, err
		}
		return db.Where("operator_id = ? AND brand_id = ?", claims.OperatorID, brandID), nil
	}
	if claims.AgencyID > 0 {
		return db.Where("service_provider_id = ?", claims.AgencyID), nil
	}
	if claims.BrandID > 0 {
		return db.Where("brand_id = ?", claims.BrandID), nil
	}
	return db, nil
}
