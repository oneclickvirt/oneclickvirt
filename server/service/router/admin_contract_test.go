package router

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"regexp"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"
)

func TestAdminRouteContract(t *testing.T) {
	gin.SetMode(gin.TestMode)
	engine := gin.New()
	InitAdminRouter(engine.Group("/api"))

	routes := make(map[string]struct{})
	const instanceActionRoute = "POST /api/v1/admin/instances/:id/action"
	instanceActionRouteCount := 0
	for _, route := range engine.Routes() {
		routeKey := route.Method + " " + route.Path
		routes[routeKey] = struct{}{}
		if routeKey == instanceActionRoute {
			instanceActionRouteCount++
		}
	}
	if instanceActionRouteCount != 1 {
		t.Fatalf("instance action route registered %d times, want exactly once", instanceActionRouteCount)
	}

	required := []string{
		"PUT /api/v1/admin/instances/:id/alias",
		"GET /api/v1/admin/system/check-updates",
		"GET /api/v1/admin/system/rollback-versions",
		"POST /api/v1/admin/system/update",
		"POST /api/v1/admin/system/rollback",
		"POST /api/v1/admin/system/restart",
		"GET /api/v1/admin/system/update-status",
		"POST /api/v1/admin/providers/:id/health-check-task",
		"GET /api/v1/admin/providers/:id/ipv6-pool",
		"GET /api/v1/admin/providers/:id/ipv6-tunnels",
		"POST /api/v1/admin/providers/:id/ipv6-tunnels/detect-local-ipv4",
		"POST /api/v1/admin/port-mappings/repair",
		"GET /api/v1/admin/instances/:id/console",
		"POST /api/v1/admin/instances/:id/console/repair",
		"GET /api/v1/admin/instances/:id/console/ws",
		"GET /api/v1/admin/instances/:id/console/terminal/ws",
		"GET /api/v1/admin/instances/:id/console/spice-ws",
		"GET /api/v1/admin/instances/:id/console/spice/*path",
	}
	for _, route := range required {
		if _, ok := routes[route]; !ok {
			t.Fatalf("required admin route is not registered: %s", route)
		}
	}
}

func TestMissingAPIRouteReturnsStructuredBuildDiagnostic(t *testing.T) {
	gin.SetMode(gin.TestMode)
	engine := gin.New()
	engine.Use(buildMetadataHeaders())
	engine.NoRoute(apiNotFoundHandler)

	recorder := httptest.NewRecorder()
	request := httptest.NewRequest(http.MethodGet, "/api/v1/admin/missing-route", nil)
	engine.ServeHTTP(recorder, request)

	if recorder.Code != http.StatusNotFound {
		t.Fatalf("status = %d, want %d", recorder.Code, http.StatusNotFound)
	}
	if got := recorder.Header().Get("X-OneClickVirt-API-Contract"); got == "" {
		t.Fatal("missing X-OneClickVirt-API-Contract response header")
	}
	var response map[string]interface{}
	if err := json.Unmarshal(recorder.Body.Bytes(), &response); err != nil {
		t.Fatalf("decode response: %v", err)
	}
	if response["message"] != "API endpoint not found" {
		t.Fatalf("message = %v, want API endpoint not found", response["message"])
	}
	if response["api_contract"] == "" || response["build_commit"] == "" {
		t.Fatalf("missing build diagnostic fields: %v", response)
	}
}

