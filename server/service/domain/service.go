package domain

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"net"
	"regexp"
	"sort"
	"strings"
	"sync"
	"time"

	"oneclickvirt/constant"
	"oneclickvirt/global"
	domainModel "oneclickvirt/model/domain"
	providerModel "oneclickvirt/model/provider"
	"oneclickvirt/service/agent"

	"go.uber.org/zap"
	"golang.org/x/sync/singleflight"
	"gorm.io/gorm"
)

// Service 域名绑定服务
type Service struct{}

// Domain proxy replay can be requested by an Agent reconnect hook, an admin
// sync button, and a provider recovery pass at nearly the same time.  Keep one
// in-flight reconciliation per provider so those edges cannot repeatedly
// rewrite the same Agent routes or race orphan cleanup.
var domainProxySyncFlights singleflight.Group

// Serialize domain mutations per Provider. A single global lock used to wrap
// Agent RPCs, so one slow or disconnected Agent blocked every other domain
// operation. Provider-local locks preserve ordering for one Agent while
// allowing independent Providers to proceed concurrently. References include
// waiters so an entry cannot be removed while another goroutine is about to
// acquire its mutex.
type domainProxyProviderLockEntry struct {
	mu   sync.Mutex
	refs int
}

var domainProxyProviderLocks = struct {
	sync.Mutex
	entries map[uint]*domainProxyProviderLockEntry
}{entries: make(map[uint]*domainProxyProviderLockEntry)}

func acquireDomainProxyProviderLock(providerID uint) *domainProxyProviderLockEntry {
	domainProxyProviderLocks.Lock()
	entry := domainProxyProviderLocks.entries[providerID]
	if entry == nil {
		entry = &domainProxyProviderLockEntry{}
		domainProxyProviderLocks.entries[providerID] = entry
	}
	entry.refs++
	domainProxyProviderLocks.Unlock()

	entry.mu.Lock()
	return entry
}

func releaseDomainProxyProviderLock(providerID uint, entry *domainProxyProviderLockEntry) {
	entry.mu.Unlock()

	domainProxyProviderLocks.Lock()
	entry.refs--
	if entry.refs == 0 && domainProxyProviderLocks.entries[providerID] == entry {
		delete(domainProxyProviderLocks.entries, providerID)
	}
	domainProxyProviderLocks.Unlock()
}

// lockDomainProxyProviders acquires provider locks in a stable order. This is
// needed by operations that move or remove several bindings and prevents
// lock-order inversion when two requests touch overlapping Providers.
func lockDomainProxyProviders(providerIDs ...uint) func() {
	ids := make([]uint, 0, len(providerIDs))
	seen := make(map[uint]struct{}, len(providerIDs))
	for _, id := range providerIDs {
		if id == 0 {
			continue
		}
		if _, ok := seen[id]; ok {
			continue
		}
		seen[id] = struct{}{}
		ids = append(ids, id)
	}
	sort.Slice(ids, func(i, j int) bool { return ids[i] < ids[j] })
	type heldLock struct {
		providerID uint
		entry      *domainProxyProviderLockEntry
	}
	locks := make([]heldLock, 0, len(ids))
	for _, id := range ids {
		locks = append(locks, heldLock{
			providerID: id,
			entry:      acquireDomainProxyProviderLock(id),
		})
	}
	return func() {
		for i := len(locks) - 1; i >= 0; i-- {
			releaseDomainProxyProviderLock(locks[i].providerID, locks[i].entry)
		}
	}
}

type AdminDomainListRequest struct {
	Page       int
	PageSize   int
	Keyword    string
	Status     string
	UserID     uint
	ProviderID uint
	InstanceID uint
}

type AdminDomainListItem struct {
	ID           uint       `json:"id" gorm:"column:id"`
	CreatedAt    time.Time  `json:"createdAt" gorm:"column:created_at"`
	UpdatedAt    time.Time  `json:"updatedAt" gorm:"column:updated_at"`
	UserID       uint       `json:"userId" gorm:"column:user_id"`
	Username     string     `json:"username" gorm:"column:username"`
	UserNickname string     `json:"userNickname" gorm:"column:user_nickname"`
	InstanceID   uint       `json:"instanceId" gorm:"column:instance_id"`
	InstanceName string     `json:"instanceName" gorm:"column:instance_name"`
	ProviderID   uint       `json:"providerId" gorm:"column:provider_id"`
	ProviderName string     `json:"providerName" gorm:"column:provider_name"`
	ProviderType string     `json:"providerType" gorm:"column:provider_type"`
	DomainName   string     `json:"domainName" gorm:"column:domain_name"`
	Protocol     string     `json:"protocol" gorm:"column:protocol"`
	InternalIP   string     `json:"internalIP" gorm:"column:internal_ip"`
	InternalPort int        `json:"internalPort" gorm:"column:internal_port"`
	EnableSSL    bool       `json:"enableSSL" gorm:"column:enable_ssl"`
	HasCert      bool       `json:"hasCert" gorm:"column:has_cert"`
	Status       string     `json:"status" gorm:"column:status"`
	ErrorMsg     string     `json:"errorMsg" gorm:"column:error_msg"`
	ExpiresAt    *time.Time `json:"expiresAt" gorm:"column:expires_at"`
}

var domainRegex = regexp.MustCompile(`^([a-zA-Z0-9]([a-zA-Z0-9-]*[a-zA-Z0-9])?\.)+[a-zA-Z]{2,}$`)

const domainStatusDeleting = "deleting"

func init() {
	agent.RegisterAgentReconnectHook(func(providerID uint) {
		svc := &Service{}
		result, err := svc.SyncProviderDomainProxies(providerID)
		if err != nil {
			global.APP_LOG.Warn("Agent 重连后同步域名代理失败",
				zap.Uint("providerID", providerID),
				zap.Error(err))
			return
		}
		if result.Success > 0 || result.Failed > 0 || result.Removed > 0 {
			global.APP_LOG.Info("Agent 重连后域名代理同步完成",
				zap.Uint("providerID", providerID),
				zap.Int("total", result.Total),
				zap.Int("success", result.Success),
				zap.Int("failed", result.Failed),
				zap.Int("skipped", result.Skipped))
		} else if result.Total > 0 {
			global.APP_LOG.Debug("Agent 重连后域名代理配置无变化",
				zap.Uint("providerID", providerID), zap.Int("total", result.Total))
		}
	})
}

// getAgentClient returns an agent client for the given provider, or nil if agent is not configured.
// Reverse Agent domain routes use the authenticated WebSocket API directly.
func getAgentClient(providerID uint) *agent.Client {
	var p providerModel.Provider
	if err := global.GetDB().First(&p, providerID).Error; err != nil {
		return nil
	}
	return getAgentClientForProvider(p)
}

func getAgentClientForProvider(p providerModel.Provider) *agent.Client {
	providerID := p.ID
	if !p.IsReverseAgent() {
		return nil
	}
	if p.AgentSecret == "" {
		return nil
	}
	config, err := agent.GetMonitoringConfig(global.GetDB(), providerID)
	if err != nil {
		return nil
	}
	if config.AgentToken == "" {
		return nil
	}
	host := agent.ResolveAgentHost(p.Endpoint, p.AgentRemoteIP)
	if host == "" {
		if p.ConnectionType == "agent" {
			host = "127.0.0.1" // loopback fallback; calls are routed through WS fallback
		} else {
			return nil
		}
	}
	port := config.AgentPort
	if port == 0 {
		port = agent.AgentPort
	}
	return agent.GetClientWithMode(providerID, host, port, config.AgentToken, p.IsReverseAgent())
}

// ensureDomainProxyProvider prevents records from being created for connection
// modes that cannot receive the Agent reverse-proxy API.  SSH/local providers
// may still manage containers, but they do not expose the listener used for
// domain and WebSocket proxy traffic.
func ensureDomainProxyProvider(provider *providerModel.Provider) error {
	if provider == nil || !provider.IsReverseAgent() {
		return fmt.Errorf("域名绑定仅支持 Agent 模式节点")
	}
	if getAgentClient(provider.ID) == nil {
		return fmt.Errorf("节点 Agent 未配置或不可用")
	}
	return nil
}

