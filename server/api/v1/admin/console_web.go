package admin

import (
	"bufio"
	"context"
	"fmt"
	"io"
	"mime"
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
	consoleService "oneclickvirt/service/console"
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
	if inst.Status != "running" || inst.IsFrozen || (inst.ExpiresAt != nil && !inst.ExpiresAt.After(time.Now())) {
		c.String(http.StatusConflict, "实例未运行，Web 控制台已关闭")
		return
	}
	isIDroid := utils.NormalizeOSType(inst.OSType) == "ios" || strings.HasPrefix(strings.ToLower(inst.Image), "idroid-")
	if origin := c.GetHeader("Origin"); origin != "" && !utils.OriginMatchesAnyHost(origin, []string{"http", "https"}, []string{c.Request.Host}) {
		c.AbortWithStatus(http.StatusForbidden)
		return
	}
	if c.Request.Method != http.MethodGet {
		if !isIDroid || !consoleService.IsViewerInput(c.Request.Method, c.Param("path")) {
			c.AbortWithStatus(http.StatusMethodNotAllowed)
			return
		}
		if mediaType, _, _ := mime.ParseMediaType(c.GetHeader("Content-Type")); mediaType != "application/json" {
			c.AbortWithStatus(http.StatusUnsupportedMediaType)
			return
		}
		if site := c.GetHeader("Sec-Fetch-Site"); site != "" && site != "same-origin" {
			c.AbortWithStatus(http.StatusForbidden)
			return
		}
		if c.Request.ContentLength <= 0 || c.Request.ContentLength > 4096 {
			c.AbortWithStatus(http.StatusRequestEntityTooLarge)
			return
		}
	}
	ctx, release, ok := consoleService.BindWebStream(c.Request.Context(), instanceID, target.webIssuedAt, target.webExpiresAt)
	if !ok {
		c.AbortWithStatus(http.StatusGone)
		return
	}
	defer release()
	c.Request = c.Request.WithContext(ctx)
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
	defer transport.CloseIdleConnections()
	// noVNC opens dozens of modules at once. Limit only static transfers,
	// never hold a slot while streaming MJPEG or an upgraded WebSocket.
	var upstream http.RoundTripper = transport
	if target.webAssets != nil && isViewerAsset(c.Request) {
		select {
		case target.webAssets <- struct{}{}:
			defer func() { <-target.webAssets }()
		case <-ctx.Done():
			c.AbortWithStatus(http.StatusGone)
			return
		}
		upstream = viewerAssetTransport{transport}
	}
	viewer := target.webViewer
	if isIDroid {
		viewer = "idroid"
	}
	serveViewer(c, base, upstream, viewer)
}

func isViewerAsset(r *http.Request) bool {
	if r.Method != http.MethodGet || r.Header.Get("Upgrade") != "" || r.ContentLength != 0 {
		return false
	}
	// The ticket landing page is static too. A fresh SSH handshake can
	// fail before any headers arrive, especially after the idle lease closes.
	if r.URL.RawQuery == "" && strings.HasSuffix(r.URL.Path, "/") {
		return true
	}
	switch strings.ToLower(path.Ext(r.URL.Path)) {
	case ".html", ".js", ".mjs", ".css", ".svg", ".png", ".woff", ".woff2", ".ico":
		return true
	}
	return false
}

type viewerAssetTransport struct{ http.RoundTripper }

func (t viewerAssetTransport) RoundTrip(r *http.Request) (*http.Response, error) {
	resp, err := t.RoundTripper.RoundTrip(r)
	if err == nil || resp != nil || !isViewerAsset(r) || r.Context().Err() != nil {
		return resp, err
	}
	// Only retry before any headers or body have been delivered.
	retry := r.Clone(r.Context())
	retry.Body = nil
	return t.RoundTripper.RoundTrip(retry)
}

