package auth

import (
	"errors"
	"fmt"

	"oneclickvirt/config"
	"oneclickvirt/global"
	"oneclickvirt/model/admin"
	configModel "oneclickvirt/model/config"

	"go.uber.org/zap"
	"gorm.io/gorm"
)

type ConfigService struct{}

func (s *ConfigService) UpdateConfig(req configModel.UpdateConfigRequest) error {
	global.APP_LOG.Debug("开始更新配置")

	// 获取配置管理器
	configManager := config.GetConfigManager()
	if configManager == nil {
		return fmt.Errorf("配置管理器未初始化")
	}

	// 构建配置更新映射
	configUpdates := make(map[string]interface{})

	// 认证配置
	authConfig := map[string]interface{}{
		"enableEmail":              req.Auth.EnableEmail,
		"enableTelegram":           req.Auth.EnableTelegram,
		"enableQQ":                 req.Auth.EnableQQ,
		"enableOAuth2":             req.Auth.EnableOAuth2,
		"enablePublicRegistration": req.Auth.EnablePublicRegistration,
		"emailSMTPHost":            req.Auth.EmailSMTPHost,
		"emailSMTPPort":            req.Auth.EmailSMTPPort,
		"emailUsername":            req.Auth.EmailUsername,
		"emailPassword":            req.Auth.EmailPassword,
		"telegramBotToken":         req.Auth.TelegramBotToken,
		"qqAppID":                  req.Auth.QQAppID,
		"qqAppKey":                 req.Auth.QQAppKey,
	}
	configUpdates["auth"] = authConfig

	// 配额配置
	quotaConfig := map[string]interface{}{
		"defaultLevel": req.Quota.DefaultLevel,
	}

	// 转换等级限制配置
	if req.Quota.LevelLimits != nil {
		levelLimits := make(map[string]interface{})
		for level, modelLimit := range req.Quota.LevelLimits {
			levelKey := fmt.Sprintf("%d", level)

			// 验证资源限制值，不允许为空或0
			if modelLimit.MaxInstances <= 0 {
				return fmt.Errorf("等级 %d 的最大实例数不能为空或小于等于0", level)
			}

			if modelLimit.MaxTraffic <= 0 {
				return fmt.Errorf("等级 %d 的流量限制不能为空或小于等于0", level)
			}

			// 验证 MaxResources
			if modelLimit.MaxResources == nil {
				return fmt.Errorf("等级 %d 的资源配置不能为空", level)
			}

			// 验证各项资源限制
			if cpu, ok := modelLimit.MaxResources["cpu"]; !ok || cpu == nil {
				return fmt.Errorf("等级 %d 的CPU配置不能为空", level)
			} else if cpuVal, ok := cpu.(float64); ok && cpuVal <= 0 {
				return fmt.Errorf("等级 %d 的CPU配置不能小于等于0", level)
			} else if cpuVal, ok := cpu.(int); ok && cpuVal <= 0 {
				return fmt.Errorf("等级 %d 的CPU配置不能小于等于0", level)
			}

			if memory, ok := modelLimit.MaxResources["memory"]; !ok || memory == nil {
				return fmt.Errorf("等级 %d 的内存配置不能为空", level)
			} else if memVal, ok := memory.(float64); ok && memVal <= 0 {
				return fmt.Errorf("等级 %d 的内存配置不能小于等于0", level)
			} else if memVal, ok := memory.(int); ok && memVal <= 0 {
				return fmt.Errorf("等级 %d 的内存配置不能小于等于0", level)
			}

			if disk, ok := modelLimit.MaxResources["disk"]; !ok || disk == nil {
				return fmt.Errorf("等级 %d 的磁盘配置不能为空", level)
			} else if diskVal, ok := disk.(float64); ok && diskVal <= 0 {
				return fmt.Errorf("等级 %d 的磁盘配置不能小于等于0", level)
			} else if diskVal, ok := disk.(int); ok && diskVal <= 0 {
				return fmt.Errorf("等级 %d 的磁盘配置不能小于等于0", level)
			}

			if bandwidth, ok := modelLimit.MaxResources["bandwidth"]; !ok || bandwidth == nil {
				return fmt.Errorf("等级 %d 的带宽配置不能为空", level)
			} else if bwVal, ok := bandwidth.(float64); ok && bwVal <= 0 {
				return fmt.Errorf("等级 %d 的带宽配置不能小于等于0", level)
			} else if bwVal, ok := bandwidth.(int); ok && bwVal <= 0 {
				return fmt.Errorf("等级 %d 的带宽配置不能小于等于0", level)
			}

			levelLimits[levelKey] = map[string]interface{}{
				"max-instances": modelLimit.MaxInstances,
				"max-resources": modelLimit.MaxResources,
				"max-traffic":   modelLimit.MaxTraffic,
			}
		}
		quotaConfig["levelLimits"] = levelLimits
	}
	configUpdates["quota"] = quotaConfig

	// 邀请码配置
	inviteCodeConfig := map[string]interface{}{
		"enabled":  req.InviteCode.Enabled,
		"required": req.InviteCode.Required,
	}
	configUpdates["inviteCode"] = inviteCodeConfig

	// 其他配置 - 使用统一的系统配置服务保存到 system_configs 表
	if err := s.updateOtherConfigs(req.Other); err != nil {
		global.APP_LOG.Error("更新其他配置失败", zap.Error(err))
		return fmt.Errorf("更新其他配置失败: %v", err)
	}

	// 通过配置管理器批量更新配置
	if err := configManager.UpdateConfig(configUpdates); err != nil {
		global.APP_LOG.Error("配置更新失败", zap.Error(err))
		return fmt.Errorf("配置更新失败: %v", err)
	}

	global.APP_LOG.Debug("配置更新完成")
	return nil
}

