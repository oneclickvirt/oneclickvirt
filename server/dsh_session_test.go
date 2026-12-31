package main

import (
	"context"
	"crypto/rand"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"testing"
	"time"

	"oneclickvirt/global"
	"oneclickvirt/initialize"
	"oneclickvirt/model/admin"
	"oneclickvirt/model/auth"
	"oneclickvirt/model/provider"
	"oneclickvirt/model/system"
	"oneclickvirt/model/user"
	"oneclickvirt/service/router"
	"oneclickvirt/service/task"

	"github.com/gin-gonic/gin"
	"go.uber.org/zap"
	"golang.org/x/crypto/bcrypt"
	"gorm.io/driver/sqlite"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"
)

// Run the shipped DSH client against the controller's auth gates. The JS HTTP
// fixture alone cannot tell whether the controller accepts a requested scope.
func TestDSHDeviceSession(t *testing.T) {
	node, err := exec.LookPath("node")
	if err != nil {
		t.Skip("DSH integration requires Node.js")
	}
	if _, err := os.Stat("../skills/dsh-service.mjs"); os.IsNotExist(err) {
		t.Skip("server-only checkout")
	}
	// The controller task service is process-wide and cannot be restarted
	// once shut down. Keep its workers and the SQLite test database isolated.
	if os.Getenv("OCV_DSH_SESSION_CHILD") != "1" {
		cmd := exec.CommandContext(t.Context(), os.Args[0], "-test.run=^TestDSHDeviceSession$", "-test.v")
		cmd.Env = append(os.Environ(), "OCV_DSH_SESSION_CHILD=1")
		if output, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("controller integration failed: %v\n%s", err, output)
		} else {
			t.Logf("%s", output)
		}
		return
	}
	dir := t.TempDir()
	db, err := gorm.Open(sqlite.Open(filepath.Join(dir, "device.db")+"?_busy_timeout=5000&_journal_mode=WAL"), &gorm.Config{Logger: logger.Default.LogMode(logger.Silent)})
	if err != nil {
		t.Fatal(err)
	}
	raw, err := db.DB()
	if err != nil {
		t.Fatal(err)
	}
	defer raw.Close()
	global.SetDB(db)
	global.APP_LOG = zap.NewNop()
	gin.SetMode(gin.TestMode)
	cfg := global.GetAppConfig()
	cfg.Captcha.Enabled = false
	cfg.JWT.ExpiresTime = "1h"
	global.SetAppConfig(cfg)
	global.SetJWTSecret(rand.Text() + rand.Text())
	if err := initialize.RegisterTables(db); err != nil {
		t.Fatal(err)
	}
	global.APP_SHUTDOWN_CONTEXT = t.Context()
	defer task.GetTaskService().Shutdown()
	password := rand.Text()
	hash, err := bcrypt.GenerateFromPassword([]byte(password), bcrypt.MinCost)
	if err != nil {
		t.Fatal(err)
	}
	engine := gin.New()
	api := engine.Group("/api")
	router.InitAuthRouter(api)
	router.InitUserRouter(api)
	router.InitAdminRouter(api)
	server := httptest.NewServer(engine)
	defer server.Close()

	for _, role := range []string{"user", "admin", "normal_admin"} {
		t.Run(role, func(t *testing.T) {
			u := user.User{Username: "dsh_" + role, UserType: role, Password: string(hash), Status: 1, Level: 5}
			if err := db.Create(&u).Error; err != nil {
				t.Fatal(err)
			}
			// The isolated controller queues and cancels requests without a hypervisor.
			nodeRecord := provider.Provider{Name: "lab-" + role, Type: "docker", Status: "active", OwnerAdminID: u.ID, Architecture: "arm64", ContainerEnabled: true, AllowClaim: true, NodeCPUCores: 8, NodeMemoryTotal: 16384, NodeDiskTotal: 81920}
			if err := db.Create(&nodeRecord).Error; err != nil {
				t.Fatal(err)
			}
			if role == "user" {
				for _, name := range []string{"dsh-debian", "dsh-missing-limits"} {
					image := system.SystemImage{Name: name, URL: "https://example.invalid/" + name + ".tar.gz", ProviderType: "docker", InstanceType: "container", Architecture: "arm64", OSType: "debian", Status: "active"}
					if name == "dsh-debian" {
						image.MinMemoryMB, image.MinDiskMB = 512, 10240
					}
					if err := db.Create(&image).Error; err != nil {
						t.Fatal(err)
					}
				}
			}
			guest := provider.Instance{Name: "guest-" + role, Alias: "demo", UserID: u.ID, ProviderID: nodeRecord.ID, Provider: nodeRecord.Name, Status: "running", Username: "ocv", Password: rand.Text(), PublicIP: "192.0.2.7", NetworkType: "nat_ipv4"}
			if err := db.Create(&guest).Error; err != nil {
				t.Fatal(err)
			}
			port := provider.Port{InstanceID: guest.ID, ProviderID: nodeRecord.ID, HostPort: 22007, GuestPort: 22, IsSSH: true, Protocol: "tcp", Status: "active"}
			if err := db.Create(&port).Error; err != nil {
				t.Fatal(err)
			}
			task := admin.Task{UserID: u.ID, ProviderID: &nodeRecord.ID, InstanceID: &guest.ID, TaskType: "restart", Status: "pending", ProgressLogs: `[{"p":5,"m":"step.getInstanceInfo","command":"private command"}]`}
			if err := db.Create(&task).Error; err != nil {
				t.Fatal(err)
			}
			ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
			defer cancel()
			cmd := exec.CommandContext(ctx, node, "../scripts/test_dsh_session.mjs", server.URL, filepath.Join(dir, role), u.Username, role, strconv.Itoa(int(guest.ID)), strconv.Itoa(int(task.ID)), strconv.Itoa(int(nodeRecord.ID)))
			cmd.Env = append(os.Environ(), "DSH_TEST_PASSWORD="+password)
			if output, err := cmd.CombinedOutput(); err != nil {
				t.Errorf("DSH session: %v\n%s", err, output)
			}
			var live int64
			if err := db.Model(&auth.ApiToken{}).Where("user_id = ?", u.ID).Count(&live).Error; err != nil || live != 0 {
				t.Fatalf("active device tokens after logout: %d, error: %v", live, err)
			}
		})
	}
}