func serveViewer(c *gin.Context, base *url.URL, transport http.RoundTripper, viewer string) {
	proxy := &httputil.ReverseProxy{
		Rewrite: func(request *httputil.ProxyRequest) {
			req := request.Out
			req.URL.Scheme = base.Scheme
			req.URL.Host = base.Host
			req.URL.Path = joinWebConsolePath(base.Path, c.Param("path"))
			req.URL.RawPath = ""
			req.Host = base.Host
			// The incoming Origin has already been checked against the panel.
			// The viewer enforces its own origin against the upstream Host.
			if req.Header.Get("Origin") != "" {
				req.Header.Set("Origin", base.Scheme+"://"+base.Host)
			}
			// The browser's Authorization header is not forwarded to a viewer
			// running on the provider node. The controller ticket is the only
			// credential accepted by this route.
			for _, key := range []string{"Authorization", "Cookie", "Referer", "X-Api-Key", "X-Auth-Token", "Accept-Encoding"} {
				req.Header.Del(key)
			}
			q := req.URL.Query()
			q.Del("token")
			req.URL.RawQuery = q.Encode()
		},
		ModifyResponse: func(response *http.Response) error {
			response.Header.Del("Set-Cookie")
			response.Header.Del("Location")
			response.Header.Del("Clear-Site-Data")
			response.Header.Set("Cache-Control", "private, no-store")
			response.Header.Set("Referrer-Policy", "no-referrer")
			if viewer == "idroid" && c.Param("path") == "/stream.mjpg" && response.StatusCode == http.StatusOK {
				mediaType, params, _ := mime.ParseMediaType(response.Header.Get("Content-Type"))
				if mediaType == "multipart/x-mixed-replace" && params["boundary"] == "frame" && response.Header.Get("Content-Encoding") == "" {
					response.Body = &idroidStream{ReadCloser: response.Body, source: bufio.NewReader(response.Body)}
					response.ContentLength = -1
					response.Header.Del("Content-Length")
					response.Header.Set("X-Accel-Buffering", "no")
				}
			}
			if viewer != "" && (c.Param("path") == "/" || c.Param("path") == "/index.html") && response.StatusCode == http.StatusOK {
				return rewriteViewerPanel(response, viewer)
			}
			return nil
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
}

// ws-scrcpy normally opens its stream in a new tab. Set the same fragment
// before its deferred bundle runs. Resolve the WebSocket against the ticket
// path in the browser, including any reverse-proxy prefix and TLS termination.
const scrcpyStreamBootstrap = `<script>
if (!location.hash) {
  const ws = new URL("./", location.href)
  ws.protocol = location.protocol === "https:" ? "wss:" : "ws:"
  const udid = "127.0.0.1:5555"
  ws.search = new URLSearchParams({action: "proxy-adb", remote: "tcp:8886", udid})
  const player = window.VideoDecoder ? "webcodecs" :
    window.MediaSource && MediaSource.isTypeSupported('video/mp4; codecs="avc1.42E01E"') ? "mse" : "tinyh264"
  const stream = new URLSearchParams({action: "stream", udid, player, ws: ws.href, fitToScreen: "true"})
  history.replaceState(null, "", "#!" + stream)
}
</script>`

// Only transform the small HTML entrypoint. MJPEG and WebSockets stay streamed.
func rewriteViewerPanel(r *http.Response, viewer string) error {
	const limit = 1 << 20
	if viewer == "ws-scrcpy" {
		mediaType, _, _ := mime.ParseMediaType(r.Header.Get("Content-Type"))
		if mediaType != "text/html" || r.Header.Get("Content-Encoding") != "" || r.ContentLength > limit {
			return nil
		}
	}
	defer r.Body.Close()
	data, err := io.ReadAll(io.LimitReader(r.Body, limit+1))
	if err != nil {
		return err
	}
	if len(data) > limit {
		return fmt.Errorf("viewer entrypoint is too large")
	}
	html := string(data)
	switch viewer {
	case "ws-scrcpy":
		const title = "<title>WS scrcpy</title>"
		if strings.Contains(html, `src="bundle.js"`) {
			html = strings.Replace(html, title, title+scrcpyStreamBootstrap, 1)
		}
	case "idroid":
		for _, endpoint := range []string{"stream.mjpg", "frame.jpg", "api/status", "api/touch", "api/key", "api/swipe"} {
			for _, quote := range []string{"'", string('"'), string(rune(96))} {
				html = strings.ReplaceAll(html, quote+"/"+endpoint+quote, quote+"./"+endpoint+quote)
			}
		}
	}
	r.Body = io.NopCloser(strings.NewReader(html))
	r.ContentLength = int64(len(html))
	r.Header.Set("Content-Length", strconv.Itoa(len(html)))
	r.Header.Del("ETag")
	return nil
}

// Multiplex viewer resources over the same SSH connection. noVNC loads
// many ES modules and opening a new SSH session for each can take minutes.
type viewerSSH struct {
	mu     sync.Mutex
	client *utils.SSHClient
	refs   int
	idle   *time.Timer
}

func (s *viewerSSH) dial(ctx context.Context, target consoleTarget, address string) (net.Conn, error) {
	s.mu.Lock()
	if s.idle != nil {
		s.idle.Stop()
		s.idle = nil
	}
	if s.client == nil {
		exec, cleanup, err := newConsoleExecutor(target.provider)
		if err != nil {
			s.mu.Unlock()
			return nil, err
		}
		client, ok := exec.(*utils.SSHClient)
		if !ok {
			s.mu.Unlock()
			cleanup()
			return nil, fmt.Errorf("SSH Web 控制台传输初始化失败")
		}
		s.client = client
	}
	client := s.client
	s.refs++
	s.mu.Unlock()
	release := func() {
		s.mu.Lock()
		defer s.mu.Unlock()
		s.refs--
		if s.refs == 0 {
			s.idle = time.AfterFunc(15*time.Second, func() {
				s.mu.Lock()
				if s.refs != 0 || s.client != client {
					s.mu.Unlock()
					return
				}
				s.client = nil
				s.mu.Unlock()
				_ = client.Close()
			})
		}
	}
	dialCtx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	conn, err := client.DialContext(dialCtx, "tcp", address)
	if err != nil {
		release()
		// Discard an idle, stalled transport before a safe GET retry. Never
		// close a stream that is still being used by another viewer request.
		if dialCtx.Err() != nil {
			s.mu.Lock()
			discard := s.client == client && s.refs == 0
			if discard {
				s.client = nil
			}
			s.mu.Unlock()
			if discard {
				_ = client.Close()
			}
		}
		return nil, err
	}
	return &cleanupWebConsoleConn{Conn: conn, cleanup: release}, nil
}

// cleanupWebConsoleConn releases the ticket's SSH lease after the proxied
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
			if target.webSSH == nil {
				return nil, fmt.Errorf("SSH Web 控制台会话缺失")
			}
			return target.webSSH.dial(ctx, target, address)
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

// iDroid sends the next part header only when the screen changes. Chromium
// waits for it to display the JPEG. Emit the next JPEG header after
// each complete frame and consume its upstream copy on the next read.
type idroidStream struct {
	io.ReadCloser
	source       *bufio.Reader
	part         io.Reader
	sentBoundary bool
	passthrough  bool
}

func (s *idroidStream) Read(p []byte) (int, error) {
	const boundary = "--frame\r\n"
	const mimeHeader = boundary + "Content-Type: image/jpeg\r\n"
	const next = mimeHeader + "\r\n"
	const prefix = mimeHeader + "Content-Length: "
	for {
		if s.part != nil {
			n, err := s.part.Read(p)
			if err != io.EOF || s.passthrough {
				return n, err
			}
			s.part = nil
			if n > 0 {
				return n, nil
			}
		}
		// Read only the short, bounded header. Never buffer the image.
		header := ""
		for i := 0; i < 4; i++ {
			line, err := s.source.ReadSlice('\n')
			if len(line) == 0 && header == "" {
				return 0, err
			}
			header += string(line)
			if err != nil || string(line) == "\r\n" || (i == 0 && header != boundary) {
				break
			}
		}
		if s.sentBoundary && strings.HasPrefix(header, "--frame--") {
			return 0, io.EOF
		}
		value, ok := strings.CutPrefix(header, prefix)
		length, complete := strings.CutSuffix(value, "\r\n\r\n")
		size, err := strconv.ParseUint(length, 10, 32)
		if !ok || !complete || err != nil || size == 0 {
			// An upstream format change should not prevent playback.
			s.part = io.MultiReader(strings.NewReader(header), s.source)
			s.passthrough = true
			continue
		}
		header = ""
		if !s.sentBoundary {
			header = next
			s.sentBoundary = true
		}
		s.part = io.MultiReader(strings.NewReader(header), io.LimitReader(s.source, int64(size)+2), strings.NewReader(next))
	}
}
