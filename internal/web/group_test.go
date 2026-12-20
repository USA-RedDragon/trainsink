package web_test

import (
	"net/http"
	"testing"

	"github.com/USA-RedDragon/trainsink/internal/web"
)

func TestUngroupedEvaluation(t *testing.T) {
	t.Parallel()
	f := &fakeStore{}
	h := web.New(f, []string{token})
	const body = `{"run":{"name":"trial"},"step":0,"name":"eval/holdout","value":0,"n":0}`
	if got := request(h, "/v1/evals", auth, body); got.Code != http.StatusOK || len(f.writes) != 1 {
		t.Fatalf("ungrouped evaluation: %d %s", got.Code, got.Body)
	}
}
