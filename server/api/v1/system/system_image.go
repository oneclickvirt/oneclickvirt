package system

import (
	"context"
	"fmt"
	"oneclickvirt/model/common"
	"oneclickvirt/service/database"
	"oneclickvirt/service/images"
	"oneclickvirt/service/taskgate"
	"oneclickvirt/source"
	"oneclickvirt/utils"
	"strconv"
	"strings"
	"time"

	"oneclickvirt/global"
	systemModel "oneclickvirt/model/system"

	"github.com/gin-gonic/gin"
	"gorm.io/gorm"
)

// SystemImageResponse 系统镜像响应结构
type SystemImageResponse struct {
	systemModel.ImagePresentation
	systemModel.SystemImage
	BootWarning string `json:"bootWarning,omitempty"` // 仅已确认无法启动的归档返回兼容性提示
}

func systemImageResponse(image systemModel.SystemImage) SystemImageResponse {
	return SystemImageResponse{SystemImage: image, ImagePresentation: images.Presentation(image), BootWarning: image.BootWarning()}
}

// CreateSystemImageRequest 创建系统镜像请求
type CreateSystemImageRequest struct {
	Name                       string `json:"name" binding:"required"`
	ProviderType               string `json:"providerType" binding:"required,oneof=proxmox lxd incus docker podman containerd orbstack qemu kubevirt vmware virtualbox multipass vagrant"`
	InstanceType               string `json:"instanceType" binding:"required,oneof=vm container"`
	Architecture               string `json:"architecture" binding:"required,oneof=amd64 arm64 s390x"`
	URL                        string `json:"url" binding:"required,url"`
	Checksum                   string `json:"checksum"`
	Size                       int64  `json:"size"`
	Description                string `json:"description"`
	DescriptionZh              string `json:"descriptionZh" binding:"max=512"`
	DescriptionEn              string `json:"descriptionEn" binding:"max=512"`
	OSType                     string `json:"osType"`
	OSVersion                  string `json:"osVersion"`
	Tags                       string `json:"tags"`
	MinMemoryMB                int    `json:"minMemoryMB" binding:"required,min=1"`
	MinDiskMB                  int    `json:"minDiskMB" binding:"required,min=1"`
	ImageImportTimeoutSeconds  int    `json:"imageImportTimeoutSeconds" binding:"omitempty,min=0,max=172800"`  // Image download/import wait in seconds. 0 uses provider default.
	InstanceInitTimeoutSeconds int    `json:"instanceInitTimeoutSeconds" binding:"omitempty,min=0,max=172800"` // Provider instance creation wait in seconds. 0 uses provider default.
	GuestBootTimeoutSeconds    int    `json:"guestBootTimeoutSeconds" binding:"omitempty,min=0,max=172800"`    // Guest boot and SSH readiness wait in seconds. 0 uses provider default.
	UseCDN                     bool   `json:"useCdn"`
}

// UpdateSystemImageRequest 更新系统镜像请求
type UpdateSystemImageRequest struct {
	Name                       string  `json:"name"`
	ProviderType               string  `json:"providerType" binding:"omitempty,oneof=proxmox lxd incus docker podman containerd orbstack qemu kubevirt vmware virtualbox multipass vagrant"`
	InstanceType               string  `json:"instanceType" binding:"omitempty,oneof=vm container"`
	Architecture               string  `json:"architecture" binding:"omitempty,oneof=amd64 arm64 s390x"`
	URL                        string  `json:"url" binding:"omitempty,url"`
	Checksum                   string  `json:"checksum"`
	Size                       int64   `json:"size"`
	Status                     string  `json:"status" binding:"omitempty,oneof=active inactive"`
	Description                string  `json:"description"`
	DescriptionZh              *string `json:"descriptionZh" binding:"omitempty,max=512"`
	DescriptionEn              *string `json:"descriptionEn" binding:"omitempty,max=512"`
	OSType                     string  `json:"osType"`
	OSVersion                  string  `json:"osVersion"`
	Tags                       string  `json:"tags"`
	MinMemoryMB                *int    `json:"minMemoryMB" binding:"omitempty,min=1"`
	MinDiskMB                  *int    `json:"minDiskMB" binding:"omitempty,min=1"`
	ImageImportTimeoutSeconds  *int    `json:"imageImportTimeoutSeconds" binding:"omitempty,min=0,max=172800"`  // Image download/import wait in seconds. 0 uses provider default.
	InstanceInitTimeoutSeconds *int    `json:"instanceInitTimeoutSeconds" binding:"omitempty,min=0,max=172800"` // Provider instance creation wait in seconds. 0 uses provider default.
	GuestBootTimeoutSeconds    *int    `json:"guestBootTimeoutSeconds" binding:"omitempty,min=0,max=172800"`    // Guest boot and SSH readiness wait in seconds. 0 uses provider default.
	UseCDN                     *bool   `json:"useCdn"`
}

