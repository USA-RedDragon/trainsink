package web_test

import (
	"fmt"
	"net/http"
	"strings"
	"testing"

	"github.com/USA-RedDragon/trainsink/internal/config"
	"github.com/USA-RedDragon/trainsink/internal/storage"
	"github.com/USA-RedDragon/trainsink/internal/store"
	"github.com/USA-RedDragon/trainsink/internal/web"
)

const listPath = "/v1/checkpoints/list-test"

func testCheckpoints(t *testing.T, db *testDB, st store.Store) {
	t.Helper()
	h := web.NewWithStorage(st, []string{token}, objects(t))
	if w := transfer(t, h, http.MethodGet, listPath, "", "", nil); w.Code != http.StatusUnauthorized || w.Header().Get("WWW-Authenticate") != "Bearer" {
		t.Fatal(w)
	}
	if w := transfer(t, h, http.MethodGet, listPath, "", auth, nil); w.Code != http.StatusNotFound {
		t.Fatal(w)
	}
	check(t, db, `SELECT count(*) FROM runs WHERE name='list-test'`, 0)
	if w := transfer(t, h, http.MethodPut, "/v1/artifacts/list-test/checkpoint/10/data.bin", "abc", auth, nil); w.Code != http.StatusOK {
		t.Fatal(w)
	}
	var id int32
	if err := db.QueryRowContext(t.Context(), `SELECT id FROM runs WHERE name='list-test'`).Scan(&id); err != nil {
		t.Fatal(err)
	}
	checkListing(t, h, fmt.Sprintf(`{"run":"list-test","run_id":%d,"group":"","aim_hash":null,"checkpoints":[]}`, id))
	for _, uri := range []string{
		"file:///legacy/list-test/checkpoint/10/CHECKPOINT.json", "file:///legacy/CHECKPOINT.json",
		"s3://objects/list-test/checkpoint/10/CHECKPOINT.json", "s3://objects/list-test/checkpoint/2/data.bin",
		"s3://objects/list-test/checkpoint/10/nested/path", "s3://objects/list-test/checkpoint/10/a%2Fb",
		"s3://objects/other/checkpoint/10/data.bin", "s3://other/list-test/checkpoint/10/data.bin",
	} {
		body := fmt.Sprintf(`{"run":{"name":"list-test","group":"team","params":{"aim_hash":"fallback","private":"hidden"}},"step":10,"kind":"checkpoint","uri":%q,"sha256":"%s","bytes":1}`, uri, strings.Repeat("a", 64))
		if w := request(h, replayArtifacts, auth, body); w.Code != http.StatusOK {
			t.Fatal(w)
		}
	}
	checkListing(t, h, fmt.Sprintf(`{"run":"list-test","run_id":%d,"group":"team","aim_hash":"fallback","checkpoints":[]}`, id))
	s3, err := storage.New(t.Context(), config.Uploads{Driver: config.UploadsDriverS3, S3Options: config.S3Options{
		Bucket: "objects", Region: "us-east-1", Endpoint: "http://127.0.0.1:1", AccessKey: "test", SecretKey: "example",
	}})
	if err != nil {
		t.Fatal(err)
	}
	checkListing(t, web.NewWithStorage(st, []string{token}, s3), fmt.Sprintf(`{"run":"list-test","run_id":%d,"group":"team","aim_hash":"fallback","checkpoints":[`+
		`{"step":10,"files":[{"name":"CHECKPOINT.json","bytes":1,"sha256":"%s"}]}]}`, id, strings.Repeat("a", 64)))
	db.exec(t, `UPDATE runs SET aim_hash='primary' WHERE name='list-test'`)
	for _, key := range []string{"10/CHECKPOINT.json", "2/CHECKPOINT.json", "2/sub_2Fnet.bin", "3/data.bin"} {
		if w := transfer(t, h, http.MethodPut, "/v1/artifacts/list-test/checkpoint/"+key, "abc", auth, nil); w.Code != http.StatusOK {
			t.Fatal(w)
		}
	}
	const digest = `"bytes":3,"sha256":"ba7816bf8f01cfea414140de5dae2223b00361a396177a9cb410ff61f20015ad"`
	const marker = `{"name":"CHECKPOINT.json",` + digest + `}`
	checkListing(t, h, fmt.Sprintf(`{"run":"list-test","run_id":%d,"group":"team","aim_hash":"primary","checkpoints":[`+
		`{"step":2,"files":[`+marker+`,{"name":"sub_2Fnet.bin",`+digest+`}]},`+
		`{"step":10,"files":[`+marker+`,{"name":"data.bin",`+digest+`}]}]}`, id))
	db.exec(t, `INSERT INTO runs(name,group_name) VALUES ('list-test','other')`)
	if w := transfer(t, h, http.MethodGet, listPath, "", auth, nil); w.Code != http.StatusConflict {
		t.Fatal(w)
	}
}

func checkListing(t *testing.T, h http.Handler, want string) {
	t.Helper()
	w := transfer(t, h, http.MethodGet, listPath, "", auth, nil)
	if w.Code != http.StatusOK || w.Header().Get("Content-Type") != "application/json" || strings.TrimSpace(w.Body.String()) != want {
		t.Fatalf("got %v, want %s", w, want)
	}
}
