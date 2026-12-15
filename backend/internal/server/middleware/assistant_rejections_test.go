//go:build unit

package middleware

import (
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/config"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
	"github.com/stretchr/testify/require"
)

// These are the two pre-handler responses recognized by the confirmation
// cards. Exercise Gin abort semantics, not just the Go response structs.
func TestAssistantPanelRejections(t *testing.T) {
	cfg := &config.Config{}
	cfg.JWT.Secret = uuid.NewString()
	cfg.JWT.ExpireHour = -1
	auth := service.NewAuthService(nil, nil, nil, nil, cfg, nil, nil, nil, nil, nil, nil, nil, nil)
	expired, err := auth.GenerateToken(t.Context(), &service.User{ID: 1, Role: service.RoleUser})
	require.NoError(t, err)
	for _, tc := range []struct {
		status     int
		middleware gin.HandlerFunc
		body       string
	}{
		{429, func(c *gin.Context) { abortPanelRateLimited(c, time.Minute) }, `{"code":"RATE_LIMITED","message":"Too many requests, please slow down and try again later"}`},
		{401, gin.HandlerFunc(NewJWTAuthMiddleware(auth, nil, nil, nil)), `{"code":"TOKEN_EXPIRED","message":"Token has expired"}`},
	} {
		for _, path := range []string{"/api/v1/keys", "/api/v1/redeem"} {
			router := gin.New()
			router.POST(path, tc.middleware, func(*gin.Context) { t.Fatal("write handler reached") })
			req := httptest.NewRequest(http.MethodPost, path, nil)
			req.Header.Set("Authorization", "Bearer "+expired)
			req.Header.Set("X-Assistant-Action", "test")
			rec := httptest.NewRecorder()
			router.ServeHTTP(rec, req)
			require.Equal(t, tc.status, rec.Code)
			require.JSONEq(t, tc.body, rec.Body.String())
		}
	}
}
