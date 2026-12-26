// Package storage stores immutable objects by key.
package storage

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strings"

	"github.com/USA-RedDragon/trainsink/internal/config"
)

var (
	ErrConflict = errors.New("object already exists with different content")
	ErrChecksum = errors.New("object checksum mismatch")
	ErrTooLarge = errors.New("object exceeds size limit")
	ErrNotFound = errors.New("object not found")
)

type Storage interface {
	URI(key string) string
	Put(ctx context.Context, key string, body io.Reader, expectedHex string) (Object, error)
	Get(ctx context.Context, key string) (io.ReadCloser, error)
}

type Object struct {
	URI    string
	SHA256 string
	Bytes  int64
}

// New opens the configured upload backend.
func New(ctx context.Context, c config.Uploads) (Storage, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	switch c.Driver {
	case config.UploadsDriverFilesystem:
		if c.FilesystemOptions.Directory == "" {
			return nil, errors.New("missing uploads directory")
		}
		dir, err := filepath.Abs(c.FilesystemOptions.Directory)
		if err != nil {
			return nil, err
		}
		if err = os.MkdirAll(dir, 0750); err != nil {
			return nil, err
		}
		return filesystem{dir: dir, max: c.MaxBytes, spare: make(spares, 1)}, nil
	case config.UploadsDriverS3:
		return newS3(ctx, c)
	default:
		return nil, fmt.Errorf("unknown uploads driver %q", c.Driver)
	}
}

const bufferSize = 64 << 10
const defaultPartSize = 16 << 20

type spares chan []byte

func (p spares) get(size int64) []byte {
	if size == bufferSize || size == defaultPartSize {
		select {
		case buf := <-p:
			if int64(cap(buf)) == size {
				return buf[:size]
			}
		default:
		}
	}
	return make([]byte, size)
}

func (p spares) put(buf []byte) {
	if cap(buf) != bufferSize && cap(buf) != defaultPartSize {
		return
	}
	select {
	case p <- buf[:cap(buf)]:
	default:
	}
}

// transfer reuses one buffer. consume must finish with each part before returning.
func (p spares) transfer(ctx context.Context, body io.Reader, maxBytes, partSize int64, expected string, consume func([]byte) error) (Object, error) {
	var buf []byte
	defer func() { p.put(buf) }()
	return transferParts(ctx, body, maxBytes, partSize, expected, func(size int64) []byte {
		if buf == nil {
			buf = p.get(size)
		}
		return buf
	}, consume)
}

// transferParts reads and hashes in order. Each buffer belongs to consume until it releases it for reuse.
func transferParts(ctx context.Context, body io.Reader, maxBytes, partSize int64, expected string, acquire func(int64) []byte, consume func([]byte) error) (Object, error) {
	if maxBytes > 0 && maxBytes < partSize {
		partSize = maxBytes + 1
	}
	hash := sha256.New()
	var size int64
	for {
		if err := ctx.Err(); err != nil {
			return Object{}, err
		}
		buf := acquire(partSize)
		if err := ctx.Err(); err != nil {
			return Object{}, err
		}
		part := buf
		if maxBytes > 0 && maxBytes-size < partSize {
			part = buf[:maxBytes-size+1]
		}
		n, eof, err := readPart(ctx, body, part)
		if err != nil {
			return Object{}, err
		}
		size += int64(n)
		if maxBytes > 0 && size > maxBytes {
			return Object{}, ErrTooLarge
		}
		if n > 0 || size == 0 {
			if saveErr := consume(part[:n]); saveErr != nil {
				return Object{}, saveErr
			}
			// The uploader and digest can read the same immutable part in
			// parallel. Only this loop reacquires and overwrites its buffer.
			hash.Write(part[:n])
		}
		if eof {
			break
		}
	}
	digest := hex.EncodeToString(hash.Sum(nil))
	if expected != "" && !strings.EqualFold(digest, expected) {
		return Object{}, ErrChecksum
	}
	if err := ctx.Err(); err != nil {
		return Object{}, err
	}
	return Object{SHA256: digest, Bytes: size}, nil
}

// io.ReadFull would turn a disconnected request into a valid short final part.
func readPart(ctx context.Context, r io.Reader, buf []byte) (int, bool, error) {
	n := 0
	for n < len(buf) {
		if err := ctx.Err(); err != nil {
			return n, false, err
		}
		m, err := r.Read(buf[n:])
		n += m
		if err == io.EOF {
			return n, true, nil
		}
		if err != nil {
			return n, false, err
		}
	}
	return n, false, nil
}

func compare(ctx context.Context, s Storage, key string, obj Object) (Object, error) {
	r, err := s.Get(ctx, key)
	if errors.Is(err, ErrNotFound) {
		return Object{}, ErrConflict
	}
	if err != nil {
		return Object{}, err
	}
	defer r.Close()
	old, err := spares(nil).transfer(ctx, r, max(1, obj.Bytes), bufferSize, "", func([]byte) error { return nil })
	if errors.Is(err, ErrTooLarge) {
		return Object{}, ErrConflict
	}
	if err != nil {
		return Object{}, err
	}
	if old.SHA256 != obj.SHA256 || old.Bytes != obj.Bytes {
		return Object{}, ErrConflict
	}
	return obj, nil
}

func validKey(key string) bool {
	return fs.ValidPath(key) && key != "." && !strings.ContainsAny(key, "\\\x00") && !strings.Contains("/"+key, "/.upload-")
}
