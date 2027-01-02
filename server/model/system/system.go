package system

import (
	"net/url"
	"path"
	"strings"
	"time"

	"github.com/google/uuid"
	"gorm.io/gorm"
)

// InviteCode 邀请码模型
type InviteCode struct {
	ID          uint           `json:"id" gorm:"primarykey"`
	Code        string         `json:"code" gorm:"size:32;not null"`           // 邀请码
	CreatorID   uint           `json:"creatorId" gorm:"not null;index"`        // 创建者ID
	CreatorName string         `json:"creatorName" gorm:"size:50;not null"`    // 创建者名称
	Description string         `json:"description" gorm:"size:255"`            // 描述
	MaxUses     int            `json:"maxUses" gorm:"not null;default:1"`      // 最大使用次数，0表示无限制
	UsedCount   int            `json:"usedCount" gorm:"not null;default:0"`    // 已使用次数
	ExpiresAt   *time.Time     `json:"expiresAt" gorm:"index"`                 // 过期时间
	Status      int            `json:"status" gorm:"not null;default:1;index"` // 状态：0-禁用 1-启用
	CreatedAt   time.Time      `json:"createdAt"`
	UpdatedAt   time.Time      `json:"updatedAt"`
	DeletedAt   gorm.DeletedAt `json:"deletedAt" gorm:"index" swaggerignore:"true"`
}

func (InviteCode) TableName() string {
	return "invite_codes"
}

// InviteCodeUsage 邀请码使用记录（仅记录成功注册）
type InviteCodeUsage struct {
	ID           uint           `json:"id" gorm:"primarykey"`
	InviteCodeID uint           `json:"inviteCodeId" gorm:"not null;index"` // 邀请码ID
	IP           string         `json:"ip" gorm:"size:45;not null"`         // 使用IP
	UserAgent    string         `json:"userAgent" gorm:"size:500"`          // 用户代理
	UsedAt       time.Time      `json:"usedAt" gorm:"not null"`             // 使用时间
	CreatedAt    time.Time      `json:"createdAt"`
	UpdatedAt    time.Time      `json:"updatedAt"`
	DeletedAt    gorm.DeletedAt `json:"-" gorm:"index"`
}

// SystemImage 系统镜像模型 - 用于管理各种操作系统镜像
type SystemImage struct {
	// 基础字段
	ID        uint           `json:"id" gorm:"primarykey"`         // 镜像主键ID
	UUID      string         `json:"uuid" gorm:"not null;size:36"` // 镜像唯一标识符
	CreatedAt time.Time      `json:"createdAt"`                    // 镜像记录创建时间
	UpdatedAt time.Time      `json:"updatedAt"`                    // 镜像记录更新时间
	DeletedAt gorm.DeletedAt `json:"-" gorm:"index"`               // 软删除时间

	// 基本信息
	Name        string `json:"name" gorm:"not null;size:128"` // 自定义镜像名称
	Description string `json:"description" gorm:"size:512"`   // 镜像描述
	// Optional translations. Keep the legacy description intact for older clients.
	DescriptionZh string `json:"-" gorm:"size:512"`
	DescriptionEn string `json:"-" gorm:"size:512"`
	URL           string `json:"url" gorm:"not null;size:512"`         // 镜像下载地址
	Status        string `json:"status" gorm:"default:active;size:16"` // 镜像状态：active, inactive
	// StatusManuallySet separates an operator's choice from catalogue refreshes,
	// which also update UpdatedAt when a published image URL changes.
	StatusManuallySet bool `json:"-" gorm:"not null;default:false"`

	// 技术规格
	ProviderType string `json:"providerType" gorm:"not null;size:32"` // 支持的Provider类型：proxmox, lxd, incus, docker
	InstanceType string `json:"instanceType" gorm:"not null;size:16"` // 实例类型：vm（虚拟机）, container（容器）
	Architecture string `json:"architecture" gorm:"not null;size:16"` // CPU架构：amd64, arm64, s390x等

	// 文件信息
	Checksum string `json:"checksum" gorm:"size:128"` // 文件校验和（用于验证完整性）
	Size     int64  `json:"size" gorm:"default:0"`    // 文件大小（字节）

	// 操作系统信息
	OSType    string `json:"osType" gorm:"size:32"`    // 操作系统类型：ubuntu, centos, debian, alpine等
	OSVersion string `json:"osVersion" gorm:"size:32"` // 操作系统版本号
	Tags      string `json:"tags" gorm:"size:255"`     // 标签列表（用逗号分隔）

	// 硬件要求
	MinMemoryMB int `json:"minMemoryMB" gorm:"default:0"` // 最低内存要求（MB）
	MinDiskMB   int `json:"minDiskMB" gorm:"default:0"`   // 最低硬盘要求（MB）

	// Optional per-image lifecycle stage overrides in seconds. Zero keeps the
	// provider-specific default, including for records created before these
	// columns existed.
	ImageImportTimeoutSeconds  int `json:"imageImportTimeoutSeconds" gorm:"not null;default:0"`
	InstanceInitTimeoutSeconds int `json:"instanceInitTimeoutSeconds" gorm:"not null;default:0"`
	GuestBootTimeoutSeconds    int `json:"guestBootTimeoutSeconds" gorm:"not null;default:0"`

	// 下载配置
	UseCDN bool `json:"useCdn" gorm:"default:true"` // 是否使用CDN加速下载

	// 管理信息
	CreatedBy *uint `json:"createdBy"` // 创建者用户ID（可为空，系统镜像）
}