func normalizeDomainName(domain string) string {
	return strings.ToLower(strings.TrimSpace(domain))
}

func normalizeProtocol(protocol string) (string, error) {
	protocol = strings.ToLower(strings.TrimSpace(protocol))
	if protocol == "" {
		return "http", nil
	}
	if protocol != "http" && protocol != "https" {
		return "", fmt.Errorf("协议仅支持 http 或 https")
	}
	return protocol, nil
}

func normalizeAllowedSuffixes(raw string) (string, error) {
	if strings.TrimSpace(raw) == "" {
		return "", nil
	}
	parts := strings.Split(raw, ",")
	normalized := make([]string, 0, len(parts))
	seen := map[string]struct{}{}
	for _, part := range parts {
		suffix := normalizeDomainName(part)
		suffix = strings.TrimPrefix(suffix, "*")
		if suffix == "" {
			continue
		}
		if !strings.HasPrefix(suffix, ".") {
			suffix = "." + suffix
		}
		candidate := strings.TrimPrefix(suffix, ".")
		if !domainRegex.MatchString(candidate) {
			return "", fmt.Errorf("域名后缀格式无效: %s", suffix)
		}
		if _, ok := seen[suffix]; ok {
			continue
		}
		seen[suffix] = struct{}{}
		normalized = append(normalized, suffix)
	}
	return strings.Join(normalized, ","), nil
}

func domainMatchesAllowedSuffix(domainName, allowedSuffixes string) bool {
	if strings.TrimSpace(allowedSuffixes) == "" {
		return true
	}
	for _, suffix := range strings.Split(allowedSuffixes, ",") {
		suffix = normalizeDomainName(suffix)
		suffix = strings.TrimPrefix(suffix, "*")
		if suffix == "" {
			continue
		}
		if !strings.HasPrefix(suffix, ".") {
			suffix = "." + suffix
		}
		rootDomain := strings.TrimPrefix(suffix, ".")
		if domainName == rootDomain || strings.HasSuffix(domainName, suffix) {
			return true
		}
	}
	return false
}

func applyDomainProxy(domain *domainModel.Domain) error {
	if err := validateDomainTarget(domain); err != nil {
		if errors.Is(err, errDomainInstanceBusy) || errors.Is(err, errDomainTargetUnavailable) {
			return err
		}
		return rejectDomainProxy(domain, err)
	}
	if !domain.OwnershipVerified {
		return rejectDomainProxy(domain, fmt.Errorf("请编辑域名并完成 TXT 验证，或请管理员确认绑定"))
	}
	client := getAgentClient(domain.ProviderID)
	if client == nil {
		return fmt.Errorf("节点 Agent 未配置或不可用")
	}
	return applyValidatedDomainProxy(domain, client)
}

func applyValidatedDomainProxy(domain *domainModel.Domain, client *agent.Client) error {
	protocol, err := normalizeProtocol(domain.Protocol)
	if err != nil {
		return err
	}
	_, err = client.AddDomainProxy(
		domain.DomainName,
		domain.InternalIP,
		domain.InternalPort,
		protocol,
		domain.EnableSSL,
		domain.SSLCertContent,
		domain.SSLKeyContent,
	)
	if err != nil {
		domain.Status = "error"
		domain.ErrorMsg = fmt.Sprintf("agent proxy error: %v", err)
		updateErr := global.GetDB().Model(domain).Updates(map[string]interface{}{
			"status":    "error",
			"error_msg": domain.ErrorMsg,
		}).Error
		if updateErr != nil {
			global.APP_LOG.Warn("更新域名代理错误状态失败",
				zap.String("domain", domain.DomainName),
				zap.Error(updateErr))
		}
		return err
	}
	domain.Status = "active"
	domain.ErrorMsg = ""
	updateErr := global.GetDB().Model(domain).Updates(map[string]interface{}{
		"status":    "active",
		"error_msg": "",
	}).Error
	if updateErr != nil {
		global.APP_LOG.Warn("更新域名代理成功状态失败",
			zap.String("domain", domain.DomainName),
			zap.Error(updateErr))
	}
	return nil
}

func removeDomainProxy(domain *domainModel.Domain) error {
	if domain == nil {
		return fmt.Errorf("域名代理记录为空")
	}
	client := getAgentClient(domain.ProviderID)
	if client == nil {
		var provider providerModel.Provider
		if err := global.GetDB().Select("connection_type", "execution_rule").First(&provider, domain.ProviderID).Error; err == nil && !provider.IsReverseAgent() {
			// Legacy records created before Agent-only domain binding have no
			// controller-side route to remove. They can be deleted safely.
			return nil
		}
		return fmt.Errorf("节点 Agent 未配置或不可用")
	}
	return client.RemoveDomainProxy(domain.DomainName)
}

func markDomainProxyDeletionPending(domain *domainModel.Domain, cause error) error {
	if domain == nil {
		return cause
	}
	message := "等待 Agent 清理"
	if cause != nil {
		message = fmt.Sprintf("%s: %v", message, cause)
	}
	if err := global.GetDB().Model(domain).Updates(map[string]interface{}{
		"status":    domainStatusDeleting,
		"error_msg": message,
	}).Error; err != nil {
		global.APP_LOG.Warn("保存域名代理待清理状态失败",
			zap.Uint("domainID", domain.ID),
			zap.String("domain", domain.DomainName),
			zap.Error(err))
	}
	return cause
}

// GetUserDomains 获取用户域名列表
func (s *Service) GetUserDomains(userID uint) ([]domainModel.Domain, error) {
	var domains []domainModel.Domain
	err := global.GetDB().Where("user_id = ?", userID).Find(&domains).Error
	return domains, err
}

// CreateDomain 用户创建域名绑定
func (s *Service) CreateDomain(userID uint, req *CreateDomainRequest) (*domainModel.Domain, error) {
	if req == nil {
		return nil, fmt.Errorf("创建参数不能为空")
	}
	req.DomainName = normalizeDomainName(req.DomainName)
	req.InternalIP = strings.TrimSpace(req.InternalIP)
	protocol, err := normalizeProtocol(req.Protocol)
	if err != nil {
		return nil, err
	}
	req.Protocol = protocol
	// 验证域名格式
	if !domainRegex.MatchString(req.DomainName) {
		return nil, fmt.Errorf("域名格式无效")
	}
	// 验证域名长度
	if len(req.DomainName) > 253 {
		return nil, fmt.Errorf("域名长度不能超过253个字符")
	}
	// 验证IP格式
	if net.ParseIP(req.InternalIP) == nil {
		return nil, fmt.Errorf("内部IP格式无效")
	}
	// 验证端口范围
	if req.InternalPort < 1 || req.InternalPort > 65535 {
		return nil, fmt.Errorf("端口范围无效")
	}
	// 验证实例归属
	var instance providerModel.Instance
	if err := global.GetDB().Where("id = ? AND user_id = ?", req.InstanceID, userID).First(&instance).Error; err != nil {
		return nil, fmt.Errorf("实例不存在或无权限")
	}
	// 检查节点是否开启了域名绑定
	var provider providerModel.Provider
	if err := global.GetDB().First(&provider, instance.ProviderID).Error; err != nil {
		return nil, fmt.Errorf("节点不存在")
	}
	if err := ensureDomainProxyProvider(&provider); err != nil {
		return nil, err
	}
	if !provider.EnableDomainBinding {
		return nil, fmt.Errorf("该节点未启用域名绑定功能")
	}
	if err := validateInstanceTarget(instance, provider, req.InternalIP); err != nil {
		return nil, err
	}
	// 检查域名配置。没有显式配置时使用节点开关派生的默认配置。
	domainConfig, err := s.GetDomainConfig(provider.ID)
	if err != nil {
		return nil, fmt.Errorf("读取节点域名配置失败: %w", err)
	}
	if !domainConfig.Enabled {
		return nil, fmt.Errorf("该节点域名绑定未启用")
	}
	if !domainMatchesAllowedSuffix(req.DomainName, domainConfig.AllowedSuffixes) {
		return nil, fmt.Errorf("不允许绑定此后缀的域名")
	}
	if err := verifyDomainOwnership(context.Background(), userID, req.DomainName, net.DefaultResolver.LookupTXT); err != nil {
		return nil, err
	}
	unlockProvider := lockDomainProxyProviders(provider.ID)
	defer unlockProvider()
	// 检查配额 + 唯一性 + 创建在同一事务中，避免 TOCTOU 竞争
	domain := &domainModel.Domain{
		OwnershipVerified: true, UserID: userID,
		InstanceID:     req.InstanceID,
		ProviderID:     provider.ID,
		DomainName:     req.DomainName,
		Protocol:       req.Protocol,
		InternalIP:     req.InternalIP,
		InternalPort:   req.InternalPort,
		EnableSSL:      req.EnableSSL,
		SSLCertContent: req.SSLCertContent,
		SSLKeyContent:  req.SSLKeyContent,
		HasCert:        req.SSLCertContent != "" && req.SSLKeyContent != "",
		Status:         "active",
	}
	if err := global.GetDB().Transaction(func(tx *gorm.DB) error {
		// 检查配额
		var count int64
		if err := tx.Model(&domainModel.Domain{}).Where("user_id = ? AND provider_id = ?", userID, provider.ID).Count(&count).Error; err != nil {
			return fmt.Errorf("查询域名配额失败: %w", err)
		}
		if int(count) >= domainConfig.MaxDomainsPerUser {
			return fmt.Errorf("已达到域名绑定上限(%d)", domainConfig.MaxDomainsPerUser)
		}
		// 检查域名唯一性
		var existing int64
		if err := tx.Model(&domainModel.Domain{}).Where("domain_name = ?", req.DomainName).Count(&existing).Error; err != nil {
			return fmt.Errorf("查询域名唯一性失败: %w", err)
		}
		if existing > 0 {
			return fmt.Errorf("该域名已被绑定")
		}
		return tx.Create(domain).Error
	}); err != nil {
		return nil, err
	}

	// Apply reverse proxy via agent
	if err := applyDomainProxy(domain); err != nil {
		global.APP_LOG.Error("域名代理应用到Agent失败",
			zap.String("domain", req.DomainName),
			zap.Error(err))
		return domain, fmt.Errorf("域名绑定已保存，但代理下发失败: %w", err)
	}

	global.APP_LOG.Info("用户域名绑定成功",
		zap.Uint("userID", userID),
		zap.String("domain", req.DomainName))

	return domain, nil
}

