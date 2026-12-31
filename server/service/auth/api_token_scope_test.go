package auth

import (
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"

	"oneclickvirt/global"
	modelAuth "oneclickvirt/model/auth"

	"go.uber.org/zap"
	"gorm.io/driver/sqlite"
	"gorm.io/gorm"
	userModel "oneclickvirt/model/user"
)

func TestTokenScopeValidationAndMatching(t *testing.T) {
	if err := ValidateTokenScopes("user", []string{"GET /api/v1/user/instances/*"}); err != nil {
		t.Fatal(err)
	}
	if err := ValidateTokenScopes("user", []string{"GET /api/v1/admin/users"}); err == nil {
		t.Fatal("ordinary user scopes must not target admin routes")
	}
	if !IsTokenScopeAllowed([]string{"GET /api/v1/user/instances/*"}, "GET", "/api/v1/user/instances/42") {
		t.Fatal("matching user route was rejected")
	}
	if IsTokenScopeAllowed([]string{"GET /api/v1/user/instances/*"}, "POST", "/api/v1/user/instances/42") {
		t.Fatal("a scope must enforce its HTTP method")
	}
	for _, scope := range []string{
		"GET /api/v1/user/instances?all=true",
		"GET /api/v1/user/instances,/api/v1/user/profile",
		"GET /api/v1/user/../admin",
		"GET /api/v1/user/*/instances",
	} {
		if err := ValidateTokenScopes("user", []string{scope}); err == nil {
			t.Errorf("invalid scope %q was accepted", scope)
		}
	}
	tooManyBytes := make([]string, 20)
	for index := range tooManyBytes {
		tooManyBytes[index] = "GET /api/v1/user/instances/*"
	}
	if err := ValidateTokenScopes("user", tooManyBytes); err == nil {
		t.Fatal("scope restriction longer than the database column was accepted")
	}
}

func TestUpdateTokenScopesEnforcesOwnershipAndDoesNotExposeHash(t *testing.T) {
	db, err := gorm.Open(sqlite.Open(fmt.Sprintf("file:api_token_scope_%d?mode=memory&cache=shared", time.Now().UnixNano())), &gorm.Config{})
	if err != nil {
		t.Fatal(err)
	}
	if err := db.AutoMigrate(&modelAuth.ApiToken{}); err != nil {
		t.Fatal(err)
	}
	oldDB := global.GetDB()
	global.SetDB(db)
	t.Cleanup(func() {
		global.SetDB(oldDB)
		if sqlDB, err := db.DB(); err == nil {
			_ = sqlDB.Close()
		}
	})

	token := modelAuth.ApiToken{
		UserID:      7,
		Username:    "token-owner",
		UserType:    "user",
		Name:        "fixture",
		Token:       strings.Repeat("a", 64),
		TokenPrefix: "tk_12345678...",
		Status:      1,
	}
	if err := db.Create(&token).Error; err != nil {
		t.Fatal(err)
	}

	service := &ApiTokenService{}
	wantScopes := []string{"GET /api/v1/user/instances", "POST /api/v1/user/checkin"}
	if err := service.UpdateTokenScopes(token.UserID, token.ID, wantScopes); err != nil {
		t.Fatal(err)
	}
	var saved modelAuth.ApiToken
	if err := db.First(&saved, token.ID).Error; err != nil {
		t.Fatal(err)
	}
	if got := SplitTokenScopes(saved.ScopeRestriction); len(got) != len(wantScopes) || got[0] != wantScopes[0] || got[1] != wantScopes[1] {
		t.Fatalf("saved scopes = %#v, want %#v", got, wantScopes)
	}
	if err := service.UpdateTokenScopes(8, token.ID, []string{"GET /api/v1/user/instances"}); !errors.Is(err, ErrApiTokenNotFound) {
		t.Fatalf("wrong owner update error = %v, want ErrApiTokenNotFound", err)
	}
	if err := service.UpdateTokenScopes(token.UserID, token.ID, []string{"GET /api/v1/admin/users"}); err == nil {
		t.Fatal("ordinary user's token accepted an admin route scope")
	}

	encoded, err := json.Marshal(saved)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(encoded), `"token"`) || strings.Contains(string(encoded), strings.Repeat("a", 64)) {
		t.Fatalf("API token hash was exposed in JSON: %s", encoded)
	}
}