type SyncSystemImagesRequest struct {
	SourceURL string `json:"sourceUrl"`
}

// GetSystemImageList 获取系统镜像列表
// @Summary 获取系统镜像列表
// @Description setupMode 描述开设步骤，descriptionZh 和 descriptionEn 用于双语展示。同一后端、实例类型、架构和镜像名仅启用一条。获取系统镜像列表，支持分页和过滤条件。bootWarning 为可选只读字段，requires_cgroup_v1 表示该归档无法在纯 cgroup v2 宿主机启动，idroid_display_unavailable 表示该标签在 ARM64 测试中未显示画面。android_emulator_nested_anr 表示该 Docker 标签在嵌套 KVM 测试中因系统界面无响应而未进入桌面。
// @Tags 系统镜像管理
// @Accept json
// @Produce json
// @Security BearerAuth
// @Param page query int false "页码" default(1)
// @Param pageSize query int false "每页数量" default(10)
// @Param providerType query string false "提供商类型" Enums(proxmox,lxd,incus,docker)
// @Param instanceType query string false "实例类型" Enums(vm,container)
// @Param architecture query string false "架构" Enums(amd64,arm64,s390x)
// @Param status query string false "状态" Enums(active,inactive)
// @Param search query string false "搜索关键字"
// @Param osType query string false "操作系统类型"
// @Success 200 {object} common.Response{data=object} "获取成功"
// @Failure 400 {object} common.Response "请求参数错误"
// @Failure 500 {object} common.Response "服务器内部错误"
// @Router /admin/system-images [get]
func GetSystemImageList(c *gin.Context) {
	// 分页参数
	page, _ := strconv.Atoi(c.DefaultQuery("page", "1"))
	pageSize, _ := strconv.Atoi(c.DefaultQuery("pageSize", "10"))
	page, pageSize = common.NormalizePagination(page, pageSize, common.DefaultPageSize)

	// 过滤参数
	providerType := c.Query("providerType")
	instanceType := c.Query("instanceType")
	architecture := c.Query("architecture")
	osType := utils.NormalizeOSType(c.Query("osType"))
	status := c.Query("status")
	search := c.Query("search")

	db := global.GetDB().Model(&systemModel.SystemImage{})

	// 应用过滤条件
	if providerType != "" {
		db = db.Where("provider_type = ?", providerType)
	}
	if instanceType != "" {
		db = db.Where("instance_type = ?", instanceType)
	}
	if architecture != "" {
		db = db.Where("architecture = ?", architecture)
	}
	if osType != "" {
		db = db.Where("LOWER(os_type) = ?", osType)
	}
	if status != "" {
		db = db.Where("status = ?", status)
	}
	if search != "" {
		pattern := "%" + search + "%"
		db = db.Where("name LIKE ? OR description LIKE ? OR description_zh LIKE ? OR description_en LIKE ? OR os_type LIKE ?",
			pattern, pattern, pattern, pattern, pattern)
	}

	// 计算总数
	var total int64
	db.Count(&total)

	// 分页查询
	var images []systemModel.SystemImage
	offset := (page - 1) * pageSize
	if err := db.Offset(offset).Limit(pageSize).Order("created_at DESC, id DESC").Find(&images).Error; err != nil {
		common.ResponseWithError(c, common.ClassifyError(err))
		return
	}

	// 直接返回镜像列表
	var responses []SystemImageResponse
	for _, image := range images {
		response := systemImageResponse(image)
		responses = append(responses, response)
	}

	common.ResponseSuccess(c, gin.H{
		"list":     responses,
		"total":    total,
		"page":     page,
		"pageSize": pageSize,
	})
}

// SyncSystemImages 手动同步系统镜像，补齐初始化定义中缺失的镜像。

