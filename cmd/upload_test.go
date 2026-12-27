package cmd_test

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"

	"github.com/USA-RedDragon/trainsink/cmd"
	"github.com/USA-RedDragon/trainsink/internal/checkpoint"
	"github.com/USA-RedDragon/trainsink/internal/config"
	"github.com/USA-RedDragon/trainsink/internal/storage"
	"github.com/USA-RedDragon/trainsink/internal/store"
	"github.com/USA-RedDragon/trainsink/internal/web"
)

const (
	marker    = "CHECKPOINT.json"
	statsFile = "RUNNING_STATS.json"
	counters  = `{"total_timesteps":42,"total_iterations":3}`
	manifest  = `{"ema/a":3,"RUNNING_STATS.json":` + counters + `}`
)

type catalog struct{ store.Store }

func (catalog) Checkpoints(context.Context, string, store.CheckpointName) (*store.CheckpointRun, error) {
	return &store.CheckpointRun{Run: "trial", RunID: 7}, nil
}

func (catalog) Write(context.Context, []store.Iteration) (int64, error) { return 1, nil }

func putLocal(t *testing.T, dir, name, data string) {
	t.Helper()
	path := filepath.Join(dir, name)
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(data), 0600); err != nil {
		t.Fatal(err)
	}
}

func fixture(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	putLocal(t, dir, "ema/a", "abc")
	putLocal(t, dir, "path-a", "extra")
	putLocal(t, dir, statsFile, counters)
	putLocal(t, dir, marker, manifest)
	return dir
}

func upload(t *testing.T, dir string, h http.Handler) error {
	t.Helper()
	s := httptest.NewServer(h)
	defer s.Close()
	cfg := t.TempDir()
	putLocal(t, cfg, "client.yaml", "token: private-value\n")
	root := cmd.NewCommand("dev")
	root.SetOut(io.Discard)
	root.SetArgs([]string{"upload-checkpoint", "-c", filepath.Join(cfg, "client.yaml"), "--url", s.URL, "--run", "trial", "--run-id", "7", "--dir", dir, "--step", "42"})
	return root.ExecuteContext(t.Context())
}

func TestUploadCheckpoint(t *testing.T) {
	t.Parallel()
	objects, err := storage.New(t.Context(), config.Uploads{Driver: config.UploadsDriverFilesystem, FilesystemOptions: config.FilesystemOptions{Directory: t.TempDir()}, MaxBytes: 1024})
	if err != nil {
		t.Fatal(err)
	}
	api := web.NewWithStorage(catalog{}, []string{"private-value"}, objects)
	var mu sync.Mutex
	var calls []string
	h := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		defer mu.Unlock()
		calls = append(calls, r.Method+" "+strings.TrimPrefix(r.URL.Path, "/v1/artifacts/trial/checkpoint/42/"))
		api.ServeHTTP(w, r)
	})
	if err := upload(t, fixture(t), h); err != nil {
		t.Fatal(err)
	}
	want := make([]string, 1, 9)
	want[0] = "GET /v1/checkpoints/trial"
	for _, name := range []string{statsFile, "path-656d612f61", "path-706174682d61", marker} {
		want = append(want, "PUT "+name, "GET "+name)
	}
	mu.Lock()
	defer mu.Unlock()
	if !slices.Equal(calls, want) {
		t.Fatalf("got %v want %v", calls, want)
	}
}

func TestUploadCheckpointPreflight(t *testing.T) {
	t.Parallel()
	for _, problem := range []string{"missing marker", "bad size", "wrong step", "wrong counters", "symlink", "linked root", "long key", "bad manifest"} {
		t.Run(problem, func(t *testing.T) {
			t.Parallel()
			dir := fixture(t)
			switch problem {
			case "missing marker":
				if err := os.Remove(filepath.Join(dir, marker)); err != nil {
					t.Fatal(err)
				}
			case "bad size":
				putLocal(t, dir, "ema/a", "ab")
			case "wrong step":
				putLocal(t, dir, statsFile, strings.ReplaceAll(counters, "42", "41"))
				putLocal(t, dir, marker, strings.ReplaceAll(manifest, "42", "41"))
			case "wrong counters":
				putLocal(t, dir, statsFile, strings.ReplaceAll(counters, "3", "4"))
			case "symlink":
				if err := os.Symlink(marker, filepath.Join(dir, "link")); err != nil {
					t.Fatal(err)
				}
			case "linked root":
				link := filepath.Join(t.TempDir(), "link")
				if err := os.Symlink(dir, link); err != nil {
					t.Fatal(err)
				}
				dir = link
			case "long key":
				putLocal(t, dir, "ema/"+strings.Repeat("x", 125), "a")
			case "bad manifest":
				putLocal(t, dir, marker, `{}`)
			}
			err := upload(t, dir, http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				t.Error("invalid checkpoint reached network")
				w.WriteHeader(http.StatusForbidden)
			}))
			if err == nil {
				t.Fatal("accepted invalid checkpoint")
			}
		})
	}
}

func TestUploadCheckpointStops(t *testing.T) {
	t.Parallel()
	const corrupt = "corrupt"
	for problem, want := range map[string]error{
		"wrong ID": checkpoint.ErrIdentity,
		"redirect": checkpoint.ErrTransfer,
		"denied":   checkpoint.ErrTransfer,
		corrupt:    checkpoint.ErrDigest,
		"swapped":  checkpoint.ErrInvalid,
	} {
		t.Run(problem, func(t *testing.T) {
			t.Parallel()
			dir := fixture(t)
			var writes atomic.Int32
			err := upload(t, dir, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Path == "/v1/checkpoints/trial" {
					switch problem {
					case "wrong ID":
						_, _ = io.WriteString(w, `{"run":"trial","run_id":8}`)
						return
					case "redirect":
						http.Redirect(w, r, "/elsewhere", http.StatusFound)
						return
					case "denied":
						http.Error(w, r.Header.Get("Authorization"), http.StatusForbidden)
						return
					case "swapped":
						path := filepath.Join(dir, statsFile)
						if err := os.Remove(path); err != nil {
							t.Error(err)
						}
						if err := os.Symlink(marker, path); err != nil {
							t.Error(err)
						}
					}
					_, _ = io.WriteString(w, `{"run":"trial","run_id":7}`)
					return
				}
				if problem != corrupt || !strings.HasSuffix(r.URL.Path, "/"+statsFile) {
					t.Error("unexpected transfer", r.URL.Path)
				}
				if r.Method == http.MethodPut {
					writes.Add(1)
					w.Header().Set("X-Content-SHA256", r.Header.Get("X-Content-SHA256"))
					return
				}
				_, _ = io.WriteString(w, strings.ReplaceAll(counters, "42", "43"))
			}))
			if !errors.Is(err, want) || strings.Contains(err.Error(), "private-value") {
				t.Fatalf("unexpected result: %v", err)
			}
			if problem == corrupt && writes.Load() != 1 {
				t.Fatal("expected just one write before readback failure")
			}
		})
	}
}
func TestUploadCheckpointRedactsConfig(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	putLocal(t, dir, "client.yaml", "token: [synthetic-credential\n")
	root := cmd.NewCommand("dev")
	root.SetArgs([]string{"upload-checkpoint", "-c", filepath.Join(dir, "client.yaml")})
	if err := root.ExecuteContext(t.Context()); err == nil || strings.Contains(err.Error(), "synthetic-credential") {
		t.Fatal("expected redacted configuration error")
	}
}