// DeleteDomain 用户删除域名绑定
func (s *Service) DeleteDomain(userID, domainID uint) error {
	// Fetch domain first for agent cleanup
	var domain domainModel.Domain
	if err := global.GetDB().Where("id = ? AND user_id = ?", domainID, userID).First(&domain).Error; err != nil {
		return fmt.Errorf("域名绑定不存在或无权限")
	}
	unlockProvider := lockDomainProxyProviders(domain.ProviderID)
	defer unlockProvider()
	if err := reloadLockedDomain(&domain); err != nil {
		return err
	}
	if domain.UserID != userID {
		return fmt.Errorf("域名绑定不存在或无权限")
	}

	if err := removeDomainProxy(&domain); err != nil {
		global.APP_LOG.Warn("从Agent移除域名代理失败",
			zap.String("domain", domain.DomainName),
			zap.Error(err))
		markDomainProxyDeletionPending(&domain, err)
		return fmt.Errorf("域名代理尚未清理，已保留记录供重试: %w", err)
	}

	// 硬删除：確保域名可被重新注册
	if err := global.GetDB().Delete(&domain).Error; err != nil {
		markDomainProxyDeletionPending(&domain, err)
		return err
	}
	return nil
}

func (s *Service) GetInstanceDomains(instanceID uint) ([]domainModel.Domain, error) {
	var domains []domainModel.Domain
	err := global.GetDB().Where("instance_id = ?", instanceID).Find(&domains).Error
	return domains, err
}

func (s *Service) DeleteInstanceDomainsInTx(tx *gorm.DB, instanceID uint) error {
	// Keep a deletion tombstone until the remote Agent confirms route removal.
	// Deleting the row inside the transaction would make an unreachable Agent
	// route impossible to reconcile after the instance metadata disappears.
	return tx.Model(&domainModel.Domain{}).
		Where("instance_id = ?", instanceID).
		Updates(map[string]interface{}{
			"status":    domainStatusDeleting,
			"error_msg": "等待 Agent 清理",
		}).Error
}

func (s *Service) removeDomainProxies(domains []domainModel.Domain, strict bool) error {
	providerIDs := make([]uint, 0, len(domains))
	for _, domain := range domains {
		providerIDs = append(providerIDs, domain.ProviderID)
	}
	unlockProviders := lockDomainProxyProviders(providerIDs...)
	defer unlockProviders()
	var firstErr error
	removed := make([]*domainModel.Domain, 0, len(domains))
	for i := range domains {
		domain := &domains[i]
		if err := removeDomainProxy(domain); err != nil {
			global.APP_LOG.Warn("移除实例域名代理失败",
				zap.Uint("instanceID", domain.InstanceID),
				zap.Uint("domainID", domain.ID),
				zap.String("domain", domain.DomainName),
				zap.Error(err))
			_ = markDomainProxyDeletionPending(domain, err)
			if firstErr == nil {
				firstErr = err
			}
			if strict {
				for _, removedDomain := range removed {
					_ = markDomainProxyDeletionPending(removedDomain, nil)
				}
				return err
			}
			continue
		}
		if strict {
			removed = append(removed, domain)
			continue
		}
		if domain.ID == 0 {
			continue
		}
		if err := global.GetDB().Where("id = ?", domain.ID).Delete(&domainModel.Domain{}).Error; err != nil {
			_ = markDomainProxyDeletionPending(domain, err)
			global.APP_LOG.Warn("删除已清理域名记录失败",
				zap.Uint("domainID", domain.ID),
				zap.String("domain", domain.DomainName),
				zap.Error(err))
			if firstErr == nil {
				firstErr = err
			}
			if strict {
				return err
			}
		}
	}
	if strict {
		for _, domain := range removed {
			if domain.ID == 0 {
				continue
			}
			if err := global.GetDB().Where("id = ?", domain.ID).Delete(&domainModel.Domain{}).Error; err != nil {
				_ = markDomainProxyDeletionPending(domain, err)
				return err
			}
		}
	}
	return firstErr
}

// RemoveDomainProxies removes routes on a best-effort cleanup path. Failed
// rows remain as deletion tombstones for Agent reconnect reconciliation.
func (s *Service) RemoveDomainProxies(domains []domainModel.Domain) {
	_ = s.removeDomainProxies(domains, false)
}

// RemoveDomainProxiesStrict is used by normal Provider deletion. It refuses to
// remove the Provider from the controller until every known Agent route has
// been acknowledged as removed.
func (s *Service) RemoveDomainProxiesStrict(domains []domainModel.Domain) error {
	return s.removeDomainProxies(domains, true)
}