// @Summary 同步System 镜像s
// @Description 创建同步System 镜像s
// @Tags 管理员管理
// @Accept json
// @Produce json
// @Security BearerAuth
// @Success 200 {object} common.Response{data=object} "同步System 镜像s成功"
// @Failure 400 {object} common.Response "参数错误"
// @Failure 500 {object} common.Response "同步System 镜像s失败"
// @Router /admin/system-images/sync [post]
func SyncSystemImages(c *gin.Context) {
	if err := taskgate.EnsureAccepting(); err != nil {
		common.ResponseWithError(c, common.ClassifyError(err))
		return
	}

	var req SyncSystemImagesRequest
	_ = c.ShouldBindJSON(&req)
	if queryURL := strings.TrimSpace(c.Query("sourceUrl")); queryURL != "" {
		req.SourceURL = queryURL
	}
	result, err := source.SyncSystemImagesFromURL(strings.TrimSpace(req.SourceURL))
	if err != nil {
		common.ResponseWithError(c, common.NewError(common.CodeInternalError, err.Error()))
		return
	}
	common.ResponseSuccess(c, result)
}

func findDuplicateSystemImage(candidate systemModel.SystemImage, excludeID uint) (string, error) {
	db := global.GetDB().Select("id", "name", "provider_type", "instance_type", "architecture", "os_type", "os_version", "url").
		Where("provider_type = ? AND instance_type = ? AND architecture = ?",
			candidate.ProviderType, candidate.InstanceType, candidate.Architecture)
	if excludeID > 0 {
		db = db.Where("id <> ?", excludeID)
	}

	var existingImages []systemModel.SystemImage
	if err := db.Find(&existingImages).Error; err != nil {
		return "", err
	}

	candidateURL := strings.TrimSpace(candidate.URL)
	candidateKey := source.SystemImageDedupKey(candidate)
	for _, existing := range existingImages {
		if candidateURL != "" && strings.TrimSpace(existing.URL) == candidateURL {
			return "同类型同架构镜像链接已存在", nil
		}
		if source.SystemImageDedupKey(existing) == candidateKey {
			return "同类型同架构系统镜像已存在，请勿重复添加同一系统版本", nil
		}
	}

	return "", nil
}

// CreateSystemImage 创建系统镜像
// @Summary 创建系统镜像
// @Description 创建新的系统镜像配置
// @Tags 系统镜像管理
// @Accept json
// @Produce json
// @Security BearerAuth
// @Param request body CreateSystemImageRequest true "创建系统镜像请求参数"
// @Success 200 {object} common.Response "创建成功"
// @Failure 400 {object} common.Response "请求参数错误"
// @Failure 401 {object} common.Response "认证失败"
// @Failure 409 {object} common.Response "镜像名称已存在"
// @Failure 500 {object} common.Response "服务器内部错误"
// @Router /admin/system-images [post]
func CreateSystemImage(c *gin.Context) {
	var req CreateSystemImageRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		common.ResponseWithError(c, common.NewError(common.CodeValidationError, "参数错误: "+err.Error()))
		return
	}

	req.OSType = normalizeSystemImageOSType(req.OSType, req.Name, req.URL)

	// 验证文件扩展名
	if err := validateImageURL(req.ProviderType, req.InstanceType, req.URL); err != nil {
		common.ResponseWithError(c, common.NewError(common.CodeValidationError, err.Error()))
		return
	}

	// 获取当前用户ID
	userID, exists := c.Get("user_id")
	if !exists {
		common.ResponseWithError(c, common.NewError(common.CodeUnauthorized, "未授权"))
		return
	}

	// 检查镜像名称是否已存在
	var existingImage systemModel.SystemImage
	if err := global.GetDB().Where("name = ? AND provider_type = ? AND instance_type = ? AND architecture = ?",
		req.Name, req.ProviderType, req.InstanceType, req.Architecture).First(&existingImage).Error; err == nil {
		common.ResponseWithError(c, common.NewError(common.CodeConflict, "该镜像名称已存在"))
		return
	}
	candidate := systemModel.SystemImage{
		ProviderType: req.ProviderType,
		InstanceType: req.InstanceType,
		Architecture: req.Architecture,
		URL:          req.URL,
		OSType:       req.OSType,
		OSVersion:    req.OSVersion,
	}
	if duplicateMessage, err := findDuplicateSystemImage(candidate, 0); err != nil {
		common.ResponseWithError(c, common.ClassifyError(err))
		return
	} else if duplicateMessage != "" {
		common.ResponseWithError(c, common.NewError(common.CodeConflict, duplicateMessage))
		return
	}

	// 创建系统镜像
	image := systemModel.SystemImage{
		Name:                       req.Name,
		ProviderType:               req.ProviderType,
		InstanceType:               req.InstanceType,
		Architecture:               req.Architecture,
		URL:                        req.URL,
		Checksum:                   req.Checksum,
		Size:                       req.Size,
		Status:                     "active",
		Description:                req.Description,
		DescriptionZh:              strings.TrimSpace(req.DescriptionZh),
		DescriptionEn:              strings.TrimSpace(req.DescriptionEn),
		OSType:                     req.OSType,
		OSVersion:                  req.OSVersion,
		Tags:                       req.Tags,
		MinMemoryMB:                req.MinMemoryMB,
		MinDiskMB:                  req.MinDiskMB,
		ImageImportTimeoutSeconds:  req.ImageImportTimeoutSeconds,
		InstanceInitTimeoutSeconds: req.InstanceInitTimeoutSeconds,
		GuestBootTimeoutSeconds:    req.GuestBootTimeoutSeconds,
		UseCDN:                     req.UseCDN,
		CreatedBy:                  func() *uint { id := userID.(uint); return &id }(),
	}

	// 使用数据库抽象层创建
	dbService := database.GetDatabaseService()
	if err := dbService.ExecuteTransaction(context.Background(), func(tx *gorm.DB) error {
		if err := tx.Create(&image).Error; err != nil {
			return err
		}
		return images.ReconcileActive(tx, []uint{image.ID})
	}); err != nil {
		common.ResponseWithError(c, common.ClassifyError(err))
		return
	}

	common.ResponseSuccess(c, systemImageResponse(image), "创建成功")
}

