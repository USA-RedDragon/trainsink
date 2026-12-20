package storage_test

import (
	"crypto/sha256"
	"fmt"
	"io"
	"strings"
	"testing"
)

func TestTransferTail(t *testing.T) {
	t.Parallel()
	s := local(t, t.TempDir(), 0)
	for i, body := range []string{strings.Repeat("A", 128<<10), strings.Repeat("B", (64<<10)+3), "C", ""} {
		name := fmt.Sprintf("part%d", i)
		digest := fmt.Sprintf("%x", sha256.Sum256([]byte(body)))
		obj, err := s.Put(t.Context(), name, strings.NewReader(body), digest)
		if err != nil || obj.Bytes != int64(len(body)) {
			t.Fatal(obj, err)
		}
		r, err := s.Get(t.Context(), name)
		if err != nil {
			t.Fatal(err)
		}
		got, err := io.ReadAll(r)
		_ = r.Close()
		if err != nil || string(got) != body {
			t.Fatalf("%s: got %d bytes, want %d: %v", name, len(got), len(body), err)
		}
	}
}