// UpdateDomain 用户更新域名绑定
func (s *Service) UpdateDomain(userID, domainID uint, req *UpdateDomainRequest) error {
	if req == nil {
		return fmt.Errorf("更新参数不能为空")
	}
	var domain domainModel.Domain
	if err := global.GetDB().Where("id = ? AND user_id = ?", domainID, userID).First(&domain).Error; err != nil {
		return fmt.Errorf("域名绑定不存在或无权限")
	}
	unlockProvider := lockDomainProxyProviders(domain.ProviderID)
	defer unlockProvider()
	if err := reloadLockedDomain(&domain); err != nil {
		return err
	}
	if domain.UserID != userID {
		return fmt.Errorf("域名绑定不存在或无权限")
	}
	if domain.Status == domainStatusDeleting {
		return fmt.Errorf("域名代理正在清理，请等待清理完成")
	}
	var provider providerModel.Provider
	if err := global.GetDB().First(&provider, domain.ProviderID).Error; err != nil {
		return fmt.Errorf("节点不存在")
	}
	if err := ensureDomainProxyProvider(&provider); err != nil {
		return err
	}

	updates := map[string]interface{}{}
	if req.InternalIP != "" {
		req.InternalIP = strings.TrimSpace(req.InternalIP)
		if net.ParseIP(req.InternalIP) == nil {
			return fmt.Errorf("内部IP格式无效")
		}
		updates["internal_ip"] = req.InternalIP
	}
	if req.InternalPort < 0 || req.InternalPort > 65535 {
		return fmt.Errorf("端口范围无效")
	}
	if req.InternalPort > 0 {
		updates["internal_port"] = req.InternalPort
	}
	if req.Protocol != "" {
		protocol, err := normalizeProtocol(req.Protocol)
		if err != nil {
			return err
		}
		updates["protocol"] = protocol
	}
	if req.EnableSSL != nil {
		updates["enable_ssl"] = *req.EnableSSL
	}

	// Handle cert content
	if req.SSLCertContent != "" && req.SSLKeyContent != "" {
		updates["ssl_cert_content"] = req.SSLCertContent
		updates["ssl_key_content"] = req.SSLKeyContent
		updates["has_cert"] = true
	}

	candidate := domain
	if ip, ok := updates["internal_ip"].(string); ok {
		candidate.InternalIP = ip
	}
	if err := validateDomainTarget(&candidate); err != nil {
		return err
	}
	if !domain.OwnershipVerified {
		if err := verifyDomainOwnership(context.Background(), userID, domain.DomainName, net.DefaultResolver.LookupTXT); err != nil {
			return err
		}
		updates["ownership_verified"] = true
	}

	if err := global.GetDB().Model(&domain).Updates(updates).Error; err != nil {
		return err
	}

	if err := global.GetDB().First(&domain, domain.ID).Error; err != nil {
		return err
	}
	if err := applyDomainProxy(&domain); err != nil {
		global.APP_LOG.Warn("域名代理更新Agent失败",
			zap.String("domain", domain.DomainName),
			zap.Error(err))
		return fmt.Errorf("域名绑定已更新，但代理下发失败: %w", err)
	}

	return nil
}

// AdminGetAllDomains 管理员获取所有域名(支持按节点过滤)
func (s *Service) AdminGetAllDomains(ownerAdminID uint) ([]domainModel.Domain, error) {
	var domains []domainModel.Domain
	query := global.GetDB().Model(&domainModel.Domain{})
	if ownerAdminID > 0 {
		// 普通管理员只看自己节点的域名
		var providerIDs []uint
		global.GetDB().Model(&providerModel.Provider{}).Where("owner_admin_id = ?", ownerAdminID).Pluck("id", &providerIDs)
		if len(providerIDs) == 0 {
			return domains, nil
		}
		query = query.Where("provider_id IN ?", providerIDs)
	}
	err := query.Find(&domains).Error
	return domains, err
}

func (s *Service) AdminGetDomainList(ownerAdminID uint, req AdminDomainListRequest) ([]AdminDomainListItem, int64, error) {
	var domains []AdminDomainListItem
	var total int64

	if req.Page <= 0 {
		req.Page = 1
	}
	if req.PageSize <= 0 {
		req.PageSize = 10
	}

	query := global.GetDB().Table("domains AS d").
		Joins("LEFT JOIN users AS u ON u.id = d.user_id").
		Joins("LEFT JOIN instances AS i ON i.id = d.instance_id").
		Joins("LEFT JOIN providers AS p ON p.id = d.provider_id")

	if ownerAdminID > 0 {
		query = query.Where("p.owner_admin_id = ?", ownerAdminID)
	}
	if req.UserID > 0 {
		query = query.Where("d.user_id = ?", req.UserID)
	}
	if req.ProviderID > 0 {
		query = query.Where("d.provider_id = ?", req.ProviderID)
	}
	if req.InstanceID > 0 {
		query = query.Where("d.instance_id = ?", req.InstanceID)
	}
	if req.Status != "" {
		query = query.Where("d.status = ?", req.Status)
	}
	if req.Keyword != "" {
		keyword := "%" + strings.TrimSpace(req.Keyword) + "%"
		query = query.Where(
			"d.domain_name LIKE ? OR d.internal_ip LIKE ? OR u.username LIKE ? OR u.nickname LIKE ? OR i.name LIKE ? OR p.name LIKE ?",
			keyword, keyword, keyword, keyword, keyword, keyword,
		)
	}

	if err := query.Count(&total).Error; err != nil {
		return nil, 0, err
	}

	offset := (req.Page - 1) * req.PageSize
	err := query.Select(`
			d.id,
			d.created_at,
			d.updated_at,
			d.user_id,
			COALESCE(u.username, '') AS username,
			COALESCE(u.nickname, '') AS user_nickname,
			d.instance_id,
			COALESCE(i.name, '') AS instance_name,
			d.provider_id,
			COALESCE(p.name, '') AS provider_name,
			COALESCE(p.type, '') AS provider_type,
			d.domain_name,
			d.protocol,
			d.internal_ip,
			d.internal_port,
			d.enable_ssl,
			d.has_cert,
			d.status,
			d.error_msg,
			d.expires_at
		`).
		Order("d.created_at DESC, d.id DESC").
		Offset(offset).
		Limit(req.PageSize).
		Scan(&domains).Error
	return domains, total, err
}

func (s *Service) ensureAdminCanAccessDomain(domain *domainModel.Domain, ownerAdminID uint) error {
	if ownerAdminID == 0 {
		return nil
	}
	var count int64
	if err := global.GetDB().Model(&providerModel.Provider{}).
		Where("id = ? AND owner_admin_id = ?", domain.ProviderID, ownerAdminID).
		Count(&count).Error; err != nil {
		return err
	}
	if count == 0 {
		return fmt.Errorf("无权操作该域名")
	}
	return nil
}

// AdminDeleteDomain 管理员删除域名
// ownerAdminID > 0 时校验域名所在节点是否属于该管理员（普通管理员隔离）
func (s *Service) AdminDeleteDomain(domainID, ownerAdminID uint) error {
	var domain domainModel.Domain
	if err := global.GetDB().First(&domain, domainID).Error; err != nil {
		return fmt.Errorf("域名不存在")
	}
	unlockProvider := lockDomainProxyProviders(domain.ProviderID)
	defer unlockProvider()
	if err := reloadLockedDomain(&domain); err != nil {
		return err
	}
	if err := s.ensureAdminCanAccessDomain(&domain, ownerAdminID); err != nil {
		return err
	}
	if domain.Status == domainStatusDeleting {
		if err := removeDomainProxy(&domain); err != nil {
			markDomainProxyDeletionPending(&domain, err)
			return fmt.Errorf("域名代理尚未清理，已保留记录供重试: %w", err)
		}
		if err := global.GetDB().Delete(&domain).Error; err != nil {
			markDomainProxyDeletionPending(&domain, err)
			return err
		}
		return nil
	}
	if err := removeDomainProxy(&domain); err != nil {
		global.APP_LOG.Warn("管理员从Agent移除域名代理失败",
			zap.String("domain", domain.DomainName),
			zap.Error(err))
		markDomainProxyDeletionPending(&domain, err)
		return fmt.Errorf("域名代理尚未清理，已保留记录供重试: %w", err)
	}
	// 硬删除：确保域名可被重新注册
	if err := global.GetDB().Delete(&domain).Error; err != nil {
		markDomainProxyDeletionPending(&domain, err)
		return err
	}
	return nil
}

