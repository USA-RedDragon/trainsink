package storage_test

import (
	"context"
	"errors"
	"io"
	"os"
	"strconv"
	"strings"
	"testing"
	"testing/iotest"

	"github.com/USA-RedDragon/trainsink/internal/config"
	"github.com/USA-RedDragon/trainsink/internal/storage"
)

const payload = "abc"

func TestFilesystemImmutable(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	s := local(t, dir, 100)
	ctx := t.Context()
	const key = "run/part.bin"
	const digest = "ba7816bf8f01cfea414140de5dae2223b00361a396177a9cb410ff61f20015ad"
	want := storage.Object{URI: "file://" + dir + "/" + key, SHA256: digest, Bytes: 3}
	for range 2 {
		got, err := s.Put(ctx, key, strings.NewReader(payload), digest)
		if err != nil || got != want {
			t.Fatalf("Put: %+v, %v", got, err)
		}
	}
	if _, err := s.Put(ctx, key, strings.NewReader("xyz"), ""); !errors.Is(err, storage.ErrConflict) {
		t.Fatalf("overwrite: %v", err)
	}
	r, err := s.Get(ctx, key)
	if err != nil {
		t.Fatal(err)
	}
	defer r.Close()
	data, err := io.ReadAll(r)
	if err != nil || string(data) != payload {
		t.Fatalf("Get: %q, %v", data, err)
	}
}

func TestFailedUploadCleanup(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	s := local(t, dir, 3)
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	for _, tc := range []struct {
		body     io.Reader
		checksum string
		want     error
	}{
		{strings.NewReader(payload), strings.Repeat("0", 64), storage.ErrChecksum},
		{strings.NewReader("abcd"), "", storage.ErrTooLarge},
		{io.MultiReader(strings.NewReader(payload), iotest.ErrReader(io.ErrUnexpectedEOF)), "", io.ErrUnexpectedEOF},
		{io.MultiReader(strings.NewReader(payload), iotest.ErrReader(errors.Join(io.ErrUnexpectedEOF, io.EOF))), "", io.ErrUnexpectedEOF},
		{strings.NewReader(payload), "", context.Canceled},
	} {
		current := t.Context()
		if errors.Is(tc.want, context.Canceled) {
			current = ctx
		}
		_, err := s.Put(current, "test", tc.body, tc.checksum)
		if !errors.Is(err, tc.want) {
			t.Errorf("got %v, want %v", err, tc.want)
		}
		if entries, err := os.ReadDir(dir); err != nil || len(entries) != 0 {
			t.Fatalf("leaked: %v, %v", entries, err)
		}
	}
	if _, err := s.Get(t.Context(), "test"); !errors.Is(err, storage.ErrNotFound) {
		t.Fatalf("missing: %v", err)
	}
}

func TestKeySafety(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	s := local(t, dir, 100)
	if err := os.Symlink(t.TempDir(), dir+"/escape"); err != nil {
		t.Fatal(err)
	}
	for _, key := range []string{"", ".", "../outside", "nested/../outside", "/absolute", "nested//empty", "bad\\name", "escape/new", ".upload-temp"} {
		if _, err := s.Put(t.Context(), key, strings.NewReader("x"), ""); err == nil {
			t.Errorf("accepted Put %q", key)
		}
		if r, err := s.Get(t.Context(), key); err == nil {
			r.Close()
			t.Errorf("accepted Get %q", key)
		}
	}
}

func TestConcurrentWriters(t *testing.T) {
	t.Parallel()
	raceWrites(t, local(t, t.TempDir(), 100))
}

func raceWrites(t *testing.T, s storage.Storage) {
	t.Helper()
	const writers = 12
	ready := make(chan struct{})
	results := make(chan error, writers)
	for i := range writers {
		go func() {
			<-ready
			_, err := s.Put(t.Context(), key, strings.NewReader(strconv.Itoa(i)), "")
			results <- err
		}()
	}
	close(ready)
	wins := 0
	for range writers {
		if err := <-results; err == nil {
			wins++
		} else if !errors.Is(err, storage.ErrConflict) {
			t.Error(err)
		}
	}
	if wins != 1 {
		t.Errorf("got %d successful writers", wins)
	}
}

func TestDirectoryIsNotAnObject(t *testing.T) {
	t.Parallel()
	s := local(t, t.TempDir(), 100)
	if _, err := s.Put(t.Context(), "parent/key", strings.NewReader("x"), ""); err != nil {
		t.Fatal(err)
	}
	if r, err := s.Get(t.Context(), "parent"); !errors.Is(err, storage.ErrNotFound) {
		if r != nil {
			r.Close()
		}
		t.Errorf("got %v", err)
	}
	if _, err := s.Put(t.Context(), "parent", strings.NewReader("x"), ""); !errors.Is(err, storage.ErrConflict) {
		t.Errorf("got %v", err)
	}
}

func local(t *testing.T, dir string, maxBytes int64) storage.Storage {
	t.Helper()
	s, err := storage.New(t.Context(), config.Uploads{Driver: config.UploadsDriverFilesystem, FilesystemOptions: config.FilesystemOptions{Directory: dir}, MaxBytes: maxBytes})
	if err != nil {
		t.Fatal(err)
	}
	return s
}

func TestCreateRoot(t *testing.T) {
	t.Parallel()
	s := local(t, t.TempDir()+"/new", 3)
	if _, err := s.Put(t.Context(), "item", strings.NewReader(payload), ""); err != nil {
		t.Fatal(err)
	}
	if _, err := storage.New(t.Context(), config.Uploads{}); err == nil {
		t.Fatal("unknown driver accepted")
	}
}
