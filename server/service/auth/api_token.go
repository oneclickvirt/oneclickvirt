package auth

import (
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"time"

	"oneclickvirt/global"
	"oneclickvirt/model/auth"
	"oneclickvirt/model/common"
	userModel "oneclickvirt/model/user"

	"go.uber.org/zap"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

// ApiTokenService API Token管理服务
type ApiTokenService struct{}

var ErrApiTokenNotFound = errors.New("token不存在或无权操作")

// generateTokenValue 生成安全的Token值
func generateTokenValue() string {
	b := make([]byte, 32)
	rand.Read(b)
	return hex.EncodeToString(b)
}

// hashToken 对Token进行哈希（用于数据库存储）
func hashToken(token string) string {
	h := sha256.Sum256([]byte(token))
	return hex.EncodeToString(h[:])
}

// generateTokenPrefix 生成Token前缀（用于列表显示，如"tk_ab12..."）
func generateTokenPrefix(token string) string {
	if len(token) >= 10 {
		return "tk_" + token[:8] + "..."
	}
	return "tk_" + token[:4] + "..."
}

// CreateToken 创建API Token（仅返回一次完整Token）
func (s *ApiTokenService) CreateToken(userID uint, username, userType string, req auth.ApiTokenCreateRequest) (*auth.ApiTokenCreateResponse, error) {
	db := global.GetDB()
	if db == nil {
		return nil, fmt.Errorf("数据库连接不可用")
	}

	if err := ValidateTokenScopes(userType, req.Scopes); err != nil {
		return nil, err
	}

	// 生成Token
	rawToken := generateTokenValue()
	hashedToken := hashToken(rawToken)
	prefix := generateTokenPrefix(rawToken)

	// 计算过期时间
	var expiresAt *time.Time
	if req.ExpireDays > 0 {
		t := time.Now().Add(time.Duration(req.ExpireDays) * 24 * time.Hour)
		expiresAt = &t
	}

	// 构建权限范围字符串
	scopeStr := ""
	if len(req.Scopes) > 0 {
		scopeStr = strings.Join(normalizeTokenScopes(req.Scopes), ",")
	}

	apiToken := &auth.ApiToken{
		UserID:           userID,
		Username:         username,
		UserType:         userType,
		Name:             req.Name,
		Token:            hashedToken,
		TokenPrefix:      prefix,
		ExpiresAt:        expiresAt,
		Status:           1,
		ScopeRestriction: scopeStr,
	}

	if err := db.Transaction(func(tx *gorm.DB) error {
		// Lock the owning user row so concurrent requests cannot both pass the
		// ordinary-user token limit.
		if userType == "user" {
			var locked userModel.User
			if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).Select("id").First(&locked, userID).Error; err != nil {
				return fmt.Errorf("用户不存在")
			}
			var count int64
			if err := tx.Model(&auth.ApiToken{}).Where("user_id = ?", userID).Count(&count).Error; err != nil {
				return fmt.Errorf("检查Token数量失败: %w", err)
			}
			if count >= 3 {
				return fmt.Errorf("普通用户最多创建3个API Token")
			}
		}
		return tx.Create(apiToken).Error
	}); err != nil {
		global.APP_LOG.Error("创建API Token失败", zap.Error(err))
		return nil, fmt.Errorf("创建Token失败")
	}

	global.APP_LOG.Info("用户创建API Token",
		zap.Uint("userID", userID),
		zap.String("username", username),
		zap.String("tokenName", req.Name))

	return &auth.ApiTokenCreateResponse{
		ID:          apiToken.ID,
		Name:        apiToken.Name,
		Token:       rawToken, // 仅创建时返回完整Token
		TokenPrefix: prefix,
		ExpiresAt:   expiresAt,
	}, nil
}