func (s *Service) AdminUpdateDomain(domainID, ownerAdminID uint, req *AdminUpdateDomainRequest) error {
	if req == nil {
		return fmt.Errorf("更新参数不能为空")
	}
	var domain domainModel.Domain
	if err := global.GetDB().First(&domain, domainID).Error; err != nil {
		return fmt.Errorf("域名不存在")
	}
	if err := s.ensureAdminCanAccessDomain(&domain, ownerAdminID); err != nil {
		return err
	}
	// Determine a possible destination Provider before taking locks so a move
	// can acquire both sides in the same stable order.
	targetProviderID := domain.ProviderID
	if req.InstanceID > 0 && req.InstanceID != domain.InstanceID {
		var targetInstance providerModel.Instance
		if err := global.GetDB().Select("provider_id").First(&targetInstance, req.InstanceID).Error; err != nil {
			return fmt.Errorf("实例不存在")
		}
		targetProviderID = targetInstance.ProviderID
	}
	unlockProviders := lockDomainProxyProviders(domain.ProviderID, targetProviderID)
	defer unlockProviders()
	if err := reloadLockedDomain(&domain); err != nil {
		return err
	}
	if err := s.ensureAdminCanAccessDomain(&domain, ownerAdminID); err != nil {
		return err
	}
	if domain.Status == domainStatusDeleting {
		return fmt.Errorf("域名代理正在清理，请先完成清理")
	}

	oldDomain := domain
	updates := map[string]interface{}{}
	providerChanged := false
	var targetProvider providerModel.Provider
	if err := global.GetDB().First(&targetProvider, targetProviderID).Error; err != nil {
		return fmt.Errorf("节点不存在")
	}
	if err := ensureDomainProxyProvider(&targetProvider); err != nil {
		return err
	}

	if req.InstanceID > 0 && req.InstanceID != domain.InstanceID {
		var instance providerModel.Instance
		if err := global.GetDB().First(&instance, req.InstanceID).Error; err != nil {
			return fmt.Errorf("实例不存在")
		}
		if ownerAdminID > 0 {
			var providerCount int64
			if err := global.GetDB().Model(&providerModel.Provider{}).
				Where("id = ? AND owner_admin_id = ?", instance.ProviderID, ownerAdminID).
				Count(&providerCount).Error; err != nil {
				return err
			}
			if providerCount == 0 {
				return fmt.Errorf("无权绑定到该实例")
			}
		}
		if targetProviderID != instance.ProviderID {
			return fmt.Errorf("实例归属已改变，请刷新后重试")
		}
		providerChanged = targetProviderID != domain.ProviderID
		if err := global.GetDB().First(&targetProvider, targetProviderID).Error; err != nil {
			return fmt.Errorf("节点不存在")
		}
		if err := ensureDomainProxyProvider(&targetProvider); err != nil {
			return err
		}
		config, err := s.GetDomainConfig(targetProviderID)
		if err != nil {
			return fmt.Errorf("读取节点域名配置失败: %w", err)
		}
		var count int64
		if err := global.GetDB().Model(&domainModel.Domain{}).
			Where("user_id = ? AND provider_id = ? AND id <> ?", instance.UserID, instance.ProviderID, domain.ID).
			Count(&count).Error; err != nil {
			return fmt.Errorf("查询域名配额失败: %w", err)
		}
		if int(count) >= config.MaxDomainsPerUser {
			return fmt.Errorf("目标用户已达到该节点域名绑定上限(%d)", config.MaxDomainsPerUser)
		}
		updates["instance_id"] = instance.ID
		updates["provider_id"] = instance.ProviderID
		updates["user_id"] = instance.UserID
	}

	domainName := normalizeDomainName(req.DomainName)
	domainNameChanged := domainName != "" && domainName != domain.DomainName
	if domainNameChanged {
		if !domainRegex.MatchString(domainName) {
			return fmt.Errorf("域名格式无效")
		}
		if len(domainName) > 253 {
			return fmt.Errorf("域名长度不能超过253个字符")
		}
		var existing int64
		if err := global.GetDB().Model(&domainModel.Domain{}).
			Where("domain_name = ? AND id <> ?", domainName, domain.ID).
			Count(&existing).Error; err != nil {
			return fmt.Errorf("查询域名唯一性失败: %w", err)
		}
		if existing > 0 {
			return fmt.Errorf("该域名已被绑定")
		}
		updates["domain_name"] = domainName
	}

	if domainNameChanged || providerChanged {
		config, err := s.GetDomainConfig(targetProviderID)
		if err != nil {
			return fmt.Errorf("读取节点域名配置失败: %w", err)
		}
		if !config.Enabled {
			return fmt.Errorf("该节点域名绑定未启用")
		}
		nameForSuffixCheck := domain.DomainName
		if domainNameChanged {
			nameForSuffixCheck = domainName
		}
		if !domainMatchesAllowedSuffix(nameForSuffixCheck, config.AllowedSuffixes) {
			return fmt.Errorf("不允许绑定此后缀的域名")
		}
	}

	if req.InternalIP != "" {
		internalIP := strings.TrimSpace(req.InternalIP)
		if net.ParseIP(internalIP) == nil {
			return fmt.Errorf("内部IP格式无效")
		}
		updates["internal_ip"] = internalIP
	}
	if req.InternalPort < 0 || req.InternalPort > 65535 {
		return fmt.Errorf("端口范围无效")
	}
	if req.InternalPort > 0 {
		updates["internal_port"] = req.InternalPort
	}
	if req.Protocol != "" {
		protocol, err := normalizeProtocol(req.Protocol)
		if err != nil {
			return err
		}
		updates["protocol"] = protocol
	}
	if req.EnableSSL != nil {
		updates["enable_ssl"] = *req.EnableSSL
	}
	if req.ClearCert {
		updates["ssl_cert_content"] = ""
		updates["ssl_key_content"] = ""
		updates["has_cert"] = false
	} else if req.SSLCertContent != "" || req.SSLKeyContent != "" {
		if req.SSLCertContent == "" || req.SSLKeyContent == "" {
			return fmt.Errorf("SSL证书和私钥必须同时填写")
		}
		updates["ssl_cert_content"] = req.SSLCertContent
		updates["ssl_key_content"] = req.SSLKeyContent
		updates["has_cert"] = true
	}

	candidate := domain
	if id, ok := updates["instance_id"].(uint); ok {
		candidate.InstanceID = id
	}
	if id, ok := updates["provider_id"].(uint); ok {
		candidate.ProviderID = id
	}
	if id, ok := updates["user_id"].(uint); ok {
		candidate.UserID = id
	}
	if ip, ok := updates["internal_ip"].(string); ok {
		candidate.InternalIP = ip
	}
	if name, ok := updates["domain_name"].(string); ok {
		candidate.DomainName = name
	}
	if err := validateDomainTarget(&candidate); err != nil {
		return err
	}
	// An explicit administrator edit also approves an existing domain claim.
	updates["ownership_verified"] = true

	newDomainName := oldDomain.DomainName
	if name, ok := updates["domain_name"].(string); ok {
		newDomainName = name
	}
	newProviderID := oldDomain.ProviderID
	if providerID, ok := updates["provider_id"].(uint); ok {
		newProviderID = providerID
	}
	routeChanged := oldDomain.DomainName != newDomainName || oldDomain.ProviderID != newProviderID
	var oldClient *agent.Client
	if routeChanged {
		// Remove the old route before changing the durable row. If cleanup fails,
		// leave the row untouched so a retry can still address the old route and
		// never report success while an orphan route remains on the old Agent.
		oldClient = getAgentClient(oldDomain.ProviderID)
		if err := removeDomainProxy(&oldDomain); err != nil {
			global.APP_LOG.Warn("管理员更新域名时移除旧代理失败",
				zap.String("domain", oldDomain.DomainName),
				zap.Error(err))
			return fmt.Errorf("旧域名代理尚未清理，更新未应用: %w", err)
		}
	}

	if err := global.GetDB().Model(&domain).Updates(updates).Error; err != nil {
		if routeChanged && oldClient != nil {
			if restoreErr := applyValidatedDomainProxy(&oldDomain, oldClient); restoreErr != nil {
				global.APP_LOG.Warn("管理员更新域名回滚旧代理失败",
					zap.String("domain", oldDomain.DomainName),
					zap.Error(restoreErr))
			}
		}
		return err
	}
	if err := global.GetDB().First(&domain, domain.ID).Error; err != nil {
		return err
	}
	if err := applyDomainProxy(&domain); err != nil {
		return err
	}

	return nil
}

func (s *Service) AdminSyncDomainProxy(domainID, ownerAdminID uint) error {
	var domain domainModel.Domain
	if err := global.GetDB().First(&domain, domainID).Error; err != nil {
		return fmt.Errorf("域名不存在")
	}
	unlockProvider := lockDomainProxyProviders(domain.ProviderID)
	defer unlockProvider()
	if err := reloadLockedDomain(&domain); err != nil {
		return err
	}
	if err := s.ensureAdminCanAccessDomain(&domain, ownerAdminID); err != nil {
		return err
	}
	if domain.Status == domainStatusDeleting {
		return fmt.Errorf("域名代理正在清理")
	}
	if getAgentClient(domain.ProviderID) == nil {
		return fmt.Errorf("节点Agent未配置或不可用")
	}
	return applyDomainProxy(&domain)
}

