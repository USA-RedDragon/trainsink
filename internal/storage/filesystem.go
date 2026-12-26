package storage

import (
	"context"
	"crypto/rand"
	"errors"
	"io"
	"io/fs"
	"net/url"
	"os"
	"path/filepath"
)

type filesystem struct {
	spare spares
	dir   string
	max   int64
}

func (s filesystem) URI(key string) string {
	return (&url.URL{Scheme: "file", Path: filepath.Join(s.dir, key)}).String()
}

func (s filesystem) Get(ctx context.Context, key string) (io.ReadCloser, error) {
	if !validKey(key) {
		return nil, fs.ErrInvalid
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	file, err := os.OpenInRoot(s.dir, key)
	if errors.Is(err, os.ErrNotExist) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	info, err := file.Stat()
	if err != nil {
		file.Close()
		return nil, err
	}
	if !info.Mode().IsRegular() {
		file.Close()
		return nil, ErrNotFound
	}
	return file, nil
}

func (s filesystem) Put(ctx context.Context, key string, body io.Reader, expectedHex string) (Object, error) {
	if !validKey(key) {
		return Object{}, fs.ErrInvalid
	}
	root, err := os.OpenRoot(s.dir)
	if err != nil {
		return Object{}, err
	}
	defer root.Close()
	dir, name := filepath.Dir(key), filepath.Base(key)
	if err = root.MkdirAll(dir, 0750); err != nil {
		return Object{}, err
	}
	parent, err := root.OpenRoot(dir)
	if err != nil {
		return Object{}, err
	}
	defer parent.Close()
	tmp := ".upload-" + rand.Text()
	file, err := parent.OpenFile(tmp, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
	if err != nil {
		return Object{}, err
	}
	defer func() { _ = parent.Remove(tmp) }()
	obj, err := s.spare.transfer(ctx, body, s.max, bufferSize, expectedHex, func(part []byte) error {
		_, err := file.Write(part)
		return err
	})
	if err == nil {
		err = file.Sync()
	}
	if err = errors.Join(err, file.Close()); err != nil {
		return Object{}, err
	}
	if err := ctx.Err(); err != nil {
		return Object{}, err
	}
	obj.URI = s.URI(key)
	err = publish(parent, tmp, name)
	if errors.Is(err, os.ErrExist) {
		return compare(ctx, s, key, obj)
	}
	if err != nil {
		return Object{}, err
	}
	return obj, nil
}
