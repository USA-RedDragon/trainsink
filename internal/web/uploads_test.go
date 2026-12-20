package web_test

import (
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/USA-RedDragon/trainsink/internal/config"
	"github.com/USA-RedDragon/trainsink/internal/storage"
	"github.com/USA-RedDragon/trainsink/internal/store"
	"github.com/USA-RedDragon/trainsink/internal/web"
)

const objectPath = "/v1/artifacts/trial/checkpoint/123/example.bin"

func objects(t *testing.T) storage.Storage {
	t.Helper()
	s, err := storage.New(t.Context(), config.Uploads{Driver: config.UploadsDriverFilesystem, FilesystemOptions: config.FilesystemOptions{Directory: t.TempDir()}, MaxBytes: 9})
	if err != nil {
		t.Fatal(err)
	}
	return s
}

func transfer(t *testing.T, h http.Handler, method, path, body, header string, headers map[string]string) *httptest.ResponseRecorder {
	t.Helper()
	r := httptest.NewRequestWithContext(t.Context(), method, path, strings.NewReader(body))
	r.ContentLength = -1
	r.Header.Set("Authorization", header)
	for k, v := range headers {
		r.Header.Set(k, v)
	}
	w := httptest.NewRecorder()
	h.ServeHTTP(w, r)
	return w
}

func TestUpload(t *testing.T) {
	t.Parallel()
	f := &fakeStore{}
	h := web.NewWithStorage(f, []string{token}, objects(t))
	for _, method := range []string{http.MethodPut, http.MethodGet} {
		if w := transfer(t, h, method, objectPath, "", "", nil); w.Code != http.StatusUnauthorized {
			t.Fatal(w)
		}
		for _, part := range []string{"..", "%2e%2e", "x%2Fy", "a%5Cb", ".upload-x", "%00", ""} {
			if w := transfer(t, h, method, strings.Replace(objectPath, "trial", part, 1), "", auth, nil); w.Code != http.StatusBadRequest {
				t.Errorf("%q: %v", part, w)
			}
		}
	}
	const content = "fixture"
	sum := sha256.Sum256([]byte(content))
	digest := hex.EncodeToString(sum[:])
	expected := map[string]string{"X-Content-SHA256": digest, "Digest": "sha-256=" + base64.StdEncoding.EncodeToString(sum[:])}
	put := func(body string, headers map[string]string, want int) {
		t.Helper()
		w := transfer(t, h, http.MethodPut, objectPath, body, auth, headers)
		if w.Code != want {
			t.Fatalf("got %d %s, want %d", w.Code, w.Body, want)
		}
	}
	put("different", expected, http.StatusBadRequest)
	put("0123456789", nil, http.StatusRequestEntityTooLarge)
	put(content, map[string]string{"Digest": "sha-256=invalid"}, http.StatusBadRequest)
	if w := transfer(t, h, http.MethodGet, objectPath, "", auth, nil); w.Code != http.StatusNotFound || len(f.writes) != 0 {
		t.Fatal(w)
	}
	put(content, expected, http.StatusOK)
	put(content, nil, http.StatusOK)
	put("changed", nil, http.StatusConflict)
	if len(f.writes) != 2 {
		t.Fatal(f.writes)
	}
	row := f.writes[0][0]
	a := row.Artifact
	if row.Run.Name != "trial" || *row.Step != 123 || a.Kind != "checkpoint" || a.SHA256 != digest || *a.Bytes != int64(len(content)) || !strings.HasSuffix(a.URI, "/trial/checkpoint/123/example.bin") {
		t.Fatal(row)
	}
	if w := transfer(t, h, http.MethodGet, objectPath, "", auth, nil); w.Code != http.StatusOK || w.Body.String() != content {
		t.Fatal(w)
	}
}

func testUploadReplay(t *testing.T, db *testDB, st store.Store) {
	t.Helper()
	h := web.NewWithStorage(st, []string{token}, objects(t))
	for i := range 2 {
		if i == 1 && db.cfg.Persistence.Database.Driver == config.DatabaseDriverSQLite {
			db.exec(t, `CREATE TRIGGER no_rewrite BEFORE UPDATE ON artifacts WHEN OLD.step=123 BEGIN SELECT RAISE(ABORT,'unexpected update'); END`)
			db.exec(t, `CREATE TRIGGER preserve_run BEFORE UPDATE ON runs WHEN OLD.name='trial' BEGIN SELECT RAISE(ABORT,'unexpected run update'); END`)
		}
		if w := transfer(t, h, http.MethodPut, objectPath, "fixture", auth, nil); w.Code != http.StatusOK {
			t.Fatal(w)
		}
	}
	check(t, db, `SELECT count(*) FROM artifacts JOIN runs ON runs.id=run_id WHERE runs.name='trial' AND step=123 AND bytes=7 AND group_name='a'`, 1)
	if db.cfg.Persistence.Database.Driver == config.DatabaseDriverSQLite {
		db.exec(t, `DROP TRIGGER preserve_run; DROP TRIGGER no_rewrite`)
	}
}
