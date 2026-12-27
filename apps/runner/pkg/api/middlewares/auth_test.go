// SPDX-License-Identifier: AGPL-3.0

package middlewares

import (
	"maps"
	"net/http"
	"net/http/httptest"
	"slices"
	"testing"

	"github.com/gin-gonic/gin"
)

// Behind the middleware a request may go on into a sandbox: what it still carries there is seen by the program in it.
func TestTheRunnersKeyEndsAtTheRunner(t *testing.T) {
	gin.SetMode(gin.TestMode)
	const daytona, common = "X-Daytona-Authorization", "Authorization"
	for name, c := range map[string]struct {
		sent, goesOn map[string]string
		refused      bool
	}{
		"beside the caller's own": {
			sent:   map[string]string{daytona: "Bearer runner-key", common: "Bearer the-callers-own"},
			goesOn: map[string]string{common: "Bearer the-callers-own"},
		},
		"the runner's key alone":            {sent: map[string]string{daytona: "Bearer runner-key"}},
		"in the header both use":            {sent: map[string]string{common: "Bearer runner-key"}},
		"in the header both use, one empty": {sent: map[string]string{daytona: "", common: "Bearer runner-key"}},
		"another key":                       {sent: map[string]string{daytona: "Bearer other", common: "Bearer runner-key"}, refused: true},
		"another key in the header both use": {
			sent: map[string]string{common: "Bearer other"}, refused: true,
		},
		"none": {refused: true},
	} {
		t.Run(name, func(t *testing.T) {
			var arrived http.Header
			r := gin.New()
			r.Use(AuthMiddleware("runner-key"))
			r.GET("/", func(ctx *gin.Context) { arrived = ctx.Request.Header.Clone() })
			req := httptest.NewRequest(http.MethodGet, "/", nil)
			req.Header.Set("X-Other", "stays")
			for k, v := range c.sent {
				req.Header.Set(k, v)
			}
			r.ServeHTTP(httptest.NewRecorder(), req)

			if c.refused {
				if arrived != nil {
					t.Fatalf("it went on with %v", arrived)
				}
				return
			}
			if arrived == nil {
				t.Fatal("it was refused")
			}
			want := []string{"X-Other"}
			for k, v := range c.goesOn {
				want = append(want, k)
				if arrived.Get(k) != v {
					t.Errorf("%s went on as %q, want %q", k, arrived.Get(k), v)
				}
			}
			if got := slices.Sorted(maps.Keys(arrived)); !slices.Equal(got, slices.Sorted(slices.Values(want))) {
				t.Errorf("headers that went on: %v, want %v", got, want)
			}
		})
	}
}
