package web_test

import (
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"testing/iotest"

	"github.com/USA-RedDragon/trainsink/internal/web"
)

func TestStreamBoundaries(t *testing.T) {
	t.Parallel()
	st := &fakeStore{}
	h := web.New(st, []string{token})
	for _, tc := range []struct {
		body string
		want int
	}{
		{" \n" + iteration + "\t", http.StatusOK},
		{iteration + "\n{}", http.StatusBadRequest},
		{iteration + "\n!", http.StatusBadRequest},
		{"!" + strings.Repeat(" ", 8<<20), http.StatusRequestEntityTooLarge},
		{iteration + strings.Repeat(" ", (8<<20)-len(iteration)), http.StatusOK},
	} {
		r := httptest.NewRequestWithContext(t.Context(), http.MethodPost, batchEndpoint, iotest.HalfReader(strings.NewReader(tc.body)))
		r.Header.Set("Authorization", auth)
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		if w.Code != tc.want {
			t.Fatalf("length %d: got %d want %d", len(tc.body), w.Code, tc.want)
		}
	}
	body := io.MultiReader(strings.NewReader(iteration), iotest.ErrReader(errors.Join(io.ErrUnexpectedEOF, io.EOF)))
	r := httptest.NewRequestWithContext(t.Context(), http.MethodPost, batchEndpoint, body)
	r.Header.Set("Authorization", auth)
	w := httptest.NewRecorder()
	h.ServeHTTP(w, r)
	if w.Code != http.StatusBadRequest {
		t.Fatal("accepted interrupted body")
	}
	if len(st.writes) != 2 {
		t.Fatal("invalid payload reached store")
	}
}