// UpdateSystemImage 更新系统镜像

// @Summary 更新System 镜像
// @Description 更新更新System 镜像
// @Tags 管理员管理
// @Accept json
// @Produce json
// @Security BearerAuth
// @Param id path int true "系统镜像ID"
// @Param request body UpdateSystemImageRequest true "更新系统镜像请求参数"
// @Success 200 {object} common.Response{data=object} "更新System 镜像成功"
// @Failure 400 {object} common.Response "参数错误"
// @Failure 500 {object} common.Response "更新System 镜像失败"
// @Router /admin/system-images/{id} [put]
func UpdateSystemImage(c *gin.Context) {
	id, err := strconv.ParseUint(c.Param("id"), 10, 32)
	if err != nil {
		common.ResponseWithError(c, common.NewError(common.CodeValidationError, "参数错误"))
		return
	}

	var req UpdateSystemImageRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		common.ResponseWithError(c, common.NewError(common.CodeValidationError, "参数错误: "+err.Error()))
		return
	}

	// 查找系统镜像
	var image systemModel.SystemImage
	if err := global.GetDB().First(&image, id).Error; err != nil {
		if err == gorm.ErrRecordNotFound {
			common.ResponseWithError(c, common.NewError(common.CodeNotFound, "系统镜像不存在"))
		} else {
			common.ResponseWithError(c, common.ClassifyError(err))
		}
		return
	}

	finalProviderType := image.ProviderType
	if req.ProviderType != "" {
		finalProviderType = req.ProviderType
	}
	finalInstanceType := image.InstanceType
	if req.InstanceType != "" {
		finalInstanceType = req.InstanceType
	}
	finalArchitecture := image.Architecture
	if req.Architecture != "" {
		finalArchitecture = req.Architecture
	}
	finalName := image.Name
	if req.Name != "" {
		finalName = req.Name
	}
	finalURL := image.URL
	if req.URL != "" {
		finalURL = req.URL
	}
	finalOSType := image.OSType
	if req.OSType != "" && req.OSType != image.OSType {
		finalOSType = normalizeSystemImageOSType(req.OSType, finalName, finalURL)
	}
	finalOSVersion := image.OSVersion
	if req.OSVersion != "" {
		finalOSVersion = req.OSVersion
	}

	// Older catalogues include multiple sources for the same selectable
	// name. Editing notes or switching the active source must still work.
	identityChanged := finalName != image.Name || finalProviderType != image.ProviderType ||
		finalInstanceType != image.InstanceType || finalArchitecture != image.Architecture ||
		finalURL != image.URL || finalOSType != image.OSType || finalOSVersion != image.OSVersion
	if identityChanged {
		// 验证文件扩展名和唯一性（更新 Provider/URL 时同样适用）
		if err := validateImageURL(finalProviderType, finalInstanceType, finalURL); err != nil {
			common.ResponseWithError(c, common.NewError(common.CodeValidationError, err.Error()))
			return
		}
		var duplicate systemModel.SystemImage
		candidate := systemModel.SystemImage{
			ProviderType: finalProviderType,
			InstanceType: finalInstanceType,
			Architecture: finalArchitecture,
			URL:          finalURL,
			OSType:       finalOSType,
			OSVersion:    finalOSVersion,
		}
		if duplicateMessage, err := findDuplicateSystemImage(candidate, image.ID); err != nil {
			common.ResponseWithError(c, common.ClassifyError(err))
			return
		} else if duplicateMessage != "" {
			common.ResponseWithError(c, common.NewError(common.CodeConflict, duplicateMessage))
			return
		}
		if err := global.GetDB().Where("name = ? AND provider_type = ? AND instance_type = ? AND architecture = ? AND id <> ?",
			finalName, finalProviderType, finalInstanceType, finalArchitecture, image.ID).First(&duplicate).Error; err == nil {
			common.ResponseWithError(c, common.NewError(common.CodeConflict, "该镜像名称已存在"))
			return
		}
	}

	// 更新字段
	updates := make(map[string]interface{})
	if req.Name != "" {
		updates["name"] = req.Name
	}
	if req.ProviderType != "" {
		updates["provider_type"] = req.ProviderType
	}
	if req.InstanceType != "" {
		updates["instance_type"] = req.InstanceType
	}
	if req.Architecture != "" {
		updates["architecture"] = req.Architecture
	}
	if req.URL != "" {
		updates["url"] = req.URL
	}
	if req.Checksum != "" {
		updates["checksum"] = req.Checksum
	}
	if req.Size > 0 {
		updates["size"] = req.Size
	}
	if req.Status != "" {
		updates["status"] = req.Status
		updates["status_manually_set"] = true
	}
	if req.DescriptionZh != nil {
		updates["description_zh"] = strings.TrimSpace(*req.DescriptionZh)
	}
	if req.DescriptionEn != nil {
		updates["description_en"] = strings.TrimSpace(*req.DescriptionEn)
	}
	if req.Description != "" {
		updates["description"] = req.Description
	}
	if req.OSType != "" {
		updates["os_type"] = finalOSType
	}
	if req.OSVersion != "" {
		updates["os_version"] = req.OSVersion
	}
	if req.Tags != "" {
		updates["tags"] = req.Tags
	}
	if req.MinMemoryMB != nil {
		updates["min_memory_mb"] = *req.MinMemoryMB
	}
	if req.MinDiskMB != nil {
		updates["min_disk_mb"] = *req.MinDiskMB
	}
	if req.ImageImportTimeoutSeconds != nil {
		updates["image_import_timeout_seconds"] = *req.ImageImportTimeoutSeconds
	}
	if req.InstanceInitTimeoutSeconds != nil {
		updates["instance_init_timeout_seconds"] = *req.InstanceInitTimeoutSeconds
	}
	if req.GuestBootTimeoutSeconds != nil {
		updates["guest_boot_timeout_seconds"] = *req.GuestBootTimeoutSeconds
	}
	if req.UseCDN != nil {
		updates["use_cdn"] = *req.UseCDN
	}
	updates["updated_at"] = time.Now()

	if err := global.GetDB().Transaction(func(tx *gorm.DB) error {
		if err := tx.Model(&image).Updates(updates).Error; err != nil {
			return err
		}
		if req.Status == "active" || identityChanged {
			if err := images.ReconcileActive(tx, []uint{image.ID}); err != nil {
				return err
			}
		}
		return tx.First(&image, image.ID).Error
	}); err != nil {
		common.ResponseWithError(c, common.ClassifyError(err))
		return
	}
	common.ResponseSuccess(c, systemImageResponse(image), "更新成功")
}

