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

func (f *fakeStore) Checkpoints(context.Context, string, store.CheckpointName) (*store.CheckpointRun, error) {
	return nil, f.err
}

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
	if !strings.Contains(get(h.Metrics, "/metrics").Body.String(), "trainsink_points_total 2\n") {
		t.Error("failed writes counted as committed")
	}
}

func TestEvalValidation(t *testing.T) {
	t.Parallel()
	const prefix = `{"run":{"name":"sample"},"step":4,`
	for _, path := range []string{batchEndpoint, evalsEndpoint} {
		fake := &fakeStore{}
		h := web.New(fake, []string{token})
		submit := func(fields string) *httptest.ResponseRecorder {
			if path == batchEndpoint {
				fields = `"metrics":{"loss":0.25},"evals":[{` + fields + `}]`
			}
			return request(h, path, auth, prefix+fields+`}`)
		}
		for _, fields := range []string{
			`"value":1`, `"name":" ","value":1`, `"name":"eval/holdout"`,
			`"name":"eval/holdout","value":null`, `"name":"eval/holdout","value":1e999`,
			`"name":"eval/holdout","value":1,"n":-1`, `"name":"eval/holdout","value":1,"n":2147483648`,
			`"name":"eval/holdout","value":1,"n":1.5`, `"name":"eval/holdout","value":1,"details":[]`,
		} {
			if got := submit(fields); got.Code != http.StatusBadRequest || len(fake.writes) != 0 {
				t.Fatalf("%s accepted %s: %v", path, fields, got)
			}
		}
		for _, fields := range []string{`"name":"eval/holdout","value":0`, `"name":"eval/holdout","value":-1,"n":0`, `"name":"eval/holdout","value":2,"n":2147483647`} {
			if got := submit(fields); got.Code != http.StatusOK {
				t.Errorf("%s rejected %s: %d %s", path, fields, got.Code, got.Body)
			}
		}
	}
}
