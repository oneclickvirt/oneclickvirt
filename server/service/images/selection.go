package images

import (
	"net/url"
	"strings"

	"oneclickvirt/model/system"
	"oneclickvirt/utils"

	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

// A chooser displays names within one runtime, guest kind and CPU architecture.
// This key deliberately does not replace the importer's per-artifact identity.
type ChoiceKey struct{ Provider, Kind, Arch, Name string }

func ChoiceOf(i system.SystemImage) ChoiceKey {
	return ChoiceKey{utils.NormalizeProviderType(i.ProviderType), utils.NormalizeInstanceType(i.InstanceType),
		utils.NormalizeArchitecture(i.Architecture), strings.ToLower(strings.TrimSpace(i.Name))}
}

func architectureNames(value string) []string {
	switch arch := utils.NormalizeArchitecture(value); arch {
	case "amd64":
		return []string{"amd64", "x86_64", "x86-64"}
	case "arm64":
		return []string{"arm64", "aarch64", "arm64-v8a"}
	default:
		return []string{arch}
	}
}

func releaseRepository(raw string) string {
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil || u.Scheme != "https" || !strings.EqualFold(u.Host, "github.com") || u.User != nil {
		return ""
	}
	parts := strings.SplitN(strings.TrimPrefix(u.EscapedPath(), "/"), "/", 5)
	if len(parts) != 5 || parts[0] != "oneclickvirt" || parts[2] != "releases" || parts[3] != "download" || !strings.Contains(parts[4], "/") {
		return ""
	}
	return parts[1]
}

func preference(i system.SystemImage) int {
	score := 0
	if i.StatusManuallySet {
		score += 32
	}
	if i.CreatedBy != nil {
		score += 16
	}
	if i.BootWarning() == "" {
		score += 8
	}
	repo := releaseRepository(i.URL)
	if repo != "" && repo == ChoiceOf(i).Provider {
		score += 4
	} else if repo == "docker" {
		score += 2
	}
	switch strings.ToLower(strings.TrimSpace(i.OSVersion)) {
	case "", "unknown", "latest":
	default:
		score++
	}
	return score
}

// Prefer the operator's selection. Within a batch the winner must not depend
// on the order in which the table was sorted or the request was submitted.
func preferred(a, b system.SystemImage, requested map[uint]bool) bool {
	if requested[a.ID] != requested[b.ID] {
		return requested[a.ID]
	}
	if a.StatusManuallySet && b.StatusManuallySet && !a.UpdatedAt.Equal(b.UpdatedAt) {
		return a.UpdatedAt.After(b.UpdatedAt)
	}
	if x, y := preference(a), preference(b); x != y {
		return x > y
	}
	return a.ID > b.ID
}

func distinctChoices(rows []system.SystemImage, requested map[uint]bool, nodeProvider string) ([]system.SystemImage, []uint) {
	indices := make(map[ChoiceKey]int, len(rows))
	kept := make([]system.SystemImage, 0, len(rows))
	var superseded []uint
	for _, row := range rows {
		key := ChoiceOf(row)
		if nodeProvider != "" {
			// Merge legacy aliases for one node's picker only. Never disable
			// another stored provider type during reconciliation.
			key.Provider = utils.NormalizeSystemImageProviderType(key.Provider)
		}
		if n, ok := indices[key]; ok && key.Name != "" {
			choose := preferred(row, kept[n], requested)
			if nodeProvider != "" && row.ProviderType != kept[n].ProviderType {
				choose = row.ProviderType == nodeProvider
			}
			if choose {
				row, kept[n] = kept[n], row
			}
			superseded = append(superseded, row.ID)
			continue
		}
		indices[key] = len(kept)
		kept = append(kept, row)
	}
	return kept, superseded
}

// Protect readers during the startup catalogue refresh.
func uniqueChoices(rows []system.SystemImage, provider string) []system.SystemImage {
	kept, _ := distinctChoices(rows, nil, utils.NormalizeSystemImageProviderType(provider))
	return kept
}

// ReconcileActive must run inside the transaction that enables the images.
// A locking read sees the latest committed rows on MySQL/MariaDB. On SQLite
// the preceding write already takes the writer lock. Do not delete old IDs,
// change lifecycle overrides or mark an automatic deactivation as a user edit.
func ReconcileActive(tx *gorm.DB, selected []uint) error {
	var rows []system.SystemImage
	if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).
		Select("id", "name", "url", "provider_type", "instance_type", "architecture", "os_version", "created_by", "updated_at", "status_manually_set").
		Where("status = ?", "active").Order("id").Find(&rows).Error; err != nil {
		return err
	}
	requested := make(map[uint]bool, len(selected))
	for _, id := range selected {
		requested[id] = true
	}
	_, ids := distinctChoices(rows, requested, "")
	for len(ids) > 0 {
		n := min(400, len(ids))
		if err := tx.Model(&system.SystemImage{}).Where("id IN ? AND status = ?", ids[:n], "active").UpdateColumn("status", "inactive").Error; err != nil {
			return err
		}
		ids = ids[n:]
	}
	return nil
}