// DeleteSystemImage 删除系统镜像

// @Summary 删除System 镜像
// @Description 删除删除System 镜像
// @Tags 管理员管理
// @Accept json
// @Produce json
// @Security BearerAuth
// @Success 200 {object} common.Response{data=object} "删除System 镜像成功"
// @Failure 400 {object} common.Response "参数错误"
// @Failure 500 {object} common.Response "删除System 镜像失败"
// @Router /admin/system-images/{id} [delete]
func DeleteSystemImage(c *gin.Context) {
	id, err := strconv.ParseUint(c.Param("id"), 10, 32)
	if err != nil {
		common.ResponseWithError(c, common.NewError(common.CodeValidationError, "参数错误"))
		return
	}

	// 查找系统镜像
	var image systemModel.SystemImage
	if err := global.GetDB().First(&image, id).Error; err != nil {
		if err == gorm.ErrRecordNotFound {
			common.ResponseWithError(c, common.NewError(common.CodeNotFound, "系统镜像不存在"))
		} else {
			common.ResponseWithError(c, common.ClassifyError(err))
		}
		return
	}

	// 软删除
	dbService := database.GetDatabaseService()
	if err := dbService.ExecuteTransaction(context.Background(), func(tx *gorm.DB) error {
		return tx.Delete(&image).Error
	}); err != nil {
		common.ResponseWithError(c, common.ClassifyError(err))
		return
	}

	common.ResponseSuccess(c, nil, "删除成功")
}