// Check the assembled router, including the outer groups and public prefixes.
// Test protected routes separately below, without the database health gate.
func TestLifecycleRouteContracts(t *testing.T) {
	gin.SetMode(gin.TestMode)
	registered := map[string]bool{}
	for _, info := range SetupRouter().Routes() {
		registered[info.Method+" "+info.Path] = true
	}
	for _, route := range []string{
		"GET /api/v1/admin/instances/:id/snapshots",
		"POST /api/v1/admin/instances/:id/snapshots",
		"POST /api/v1/admin/snapshot-batches",
		"GET /api/v1/admin/snapshots/overview",
		"GET /api/v1/admin/snapshots",
		"GET /api/v1/admin/snapshot-tasks/:id",
		"DELETE /api/v1/admin/snapshots/:id",
		"POST /api/v1/admin/snapshots/:id/restore",
		"GET /api/v1/admin/snapshots/download/:id",
		"GET /api/v1/admin/snapshot-schedules",
		"POST /api/v1/admin/snapshot-schedules",
		"PUT /api/v1/admin/snapshot-schedules/:id",
		"DELETE /api/v1/admin/snapshot-schedules/:id",
		"GET /api/v1/admin/instances/:id/console/web/:ticket/*path",
		"POST /api/v1/admin/instances/:id/console/web/:ticket/*path",
		"GET /api/v1/admin/providers/local/detect",
		"POST /api/v1/admin/providers/import-csv",
		"POST /api/v1/admin/providers/:id/force-recovery-sync",
		"POST /api/v1/admin/providers/:id/cleanup-orphans",
		"GET /api/v1/admin/providers/:id/ipv6-pool/network",
		"GET /api/v1/admin/providers/:id/monitoring/sync/latest",
		"GET /api/v1/admin/providers/:id/monitoring/sync/:taskId",
		"POST /api/v1/admin/domains/sync-proxies",
		"POST /api/v1/admin/domains/:id/sync",
		"POST /api/v1/admin/system-images/sync",
		"PUT /api/v1/admin/users/:id/reset-password-notify",
		"GET /api/v1/admin/monitoring/logs",
		"GET /api/v1/admin/monitoring/provider",
		"GET /api/v1/admin/logs/read",
		"POST /api/v1/admin/logs/cleanup",
		"POST /api/v1/admin/storage/init",
		"POST /api/v1/admin/storage/cleanup",
		"GET /api/v1/auth/oauth2/callback",
		"POST /api/v1/providers/:id/instances/:name/start",
		"POST /api/v1/providers/:id/instances/:name/stop",
		"DELETE /api/v1/providers/:id/images/:image",
		"GET /api/v1/public/instance-shares/:token/snapshots",
		"GET /api/v1/public/instance-shares/:token/snapshots/:snapshotId/download",
		"GET /api/v1/public/instance-shares/:token/ssh",
		"GET /api/v1/public/instance-shares/:token/exec",
		"GET /api/v1/public/instance-shares/:token/sftp/list",
		"GET /api/v1/public/instance-shares/:token/sftp/download",
		"POST /api/v1/public/instance-shares/:token/sftp/upload",
		"GET /api/v1/public/instance-shares/:token/sftp/upload/status",
		"POST /api/v1/public/instance-shares/:token/sftp/upload/abort",
		"GET /swagger/*any",
		"GET /api/v1/health",
		"GET /api/v1/public/agent/releases/:filename",
		"GET /api/v1/ws/agent",
		"PUT /api/v1/user/instances/:id/alias",
		"GET /api/v1/user/instances/:id/snapshots",
		"POST /api/v1/user/instances/:id/snapshots",
		"POST /api/v1/user/instances/:id/snapshots/upload",
		"POST /api/v1/user/snapshots/:id/restore",
		"DELETE /api/v1/user/snapshots/:id",
		"GET /api/v1/user/snapshots/:id/download",
		"GET /api/v1/user/instances/:id/vnc",
		"GET /api/v1/user/instances/:id/vnc/ws",
		"GET /api/v1/user/instances/:id/console",
		"POST /api/v1/user/instances/:id/console/repair",
		"GET /api/v1/user/instances/:id/console/ws",
		"GET /api/v1/user/instances/:id/console/terminal/ws",
		"GET /api/v1/user/instances/:id/console/spice-ws",
		"GET /api/v1/user/instances/:id/console/spice/*path",
		"GET /api/v1/user/instances/:id/console/web/:ticket/*path",
		"POST /api/v1/user/instances/:id/console/web/:ticket/*path",
		"GET /api/v1/user/domains/verification",
		"GET /api/v1/user/checkin/eligible-instances",
		"PUT /api/v1/user/api-tokens/:id/scopes",
	} {
		if !registered[route] {
			t.Errorf("missing route: %s", route)
		}
	}
}

func TestProtectedLifecycleRoutesRequireLogin(t *testing.T) {
	gin.SetMode(gin.TestMode)
	engine := gin.New()
	api := engine.Group("/api")
	InitAdminRouter(api)
	InitUserRouter(api)
	InitProviderRouter(api)
	params := regexp.MustCompile(`/[:*][^/]+`)
	for _, info := range engine.Routes() {
		if !strings.Contains(info.Path, "/snapshots") &&
			!strings.Contains(info.Path, "/snapshot-") &&
			!strings.Contains(info.Path, "/storage/") &&
			!strings.Contains(info.Path, "/console/web/") &&
			!strings.HasSuffix(info.Path, "/scopes") {
			continue
		}
		recorder := httptest.NewRecorder()
		req := httptest.NewRequest(info.Method, params.ReplaceAllString(info.Path, "/1"), nil)
		engine.ServeHTTP(recorder, req)
		if recorder.Code != http.StatusUnauthorized {
			t.Errorf("%s %s returned %d without login", info.Method, info.Path, recorder.Code)
		}
	}
}
