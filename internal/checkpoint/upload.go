package checkpoint

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json/v2"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/USA-RedDragon/trainsink/internal/store"
	"github.com/USA-RedDragon/trainsink/internal/web"
)

const marker = "CHECKPOINT.json"

var (
	ErrTransfer = errors.New("checkpoint transfer failed")
	ErrIdentity = errors.New("checkpoint run identity mismatch")
	ErrInvalid  = errors.New("invalid checkpoint")
	ErrDigest   = errors.New("checkpoint checksum mismatch")
)

type client struct {
	http *http.Client
	cfg  *Config
}

func (c client) request(ctx context.Context, method, path string, body io.Reader, size int64, digest string) (*http.Response, error) {
	req, err := http.NewRequestWithContext(ctx, method, strings.TrimRight(c.cfg.URL, "/")+path, body)
	if err != nil {
		return nil, ErrConfiguration
	}
	req.Header.Set("Authorization", "Bearer "+c.cfg.Token)
	req.ContentLength = size
	if digest != "" {
		req.Header.Set("X-Content-SHA256", digest)
	}
	resp, err := c.http.Do(req)
	if err != nil {
		return nil, ErrTransfer
	}
	if resp.StatusCode != http.StatusOK {
		resp.Body.Close()
		return nil, fmt.Errorf("%w: %s HTTP %d", ErrTransfer, method, resp.StatusCode)
	}
	return resp, nil
}

func (c client) identify(ctx context.Context) error {
	resp, err := c.request(ctx, http.MethodGet, "/v1/checkpoints/"+c.cfg.Run, nil, 0, "")
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	var run store.CheckpointRun
	if json.UnmarshalRead(resp.Body, &run) != nil || run.Run != c.cfg.Run || run.RunID != c.cfg.RunID {
		return ErrIdentity
	}
	return nil
}

func (c client) send(ctx context.Context, root *os.Root, file entry) error {
	name := file.name
	current, err := root.Lstat(name)
	if err != nil || !current.Mode().IsRegular() || !os.SameFile(file.info, current) {
		return ErrInvalid
	}
	f, err := root.Open(name)
	if err != nil {
		return err
	}
	defer f.Close()
	opened, err := f.Stat()
	if err != nil || !os.SameFile(file.info, opened) || opened.Size() != file.info.Size() || !opened.ModTime().Equal(file.info.ModTime()) {
		return ErrInvalid
	}
	h := sha256.New()
	size, err := io.Copy(h, f)
	if err != nil {
		return err
	}
	digest := hex.EncodeToString(h.Sum(nil))
	path := fmt.Sprintf("/v1/artifacts/%s/checkpoint/%d/%s", c.cfg.Run, c.cfg.Step, wireName(filepath.ToSlash(name)))
	resp, err := c.request(ctx, http.MethodPut, path, io.NewSectionReader(f, 0, size), size, digest)
	if err != nil {
		return err
	}
	resp.Body.Close()
	if resp.Header.Get("X-Content-SHA256") != digest {
		return ErrDigest
	}
	resp, err = c.request(ctx, http.MethodGet, path, nil, 0, "")
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	h.Reset()
	n, err := io.Copy(h, resp.Body)
	if err != nil || n != size || hex.EncodeToString(h.Sum(nil)) != digest {
		return ErrDigest
	}
	return nil
}

func wireName(name string) string {
	if web.ValidSegment(name) && !strings.HasPrefix(name, "path-") {
		return name
	}
	return "path-" + hex.EncodeToString([]byte(name))
}

func Upload(ctx context.Context, cfg *Config) error {
	dir := filepath.Clean(cfg.Dir)
	info, err := os.Lstat(dir)
	if err != nil {
		return err
	}
	if !info.IsDir() {
		return ErrInvalid
	}
	root, err := os.OpenRoot(dir)
	if err != nil {
		return err
	}
	defer root.Close()
	entries, err := inspect(root, cfg.Step)
	if err != nil {
		return err
	}
	c := client{cfg: cfg, http: &http.Client{Timeout: time.Hour, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}}
	if err := c.identify(ctx); err != nil {
		return err
	}
	for _, file := range entries {
		if err := c.send(ctx, root, file); err != nil {
			return fmt.Errorf("upload %q: %w", file.name, err)
		}
	}
	return nil
}
