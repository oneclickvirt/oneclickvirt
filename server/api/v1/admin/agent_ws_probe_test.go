package admin

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"oneclickvirt/global"

	"github.com/gin-gonic/gin"
	"github.com/gorilla/websocket"
	"gorm.io/driver/sqlite"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"
)

func TestAgentWebSocketStoreUnavailable(t *testing.T) {
	oldDB, oldLog := global.GetDB(), global.APP_LOG
	t.Cleanup(func() { global.SetDB(oldDB); global.APP_LOG = oldLog })
	global.SetDB(nil)
	global.APP_LOG = nil
	router := gin.New()
	router.GET("/api/v1/ws/agent", AgentWebSocket)
	check := func(want int) {
		t.Helper()
		r := httptest.NewRequest(http.MethodGet, "/api/v1/ws/agent", nil)
		r.Header.Set("X-Agent-Secret", "private-test-value")
		w := httptest.NewRecorder()
		router.ServeHTTP(w, r)
		if w.Code != want || strings.Contains(w.Body.String(), "private-test-value") {
			t.Fatalf("agent status = %d, want %d, body = %s", w.Code, want, w.Body.String())
		}
		if (want == http.StatusServiceUnavailable) != (w.Header().Get("Retry-After") != "") {
			t.Fatalf("invalid retry policy for HTTP %d", want)
		}
	}
	check(http.StatusServiceUnavailable)
	db, err := gorm.Open(sqlite.Open(":memory:"), &gorm.Config{Logger: logger.Default.LogMode(logger.Silent)})
	if err != nil {
		t.Fatal(err)
	}
	pool, err := db.DB()
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()
	global.SetDB(db)
	check(http.StatusServiceUnavailable) // Migration has not created the table yet.
	if err := db.Exec("CREATE TABLE providers(id INTEGER PRIMARY KEY, agent_secret TEXT, connection_type TEXT, deleted_at DATETIME)").Error; err != nil {
		t.Fatal(err)
	}
	check(http.StatusUnauthorized)
}

func TestAgentWebSocketAnonymousProbe(t *testing.T) {
	for _, tls := range []bool{false, true} {
		t.Run(map[bool]string{false: "ws", true: "wss"}[tls], func(t *testing.T) {
			router := gin.New()
			router.GET("/api/v1/ws/agent", AgentWebSocket)
			server := httptest.NewUnstartedServer(router)
			if tls {
				server.StartTLS()
			} else {
				server.Start()
			}
			defer server.Close()
			dialer := *websocket.DefaultDialer
			if tls {
				dialer.TLSClientConfig = server.Client().Transport.(*http.Transport).TLSClientConfig
			}
			url := "ws" + strings.TrimPrefix(server.URL, "http") + "/api/v1/ws/agent?probe=1"
			conn, response, err := dialer.Dial(url, nil)
			if err != nil {
				t.Fatalf("probe handshake: %v", err)
			}
			defer conn.Close()
			if response.StatusCode != 101 {
				t.Fatalf("status = %d", response.StatusCode)
			}
			_, _, err = conn.ReadMessage()
			if !websocket.IsCloseError(err, websocket.CloseNormalClosure) {
				t.Fatalf("probe should close without registering an Agent: %v", err)
			}
		})
	}
}

func TestAgentWebSocketStillRequiresSecret(t *testing.T) {
	router := gin.New()
	router.GET("/api/v1/ws/agent", AgentWebSocket)
	recorder := httptest.NewRecorder()
	router.ServeHTTP(recorder, httptest.NewRequest("GET", "/api/v1/ws/agent", nil))
	if !strings.Contains(recorder.Body.String(), "缺少 secret") {
		t.Fatalf("anonymous Agent registration was not rejected: %s", recorder.Body.String())
	}
}
