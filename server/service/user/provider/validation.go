package provider

import (
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	"oneclickvirt/constant"
	"oneclickvirt/global"
	"oneclickvirt/model/common"
	providerModel "oneclickvirt/model/provider"
	systemModel "oneclickvirt/model/system"
	"oneclickvirt/service/auth"
	"oneclickvirt/service/userquota"
	"oneclickvirt/utils"

	"go.uber.org/zap"
)

// validateProviderImageCompatibility 验证Provider和Image的兼容性
func (s *Service) validateProviderImageCompatibility(provider *providerModel.Provider, image *systemModel.SystemImage) error {
	// 验证Provider类型是否支持该镜像
	supportedProviders := strings.Split(image.ProviderType, ",")
	providerSupported := false
	for _, supportedType := range supportedProviders {
		if utils.SystemImageProviderTypeMatches(provider.Type, supportedType) {
			providerSupported = true
			break
		}
	}

	if !providerSupported {
		return fmt.Errorf("所选镜像不支持Provider类型 %s，支持的类型: %s", provider.Type, image.ProviderType)
	}

	if reason := utils.InstallerUnavailableReason(provider.Type, provider.Version, image.URL); reason != "" {
		return errors.New(reason)
	}
	var caps utils.HostCapabilities
	if provider.Capabilities != "" {
		if err := json.Unmarshal([]byte(provider.Capabilities), &caps); err != nil {
			return fmt.Errorf("宿主能力数据无效，请等待节点重新上报")
		}
	}
	providerArchitecture := provider.Architecture
	if caps.Architecture != "" {
		providerArchitecture = caps.Architecture
	}
	providerArchitecture = utils.NormalizeArchitecture(providerArchitecture)
	imageArchitecture := utils.NormalizeArchitecture(image.Architecture)
	if providerArchitecture != "" && imageArchitecture != "" && providerArchitecture != imageArchitecture {
		return fmt.Errorf("架构不匹配：Provider架构为 %s，镜像架构为 %s", providerArchitecture, imageArchitecture)
	}

	// 验证实例类型支持
	if image.InstanceType == "vm" && !provider.VirtualMachineEnabled {
		return errors.New("该Provider不支持虚拟机实例")
	}

	if image.InstanceType == "container" && !provider.ContainerEnabled {
		return errors.New("该Provider不支持容器实例")
	}

	// Guest-specific host gates are evaluated from the persisted agent probe.
	// Empty capabilities preserve compatibility for old agents, except iOS,
	// which must never be offered without a confirmed native arm64 host.
	if profile, ok := utils.GuestProfileForImage(image.OSType, image.InstanceType, image.Name, image.URL); ok {
		if reason := utils.GuestUnavailableReason(profile, provider.Type, caps, provider.NodeMemoryTotal, provider.NodeCPUCores); reason != "" {
			return fmt.Errorf("%s", reason)
		}
	}

	return nil
}

// validateUserSpecPermissions 验证用户等级限制和资源规格权限
//
// 功能说明：
// 1. 获取用户全局等级限制（从 global.GetAppConfig().Quota.LevelLimits）
// 2. 获取Provider节点等级限制（从 provider.LevelLimits）
// 3. 合并两者限制，取最小值作为最终限制
// 4. 验证所选规格（CPU、内存、磁盘、带宽）是否超过限制
//
// - 此函数在事务外执行，可以快速失败
// - 不验证实例数量限制（在事务内验证以防并发问题）
// - 管理员不受限制
func (s *Service) validateUserSpecPermissions(userID uint, providerID uint, cpuSpec *constant.CPUSpec, memorySpec *constant.MemorySpec, diskSpec *constant.DiskSpec, bandwidthSpec *constant.BandwidthSpec) error {
	// 获取用户权限信息
	permissionService := auth.PermissionService{}
	effective, err := permissionService.GetUserEffectivePermission(userID)
	if err != nil {
		return fmt.Errorf("获取用户权限失败: %v", err)
	}

	// 管理员可以使用所有规格
	if effective.EffectiveType == "admin" {
		return nil
	}

	// 获取用户全局等级限制
	levelLimits, err := userquota.ResolveLevelLimit(effective.EffectiveLevel)
	if err != nil {
		return err
	}

	// 如果指定了Provider，获取并合并Provider的节点等级限制（取最小值）
	if providerID > 0 {
		var provider providerModel.Provider
		if err := global.GetDB().First(&provider, providerID).Error; err == nil && provider.LevelLimits != "" {
			// 解析Provider的LevelLimits JSON
			var allProviderLimits map[string]map[string]interface{}
			if err := json.Unmarshal([]byte(provider.LevelLimits), &allProviderLimits); err == nil {
				// 获取用户等级对应的Provider限制
				levelKey := fmt.Sprintf("%d", effective.EffectiveLevel)
				if providerLimits, ok := allProviderLimits[levelKey]; ok {
					if providerMaxResources, ok := providerLimits["max-resources"].(map[string]interface{}); ok {
						for key := range levelLimits.MaxResources {
							currentVal := userquota.ResourceInt(levelLimits.MaxResources, key)
							providerVal := userquota.AnyInt(providerMaxResources[key])
							if providerVal > 0 && (currentVal <= 0 || providerVal < currentVal) {
								levelLimits.MaxResources[key] = providerVal
							}
						}
					}
				}
			}
		}
	}

	// 从配置中获取当前等级的最大资源限制
	if maxCPU := userquota.ResourceInt(levelLimits.MaxResources, "cpu"); maxCPU > 0 && cpuSpec.Cores > maxCPU {
		return fmt.Errorf("您的等级不足以使用CPU规格 %s（需要 %d 核，您的等级 %d 最多支持 %d 核）",
			cpuSpec.Name, cpuSpec.Cores, effective.EffectiveLevel, maxCPU)
	}

	if maxMemory := userquota.ResourceInt(levelLimits.MaxResources, "memory"); maxMemory > 0 && memorySpec.SizeMB > maxMemory {
		return fmt.Errorf("您的等级不足以使用内存规格 %s（需要 %d MB，您的等级 %d 最多支持 %d MB）",
			memorySpec.Name, memorySpec.SizeMB, effective.EffectiveLevel, maxMemory)
	}

	if maxDisk := userquota.ResourceInt(levelLimits.MaxResources, "disk"); maxDisk > 0 && diskSpec.SizeMB > maxDisk {
		return fmt.Errorf("您的等级不足以使用磁盘规格 %s（需要 %d MB，您的等级 %d 最多支持 %d MB）",
			diskSpec.Name, diskSpec.SizeMB, effective.EffectiveLevel, maxDisk)
	}

	if maxBandwidth := userquota.ResourceInt(levelLimits.MaxResources, "bandwidth"); maxBandwidth > 0 && bandwidthSpec.SpeedMbps > maxBandwidth {
		return fmt.Errorf("您的等级不足以使用带宽规格 %s（需要 %d Mbps，您的等级 %d 最多支持 %d Mbps）",
			bandwidthSpec.Name, bandwidthSpec.SpeedMbps, effective.EffectiveLevel, maxBandwidth)
	}

	return nil
}

