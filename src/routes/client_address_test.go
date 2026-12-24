package routes

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/gin-gonic/gin"
)

// The login limits count attempts by ClientIP, so it must be the visitor's
// address and must not be something the visitor can choose.
func TestClientAddressComesOnlyFromTheLoopbackProxy(t *testing.T) {
	router := newCredentialRouteTestRouter(t)
	router.GET("/test/client-address", func(ctx *gin.Context) { ctx.String(http.StatusOK, ctx.ClientIP()) })

	for name, test := range map[string]struct {
		peer    string
		headers map[string]string
		want    string
	}{
		"visitor through the local web server":     {"127.0.0.1:5000", map[string]string{"X-Forwarded-For": "203.0.113.7"}, "203.0.113.7"},
		"visitor through the web server on IPv6":   {"[::1]:5000", map[string]string{"X-Forwarded-For": "2001:db8::7"}, "2001:db8::7"},
		"invented address in front of the real":    {"127.0.0.1:5000", map[string]string{"X-Forwarded-For": "198.51.100.1, 203.0.113.7"}, "203.0.113.7"},
		"invented loopback in front of the real":   {"127.0.0.1:5000", map[string]string{"X-Forwarded-For": "127.0.0.1, 203.0.113.7"}, "203.0.113.7"},
		"header from another machine":              {"198.51.100.9:5000", map[string]string{"X-Forwarded-For": "203.0.113.7"}, "198.51.100.9"},
		"other forwarding headers are not used":    {"127.0.0.1:5000", map[string]string{"X-Real-IP": "203.0.113.7", "CF-Connecting-IP": "203.0.113.8"}, "127.0.0.1"},
		"real address wins over X-Real-IP":         {"127.0.0.1:5000", map[string]string{"X-Real-IP": "198.51.100.1", "X-Forwarded-For": "203.0.113.7"}, "203.0.113.7"},
		"direct call on the server without header": {"127.0.0.1:5000", nil, "127.0.0.1"},
	} {
		t.Run(name, func(t *testing.T) {
			request := httptest.NewRequest(http.MethodGet, "/test/client-address", nil)
			request.RemoteAddr = test.peer
			for key, value := range test.headers {
				request.Header.Set(key, value)
			}
			recorder := httptest.NewRecorder()
			router.ServeHTTP(recorder, request)
			if got := recorder.Body.String(); got != test.want {
				t.Fatalf("client address = %q, want %q", got, test.want)
			}
		})
	}
}