// GetTokenList 获取用户的API Token列表
func (s *ApiTokenService) GetTokenList(userID uint, req auth.ApiTokenListRequest) ([]auth.ApiToken, int64, error) {
	var tokens []auth.ApiToken
	var total int64

	query := global.GetDB().Model(&auth.ApiToken{}).Where("user_id = ?", userID)

	if req.Keyword != "" {
		query = query.Where("name LIKE ?", "%"+req.Keyword+"%")
	}
	if err := query.Count(&total).Error; err != nil {
		return nil, 0, err
	}

	if req.Page <= 0 {
		req.Page = 1
	}
	if req.PageSize <= 0 || req.PageSize > 100 {
		req.PageSize = 10
	}
	offset := (req.Page - 1) * req.PageSize

	if err := query.Order("created_at DESC").Offset(offset).Limit(req.PageSize).Find(&tokens).Error; err != nil {
		return nil, 0, err
	}

	return tokens, total, nil
}

// GetAdminTokenList 管理员获取所有API Token列表
func (s *ApiTokenService) GetAdminTokenList(req auth.ApiTokenListRequest) ([]auth.ApiToken, int64, error) {
	var tokens []auth.ApiToken
	var total int64

	query := global.GetDB().Model(&auth.ApiToken{})

	if req.Keyword != "" {
		query = query.Where("name LIKE ? OR username LIKE ?", "%"+req.Keyword+"%", "%"+req.Keyword+"%")
	}
	if err := query.Count(&total).Error; err != nil {
		return nil, 0, err
	}

	if req.Page <= 0 {
		req.Page = 1
	}
	if req.PageSize <= 0 || req.PageSize > 100 {
		req.PageSize = 10
	}
	offset := (req.Page - 1) * req.PageSize

	if err := query.Order("created_at DESC").Offset(offset).Limit(req.PageSize).Find(&tokens).Error; err != nil {
		return nil, 0, err
	}

	return tokens, total, nil
}

// DeleteToken 硬删除 API Token
func (s *ApiTokenService) DeleteToken(userID uint, tokenID uint) error {
	result := global.GetDB().Unscoped().
		Where("id = ? AND user_id = ?", tokenID, userID).
		Delete(&auth.ApiToken{})
	if result.Error != nil {
		return result.Error
	}
	if result.RowsAffected == 0 {
		return fmt.Errorf("Token不存在或无权操作")
	}
	return nil
}

// AdminDeleteToken 管理员硬删除任意 API Token
func (s *ApiTokenService) AdminDeleteToken(tokenID uint) error {
	result := global.GetDB().Unscoped().
		Where("id = ?", tokenID).
		Delete(&auth.ApiToken{})
	if result.Error != nil {
		return result.Error
	}
	if result.RowsAffected == 0 {
		return fmt.Errorf("Token不存在")
	}
	return nil
}

// AdminBatchDeleteTokens 管理员批量硬删除 API Token
func (s *ApiTokenService) AdminBatchDeleteTokens(ids []uint) error {
	if len(ids) == 0 {
		return fmt.Errorf("未指定要删除的Token ID")
	}
	result := global.GetDB().Unscoped().
		Where("id IN ?", ids).
		Delete(&auth.ApiToken{})
	return result.Error
}

