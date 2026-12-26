//go:build embed
// +build embed

package router

import (
	"embed"
	"io/fs"
	"net/http"
	pathpkg "path"
	"strings"

	"github.com/gin-gonic/gin"
)

// Vite emits shared helpers such as _plugin-vue_export-helper-*.js. The
// default embed rule omits names beginning with '_' or '.', breaking imports.
//
//go:embed all:dist
var FS embed.FS

// isAPIPath 判断路径是否属于 API 路径，用于嵌入模式下区分静态资源与动态接口。
func isAPIPath(path string) bool {
	return strings.HasPrefix(path, "/api/") ||
		strings.HasPrefix(path, "/swagger/") ||
		path == "/health"
}

// setupStaticRoutes 设置静态文件路由（嵌入模式）
func setupStaticRoutes(router *gin.Engine) error {
	// 获取嵌入的文件系统，去掉 dist 前缀
	staticFS, err := fs.Sub(FS, "dist")
	if err != nil {
		return err
	}

	// 创建 http.FileServer 来处理静态文件
	fileServer := http.FileServer(http.FS(staticFS))

	// NoRoute 处理 SPA 路由
	// 这是最后的兜底处理，所有未匹配的路由都返回 index.html
	router.NoRoute(func(c *gin.Context) {
		path := c.Request.URL.Path

		// 如果是 API 路径，返回 404 JSON 响应
		if isAPIPath(path) {
			apiNotFoundHandler(c)
			return
		}

		// An old cached HTML entry can reference chunks removed by an upgrade.
		// Revalidate frontend responses just like the generated reverse proxies.
		c.Header("Cache-Control", "no-cache, max-age=0, must-revalidate")

		// 去掉开头的斜杠
		path = strings.TrimPrefix(path, "/")

		// 尝试打开文件
		if f, err := staticFS.Open(path); err == nil {
			// 检查是否是文件
			if stat, err := f.Stat(); err == nil && !stat.IsDir() {
				f.Close()
				// 文件存在，使用 fileServer 处理
				fileServer.ServeHTTP(c.Writer, c.Request)
				return
			}
			f.Close()
		}

		// Missing static resources must remain 404s. Returning HTML for a stale
		// module URL hides incomplete releases and prevents import recovery.
		if strings.HasPrefix(path, "js/") || strings.HasPrefix(path, "assets/") ||
			strings.HasPrefix(path, "controller-agent/") || pathpkg.Ext(path) != "" {
			c.AbortWithStatus(http.StatusNotFound)
			return
		}

		// 文件不存在或是目录，返回 index.html（用于 SPA 路由）
		c.Request.URL.Path = "/"
		fileServer.ServeHTTP(c.Writer, c.Request)
	})

	return nil
}
