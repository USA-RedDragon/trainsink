package web_test

import (
	"net/http"
	"strings"
	"testing"

	"github.com/USA-RedDragon/trainsink/internal/web"
)

func TestSplitStep(t *testing.T) {
	t.Parallel()
	st := &fakeStore{}
	h := web.New(st, []string{token})
	const prefix = `{"run":{"name":"trial"},"step":1,"metrics":`
	first := prefix + `{"loss":2}}`
	second := prefix + `{"rate":3}}`
	other := strings.Replace(first, `"trial"`, `"other"`, 1)
	body := "[" + strings.Join([]string{first, other, second, second, first}, ",") + "]"
	send(t, h, body)
	for _, row := range st.writes[0] {
		if len(row.Metrics) != 1 {
			t.Fatal("validation changed input")
		}
	}
	bad := strings.Replace(body, second, prefix+`{"rate":4}}`, 1)
	if got := post(h, auth, bad); got.Code != http.StatusBadRequest || !strings.Contains(got.Body.String(), "conflicting values") || len(st.writes) != 1 {
		t.Fatalf("missed conflict on repeated step: %v", got)
	}
}
