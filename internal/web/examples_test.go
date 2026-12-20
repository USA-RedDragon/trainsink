package web_test

import (
	"encoding/json/v2"
	"net/http"
	"os"
	"strings"
	"testing"
)

func fixture(t *testing.T, name string) string {
	t.Helper()
	data, err := os.ReadFile("testdata/" + name)
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}

func testExamples(t *testing.T, h http.Handler, db *testDB) {
	t.Helper()
	var response struct {
		Status int    `json:"status"`
		Body   string `json:"body"`
	}
	if err := json.Unmarshal([]byte(fixture(t, "response.json")), &response, json.RejectUnknownMembers(true)); err != nil {
		t.Fatal(err)
	}
	script := fixture(t, "quickstart.sh")
	command, body, ok := strings.Cut(script, "<<'JSON'\n")
	if !ok || !strings.Contains(command, batchEndpoint) || !strings.HasSuffix(body, "\nJSON\n") {
		t.Fatal("expected a curl batch heredoc")
	}
	for _, example := range []struct{ path, body string }{
		{batchEndpoint, strings.TrimSuffix(body, "JSON\n")},
		{batchEndpoint, fixture(t, "batch.json")},
		{evalsEndpoint, fixture(t, "evals.json")},
		{"/v1/artifacts", fixture(t, "artifacts.json")},
	} {
		for range 2 {
			got := request(h, example.path, auth, example.body)
			if got.Code != response.Status || got.Body.String() != response.Body {
				t.Fatalf("%s: %d %s", example.path, got.Code, got.Body)
			}
		}
	}
	check(t, db, `SELECT count(*) FROM points JOIN runs ON runs.id=run_id WHERE runs.name='quickstart' AND group_name IS NULL AND value=0.25`, 1)
	check(t, db, `SELECT count(*) FROM points JOIN runs ON runs.id=run_id WHERE runs.name='trial-1'`, 2)
	check(t, db, `SELECT count(*) FROM evals JOIN runs ON runs.id=run_id WHERE runs.name='trial-1'`, 1)
	check(t, db, `SELECT count(*) FROM artifacts JOIN runs ON runs.id=run_id WHERE runs.name='trial-1'`, 1)
}
