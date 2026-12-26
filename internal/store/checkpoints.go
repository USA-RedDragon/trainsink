package store

import (
	"context"
	"encoding/json/v2"
	"slices"
	"strings"
)

// CheckpointRun identifies the owner of a set of checkpoints.
type CheckpointRun struct {
	Run         string       `json:"run"`
	RunID       int32        `json:"run_id"`
	Group       string       `json:"group"`
	AimHash     *string      `json:"aim_hash"`
	Checkpoints []Checkpoint `json:"checkpoints"`
}

type Checkpoint struct {
	Step  int64            `json:"step"`
	Files []CheckpointFile `json:"files"`
}

type CheckpointFile struct {
	Name   string `json:"name"`
	Bytes  int64  `json:"bytes"`
	SHA256 string `json:"sha256"`
}

// CheckpointName returns the wire name only for files in the managed namespace.
type CheckpointName func(step int64, uri string) (string, bool)

func (d *database) Checkpoints(ctx context.Context, name string, match CheckpointName) (*CheckpointRun, error) {
	r := d.q.Run
	runs, err := r.WithContext(ctx).Select(r.ID, r.GroupName, r.AimHash, r.Params).Where(r.Name.Eq(name)).Limit(2).Find()
	if err != nil || len(runs) == 0 {
		return nil, err
	}
	if len(runs) > 1 {
		return nil, ErrAmbiguousRun
	}
	row := runs[0]
	result := &CheckpointRun{Run: name, RunID: row.ID, AimHash: row.AimHash}
	if row.AimHash == nil || *row.AimHash == "" {
		var params struct {
			AimHash string `json:"aim_hash"`
		}
		result.AimHash = nil
		if json.Unmarshal(row.Params, &params) == nil && params.AimHash != "" {
			result.AimHash = &params.AimHash
		}
	}
	if row.GroupName != nil {
		result.Group = *row.GroupName
	}
	if err := d.listFiles(ctx, result, match); err != nil {
		return nil, err
	}
	return result, nil
}

func (d *database) listFiles(ctx context.Context, result *CheckpointRun, match CheckpointName) error {
	a := d.q.Artifact
	rows, err := a.WithContext(ctx).Select(a.Step, a.URI, a.Bytes, a.SHA256).
		Where(a.RunID.Eq(result.RunID), a.Kind.Eq("checkpoint")).Order(a.Step).Rows()
	if err != nil {
		return err
	}
	defer rows.Close()
	var current Checkpoint
	for rows.Next() {
		var step int64
		var uri string
		var file CheckpointFile
		if err := rows.Scan(&step, &uri, &file.Bytes, &file.SHA256); err != nil {
			return err
		}
		name, ok := match(step, uri)
		if !ok {
			continue
		}
		if current.Step != step {
			result.addCommitted(current)
			current = Checkpoint{Step: step}
		}
		file.Name = name
		current.Files = append(current.Files, file)
	}
	result.addCommitted(current)
	return rows.Err()
}

func (r *CheckpointRun) addCommitted(c Checkpoint) {
	if slices.ContainsFunc(c.Files, func(f CheckpointFile) bool { return f.Name == "CHECKPOINT.json" }) {
		slices.SortFunc(c.Files, func(a, b CheckpointFile) int { return strings.Compare(a.Name, b.Name) })
		r.Checkpoints = append(r.Checkpoints, c)
	}
}