func (s *ConfigService) GetConfig() map[string]interface{} {
	// 获取配置管理器
	configManager := config.GetConfigManager()
	if configManager == nil {
		global.APP_LOG.Warn("配置管理器未初始化")
		return map[string]interface{}{}
	}

	// 从配置管理器获取扁平化配置
	flatConfig := configManager.GetAllConfig()
	global.APP_LOG.Debug("获取扁平化配置", zap.Int("count", len(flatConfig)))

	// 记录所有auth相关的配置
	for key, value := range flatConfig {
		if len(key) >= 4 && key[:4] == "auth" {
			global.APP_LOG.Debug("扁平化配置项", zap.String("key", key), zap.Any("value", value))
		}
	}

	// 将扁平化配置转换为嵌套结构
	result := unflattenConfig(flatConfig)

	// 记录转换后的auth配置
	if auth, exists := result["auth"]; exists {
		global.APP_LOG.Debug("转换后的auth配置", zap.Any("auth", auth))
	}

	// 从 system_configs 表读取 other 配置
	otherConfig, err := s.getOtherConfigs()
	if err != nil {
		global.APP_LOG.Warn("获取其他配置失败", zap.Error(err))
	} else {
		result["other"] = otherConfig
	}

	return result
}

// getOtherConfigs 从 system_configs 表获取其他配置
func (s *ConfigService) getOtherConfigs() (map[string]interface{}, error) {
	var configs []struct {
		Key   string `gorm:"column:key"`
		Value string `gorm:"column:value"`
	}

	err := global.GetDB().Table("system_configs").
		Select("key, value").
		Where("category = ? AND deleted_at IS NULL", "other").
		Find(&configs).Error

	if err != nil {
		return nil, err
	}

	global.APP_LOG.Debug("从数据库读取其他配置", zap.Int("count", len(configs)))

	result := make(map[string]interface{})
	for _, cfg := range configs {
		global.APP_LOG.Debug("配置项", zap.String("key", cfg.Key), zap.String("value", cfg.Value))
		switch cfg.Key {
		case "max_avatar_size":
			// 转换为 float64
			var size float64
			fmt.Sscanf(cfg.Value, "%f", &size)
			result["maxAvatarSize"] = size
		case "default_language":
			result["defaultLanguage"] = cfg.Value
		case "logo_url":
			result["logoURL"] = cfg.Value
		case "site_name":
			result["siteName"] = cfg.Value
		}
	}

	global.APP_LOG.Debug("返回其他配置", zap.Any("result", result))
	return result, nil
}

