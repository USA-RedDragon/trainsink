package web_test

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/USA-RedDragon/trainsink/internal/store"
	"github.com/USA-RedDragon/trainsink/internal/web"
)

type fakeStore struct {
	writes [][]store.Iteration
	err    error
}

func (f *fakeStore) Close() {}

func (f *fakeStore) Ready(context.Context) error { return f.err }
func (f *fakeStore) Write(_ context.Context, items []store.Iteration) (int64, error) {
	f.writes = append(f.writes, items)
	return 2, f.err
}

func TestHandlerStore(t *testing.T) {
	t.Parallel()
	fake := &fakeStore{}
	h := web.New(fake, []string{token})
	if got := get(h, "/readyz"); got.Code != http.StatusOK {
		t.Error(got)
	}
	if got := post(h, auth, "["+iteration+",{}]"); got.Code != http.StatusBadRequest || len(fake.writes) != 0 {
		t.Fatal("invalid request reached store")
	}
	send(t, h, "["+iteration+","+iteration+"]")
	if len(fake.writes) != 1 || len(fake.writes[0]) != 2 || *fake.writes[0][0].Step != 9007199254740993 {
		t.Fatal("did not write whole batch once")
	}
	fake.err = errors.New("private backend detail")
	for _, got := range []*httptest.ResponseRecorder{get(h, "/readyz"), post(h, auth, iteration)} {
		if got.Code != http.StatusServiceUnavailable || strings.Contains(got.Body.String(), fake.err.Error()) {
			t.Errorf("backend failure: %v", got)
		}
	}
	if !strings.Contains(get(h, "/metrics").Body.String(), "trainsink_points_total 2\n") {
		t.Error("failed writes counted as committed")
	}
}
