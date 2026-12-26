package checkin

import (
	"time"

	"gorm.io/gorm"
)

// CheckinConfig 签到续期配置(每节点一条)
type CheckinConfig struct {
	ID        uint      `json:"id" gorm:"primarykey"`
	CreatedAt time.Time `json:"createdAt"`
	UpdatedAt time.Time `json:"updatedAt"`
	// 关联节点
	ProviderID uint `json:"providerId" gorm:"uniqueIndex;not null"`
	// 功能开关
	Enabled bool `json:"enabled" gorm:"default:false"` // 是否启用签到续期
	// 签到配置
	DefaultExpireDays int    `json:"defaultExpireDays" gorm:"default:7"`           // 默认实例到期天数
	RenewalDays       int    `json:"renewalDays" gorm:"default:7"`                 // 每次签到续期天数
	MaxExpireDays     int    `json:"maxExpireDays" gorm:"default:30"`              // 最大累计到期天数(0=不限)
	OverdueAction     string `json:"overdueAction" gorm:"size:16;default:stop"`    // 超期操作: stop(关停), delete(删除)
	CheckinMethod     string `json:"checkinMethod" gorm:"size:32;default:captcha"` // 签到方式: captcha|turnstile|recaptcha|hcaptcha|pow
	// 第三方验证配置
	CaptchaSiteKey   string `json:"captchaSiteKey" gorm:"size:256"`   // 第三方验证的站点密钥(公开)
	CaptchaSecretKey string `json:"captchaSecretKey" gorm:"size:256"` // 第三方验证的服务端密钥(保密)
	// PoW 配置
	PowDifficulty int `json:"powDifficulty" gorm:"default:4"` // PoW难度(前导零位数, 1-8)
}

// CheckinRecord 签到记录
type CheckinRecord struct {
	ID        uint      `json:"id" gorm:"primarykey"`
	CreatedAt time.Time `json:"createdAt"`
	// 关联
	UserID        uint   `json:"userId" gorm:"not null;index:idx_checkin_records_user_id"`
	InstanceID    uint   `json:"instanceId" gorm:"not null;index:idx_checkin_records_instance_id"`
	ProviderID    uint   `json:"providerId" gorm:"not null;index:idx_checkin_records_provider_id"`
	CheckinDate   string `json:"checkinDate" gorm:"size:10;not null;default:'';index:idx_checkin_date"`
	CheckinDayKey string `json:"-" gorm:"size:80;not null;default:''"`
	// 签到方式
	Method string `json:"method" gorm:"size:32;not null"` // captcha|turnstile|recaptcha|hcaptcha|pow
	// 续期结果
	RenewalDays int        `json:"renewalDays" gorm:"not null"` // 本次续期天数
	NewExpireAt time.Time  `json:"newExpireAt" gorm:"not null"` // 续期后的到期时间
	OldExpireAt *time.Time `json:"oldExpireAt"`                 // 续期前的到期时间
}

func (r *CheckinRecord) BeforeCreate(tx *gorm.DB) error {
	if r.CheckinDate == "" {
		createdAt := r.CreatedAt
		if createdAt.IsZero() {
			createdAt = time.Now()
		}
		r.CheckinDate = createdAt.Format("2006-01-02")
	}
	if r.CheckinDayKey == "" {
		r.CheckinDayKey = r.CheckinDate
	}
	return nil
}

// CheckinVerification 签到验证码(预留扩展)
type CheckinVerification struct {
	ID        uint           `json:"id" gorm:"primarykey"`
	CreatedAt time.Time      `json:"createdAt"`
	DeletedAt gorm.DeletedAt `json:"-" gorm:"index"`
	// 关联
	UserID     uint      `json:"userId" gorm:"not null;index"`
	InstanceID uint      `json:"instanceId" gorm:"not null"`
	Method     string    `json:"method" gorm:"size:32;not null"` // captcha|turnstile|recaptcha|hcaptcha|pow
	Code       string    `json:"code" gorm:"size:256;not null"`  // 验证码或PoW challenge
	Used       bool      `json:"used" gorm:"default:false"`
	ExpiredAt  time.Time `json:"expiredAt" gorm:"not null"`
}
