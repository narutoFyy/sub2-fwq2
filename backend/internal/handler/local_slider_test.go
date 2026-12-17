//go:build unit

package handler

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

func TestSliderVerifyRequestBoundary(t *testing.T) {
	// A valid JSON object reaches the service, which fails closed without Redis.
	h := &AuthHandler{authService: &service.AuthService{}}
	for _, tc := range []struct {
		name, body string
		status     int
	}{
		{"at limit", "{}" + strings.Repeat(" ", 8190), http.StatusServiceUnavailable},
		{"one byte over", "{}" + strings.Repeat(" ", 8191), http.StatusBadRequest},
		{"long suffix", "{}" + strings.Repeat(" ", 9000), http.StatusBadRequest},
		{"two objects", "{}{}", http.StatusBadRequest},
		{"trailing token", "{} true", http.StatusBadRequest},
		{"null", "null", http.StatusBadRequest},
		{"single value", "{} \r\n", http.StatusServiceUnavailable},
	} {
		for _, length := range []string{"known", "unknown"} {
			t.Run(tc.name+"/"+length, func(t *testing.T) {
				rec := httptest.NewRecorder()
				c, _ := gin.CreateTestContext(rec)
				c.Request = httptest.NewRequest(http.MethodPost, "/captcha/slider/verify", strings.NewReader(tc.body))
				if length == "unknown" {
					c.Request.ContentLength = -1
				}
				h.SliderVerify(c)
				require.Equal(t, tc.status, rec.Code)
			})
		}
	}
}