// GetDomainConfig 获取节点域名配置
func (s *Service) GetDomainConfig(providerID uint) (*domainModel.DomainConfig, error) {
	var config domainModel.DomainConfig
	err := global.GetDB().Where("provider_id = ?", providerID).First(&config).Error
	if err == gorm.ErrRecordNotFound {
		var provider providerModel.Provider
		if dbErr := global.GetDB().Select("enable_domain_binding").First(&provider, providerID).Error; dbErr != nil {
			if errors.Is(dbErr, gorm.ErrRecordNotFound) {
				return nil, fmt.Errorf("节点不存在")
			}
			return nil, dbErr
		}
		// 返回默认配置
		return &domainModel.DomainConfig{
			ProviderID:        providerID,
			Enabled:           provider.EnableDomainBinding,
			MaxDomainsPerUser: 3,
			DNSType:           "hosts",
		}, nil
	}
	return &config, err
}

// UpdateDomainConfig 更新节点域名配置
func (s *Service) UpdateDomainConfig(providerID uint, req *UpdateDomainConfigRequest) error {
	if req == nil {
		return fmt.Errorf("更新参数不能为空")
	}
	if req.MaxDomainsPerUser <= 0 {
		return fmt.Errorf("每用户最大域名数必须大于0")
	}
	dnsType := strings.ToLower(strings.TrimSpace(req.DNSType))
	if dnsType == "" {
		dnsType = "hosts"
	}
	if dnsType != "hosts" && dnsType != "nginx" {
		return fmt.Errorf("DNS类型仅支持 hosts 或 nginx")
	}
	allowedSuffixes, err := normalizeAllowedSuffixes(req.AllowedSuffixes)
	if err != nil {
		return err
	}

	var config domainModel.DomainConfig
	err = global.GetDB().Where("provider_id = ?", providerID).First(&config).Error
	if err != nil && err != gorm.ErrRecordNotFound {
		return err
	}

	return global.GetDB().Transaction(func(tx *gorm.DB) error {
		var providerCount int64
		if err := tx.Model(&providerModel.Provider{}).
			Where("id = ?", providerID).
			Count(&providerCount).Error; err != nil {
			return err
		}
		if providerCount == 0 {
			return fmt.Errorf("节点不存在")
		}
		if err := tx.Model(&providerModel.Provider{}).
			Where("id = ?", providerID).
			Update("enable_domain_binding", req.Enabled).Error; err != nil {
			return err
		}

		values := map[string]interface{}{
			"enabled":              req.Enabled,
			"max_domains_per_user": req.MaxDomainsPerUser,
			"dns_type":             dnsType,
			"dns_config_path":      strings.TrimSpace(req.DNSConfigPath),
			"nginx_config_path":    strings.TrimSpace(req.NginxConfigPath),
			"nginx_reload_cmd":     strings.TrimSpace(req.NginxReloadCmd),
			"allowed_suffixes":     allowedSuffixes,
		}
		if err == gorm.ErrRecordNotFound {
			config = domainModel.DomainConfig{
				ProviderID:        providerID,
				Enabled:           req.Enabled,
				MaxDomainsPerUser: req.MaxDomainsPerUser,
				DNSType:           dnsType,
				DNSConfigPath:     strings.TrimSpace(req.DNSConfigPath),
				NginxConfigPath:   strings.TrimSpace(req.NginxConfigPath),
				NginxReloadCmd:    strings.TrimSpace(req.NginxReloadCmd),
				AllowedSuffixes:   allowedSuffixes,
			}
			return tx.Create(&config).Error
		}
		return tx.Model(&config).Updates(values).Error
	})
}

// SyncDomainProxiesResult records the outcome of replaying domain proxy config.
type SyncDomainProxiesResult struct {
	Total   int `json:"total"`
	Success int `json:"success"`
	Failed  int `json:"failed"`
	Skipped int `json:"skipped"`
	Removed int `json:"removed"`
}

// AdminSyncDomainProxies replays active/error domain bindings for all providers visible to the admin.
func (s *Service) AdminSyncDomainProxies(ownerAdminID uint) (*SyncDomainProxiesResult, error) {
	providerIDs, err := s.getVisibleDomainProviderIDs(ownerAdminID)
	if err != nil {
		return nil, err
	}
	result := &SyncDomainProxiesResult{}
	for _, providerID := range providerIDs {
		providerResult, err := s.SyncProviderDomainProxies(providerID)
		if err != nil {
			return nil, err
		}
		result.merge(providerResult)
	}
	return result, nil
}

// SyncProviderDomainProxies replays active/error domain bindings for a single provider.
// It is used as an agent reconnect hook so the controller database remains the
// authoritative source if the agent restarts, is reinstalled, or loses its local sqlite DB.
func (s *Service) SyncProviderDomainProxies(providerID uint) (*SyncDomainProxiesResult, error) {
	value, err, _ := domainProxySyncFlights.Do(fmt.Sprintf("provider:%d", providerID), func() (interface{}, error) {
		unlockProvider := lockDomainProxyProviders(providerID)
		defer unlockProvider()
		domains, err := s.getProviderDomains(providerID)
		if err != nil {
			return nil, err
		}
		return s.syncProviderDomainProxyRows(providerID, domains), nil
	})
	if err != nil {
		return nil, err
	}
	result, ok := value.(*SyncDomainProxiesResult)
	if !ok || result == nil {
		return nil, fmt.Errorf("域名代理同步返回结果无效")
	}
	return result, nil
}

func (s *Service) getVisibleDomainProviderIDs(ownerAdminID uint) ([]uint, error) {
	var providerIDs []uint
	query := global.GetDB().Model(&providerModel.Provider{})
	if ownerAdminID > 0 {
		query = query.Where("owner_admin_id = ?", ownerAdminID)
	}
	if err := query.Pluck("id", &providerIDs).Error; err != nil {
		return nil, err
	}
	return providerIDs, nil
}

func (s *Service) getProviderDomains(providerID uint) ([]domainModel.Domain, error) {
	var domains []domainModel.Domain
	if err := global.GetDB().Where("provider_id = ?", providerID).Find(&domains).Error; err != nil {
		return nil, err
	}
	return domains, nil
}

func (r *SyncDomainProxiesResult) merge(other *SyncDomainProxiesResult) {
	if other == nil {
		return
	}
	r.Total += other.Total
	r.Success += other.Success
	r.Failed += other.Failed
	r.Skipped += other.Skipped
	r.Removed += other.Removed
}