// ImagePresentation is derived at read time so new and upgraded catalogues
// share the same guidance. SetupMode describes the provisioning workflow.
type ImagePresentation struct {
	SetupMode     string `json:"setupMode"`
	DescriptionZh string `json:"descriptionZh"`
	DescriptionEn string `json:"descriptionEn"`
}

// BootWarning is derived from the selected archive, never from its display
// name or OS family. Do not persist it in the administrator's description.
func (s SystemImage) BootWarning() string {
	if s.InstanceType != "container" {
		return ""
	}
	// This exact Docker tag failed to reach a usable desktop on nested KVM.
	// Keep the warning advisory and scoped to the tested provider and image.
	if s.ProviderType == "docker" && strings.TrimSpace(s.URL) == "docker://budtmo/docker-android:emulator_14.0" {
		switch strings.ToLower(strings.TrimSpace(s.Architecture)) {
		case "amd64", "x86_64", "x86-64":
			return "android_emulator_nested_anr"
		}
	}
	u, err := url.Parse(strings.TrimSpace(s.URL))
	if err != nil || u.Hostname() == "" {
		return ""
	}
	if u.Scheme == "docker" && u.Host == "ghcr.io" && u.User == nil && u.Fragment == "" &&
		(s.ProviderType == "docker" || s.ProviderType == "orbstack") &&
		(s.Architecture == "arm64" || s.Architecture == "aarch64" || s.Architecture == "arm64-v8a") {
		switch u.EscapedPath() {
		case "/tiann/idroid:v0.5", "/tiann/idroid:v0.6", "/tiann/idroid:v0.7", "/tiann/idroid:v0.7.1":
			return "idroid_display_unavailable"
		}
	}
	if u.Scheme != "https" && u.Scheme != "http" {
		return ""
	}
	if s.requiresLegacyCgroup(path.Base(u.Path)) {
		return "requires_cgroup_v1"
	}
	return ""
}

// Match the exact archive on the tested provider and architecture. Mirrors
// may change the host and directory, and VMs can share the same OS version.
func (s SystemImage) requiresLegacyCgroup(archive string) bool {
	arch := strings.ToLower(strings.TrimSpace(s.Architecture))
	amd64 := arch == "amd64" || arch == "x86_64" || arch == "x86-64"
	arm64 := arch == "arm64" || arch == "aarch64" || arch == "arm64-v8a"
	switch archive {
	case "centos_7_7_x86_64_cloud.zip", "centos_7_7_x86_64_default.zip":
		return s.ProviderType == "incus" && amd64
	case "oracle_7_7_arm64_default.zip":
		return s.ProviderType == "lxd" && arm64
	case "oracle_7_7_amd64_default.zip":
		return s.ProviderType == "lxd" && amd64
	}
	if s.ProviderType != "proxmox" && s.ProviderType != "qemu" {
		return false
	}
	switch archive {
	case "centos_7_7_arm64_cloud.tar.xz", "centos_7_7_arm64_default.tar.xz":
		return arm64
	case "centos_7_7_x86_64_cloud.tar.xz", "centos_7_7_x86_64_default.tar.xz",
		"centos-7-default_20170504_amd64.tar.zst",
		"centos-7-default_20171212_amd64.tar.zst",
		"centos-7-default_20190926_amd64.tar.zst",
		"fedora-24-default_20161207_amd64.tar.xz",
		"opensuse-42.2-default_20170406_amd64.tar.zst",
		"opensuse-42.3-default_20171214_amd64.tar.zst",
		"ubuntu-16.04-standard_16.04-1_amd64.tar.zst",
		"ubuntu-16.04-standard_16.04.5-1_amd64.tar.zst":
		return amd64
	}
	return false
}

func (s *SystemImage) BeforeCreate(tx *gorm.DB) error {
	s.UUID = uuid.New().String()
	return nil
}

// Announcement 公告模型
type Announcement struct {
	ID            uint           `json:"id" gorm:"primarykey"`
	CreatedAt     time.Time      `json:"createdAt"`
	UpdatedAt     time.Time      `json:"updatedAt"`
	DeletedAt     gorm.DeletedAt `json:"-" gorm:"index"`
	Title         string         `json:"title" gorm:"not null;size:255"`
	Content       string         `json:"content" gorm:"type:longtext"`         // 改为longtext支持富文本
	ContentHTML   string         `json:"contentHtml" gorm:"type:longtext"`     // 渲染后的HTML内容
	Type          string         `json:"type" gorm:"size:32;default:homepage"` // homepage=首页公告, topbar=顶部栏公告
	Priority      int            `json:"priority" gorm:"default:0"`            // 优先级，数字越大越靠前
	Status        int            `json:"status" gorm:"default:1"`              // 1=启用 0=禁用
	IsSticky      bool           `json:"isSticky" gorm:"default:false"`        // 是否置顶
	StartTime     *time.Time     `json:"startTime"`                            // 开始时间
	EndTime       *time.Time     `json:"endTime"`                              // 结束时间
	CreatedBy     *uint          `json:"createdBy"`                            // 创建者ID，可为空
	CreatedByUser string         `json:"createdByUser" gorm:"-"`               // 创建者用户名（查询时填充）
}

// Captcha 图形验证码模型
type Captcha struct {
	ID        string         `json:"id" gorm:"primarykey;size:64"`
	Code      string         `json:"code" gorm:"not null;size:16"`
	CreatedAt time.Time      `json:"createdAt"`
	UpdatedAt time.Time      `json:"updatedAt"`
	DeletedAt gorm.DeletedAt `json:"-" gorm:"index"` // 软删除字段
	ExpiresAt time.Time      `json:"expiresAt" gorm:"index"`
}
