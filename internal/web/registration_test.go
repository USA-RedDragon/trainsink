package web_test

import (
	"fmt"
	"net/http"
	"strings"
	"testing"

	"github.com/USA-RedDragon/trainsink/internal/web"
)

func TestRegistrationRows(t *testing.T) {
	t.Parallel()
	st := &fakeStore{}
	h := web.New(st, []string{token})
	const path = "/v1/artifacts"
	const format = `{"run":{"name":"train"},"step":1,"kind":"weights","bytes":%d,"uri":"s3://models/%d","sha256":"%s"}`
	rows := make([]string, 16)
	for i := range rows {
		rows[i] = fmt.Sprintf(format, i, i, strings.Repeat("a", 64))
	}
	if got := request(h, path, auth, "["+strings.Join(rows, ",")+"]"); got.Code != http.StatusOK {
		t.Fatal(got)
	}
	if len(st.writes) != 1 || len(st.writes[0]) != len(rows) {
		t.Fatal("registration count")
	}
	for i, row := range st.writes[0] {
		if *row.Artifact.Bytes != int64(i) {
			t.Fatalf("row %d: %+v", i, row.Artifact)
		}
	}
}