func (s *Service) syncProviderDomainProxyRows(providerID uint, domains []domainModel.Domain) *SyncDomainProxiesResult {
	result := &SyncDomainProxiesResult{Total: len(domains)}
	provider, instances, loadErr := loadDomainTargets(providerID)
	if loadErr != nil {
		result.Failed = len(domains)
		global.APP_LOG.Warn("读取域名同步快照失败，保留现有代理", zap.Uint("providerID", providerID), zap.Error(loadErr))
		return result
	}
	client := getAgentClientForProvider(provider)
	if client == nil {
		result.Skipped += len(domains)
		return result
	}

	desiredDomains := make(map[string]struct{}, len(domains))
	existing, err := client.ListDomainProxies()
	if err != nil {
		result.Failed++
		global.APP_LOG.Warn("列出Agent域名代理失败，本轮停止写入以避免重复超时；检查 Agent 版本与连接",
			zap.Uint("providerID", providerID),
			zap.Error(err))
		return result
	}
	existingByDomain := make(map[string]agent.DomainProxyItem)
	if existing != nil {
		for _, proxy := range existing.Proxies {
			existingByDomain[normalizeDomainName(proxy.Domain)] = proxy
		}
	}
	for i := range domains {
		domain := &domains[i]
		if domain.Status != "" && domain.Status != "active" && domain.Status != "error" {
			result.Skipped++
			continue
		}
		if err := validateDomainTargetRow(domain, instances[domain.InstanceID], provider); err != nil {
			if err == errDomainInstanceBusy {
				desiredDomains[normalizeDomainName(domain.DomainName)] = struct{}{}
				result.Skipped++
				continue
			}
			_ = rejectDomainProxyWithClient(domain, err, client)
			result.Failed++
			continue
		}
		if !domain.OwnershipVerified {
			_ = rejectDomainProxyWithClient(domain, fmt.Errorf("请编辑域名并完成 TXT 验证，或请管理员确认绑定"), client)
			result.Failed++
			continue
		}
		domainName := normalizeDomainName(domain.DomainName)
		desiredDomains[domainName] = struct{}{}
		if proxy, ok := existingByDomain[domainName]; ok && domainProxyMatches(domain, proxy) {
			markDomainProxyActive(domain)
			result.Skipped++
			continue
		}
		if err := applyValidatedDomainProxy(domain, client); err != nil {
			result.Failed++
			global.APP_LOG.Warn("同步域名代理失败",
				zap.Uint("domainID", domain.ID),
				zap.String("domain", domain.DomainName),
				zap.Error(err))
			continue
		}
		result.Success++
	}

	pendingRemoval := make(map[string]struct{})
	for i := range domains {
		domain := &domains[i]
		if domain.Status != domainStatusDeleting {
			continue
		}
		domainName := normalizeDomainName(domain.DomainName)
		pendingRemoval[domainName] = struct{}{}
		if err := client.RemoveDomainProxy(domain.DomainName); err != nil {
			result.Failed++
			_ = markDomainProxyDeletionPending(domain, err)
			global.APP_LOG.Warn("同步删除待清理域名代理失败",
				zap.Uint("domainID", domain.ID),
				zap.String("domain", domain.DomainName),
				zap.Error(err))
			continue
		}
		if err := global.GetDB().Delete(domain).Error; err != nil {
			result.Failed++
			_ = markDomainProxyDeletionPending(domain, err)
			global.APP_LOG.Warn("删除已清理域名记录失败",
				zap.Uint("domainID", domain.ID),
				zap.String("domain", domain.DomainName),
				zap.Error(err))
			continue
		}
		result.Removed++
	}
	if existing == nil {
		return result
	}
	for _, proxy := range existing.Proxies {
		if _, pending := pendingRemoval[normalizeDomainName(proxy.Domain)]; pending {
			continue
		}
		if _, ok := desiredDomains[normalizeDomainName(proxy.Domain)]; ok {
			continue
		}
		if err := client.RemoveDomainProxy(proxy.Domain); err != nil {
			result.Failed++
			global.APP_LOG.Warn("删除Agent孤儿域名代理失败",
				zap.Uint("providerID", providerID),
				zap.String("domain", proxy.Domain),
				zap.Error(err))
			continue
		}
		result.Removed++
	}
	return result
}

func normalizeDomainProxyIP(raw string) string {
	raw = strings.TrimSpace(raw)
	raw = strings.TrimPrefix(raw, "[")
	raw = strings.TrimSuffix(raw, "]")
	if parsed := net.ParseIP(raw); parsed != nil {
		return parsed.String()
	}
	return strings.ToLower(raw)
}

// domainProxyMatches compares the desired controller row with the Agent's
// persisted route.  The Agent's created_at is advanced whenever a route really
// changes; using it as a revision lets us detect certificate content changes
// without ever returning certificate material from the list API.
func domainProxyMatches(domain *domainModel.Domain, proxy agent.DomainProxyItem) bool {
	if domain == nil {
		return false
	}
	protocol, err := normalizeProtocol(domain.Protocol)
	if err != nil {
		return false
	}
	if normalizeDomainName(domain.DomainName) != normalizeDomainName(proxy.Domain) ||
		normalizeDomainProxyIP(domain.InternalIP) != normalizeDomainProxyIP(proxy.InternalIP) ||
		domain.InternalPort != proxy.InternalPort ||
		protocol != strings.ToLower(strings.TrimSpace(proxy.Protocol)) ||
		domain.EnableSSL != proxy.EnableSSL ||
		(domain.EnableSSL && domain.SSLCertContent != "" && domain.SSLKeyContent != "") != proxy.HasCert {
		return false
	}
	// Older Agents omit this field and must receive a replay after upgrade.
	// The digest includes certificate material while the API response does not,
	// so a same-second certificate rotation cannot be silently skipped.
	return proxy.ConfigHash != "" && proxy.ConfigHash == domainProxyConfigHash(domain)
}

func domainProxyConfigHash(domain *domainModel.Domain) string {
	if domain == nil {
		return ""
	}
	protocol, err := normalizeProtocol(domain.Protocol)
	if err != nil {
		return ""
	}
	cert, key := "", ""
	if domain.EnableSSL {
		cert, key = domain.SSLCertContent, domain.SSLKeyContent
	}
	fields := []string{
		normalizeDomainName(domain.DomainName),
		normalizeDomainProxyIP(domain.InternalIP),
		fmt.Sprintf("%d", domain.InternalPort),
		protocol,
		"0",
		cert,
		key,
	}
	if domain.EnableSSL {
		fields[4] = "1"
	}
	h := sha256.New()
	for _, field := range fields {
		_, _ = h.Write([]byte(field))
		_, _ = h.Write([]byte{0})
	}
	return hex.EncodeToString(h.Sum(nil))
}

func markDomainProxyActive(domain *domainModel.Domain) {
	if domain == nil {
		return
	}
	needsUpdate := domain.Status != "active" || domain.ErrorMsg != ""
	domain.Status = "active"
	if !needsUpdate {
		return
	}
	domain.ErrorMsg = ""
	if err := global.GetDB().Model(domain).Updates(map[string]interface{}{
		"status":    "active",
		"error_msg": "",
	}).Error; err != nil {
		global.APP_LOG.Warn("更新幂等域名代理成功状态失败",
			zap.String("domain", domain.DomainName), zap.Error(err))
	}
}

// Request/Response types

type CreateDomainRequest struct {
	InstanceID     uint   `json:"instanceId" binding:"required"`
	DomainName     string `json:"domainName" binding:"required"`
	Protocol       string `json:"protocol"`
	InternalIP     string `json:"internalIP" binding:"required"`
	InternalPort   int    `json:"internalPort" binding:"required"`
	EnableSSL      bool   `json:"enableSSL"`
	SSLCertContent string `json:"sslCertContent"`
	SSLKeyContent  string `json:"sslKeyContent"`
}

type UpdateDomainRequest struct {
	InternalIP     string `json:"internalIP"`
	InternalPort   int    `json:"internalPort"`
	Protocol       string `json:"protocol"`
	EnableSSL      *bool  `json:"enableSSL"`
	SSLCertContent string `json:"sslCertContent"`
	SSLKeyContent  string `json:"sslKeyContent"`
}

type AdminUpdateDomainRequest struct {
	InstanceID     uint   `json:"instanceId"`
	DomainName     string `json:"domainName"`
	InternalIP     string `json:"internalIP"`
	InternalPort   int    `json:"internalPort"`
	Protocol       string `json:"protocol"`
	EnableSSL      *bool  `json:"enableSSL"`
	SSLCertContent string `json:"sslCertContent"`
	SSLKeyContent  string `json:"sslKeyContent"`
	ClearCert      bool   `json:"clearCert"`
}

type UpdateDomainConfigRequest struct {
	Enabled           bool   `json:"enabled"`
	MaxDomainsPerUser int    `json:"maxDomainsPerUser"`
	DNSType           string `json:"dnsType"`
	DNSConfigPath     string `json:"dnsConfigPath"`
	NginxConfigPath   string `json:"nginxConfigPath"`
	NginxReloadCmd    string `json:"nginxReloadCmd"`
	AllowedSuffixes   string `json:"allowedSuffixes"`
}

// Invalid historical routes are removed as well as rejected on new writes.
func rejectDomainProxy(domain *domainModel.Domain, cause error) error {
	return rejectDomainProxyWithClient(domain, cause, nil)
}

