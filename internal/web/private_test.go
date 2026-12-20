package web_test

import (
	"net/http"
	"testing"

	"github.com/USA-RedDragon/trainsink/internal/web"
)

func TestPrivateRoutes(t *testing.T) {
	t.Parallel()
	api := web.New(&fakeStore{}, []string{token})
	for _, path := range []string{"/metrics", "/debug/pprof/", "/debug/pprof/heap"} {
		if w := get(api, path); w.Code != http.StatusNotFound {
			t.Errorf("public %s: %d", path, w.Code)
		}
	}
}