// BatchDeleteSystemImages 批量删除系统镜像

// @Summary 批量Delete System 镜像s
// @Description 创建批量Delete System 镜像s
// @Tags 管理员管理
// @Accept json
// @Produce json
// @Security BearerAuth
// @Success 200 {object} common.Response{data=object} "批量Delete System 镜像s成功"
// @Failure 400 {object} common.Response "参数错误"
// @Failure 500 {object} common.Response "批量Delete System 镜像s失败"
// @Router /admin/system-images/batch-delete [post]
func BatchDeleteSystemImages(c *gin.Context) {
	var req struct {
		IDs []uint `json:"ids" binding:"required,min=1"`
	}

	if err := c.ShouldBindJSON(&req); err != nil {
		common.ResponseWithError(c, common.NewError(common.CodeValidationError, "参数错误: "+err.Error()))
		return
	}

	if err := global.GetDB().Where("id IN ?", req.IDs).Delete(&systemModel.SystemImage{}).Error; err != nil {
		common.ResponseWithError(c, common.ClassifyError(err))
		return
	}

	common.ResponseSuccess(c, nil, "批量删除成功")
}

// BatchUpdateSystemImageStatus 批量更新系统镜像状态

// @Summary 批量Update System 镜像 状态
// @Description 更新批量Update System 镜像 状态
// @Tags 管理员管理
// @Accept json
// @Produce json
// @Security BearerAuth
// @Success 200 {object} common.Response{data=object} "批量Update System 镜像 状态成功"
// @Failure 400 {object} common.Response "参数错误"
// @Failure 500 {object} common.Response "批量Update System 镜像 状态失败"
// @Router /admin/system-images/batch-status [put]
func BatchUpdateSystemImageStatus(c *gin.Context) {
	var req struct {
		IDs    []uint `json:"ids" binding:"required,min=1"`
		Status string `json:"status" binding:"required,oneof=active inactive"`
	}

	if err := c.ShouldBindJSON(&req); err != nil {
		common.ResponseWithError(c, common.NewError(common.CodeValidationError, "参数错误: "+err.Error()))
		return
	}

	if err := global.GetDB().Transaction(func(tx *gorm.DB) error {
		if err := tx.Model(&systemModel.SystemImage{}).Where("id IN ?", req.IDs).
			Updates(map[string]interface{}{
				"status": req.Status, "status_manually_set": true, "updated_at": time.Now(),
			}).Error; err != nil {
			return err
		}
		if req.Status == "active" {
			return images.ReconcileActive(tx, req.IDs)
		}
		return nil
	}); err != nil {
		common.ResponseWithError(c, common.ClassifyError(err))
		return
	}

	common.ResponseSuccess(c, nil, "批量更新状态成功")
}

// GetAvailableSystemImages 获取可用的系统镜像（用于实例创建）

