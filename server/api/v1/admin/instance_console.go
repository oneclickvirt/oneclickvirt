package admin

import (
	"strconv"

	"oneclickvirt/middleware"
	"oneclickvirt/model/common"
	consoleService "oneclickvirt/service/console"

	"github.com/gin-gonic/gin"
)

func adminConsoleInstanceID(c *gin.Context) (uint, error) {
	instanceID, err := strconv.ParseUint(c.Param("id"), 10, 32)
	if err != nil || instanceID == 0 {
		return 0, common.NewError(common.CodeValidationError, "无效的实例ID")
	}
	if err := ensureInstanceOwner(c, uint(instanceID)); err != nil {
		return 0, err
	}
	return uint(instanceID), nil
}

// AdminInstanceConsoleInfo returns every detected control method for an
// administrator-selected instance. It only reads capabilities; the browser
// must explicitly select a protocol before a remote session is opened.
// @Summary 获取实例控制台能力
// @Description 返回 native、terminal 与短期 web 控制台入口。webURL 仅为主控受控路径，ticket 默认十分钟后过期并可随实例删除撤销。
// @Tags 管理员实例
// @Produce json
// @Security BearerAuth
// @Param id path uint true "实例 ID"
// @Success 200 {object} common.Response{data=object} "获取成功"
// @Failure 404 {object} common.Response "实例不存在"
// @Router /admin/instances/{id}/console [get]
func AdminInstanceConsoleInfo(c *gin.Context) {
	instanceID, err := adminConsoleInstanceID(c)
	if err != nil {
		common.ResponseWithError(c, common.ClassifyError(err))
		return
	}
	info, err := BuildInstanceConsoleInfoForAdmin(instanceID)
	if err != nil {
		common.ResponseWithError(c, common.ClassifyError(err))
		return
	}
	middleware.IssueConsoleSessionCookie(c, instanceID)
	common.ResponseSuccess(c, info)
}

// AdminInstanceConsoleRepair starts the bounded SPICE browser adapter for a
// VM only after an administrator explicitly requests that repair.
func AdminInstanceConsoleRepair(c *gin.Context) {
	instanceID, err := adminConsoleInstanceID(c)
	if err != nil {
		common.ResponseWithError(c, common.ClassifyError(err))
		return
	}
	info, err := RepairInstanceConsoleForAdmin(instanceID)
	if err != nil {
		common.ResponseWithError(c, common.ClassifyError(err))
		return
	}
	common.ResponseSuccess(c, info)
}

// AdminInstanceConsoleWebSocket proxies a selected VNC/SPICE control stream.
func AdminInstanceConsoleWebSocket(c *gin.Context) {
	instanceID, err := adminConsoleInstanceID(c)
	if err != nil {
		common.ResponseWithError(c, common.ClassifyError(err))
		return
	}
	ProxyInstanceConsoleForAdmin(c, instanceID)
}

// AdminInstanceConsoleTerminalWebSocket proxies a selected server-generated
// serial/exec/attach console over the configured provider transport.
func AdminInstanceConsoleTerminalWebSocket(c *gin.Context) {
	instanceID, err := adminConsoleInstanceID(c)
	if err != nil {
		common.ResponseWithError(c, common.ClassifyError(err))
		return
	}
	target, err := ResolveInstanceConsoleTerminalForAdmin(instanceID, c.Query("protocol"))
	if err != nil {
		common.ResponseWithError(c, common.ClassifyError(err))
		return
	}
	ws, err := vncUpgrader.Upgrade(c.Writer, c.Request, nil)
	if err != nil {
		return
	}
	defer ws.Close()
	consoleService.ProxyTerminalWebSocket(ws, consoleService.TerminalTarget{
		ProviderID: target.ProviderID, ConnectionType: target.ConnectionType,
		Provider: target.Provider, Command: target.Command, Protocol: target.Protocol,
	})
}

// AdminInstanceConsoleSpiceWebSocket proxies the browser-facing websockify
// stream after the path-scoped console cookie has passed authentication.
func AdminInstanceConsoleSpiceWebSocket(c *gin.Context) {
	instanceID, err := adminConsoleInstanceID(c)
	if err != nil {
		common.ResponseWithError(c, common.ClassifyError(err))
		return
	}
	ProxyInstanceConsoleSpiceForAdmin(c, instanceID)
}

// AdminInstanceConsoleSpiceAsset serves node SPICE assets from the panel
// origin, preserving the administrator route scope for all iframe resources.
func AdminInstanceConsoleSpiceAsset(c *gin.Context) {
	instanceID, err := adminConsoleInstanceID(c)
	if err != nil {
		common.ResponseWithError(c, common.ClassifyError(err))
		return
	}
	ServeInstanceConsoleSpiceAssetForAdmin(c, instanceID)
}

// AdminInstanceConsoleWeb proxies the short-lived embedded Web viewer.
// @Summary 代理 Web 控制台
// @Description 使用单实例短期 ticket 代理 Android scrcpy 或 iDroid viewer，不暴露节点内部端口。POST 仅支持 iDroid 的 api/touch、api/key、api/swipe JSON 操作。
// @Tags 管理员实例
// @Security BearerAuth
// @Param id path uint true "实例 ID"
// @Param ticket path string true "短期控制台 ticket"
// @Param path path string true "viewer 资源路径"
// @Success 200 {string} string "viewer 内容"
// @Failure 410 {object} common.Response "ticket 已过期或已撤销"
// @Router /admin/instances/{id}/console/web/{ticket}/{path} [get]
// @Router /admin/instances/{id}/console/web/{ticket}/{path} [post]
func AdminInstanceConsoleWeb(c *gin.Context) {
	instanceID, err := adminConsoleInstanceID(c)
	if err != nil {
		common.ResponseWithError(c, common.ClassifyError(err))
		return
	}
	ProxyInstanceConsoleWebForAdmin(c, instanceID)
}
