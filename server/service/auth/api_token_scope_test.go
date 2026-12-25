package auth

import "testing"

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
}