// @Summary 获取可用系统镜像
// @Description 获取获取可用系统镜像
// @Tags 公开接口
// @Accept json
// @Produce json
// @Success 200 {object} common.Response{data=object} "获取可用系统镜像成功"
// @Failure 400 {object} common.Response "参数错误"
// @Failure 500 {object} common.Response "获取可用系统镜像失败"
// @Router /public/system-images/available [get]
func GetAvailableSystemImages(c *gin.Context) {
	providerType := c.Query("providerType")
	instanceType := c.Query("instanceType")
	architecture := c.Query("architecture")
	osType := utils.NormalizeOSType(c.Query("osType"))

	imageService := images.ImageService{}
	images, err := imageService.GetAvailableImagesWithOS(providerType, instanceType, architecture, osType)
	if err != nil {
		common.ResponseWithError(c, common.ClassifyError(err))
		return
	}

	response := make([]SystemImageResponse, 0, len(images))
	for _, image := range images {
		response = append(response, systemImageResponse(image))
	}
	common.ResponseSuccess(c, response)
}

func normalizeSystemImageOSType(osType, name, imageURL string) string {
	if normalized := utils.NormalizeOSType(osType); normalized != "" {
		return normalized
	}
	if detected := utils.DetectOSTypeFromText(name + " " + imageURL); detected != "" {
		return detected
	}
	return "unknown"
}

// validateImageURL 验证镜像URL的文件扩展名
func validateImageURL(providerType, instanceType, url string) error {
	cleanURL := cleanImageURLForValidation(url)
	switch providerType {
	case "proxmox":
		if instanceType == "vm" && !hasAnyImageSuffix(cleanURL, ".qcow2", ".iso", ".iso.7z") {
			return fmt.Errorf("ProxmoxVE虚拟机镜像地址必须是.qcow2、.iso或.iso.7z文件")
		}
		if instanceType == "container" && !hasAnyImageSuffix(cleanURL, ".tar.xz", ".tar.zst", ".tar.gz") {
			return fmt.Errorf("ProxmoxVE LXC 容器模板需使用 .tar.xz、.tar.zst 或 .tar.gz 格式")
		}
	case "lxd", "incus":
		if instanceType == "vm" && hasAnyImageSuffix(cleanURL, ".iso") {
			return nil
		}
		if !strings.HasSuffix(cleanURL, ".zip") {
			return fmt.Errorf("LXD/Incus镜像地址必须是zip文件；Windows虚拟机可使用.iso安装镜像")
		}
	case "docker", "orbstack":
		if instanceType == "container" && strings.HasPrefix(url, "docker://") {
			return nil
		}
		if instanceType == "container" && !strings.HasSuffix(cleanURL, ".tar.gz") {
			return fmt.Errorf("Docker/Orbstack容器镜像地址必须是.tar.gz文件或docker://运行时镜像")
		}
	case "podman", "containerd":
		if instanceType == "container" && !strings.HasSuffix(cleanURL, ".tar.gz") {
			return fmt.Errorf("Podman/Containerd容器镜像地址必须是.tar.gz文件")
		}
	case "qemu":
		if instanceType == "vm" && !strings.HasSuffix(cleanURL, ".qcow2") {
			return fmt.Errorf("QEMU当前仅支持.qcow2磁盘镜像，ISO安装镜像请使用Proxmox installer provider")
		}
		if instanceType == "container" && !hasAnyImageSuffix(cleanURL, ".tar.xz", ".tar.zst") {
			return fmt.Errorf("QEMU/LXC容器镜像地址必须是.tar.xz或.tar.zst文件")
		}
	case "kubevirt":
		if instanceType == "vm" && !strings.HasSuffix(cleanURL, ".qcow2") {
			return fmt.Errorf("KubeVirt当前仅支持.qcow2磁盘镜像，ISO安装镜像请使用Proxmox installer provider")
		}
		if instanceType == "container" && !strings.HasSuffix(cleanURL, ".tar.gz") {
			return fmt.Errorf("KubeVirt容器镜像归档地址必须是.tar.gz文件")
		}
	case "vmware":
		if instanceType == "vm" && !strings.HasSuffix(cleanURL, ".vmx") && !strings.HasSuffix(cleanURL, ".zip") && !strings.HasSuffix(cleanURL, ".tar.gz") {
			return fmt.Errorf("VMware虚拟机模板地址必须是.vmx、.zip或.tar.gz文件")
		}
	}
	return nil
}

func cleanImageURLForValidation(rawURL string) string {
	cleanURL := strings.ToLower(strings.TrimSpace(strings.Split(rawURL, "?")[0]))
	cleanURL = strings.TrimSuffix(cleanURL, "/download")
	return cleanURL
}

func hasAnyImageSuffix(value string, suffixes ...string) bool {
	for _, suffix := range suffixes {
		if strings.HasSuffix(value, suffix) {
			return true
		}
	}
	return false
}