func rejectDomainProxyWithClient(domain *domainModel.Domain, cause error, client *agent.Client) error {
	domain.Status, domain.ErrorMsg = "error", cause.Error()
	if err := global.GetDB().Model(domain).Updates(map[string]interface{}{"status": "error", "error_msg": cause.Error()}).Error; err != nil {
		return fmt.Errorf("%v: %w", cause, err)
	}
	var err error
	if client != nil {
		err = client.RemoveDomainProxy(domain.DomainName)
	} else {
		err = removeDomainProxy(domain)
	}
	if err != nil {
		return fmt.Errorf("%v; 移除旧代理失败: %w", cause, err)
	}
	return cause
}

// SuspendInstanceDomains removes routes before a guest address can be released
// and assigned to another tenant. The desired rows remain available for reset.
func (s *Service) SuspendInstanceDomains(instanceID uint) error {
	var providerIDs []uint
	if err := global.GetDB().Model(&domainModel.Domain{}).
		Where("instance_id = ?", instanceID).
		Distinct("provider_id").Pluck("provider_id", &providerIDs).Error; err != nil {
		return err
	}
	unlockProviders := lockDomainProxyProviders(providerIDs...)
	defer unlockProviders()
	var domains []domainModel.Domain
	if err := global.GetDB().Where("instance_id = ?", instanceID).Find(&domains).Error; err != nil {
		return err
	}
	lockedProviders := make(map[uint]struct{}, len(providerIDs))
	for _, providerID := range providerIDs {
		lockedProviders[providerID] = struct{}{}
	}
	activeDomains := make([]domainModel.Domain, 0, len(domains))
	for i := range domains {
		domain := &domains[i]
		if _, ok := lockedProviders[domain.ProviderID]; !ok {
			return fmt.Errorf("域名所属节点已改变，请重试")
		}
		if domain.Status == domainStatusDeleting {
			continue
		}
		if domain.Status == "active" || domain.Status == "error" {
			activeDomains = append(activeDomains, *domain)
		}
	}
	restoreActiveRoutes := func(cause error) error {
		restoreErr := s.restoreDomainProxyRows(activeDomains, true)
		if restoreErr != nil {
			return errors.Join(cause, restoreErr)
		}
		return cause
	}
	for i := range domains {
		domain := &domains[i]
		if domain.Status == domainStatusDeleting {
			if err := removeDomainProxy(domain); err != nil {
				restoreErr := restoreActiveRoutes(err)
				return fmt.Errorf("移除待删除域名代理失败: %w", restoreErr)
			}
			continue
		}
		if err := removeDomainProxy(domain); err != nil {
			return fmt.Errorf("移除旧实例域名代理失败: %w", restoreActiveRoutes(err))
		}
	}
	if len(activeDomains) > 0 {
		ids := make([]uint, 0, len(activeDomains))
		for _, domain := range activeDomains {
			ids = append(ids, domain.ID)
		}
		if err := global.GetDB().Model(&domainModel.Domain{}).
			Where("id IN ? AND instance_id = ? AND status IN ?", ids, instanceID, []string{"active", "error"}).
			Update("status", "pending").Error; err != nil {
			return fmt.Errorf("保存域名暂停状态失败: %w", restoreActiveRoutes(err))
		}
	}
	return nil
}

func (s *Service) RestoreInstanceDomains(instanceID uint) error {
	return s.restoreInstanceDomains(instanceID, false)
}

// RestoreInstanceDomainsAfterDeleteFailure restores routes when a destructive
// provider call failed before the guest was removed. The instance row is still
// in its reserved deleting/resetting state until task reconciliation runs.
func (s *Service) RestoreInstanceDomainsAfterDeleteFailure(instanceID uint) error {
	return s.restoreInstanceDomains(instanceID, true)
}

func (s *Service) restoreInstanceDomains(instanceID uint, allowBusy bool) error {
	var providerIDs []uint
	if err := global.GetDB().Model(&domainModel.Domain{}).
		Where("instance_id = ?", instanceID).
		Distinct("provider_id").Pluck("provider_id", &providerIDs).Error; err != nil {
		return err
	}
	unlockProviders := lockDomainProxyProviders(providerIDs...)
	defer unlockProviders()
	var domains []domainModel.Domain
	if err := global.GetDB().Where("instance_id = ?", instanceID).Find(&domains).Error; err != nil {
		return err
	}
	lockedProviders := make(map[uint]struct{}, len(providerIDs))
	for _, providerID := range providerIDs {
		lockedProviders[providerID] = struct{}{}
	}
	for i := range domains {
		if _, ok := lockedProviders[domains[i].ProviderID]; !ok {
			return fmt.Errorf("域名所属节点已改变，请重试")
		}
	}
	return s.restoreDomainProxyRows(domains, allowBusy)
}

func (s *Service) restoreDomainProxyRows(domains []domainModel.Domain, allowBusy bool) error {
	type providerTargets struct {
		provider  providerModel.Provider
		instances map[uint]providerModel.Instance
		client    *agent.Client
		err       error
	}
	targets := make(map[uint]providerTargets)
	for _, domain := range domains {
		if _, loaded := targets[domain.ProviderID]; loaded {
			continue
		}
		provider, instances, err := loadDomainTargets(domain.ProviderID)
		loaded := providerTargets{provider: provider, instances: instances, err: err}
		if err == nil {
			loaded.client = getAgentClientForProvider(provider)
			if loaded.client == nil {
				loaded.err = fmt.Errorf("节点 Agent 未配置或不可用")
			}
		}
		targets[domain.ProviderID] = loaded
	}

	var restoreErrors []error
	for i := range domains {
		domain := &domains[i]
		if domain.Status == domainStatusDeleting {
			continue
		}
		target := targets[domain.ProviderID]
		if target.err != nil {
			restoreErrors = append(restoreErrors, fmt.Errorf("域名 %s: %w", domain.DomainName, target.err))
			continue
		}
		instance, ok := target.instances[domain.InstanceID]
		if !ok {
			err := fmt.Errorf("实例不存在或归属已改变")
			_ = rejectDomainProxyWithClient(domain, err, target.client)
			restoreErrors = append(restoreErrors, fmt.Errorf("域名 %s: %w", domain.DomainName, err))
			continue
		}
		if err := validateDomainRestoreTarget(domain, instance, target.provider, allowBusy); err != nil {
			_ = rejectDomainProxyWithClient(domain, err, target.client)
			restoreErrors = append(restoreErrors, fmt.Errorf("域名 %s: %w", domain.DomainName, err))
			continue
		}
		if !domain.OwnershipVerified {
			err := fmt.Errorf("请编辑域名并完成 TXT 验证，或请管理员确认绑定")
			_ = rejectDomainProxyWithClient(domain, err, target.client)
			restoreErrors = append(restoreErrors, fmt.Errorf("域名 %s: %w", domain.DomainName, err))
			continue
		}
		if err := applyValidatedDomainProxy(domain, target.client); err != nil {
			restoreErrors = append(restoreErrors, fmt.Errorf("域名 %s: %w", domain.DomainName, err))
		}
	}
	return errors.Join(restoreErrors...)
}

func validateDomainRestoreTarget(domain *domainModel.Domain, instance providerModel.Instance, provider providerModel.Provider, allowBusy bool) error {
	err := validateDomainTargetRow(domain, instance, provider)
	if err == nil || !allowBusy || (!errors.Is(err, errDomainInstanceBusy) && instance.Status != constant.InstanceStatusError) {
		return err
	}
	if instance.ID != domain.InstanceID || instance.UserID != domain.UserID || instance.ProviderID != domain.ProviderID {
		return fmt.Errorf("实例不存在或归属已改变")
	}
	return validateInstanceTarget(instance, provider, domain.InternalIP)
}

// The row may have moved or been deleted while this operation waited for its
// provider lock. Never act on the stale copy, especially for route deletion.
func reloadLockedDomain(domain *domainModel.Domain) error {
	var current domainModel.Domain
	if err := global.GetDB().First(&current, domain.ID).Error; err != nil {
		return err
	}
	if current.ProviderID != domain.ProviderID {
		return fmt.Errorf("域名所属节点已改变，请刷新后重试")
	}
	*domain = current
	return nil
}
