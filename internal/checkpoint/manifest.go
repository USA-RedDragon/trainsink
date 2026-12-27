package checkpoint

import (
	"encoding/json/jsontext"
	"encoding/json/v2"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
)

const statsFile = "RUNNING_STATS.json"

type counters struct {
	Steps      *int64  `json:"total_timesteps"`
	Iterations *uint64 `json:"total_iterations"`
}

func (c counters) valid(step int64) bool {
	return c.Steps != nil && *c.Steps == step && c.Iterations != nil
}

func readMetadata(root *os.Root, name string, dst any) error {
	f, err := root.Open(name)
	if err != nil {
		return err
	}
	defer f.Close()
	if json.UnmarshalRead(f, dst) != nil {
		return fmt.Errorf("%w: malformed %s", ErrInvalid, name)
	}
	return nil
}

func validate(root *os.Root, sizes map[string]int64, step int64) error {
	var files map[string]jsontext.Value
	if err := readMetadata(root, marker, &files); err != nil {
		return err
	}
	var stats, saved counters
	if err := readMetadata(root, statsFile, &stats); err != nil {
		return err
	}
	if !stats.valid(step) || json.Unmarshal(files[statsFile], &saved) != nil || !saved.valid(step) || *stats.Iterations != *saved.Iterations {
		return fmt.Errorf("%w: training counters do not match", ErrInvalid)
	}
	delete(files, statsFile)
	if len(files) == 0 {
		return fmt.Errorf("%w: empty manifest", ErrInvalid)
	}
	for name, value := range files {
		var want int64
		size, ok := sizes[name]
		if !ok || value.Kind() != '0' || json.Unmarshal(value, &want) != nil || size != want {
			return fmt.Errorf("%w: manifest file missing or wrong size", ErrInvalid)
		}
	}
	return nil
}

type entry struct {
	name string
	info fs.FileInfo
}

func inspect(root *os.Root, step int64) ([]entry, error) {
	var entries []entry
	var last entry
	sizes := make(map[string]int64)
	err := fs.WalkDir(root.FS(), ".", func(name string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() {
			return nil
		}
		info, err := d.Info()
		if err != nil {
			return err
		}
		if !info.Mode().IsRegular() || len(wireName(name)) > 255 {
			return fmt.Errorf("%w: unsafe checkpoint entry", ErrInvalid)
		}
		if name == marker {
			last = entry{name, info}
		} else {
			sizes[name] = info.Size()
			entries = append(entries, entry{filepath.FromSlash(name), info})
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	if err := validate(root, sizes, step); err != nil {
		return nil, err
	}
	return append(entries, last), nil
}
