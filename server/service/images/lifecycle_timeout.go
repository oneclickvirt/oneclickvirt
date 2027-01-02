package images

import (
	"errors"
	"strings"

	providerModel "oneclickvirt/model/provider"
	"oneclickvirt/model/system"
	"oneclickvirt/utils"

	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

// ResolveCreateImage uses the same active image for scheduling, downloading,
// and SSH readiness. An OS alias such as debian:12 must not select another
// architecture, or an unrelated release just because it has a similar name.
func ResolveCreateImage(db *gorm.DB, providerType, architecture, instanceType, name string) (system.SystemImage, error) {
	var image system.SystemImage
	name = strings.ToLower(strings.TrimSpace(name))
	providers := utils.SystemImageProviderTypeCandidates(providerType)
	if db == nil || name == "" || len(providers) == 0 {
		return image, gorm.ErrRecordNotFound
	}
	base := db.Model(&system.SystemImage{}).Where("provider_type IN ? AND instance_type = ? AND status = ?", providers, instanceType, "active")
	if arch := strings.TrimSpace(architecture); arch != "" {
		base = base.Where("architecture IN ?", architectureNames(arch))
	}
	base = base.Order(clause.OrderBy{Expression: clause.Expr{
		SQL: "CASE WHEN provider_type = ? THEN 0 ELSE 1 END, created_at DESC, id DESC", Vars: []any{providers[0]},
	}}).Session(&gorm.Session{})
	lookup := func(condition string, args ...any) error {
		result := base.Where(condition, args...).Limit(1).Find(&image)
		if result.Error != nil {
			return result.Error
		}
		if result.RowsAffected == 0 {
			return gorm.ErrRecordNotFound
		}
		return nil
	}
	if err := lookup("LOWER(TRIM(name)) = ?", name); !errors.Is(err, gorm.ErrRecordNotFound) {
		return image, err
	}
	osName, version := name, ""
	if idx := strings.IndexAny(name, ":/"); idx > 0 {
		osName, version = name[:idx], strings.TrimPrefix(name[idx+1:], "v")
	}
	// Escape LIKE wildcards, including underscores in distro names.
	escape := strings.NewReplacer("!", "!!", "%", "!%", "_", "!_")
	if version != "" {
		err := lookup("LOWER(os_type) = ? AND (LOWER(os_version) = ? OR LOWER(os_version) LIKE ? ESCAPE '!')", osName, version, escape.Replace(version)+".%")
		return image, err
	}
	if err := lookup("LOWER(os_type) = ?", osName); !errors.Is(err, gorm.ErrRecordNotFound) {
		return image, err
	}
	pattern := "%" + escape.Replace(osName) + "%"
	err := lookup("(LOWER(name) LIKE ? ESCAPE '!' OR LOWER(os_type) LIKE ? ESCAPE '!')", pattern, pattern)
	return image, err
}

// ResolveResetImage retains the existing exact-match policy for a rebuild,
// including a previously installed image that is no longer offered for new guests.
func ResolveResetImage(db *gorm.DB, providerType, architecture, instanceType, name string) (system.SystemImage, error) {
	var image system.SystemImage
	providers := utils.SystemImageProviderTypeCandidates(providerType)
	if db == nil || len(providers) == 0 || strings.TrimSpace(name) == "" {
		return image, gorm.ErrRecordNotFound
	}
	err := db.Where("LOWER(TRIM(name)) = ? AND provider_type IN ? AND instance_type = ? AND architecture IN ?",
		strings.ToLower(strings.TrimSpace(name)), providers, instanceType, architectureNames(architecture)).
		Order(clause.OrderBy{Expression: clause.Expr{SQL: "CASE WHEN status = 'active' THEN 0 ELSE 1 END, CASE WHEN provider_type = ? THEN 0 ELSE 1 END, id ASC", Vars: []any{providers[0]}}}).
		Take(&image).Error
	return image, err
}

// CreateTaskTimeoutForImageName returns a task budget that includes the
// provider's normal create budget and, when present, the selected system
// image's per-stage lifecycle overrides. additionalSeconds is used by reset
// operations for their delete/replace work outside provider creation.
func CreateTaskTimeoutForImageName(db *gorm.DB, providerType, architecture, instanceType, imageName string, additionalSeconds int) (int, error) {
	image, err := ResolveCreateImage(db, providerType, architecture, instanceType, imageName)
	return taskTimeoutForImage(providerType, instanceType, additionalSeconds, image, err)
}

func taskTimeoutForImage(providerType, instanceType string, additionalSeconds int, image system.SystemImage, err error) (int, error) {
	baseTimeout := utils.GetCreateTaskTimeout(providerType, instanceType)
	if err == nil {
		baseTimeout = max(baseTimeout, utils.GetCreateTaskTimeoutForImageWithOverrides(providerType, image.InstanceType, image.OSType, image.URL,
			image.ImageImportTimeoutSeconds, image.InstanceInitTimeoutSeconds, image.GuestBootTimeoutSeconds))
	} else if !errors.Is(err, gorm.ErrRecordNotFound) {
		return 0, err
	}

	if additionalSeconds > 0 {
		baseTimeout += additionalSeconds
	}
	return baseTimeout, nil
}

// CreateTaskTimeoutForProviderImage resolves provider type and architecture
// before calculating a budget for an instance action.
func CreateTaskTimeoutForProviderImage(db *gorm.DB, providerID uint, instanceType, imageName string, additionalSeconds int) (int, error) {
	var provider providerModel.Provider
	if err := db.Select("id", "type", "architecture").First(&provider, providerID).Error; err != nil {
		return 0, err
	}
	image, err := ResolveResetImage(db, provider.Type, provider.Architecture, instanceType, imageName)
	return taskTimeoutForImage(provider.Type, instanceType, additionalSeconds, image, err)
}