// ValidateToken 验证API Token并返回认证上下文
// 返回 authCtx, apiToken, error
func (s *ApiTokenService) ValidateToken(rawToken string) (*auth.AuthContext, *auth.ApiToken, error) {
	if rawToken == "" {
		return nil, nil, common.NewError(common.CodeUnauthorized, "未提供API Token")
	}

	db := global.GetDB()
	if db == nil {
		return nil, nil, common.NewError(common.CodeInternalError, "数据库连接不可用")
	}
	hashedToken := hashToken(rawToken)

	var apiToken auth.ApiToken
	if err := db.Where("token = ? AND status = 1", hashedToken).First(&apiToken).Error; err != nil {
		if err == gorm.ErrRecordNotFound {
			return nil, nil, common.NewError(common.CodeUnauthorized, "无效的API Token")
		}
		return nil, nil, common.NewError(common.CodeInternalError, "验证Token失败")
	}

	// 检查过期
	if apiToken.ExpiresAt != nil && time.Now().After(*apiToken.ExpiresAt) {
		db.Unscoped().Delete(&apiToken)
		return nil, nil, common.NewError(common.CodeUnauthorized, "API Token已过期")
	}

	// 检查所属用户是否存在且状态正常
	var user userModel.User
	if err := db.Select("id", "status", "user_type").First(&user, apiToken.UserID).Error; err != nil {
		return nil, nil, common.NewError(common.CodeUnauthorized, "Token关联的用户不存在")
	}
	if user.Status != 1 || user.UserType != apiToken.UserType {
		return nil, nil, common.NewError(common.CodeUnauthorized, "Token所属用户已禁用或角色已变更")
	}
	scopes := SplitTokenScopes(apiToken.ScopeRestriction)
	if apiToken.ScopeRestriction != "" && (len(scopes) == 0 || ValidateTokenScopes(user.UserType, scopes) != nil) {
		return nil, nil, common.NewError(common.CodeForbidden, "Token权限范围无效，请在面板中重新设置")
	}

	// Keep accounting on the same connection pool as validation and do not
	// let an asynchronous GORM write mutate the token returned to the caller.
	if err := db.Model(&auth.ApiToken{}).Where("id = ? AND status = 1", apiToken.ID).
		UpdateColumns(map[string]interface{}{
			"last_used_at": time.Now(),
			"use_count":    gorm.Expr("use_count + 1"),
		}).Error; err != nil {
		global.APP_LOG.Warn("更新Token使用记录失败", zap.Error(err))
	}

	// 构建认证上下文（与JWT认证上下文一致的结构）
	authCtx := &auth.AuthContext{
		UserID:       apiToken.UserID,
		Username:     apiToken.Username,
		UserType:     apiToken.UserType,
		Level:        s.getLevelByUserType(apiToken.UserType),
		BaseUserType: apiToken.UserType,
		IsEffective:  true,
	}

	// 如果有权限范围限制，记录到上下文中（供中间件使用）
	if apiToken.ScopeRestriction != "" {
		authCtx.TokenScopes = scopes
	}

	return authCtx, &apiToken, nil
}

func SplitTokenScopes(value string) []string {
	parts := strings.Split(value, ",")
	result := make([]string, 0, len(parts))
	for _, part := range parts {
		if scope := strings.TrimSpace(part); scope != "" {
			result = append(result, scope)
		}
	}
	return result
}

// UpdateTokenScopes changes the route allow-list without rotating or exposing
// the token value. Ownership and token type are re-read from the stored row.
func (s *ApiTokenService) UpdateTokenScopes(userID, tokenID uint, scopes []string) error {
	db := global.GetDB()
	if db == nil {
		return gorm.ErrInvalidDB
	}
	return db.Transaction(func(tx *gorm.DB) error {
		var apiToken auth.ApiToken
		if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).
			Where("id = ? AND user_id = ?", tokenID, userID).
			First(&apiToken).Error; err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				return ErrApiTokenNotFound
			}
			return err
		}
		if err := ValidateTokenScopes(apiToken.UserType, scopes); err != nil {
			return err
		}
		return tx.Model(&apiToken).Update("scope_restriction", strings.Join(normalizeTokenScopes(scopes), ",")).Error
	})
}

