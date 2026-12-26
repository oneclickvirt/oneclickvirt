package domain

import (
	"time"
)

// Domain 用户域名绑定记录
type Domain struct {
	ID        uint      `json:"id" gorm:"primarykey"`
	CreatedAt time.Time `json:"createdAt"`
	UpdatedAt time.Time `json:"updatedAt"`
	// 关联
	UserID     uint `json:"userId" gorm:"not null;index:idx_domains_user_id"`
	InstanceID uint `json:"instanceId" gorm:"not null;index:idx_domains_instance_id"`
	ProviderID uint `json:"providerId" gorm:"not null;index:idx_domains_provider_id"`
	// 域名信息
	OwnershipVerified bool   `json:"ownershipVerified" gorm:"default:false"`
	DomainName        string `json:"domainName" gorm:"uniqueIndex;not null;size:255"`
	Protocol          string `json:"protocol" gorm:"size:16;default:http"`
	InternalIP        string `json:"internalIP" gorm:"size:64;not null"`
	InternalPort      int    `json:"internalPort" gorm:"not null"`
	EnableSSL         bool   `json:"enableSSL" gorm:"default:false"`
	// SSL证书
	SSLCertContent string `json:"-" gorm:"type:text"`           // PEM格式证书(不返回给前端)
	SSLKeyContent  string `json:"-" gorm:"type:text"`           // PEM格式私钥(不返回给前端)
	HasCert        bool   `json:"hasCert" gorm:"default:false"` // 是否已上传证书
	// 状态
	Status    string     `json:"status" gorm:"size:16;default:pending"`
	ErrorMsg  string     `json:"errorMsg" gorm:"size:512"`
	ExpiresAt *time.Time `json:"expiresAt"`
}

// DomainConfig 域名绑定全局/节点配置
type DomainConfig struct {
	ID        uint      `json:"id" gorm:"primarykey"`
	CreatedAt time.Time `json:"createdAt"`
	UpdatedAt time.Time `json:"updatedAt"`
	// 关联节点(每节点一条配置)
	ProviderID uint `json:"providerId" gorm:"uniqueIndex;not null"`
	// 功能开关
	Enabled bool `json:"enabled" gorm:"default:false"`
	// 配额
	MaxDomainsPerUser int `json:"maxDomainsPerUser" gorm:"default:3"`
	// DNS配置
	DNSType       string `json:"dnsType" gorm:"size:32;default:hosts"`
	DNSConfigPath string `json:"dnsConfigPath" gorm:"size:512"`
	// Legacy Nginx fields retained for database/API compatibility. The current
	// domain proxy is provided by the Rust Agent and does not use these values.
	NginxConfigPath string `json:"nginxConfigPath" gorm:"size:512"`
	NginxReloadCmd  string `json:"nginxReloadCmd" gorm:"size:512;default:systemctl reload nginx"`
	// 域名后缀限制
	AllowedSuffixes string `json:"allowedSuffixes" gorm:"size:1024"` // 允许的域名后缀(逗号分隔,空=不限)
}
