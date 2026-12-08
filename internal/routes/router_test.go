package routes

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"testing"

	"github.com/gin-gonic/gin"
	"gorm.io/driver/sqlite"
	"gorm.io/gorm"

	"market-erp-backend/internal/models"
	"market-erp-backend/internal/services"
)

func TestMobileCustomerFinanceRequiresStaffIdentity(t *testing.T) {
	gin.SetMode(gin.TestMode)
	db, err := gorm.Open(sqlite.Open("file:finance_privacy?mode=memory&cache=shared"), &gorm.Config{})
	if err != nil {
		t.Fatal(err)
	}
	router := SetupRouter(db, "privacy-test", nil)
	for _, path := range []string{"/api/mobile/customer/profile?phone=05550000000", "/api/mobile/customer/transactions?phone=05550000000"} {
		for _, role := range []string{"", "warehouse", "customer"} {
			w := httptest.NewRecorder()
			req := httptest.NewRequest("GET", path, nil)
			want := 401
			if role != "" {
				token, err := services.GenerateJWT("privacy-test", services.NewAuthClaims(1, "test", role))
				if err != nil {
					t.Fatal(err)
				}
				req.Header.Set("Authorization", "Bearer "+token)
				want = 403
			}
			router.ServeHTTP(w, req)
			if w.Code != want {
				t.Fatalf("%s role=%s: status %d want %d", path, role, w.Code, want)
			}
		}
	}
}

func TestAdminEmployeeRoutesRegistered(t *testing.T) {
	gin.SetMode(gin.TestMode)
	dsn := fmt.Sprintf("file:%s?mode=memory&cache=shared", url.QueryEscape(t.Name()))
	db, err := gorm.Open(sqlite.Open(dsn), &gorm.Config{})
	if err != nil {
		t.Fatalf("open sqlite db: %v", err)
	}
	db.AutoMigrate(&models.User{})

	router := SetupRouter(db, "test_secret", []string{"*"})

	routes := router.Routes()
	foundMap := make(map[string]bool)
	for _, r := range routes {
		t.Logf("Registered Route: %s %s", r.Method, r.Path)
		key := fmt.Sprintf("%s %s", r.Method, r.Path)
		foundMap[key] = true
	}

	expectedRouteMap := map[string][]string{
		"/api/admin/employees":              {"GET", "POST"},
		"/api/admin/employees/:id":          {"PUT", "DELETE"},
		"/api/admin/employees/:id/status":   {"PATCH"},
		"/api/admin/employees/:id/password": {"PATCH"},
	}

	for path, methods := range expectedRouteMap {
		for _, m := range methods {
			key := fmt.Sprintf("%s %s", m, path)
			if !foundMap[key] {
				t.Errorf("Expected route %s not found in registered routes!", key)
			}
		}
	}

	// Local HTTP request without token -> must return 401 Unauthorized (not 404 page not found)
	req := httptest.NewRequest(http.MethodGet, "/api/admin/employees", nil)
	resp := httptest.NewRecorder()
	router.ServeHTTP(resp, req)

	if resp.Code != http.StatusUnauthorized {
		t.Fatalf("status = %d, want 401 Unauthorized; body: %s", resp.Code, resp.Body.String())
	}
}