// ValidateTokenScopes prevents malformed or privilege-escalating restrictions
// from being stored. Empty scopes retain the historical unrestricted behavior.
func ValidateTokenScopes(userType string, scopes []string) error {
	if len(scopes) > 32 {
		return fmt.Errorf("token scope 数量不能超过32个")
	}
	canonical := normalizeTokenScopes(scopes)
	if len(strings.Join(canonical, ",")) > 512 {
		return fmt.Errorf("token scope 总长度不能超过512个字符")
	}
	for _, raw := range scopes {
		scope := strings.TrimSpace(raw)
		if scope == "" || len(scope) > 256 || strings.ContainsAny(raw, ",\r\n") {
			return fmt.Errorf("token scope 格式无效")
		}
		method, path := parseTokenScope(scope)
		if method == "" || path == "" || !strings.HasPrefix(path, "/api/") || strings.ContainsAny(path, "?#\\") || strings.Contains(path, "//") || strings.HasSuffix(path, "/") {
			return fmt.Errorf("token scope 必须使用 METHOD /api/... 格式")
		}
		if strings.Contains(path, "*") && (!strings.HasSuffix(path, "/*") || strings.Count(path, "*") != 1) {
			return fmt.Errorf("token scope 只允许在路径末尾使用 /*")
		}
		for _, segment := range strings.Split(strings.TrimPrefix(path, "/"), "/") {
			if segment == "." || segment == ".." || segment == "" {
				return fmt.Errorf("token scope 路径包含无效片段")
			}
		}
		if method != "*" && !isTokenHTTPMethod(method) {
			return fmt.Errorf("token scope HTTP 方法无效: %s", method)
		}
		if userType == "user" && !strings.HasPrefix(path, "/api/v1/user/") {
			return fmt.Errorf("普通用户 Token 只能限制用户 API 路由")
		}
	}
	return nil
}

func normalizeTokenScopes(scopes []string) []string {
	result := make([]string, 0, len(scopes))
	for _, raw := range scopes {
		value := strings.TrimSpace(raw)
		if value == "" {
			continue
		}
		method, path := parseTokenScope(value)
		if method == "" || path == "" {
			result = append(result, value)
			continue
		}
		if method == "*" && len(strings.Fields(value)) == 1 {
			result = append(result, path)
		} else {
			result = append(result, method+" "+path)
		}
	}
	return result
}

func parseTokenScope(scope string) (string, string) {
	fields := strings.Fields(scope)
	if len(fields) == 1 {
		return "*", fields[0]
	}
	if len(fields) != 2 {
		return "", ""
	}
	return strings.ToUpper(fields[0]), fields[1]
}

func isTokenHTTPMethod(method string) bool {
	switch method {
	case "GET", "POST", "PUT", "PATCH", "DELETE", "HEAD", "OPTIONS":
		return true
	default:
		return false
	}
}

// IsTokenScopeAllowed checks a scope without a verified token identity.
func IsTokenScopeAllowed(scopes []string, method, path string) bool {
	return IsTokenRequestAllowed(scopes, 0, method, path)
}

// IsTokenRequestAllowed takes the token ID from ValidateToken, never a request
// parameter. Self-revocation still requires a matching method and path scope.
func IsTokenRequestAllowed(scopes []string, tokenID uint, method, path string) bool {
	if len(scopes) == 0 {
		return true
	}
	method = strings.ToUpper(method)
	const userTokens = "/api/v1/user/api-tokens"
	const adminTokens = "/api/v1/admin/api-tokens"
	if path == adminTokens || strings.HasPrefix(path, adminTokens+"/") {
		return false
	}
	if path == userTokens || strings.HasPrefix(path, userTokens+"/") {
		if method != http.MethodDelete || tokenID == 0 || path != userTokens+"/"+strconv.FormatUint(uint64(tokenID), 10) {
			return false
		}
	}
	for _, raw := range scopes {
		scopeMethod, scopePath := parseTokenScope(strings.TrimSpace(raw))
		if scopeMethod != "*" && scopeMethod != method {
			continue
		}
		if strings.HasSuffix(scopePath, "/*") {
			if strings.HasPrefix(path, strings.TrimSuffix(scopePath, "*")) {
				return true
			}
		} else if path == scopePath || strings.HasPrefix(path, strings.TrimSuffix(scopePath, "/")+"/") {
			return true
		}
	}
	return false
}

// getLevelByUserType 根据用户类型获取权限级别
func (s *ApiTokenService) getLevelByUserType(userType string) int {
	switch userType {
	case "admin", "super_admin":
		return int(auth.AuthLevelAdmin)
	case "normal_admin":
		return int(auth.AuthLevelNormalAdmin)
	default:
		return int(auth.AuthLevelUser)
	}
}
