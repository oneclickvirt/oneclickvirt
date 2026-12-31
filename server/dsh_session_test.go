package main

import (
	"context"
	"crypto/rand"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"time"

	"oneclickvirt/global"
	"oneclickvirt/initialize"
	"oneclickvirt/model/auth"
	"oneclickvirt/model/user"
	"oneclickvirt/service/router"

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
	previousDB, previousLog := global.GetDB(), global.APP_LOG
	previousConfig, previousSecret := global.GetAppConfig(), global.GetJWTSecret()
	defer func() {
		global.SetDB(previousDB)
		global.APP_LOG = previousLog
		global.SetAppConfig(previousConfig)
		global.SetJWTSecret(previousSecret)
	}()
	global.SetDB(db)
	global.APP_LOG = zap.NewNop()
	cfg := previousConfig
	cfg.Captcha.Enabled = false
	cfg.JWT.ExpiresTime = "1h"
	global.SetAppConfig(cfg)
	global.SetJWTSecret(rand.Text() + rand.Text())
	if err := initialize.RegisterTables(db); err != nil {
		t.Fatal(err)
	}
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
			u := user.User{Username: "dsh_" + role, UserType: role, Password: string(hash), Status: 1}
			if err := db.Create(&u).Error; err != nil {
				t.Fatal(err)
			}
			ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
			defer cancel()
			cmd := exec.CommandContext(ctx, node, "../scripts/test_dsh_session.mjs", server.URL, filepath.Join(dir, role), u.Username, role)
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