// validateInstanceMinimumRequirements 验证实例的最低硬件要求（统一验证）
func (s *Service) validateInstanceMinimumRequirements(image *systemModel.SystemImage, cpuSpec *constant.CPUSpec, memorySpec *constant.MemorySpec, diskSpec *constant.DiskSpec, provider *providerModel.Provider) error {
	if image == nil {
		return fmt.Errorf("镜像信息不能为空")
	}
	if cpuSpec == nil || memorySpec == nil || diskSpec == nil {
		return fmt.Errorf("实例规格信息不能为空")
	}

	// 镜像最低要求和统一 guest profile 要求同时生效，取两者较大值。
	// 这样 iDroid、macOS 及 Android VM 的硬门槛不会依赖管理员是否为
	// 每一条镜像记录重复填写相同的资源值。
	minMemoryMB := image.MinMemoryMB
	minDiskMB := image.MinDiskMB
	minCPUCores := 0
	if candidate, ok := utils.GuestProfileForImage(image.OSType, image.InstanceType, image.Name, image.URL); ok {
		var capabilities utils.HostCapabilities
		if provider.Capabilities != "" {
			if err := json.Unmarshal([]byte(provider.Capabilities), &capabilities); err != nil {
				return fmt.Errorf("宿主能力数据无效，请等待节点重新上报")
			}
		}
		if reason := utils.ValidateGuestProfile(candidate, capabilities, int64(memorySpec.SizeMB), int64(diskSpec.SizeMB)); reason != "" {
			return fmt.Errorf("%s", reason)
		}
		if candidate.MinCPU > minCPUCores {
			minCPUCores = candidate.MinCPU
		}
		minMemoryMB, minDiskMB = candidate.ResourceMinimums(minMemoryMB, minDiskMB)
	}

	// 验证镜像是否设置了最低要求
	if minMemoryMB <= 0 || minDiskMB <= 0 {
		return common.NewError(common.CodeBadRequest, "镜像未设置最低硬件要求，请联系管理员")
	}

	if cpuSpec.Cores < minCPUCores {
		instanceTypeDesc := "虚拟机"
		if image.InstanceType == "container" {
			instanceTypeDesc = "容器"
		}
		return common.NewError(common.CodeBadRequest, fmt.Sprintf("%s镜像 %s 最少需要%d核CPU，当前选择%d核不足",
			instanceTypeDesc, image.Name, minCPUCores, cpuSpec.Cores))
	}

	// 验证内存要求
	if memorySpec.SizeMB < minMemoryMB {
		instanceTypeDesc := "虚拟机"
		if image.InstanceType == "container" {
			instanceTypeDesc = "容器"
		}
		return common.NewError(common.CodeBadRequest, fmt.Sprintf("%s镜像 %s 最少需要%dMB内存，当前选择%dMB不足",
			instanceTypeDesc, image.Name, minMemoryMB, memorySpec.SizeMB))
	}

	// 验证磁盘要求
	if diskSpec.SizeMB < minDiskMB {
		instanceTypeDesc := "虚拟机"
		if image.InstanceType == "container" {
			instanceTypeDesc = "容器"
		}
		return common.NewError(common.CodeBadRequest, fmt.Sprintf("%s镜像 %s 最少需要%dMB硬盘，当前选择%dMB不足",
			instanceTypeDesc, image.Name, minDiskMB, diskSpec.SizeMB))
	}

	global.APP_LOG.Debug("实例最低硬件要求验证通过",
		zap.String("imageName", image.Name),
		zap.String("instanceType", image.InstanceType),
		zap.String("providerType", provider.Type),
		zap.Int("requiredCPUCores", minCPUCores),
		zap.Int("requiredMemoryMB", minMemoryMB),
		zap.Int("requiredDiskMB", minDiskMB),
		zap.Int("selectedCPUCores", cpuSpec.Cores),
		zap.Int("selectedMemoryMB", memorySpec.SizeMB),
		zap.Int("selectedDiskMB", diskSpec.SizeMB))

	return nil
}