// updateOtherConfigs 更新其他配置到 system_configs 表
func (s *ConfigService) updateOtherConfigs(other configModel.OtherConfig) error {
	global.APP_LOG.Debug("开始更新其他配置",
		zap.Float64("maxAvatarSize", other.MaxAvatarSize),
		zap.String("defaultLanguage", other.DefaultLanguage))

	// 使用 admin system service 的方法来更新配置
	adminSystemService := &struct {
		UpdateSystemConfig func(req interface{}) error
	}{}

	// 更新 max_avatar_size
	if other.MaxAvatarSize > 0 {
		var existingConfig admin.SystemConfig
		err := global.GetDB().Where("key = ?", "max_avatar_size").First(&existingConfig).Error

		if err != nil && !errors.Is(err, gorm.ErrRecordNotFound) {
			return err
		}

		valueStr := fmt.Sprintf("%.1f", other.MaxAvatarSize)
		if errors.Is(err, gorm.ErrRecordNotFound) {
			// 创建新配置
			newConfig := admin.SystemConfig{
				Key:         "max_avatar_size",
				Value:       valueStr,
				Description: "用户头像上传的最大文件大小限制（单位：MB）",
				Category:    "other",
				Type:        "number",
				IsPublic:    false,
			}
			if err := global.GetDB().Create(&newConfig).Error; err != nil {
				return err
			}
			global.APP_LOG.Debug("创建max_avatar_size配置", zap.String("value", valueStr))
		} else {
			// 更新配置
			existingConfig.Value = valueStr
			if err := global.GetDB().Save(&existingConfig).Error; err != nil {
				return err
			}
			global.APP_LOG.Debug("更新max_avatar_size配置", zap.String("value", valueStr))
		}
	}

	// 更新 default_language
	var existingConfig admin.SystemConfig
	err := global.GetDB().Where("key = ?", "default_language").First(&existingConfig).Error

	if err != nil && !errors.Is(err, gorm.ErrRecordNotFound) {
		return err
	}

	if errors.Is(err, gorm.ErrRecordNotFound) {
		// 创建新配置
		newConfig := admin.SystemConfig{
			Key:         "default_language",
			Value:       other.DefaultLanguage,
			Description: "系统默认语言设置，支持zh-CN（中文）和en-US（英文）。留空则根据浏览器语言自动选择",
			Category:    "other",
			Type:        "string",
			IsPublic:    true,
		}
		if err := global.GetDB().Create(&newConfig).Error; err != nil {
			return err
		}
		global.APP_LOG.Debug("创建default_language配置", zap.String("value", other.DefaultLanguage))
	} else {
		// 更新配置
		existingConfig.Value = other.DefaultLanguage
		if err := global.GetDB().Save(&existingConfig).Error; err != nil {
			return err
		}
		global.APP_LOG.Debug("更新default_language配置",
			zap.String("oldValue", existingConfig.Value),
			zap.String("newValue", other.DefaultLanguage))
	}

	_ = adminSystemService

	// 更新 logo_url
	var existingLogoConfig admin.SystemConfig
	errLogo := global.GetDB().Where("key = ?", "logo_url").First(&existingLogoConfig).Error
	if errLogo != nil && !errors.Is(errLogo, gorm.ErrRecordNotFound) {
		return errLogo
	}
	if errors.Is(errLogo, gorm.ErrRecordNotFound) {
		newConfig := admin.SystemConfig{
			Key:         "logo_url",
			Value:       other.LogoURL,
			Description: "自定义 Logo 图片第三方 URL，空表示使用默认logo",
			Category:    "other",
			Type:        "string",
			IsPublic:    true,
		}
		if err := global.GetDB().Create(&newConfig).Error; err != nil {
			return err
		}
		global.APP_LOG.Debug("创建logo_url配置", zap.String("value", other.LogoURL))
	} else {
		existingLogoConfig.Value = other.LogoURL
		if err := global.GetDB().Save(&existingLogoConfig).Error; err != nil {
			return err
		}
		global.APP_LOG.Debug("更新logo_url配置", zap.String("value", other.LogoURL))
	}

	// 更新 site_name
	var existingSiteNameConfig admin.SystemConfig
	errSiteName := global.GetDB().Where("key = ?", "site_name").First(&existingSiteNameConfig).Error
	if errSiteName != nil && !errors.Is(errSiteName, gorm.ErrRecordNotFound) {
		return errSiteName
	}
	if errors.Is(errSiteName, gorm.ErrRecordNotFound) {
		newSiteNameConfig := admin.SystemConfig{
			Key:         "site_name",
			Value:       other.SiteName,
			Description: "自定义网站名称，空表示使用默认名称 OneClickVirt",
			Category:    "other",
			Type:        "string",
			IsPublic:    true,
		}
		if err := global.GetDB().Create(&newSiteNameConfig).Error; err != nil {
			return err
		}
		global.APP_LOG.Debug("创建site_name配置", zap.String("value", other.SiteName))
	} else {
		existingSiteNameConfig.Value = other.SiteName
		if err := global.GetDB().Save(&existingSiteNameConfig).Error; err != nil {
			return err
		}
		global.APP_LOG.Debug("更新site_name配置", zap.String("value", other.SiteName))
	}

	return nil
}