func TestScopedCredentialsCannotManageTokens(t *testing.T) {
	for _, path := range []string{"/api/v1/user/api-tokens", "/api/v1/user/api-tokens/7/scopes"} {
		if IsTokenScopeAllowed([]string{"* /api/v1/user/*"}, "PUT", path) || !IsTokenScopeAllowed(nil, "PUT", path) {
			t.Fatalf("unexpected token management access for %s", path)
		}
	}
}

func TestScopedTokenCanRevokeOnlyItself(t *testing.T) {
	const own = "/api/v1/user/api-tokens/7"
	for _, tc := range []struct {
		scope, method, path string
		id                  uint
		want                bool
	}{
		{"DELETE /api/v1/user/api-tokens/*", "DELETE", own, 7, true},
		{"/api/v1/user", "DELETE", own, 7, true}, // older DSH device
		{"/api/v1/user", "DELETE", own, 0, false},
		{"/api/v1/user", "DELETE", own, 8, false},
		{"GET /api/v1/user/*", "DELETE", own, 7, false},
		{"DELETE /api/v1/user/instances", "DELETE", own, 7, false},
		{"/api/v1/user", "DELETE", own + "0", 7, false},
		{"/api/v1/user", "DELETE", own + "/scopes", 7, false},
		{"/api/v1/user", "PUT", own + "/scopes", 7, false},
		{"/api/v1/user", "POST", "/api/v1/user/api-tokens", 7, false},
		{"/api/v1/user", "GET", "/api/v1/user/api-tokens", 7, false},
		{"/api/v1/admin", "GET", "/api/v1/admin/api-tokens", 7, false},
		{"/api/v1/admin", "DELETE", "/api/v1/admin/api-tokens/8", 7, false},
		{"/api/v1/admin", "POST", "/api/v1/admin/api-tokens/batch-delete", 7, false},
	} {
		if got := IsTokenRequestAllowed([]string{tc.scope}, tc.id, tc.method, tc.path); got != tc.want {
			t.Errorf("id=%d scope=%q %s %s: got %t, want %t", tc.id, tc.scope, tc.method, tc.path, got, tc.want)
		}
	}
}

func TestConcurrentTokenLimitAndOwnerChanges(t *testing.T) {
	db, err := gorm.Open(sqlite.Open(t.TempDir()+"/tokens.db?_busy_timeout=5000&_txlock=immediate"), &gorm.Config{})
	if err != nil {
		t.Fatal(err)
	}
	sqlDB, err := db.DB()
	if err != nil {
		t.Fatal(err)
	}
	defer sqlDB.Close()
	if err := db.AutoMigrate(&userModel.User{}, &modelAuth.ApiToken{}); err != nil {
		t.Fatal(err)
	}
	owner := userModel.User{Username: "owner", Password: "fixture", UserType: "user", Status: 1}
	if err := db.Create(&owner).Error; err != nil {
		t.Fatal(err)
	}
	prev, logger := global.GetDB(), global.APP_LOG
	global.SetDB(db)
	global.APP_LOG = zap.NewNop()
	defer func() { global.SetDB(prev); global.APP_LOG = logger }()
	var service ApiTokenService
	var wg sync.WaitGroup
	tokens := make(chan string, 10)
	for i := 0; i < 10; i++ {
		wg.Go(func() {
			v, err := service.CreateToken(owner.ID, owner.Username, owner.UserType, modelAuth.ApiTokenCreateRequest{Name: "test"})
			if err == nil {
				tokens <- v.Token
			}
		})
	}
	wg.Wait()
	close(tokens)
	var count int64
	if err := db.Model(&modelAuth.ApiToken{}).Count(&count).Error; err != nil || count != 3 || len(tokens) != 3 {
		t.Fatalf("concurrent creations: stored=%d returned=%d err=%v", count, len(tokens), err)
	}
	key := <-tokens
	if _, _, err := service.ValidateToken(key); err != nil {
		t.Fatal(err)
	}
	if err := db.Model(&owner).Update("user_type", "normal_admin").Error; err != nil {
		t.Fatal(err)
	}
	if _, _, err := service.ValidateToken(key); err == nil {
		t.Fatal("role change must invalidate the old token")
	}
	if err := db.Model(&owner).Update("user_type", "user").Error; err != nil {
		t.Fatal(err)
	}
	if err := db.Delete(&owner).Error; err != nil {
		t.Fatal(err)
	}
	if _, _, err := service.ValidateToken(key); err == nil {
		t.Fatal("deleted owner must invalidate the token")
	}
}
