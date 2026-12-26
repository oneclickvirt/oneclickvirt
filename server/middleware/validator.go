package middleware

import (
	"net/url"
	"oneclickvirt/model/common"
	"oneclickvirt/utils"
	"regexp"

	"github.com/gin-gonic/gin"
)

// xssPatterns 预编译的 XSS 模式
var xssPatterns = []*regexp.Regexp{
	regexp.MustCompile(`(?i)(<script[^>]*>)`),
	regexp.MustCompile(`(?i)(</script>)`),
	regexp.MustCompile(`(?i)(javascript:)`),
	// Event-handler attributes must begin at an attribute/query boundary. The
	// former unbounded `on\w+=` pattern also matched ordinary identifiers such
	// as `skipConflictCheck`, making a legitimate import option unreachable.
	regexp.MustCompile("(?i)(?:^|[?&\\s<\"'`])on[a-z0-9_-]+\\s*="),
	regexp.MustCompile(`(?i)(<iframe[^>]*>)`),
	regexp.MustCompile(`(?i)(<object[^>]*>)`),
	regexp.MustCompile(`(?i)(<embed[^>]*>)`),
	regexp.MustCompile(`(?i)(<link[^>]*>)`),
	regexp.MustCompile(`(?i)(<meta[^>]*>)`),
}

// InputValidator 输入验证中间件（检查 URL 查询字符串和路径）
func InputValidator() gin.HandlerFunc {
	return func(c *gin.Context) {
		target := c.Request.URL.RawQuery + c.Request.URL.Path
		// Also check URL-decoded version to catch encoded injection attempts
		decoded, err := url.QueryUnescape(target)
		if err == nil && decoded != target {
			target = target + decoded
		}

		if utils.ContainsSQLInjectionPattern(target) {
			common.ResponseWithError(c, common.NewError(common.CodeValidationError, "检测到潜在的SQL注入攻击"))
			c.Abort()
			return
		}

		if containsXSS(target) {
			common.ResponseWithError(c, common.NewError(common.CodeValidationError, "检测到潜在的XSS攻击"))
			c.Abort()
			return
		}

		c.Next()
	}
}

// containsXSS 检查是否包含XSS攻击模式
func containsXSS(input string) bool {
	for _, re := range xssPatterns {
		if re.MatchString(input) {
			return true
		}
	}
	return false
}
