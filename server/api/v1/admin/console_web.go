package admin

import (
	"context"
	"fmt"
	"net"
	"net/http"
	"net/http/httputil"
	"net/url"
	"path"
	"strconv"
	"strings"
	"sync"
	"time"

	agentService "oneclickvirt/service/agent"
	"oneclickvirt/utils"

	"github.com/gin-gonic/gin"
)

// ProxyInstanceConsoleWebForUser serves a short-lived, instance-bound Web
// viewer through the controller. The viewer URL stored in instance metadata
// is never sent to the browser and is reached through SSH/Agent when it is a
// node-local service.
func ProxyInstanceConsoleWebForUser(c *gin.Context, instanceID, userID uint) {
	proxyInstanceConsoleWeb(c, instanceID, userID, false)
}

// ProxyInstanceConsoleWebForAdmin is the administrator equivalent of the
// instance-bound Web viewer proxy.
func ProxyInstanceConsoleWebForAdmin(c *gin.Context, instanceID uint) {
	proxyInstanceConsoleWeb(c, instanceID, 0, true)
}

func proxyInstanceConsoleWeb(c *gin.Context, instanceID, userID uint, admin bool) {
	ticket := strings.TrimSpace(c.Param("ticket"))
	target, ok := resolveWebConsoleTicket(ticket, instanceID, userID, admin)
	if !ok || target.protocol != consoleProtocolWeb || !target.available {
		c.String(http.StatusGone, "Web 控制台访问入口已过期，请重新打开控制台")
		return
	}
	inst, provider, err := loadConsoleRecords(instanceID, userID, admin)
	if err != nil {
		c.String(http.StatusNotFound, "实例不存在")
		return
	}
	if inst.Status != "running" {
		c.String(http.StatusConflict, "实例未运行，Web 控制台已关闭")
		return
	}
	target.provider = provider
	base, err := url.Parse(target.webURL)
	if err != nil || base.Scheme == "" || base.Host == "" {
		c.String(http.StatusBadGateway, "Web 控制台地址无效")
		return
	}

	transport, err := webConsoleTransport(target)
	if err != nil {
		c.String(http.StatusBadGateway, "Web 控制台传输初始化失败: %s", err.Error())
		return
	}
	proxy := &httputil.ReverseProxy{
		Rewrite: func(request *httputil.ProxyRequest) {
			req := request.Out
			req.URL.Scheme = base.Scheme
			req.URL.Host = base.Host
			req.URL.Path = joinWebConsolePath(base.Path, c.Param("path"))
			req.URL.RawPath = ""
			req.Host = base.Host
			// The browser's Authorization header is not forwarded to a viewer
			// running on the provider node. The controller ticket is the only
			// credential accepted by this route.
			req.Header.Del("Authorization")
		},
		Transport:     transport,
		FlushInterval: 100 * time.Millisecond,
		ErrorHandler: func(writer http.ResponseWriter, _ *http.Request, proxyErr error) {
			writer.Header().Set("Content-Type", "text/plain; charset=utf-8")
			writer.WriteHeader(http.StatusBadGateway)
			_, _ = writer.Write([]byte("Web 控制台连接失败: " + utils.TruncateString(proxyErr.Error(), 600)))
		},
	}
	proxy.ServeHTTP(c.Writer, c.Request)
	transport.CloseIdleConnections()
}

// cleanupWebConsoleConn closes the per-request SSH client after the proxied
// connection is released. A Web Console may upgrade to WebSocket, so cleanup
// must happen when the actual stream closes instead of immediately after the
// dial succeeds.
type cleanupWebConsoleConn struct {
	net.Conn
	once    sync.Once
	cleanup func()
}

func (c *cleanupWebConsoleConn) Close() error {
	err := c.Conn.Close()
	if c.cleanup != nil {
		c.once.Do(c.cleanup)
	}
	return err
}

func joinWebConsolePath(basePath, suffix string) string {
	basePath = strings.TrimSpace(basePath)
	if basePath == "" {
		basePath = "/"
	}
	suffix = strings.TrimSpace(suffix)
	if suffix == "" || suffix == "/" {
		if !strings.HasSuffix(basePath, "/") {
			return basePath + "/"
		}
		return basePath
	}
	return path.Join(basePath, "/"+strings.TrimPrefix(suffix, "/"))
}

func webConsoleTransport(target consoleTarget) (*http.Transport, error) {
	base, err := url.Parse(target.webURL)
	if err != nil {
		return nil, err
	}
	addressHost := base.Hostname()
	addressPort := base.Port()
	if addressPort == "" {
		if base.Scheme == "https" {
			addressPort = "443"
		} else {
			addressPort = "80"
		}
	}
	address := net.JoinHostPort(addressHost, addressPort)
	transport := strings.ToLower(strings.TrimSpace(target.webTransport))
	dial := func(ctx context.Context, _, _ string) (net.Conn, error) {
		switch transport {
		case "agent":
			port, parseErr := strconv.Atoi(addressPort)
			if parseErr != nil {
				return nil, parseErr
			}
			return agentService.OpenTunnelConn(target.provider.ID, addressHost, port)
		case "ssh":
			exec, cleanup, execErr := newConsoleExecutor(target.provider)
			if execErr != nil {
				return nil, execErr
			}
			client, ok := exec.(*utils.SSHClient)
			if !ok {
				cleanup()
				return nil, fmt.Errorf("SSH Web 控制台传输初始化失败")
			}
			conn, dialErr := client.Dial("tcp", address)
			if dialErr != nil {
				cleanup()
				return nil, dialErr
			}
			return &cleanupWebConsoleConn{Conn: conn, cleanup: cleanup}, nil
		default:
			return (&net.Dialer{Timeout: 10 * time.Second}).DialContext(ctx, "tcp", address)
		}
	}
	return &http.Transport{
		Proxy:                 nil,
		DialContext:           dial,
		ForceAttemptHTTP2:     false,
		DisableCompression:    false,
		MaxIdleConns:          16,
		IdleConnTimeout:       30 * time.Second,
		TLSHandshakeTimeout:   10 * time.Second,
		ResponseHeaderTimeout: 30 * time.Second,
		ExpectContinueTimeout: 1 * time.Second,
	}, nil
}