// unflattenConfig 将扁平化配置转换为嵌套结构
// 例如: {"auth.enableEmail": true} => {"auth": {"enableEmail": true}}
func unflattenConfig(flat map[string]interface{}) map[string]interface{} {
	result := make(map[string]interface{})

	for key, value := range flat {
		parts := splitKey(key)
		setNestedValue(result, parts, value)
	}

	return result
}

// splitKey 分割配置键
func splitKey(key string) []string {
	parts := []string{}
	current := ""

	for _, char := range key {
		if char == '.' {
			if current != "" {
				parts = append(parts, current)
				current = ""
			}
		} else {
			current += string(char)
		}
	}

	if current != "" {
		parts = append(parts, current)
	}

	return parts
}

// setNestedValue 设置嵌套值
func setNestedValue(m map[string]interface{}, keys []string, value interface{}) {
	if len(keys) == 0 {
		return
	}

	if len(keys) == 1 {
		m[keys[0]] = value
		return
	}

	key := keys[0]
	if _, exists := m[key]; !exists {
		m[key] = make(map[string]interface{})
	}

	if nested, ok := m[key].(map[string]interface{}); ok {
		setNestedValue(nested, keys[1:], value)
	}
}

// SaveInstanceTypePermissions 保存实例类型权限配置
func (s *ConfigService) SaveInstanceTypePermissions(minLevelForContainer, minLevelForVM, minLevelForDeleteContainer, minLevelForDeleteVM, minLevelForResetContainer, minLevelForResetVM int) error {
	global.APP_LOG.Info("更新实例类型权限配置",
		zap.Int("minLevelForContainer", minLevelForContainer),
		zap.Int("minLevelForVM", minLevelForVM),
		zap.Int("minLevelForDeleteContainer", minLevelForDeleteContainer),
		zap.Int("minLevelForDeleteVM", minLevelForDeleteVM),
		zap.Int("minLevelForResetContainer", minLevelForResetContainer),
		zap.Int("minLevelForResetVM", minLevelForResetVM))

	// 获取配置管理器
	configManager := config.GetConfigManager()
	if configManager == nil {
		return fmt.Errorf("配置管理器未初始化")
	}

	// 构建实例类型权限配置 - 使用嵌套格式（会被自动转换为 kebab-case）
	instanceTypePermissions := map[string]interface{}{
		"minLevelForContainer":       minLevelForContainer,
		"minLevelForVM":              minLevelForVM,
		"minLevelForDeleteContainer": minLevelForDeleteContainer,
		"minLevelForDeleteVM":        minLevelForDeleteVM,
		"minLevelForResetContainer":  minLevelForResetContainer,
		"minLevelForResetVM":         minLevelForResetVM,
	}

	// 更新配置 - 使用嵌套格式，ConfigManager 会自动转换键名为 kebab-case 并扁平化
	configUpdates := map[string]interface{}{
		"quota": map[string]interface{}{
			"instanceTypePermissions": instanceTypePermissions,
		},
	}

	if err := configManager.UpdateConfig(configUpdates); err != nil {
		global.APP_LOG.Error("保存实例类型权限配置失败", zap.Error(err))
		return fmt.Errorf("保存实例类型权限配置失败: %v", err)
	}

	// 不需要手动同步到全局配置，ConfigManager 会通过回调机制自动同步
	global.APP_LOG.Info("实例类型权限配置保存成功，ConfigManager 将自动同步到全局配置")
	return nil
}

// UpdateOAuth2Config 更新OAuth2配置
func (s *ConfigService) UpdateOAuth2Config(updates map[string]interface{}) error {
	configManager := config.GetConfigManager()
	if configManager == nil {
		return fmt.Errorf("配置管理器未初始化")
	}

	configUpdates := make(map[string]interface{})
	for key, value := range updates {
		configUpdates[fmt.Sprintf("oauth2.%s", key)] = value
	}

	if err := configManager.UpdateConfig(configUpdates); err != nil {
		global.APP_LOG.Error("更新OAuth2配置失败", zap.Error(err))
		return err
	}

	return nil
}
