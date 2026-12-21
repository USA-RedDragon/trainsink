// Package store writes training iterations in a single transaction.
package store

import (
	"context"
	"database/sql"
	"encoding/json/jsontext"
	"encoding/json/v2"
	"errors"
	"maps"
	"slices"
	"strings"
	"sync/atomic"
	"time"

	"github.com/USA-RedDragon/trainsink/internal/config"
	"github.com/USA-RedDragon/trainsink/internal/store/model"
	"github.com/USA-RedDragon/trainsink/internal/store/query"
	"github.com/go-sql-driver/mysql"
	"github.com/jackc/pgx/v5/pgconn"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

//go:generate go run ./gen

// Run describes the metadata recorded on the first write.
type Run struct {
	Name   string                    `json:"name"`
	Group  *string                   `json:"group"`
	Host   *string                   `json:"host"`
	Params map[string]jsontext.Value `json:"params"`
	Tags   []string                  `json:"tags"`
}

// Iteration contains observations at one trainer step.
type Iteration struct {
	Run      Run                 `json:"run"`
	Step     *int64              `json:"step"`
	Metrics  map[string]*float64 `json:"metrics"`
	Evals    []Eval              `json:"evals"`
	Artifact *Artifact           `json:"-"`
}

// Eval is a named result.
type Eval struct {
	Name    string                    `json:"name"`
	Value   *float64                  `json:"value"`
	Lo      *float64                  `json:"lo"`
	Hi      *float64                  `json:"hi"`
	N       *int32                    `json:"n"`
	Details map[string]jsontext.Value `json:"details"`
}

// Artifact references an object already uploaded by a trainer.
type Artifact struct {
	Kind   string                    `json:"kind"`
	URI    string                    `json:"uri"`
	SHA256 string                    `json:"sha256"`
	Bytes  *int64                    `json:"bytes"`
	Meta   map[string]jsontext.Value `json:"meta"`
}

var (
	ErrSchema       = errors.New("missing or outdated schema (runs.last_point_at and version 5 required)")
	ErrCatalogFull  = errors.New("metric catalog full")
	ErrAmbiguousRun = errors.New("ambiguous run name")
	ErrInvalidValue = errors.New("invalid value")
)

func collect(items []Iteration) (map[string]Run, []string) {
	runs := make(map[string]Run)
	metrics := make(map[string]struct{})
	for _, item := range items {
		run := item.Run
		run.Params = maps.Clone(run.Params)
		if old, ok := runs[run.Name]; ok {
			if run.Group == nil {
				run.Group = old.Group
			}
			if run.Tags == nil {
				run.Tags = old.Tags
			}
			if run.Host == nil {
				run.Host = old.Host
			}
			if old.Params != nil {
				maps.Copy(old.Params, run.Params)
				run.Params = old.Params
			}
		}
		runs[run.Name] = run
		for name := range item.Metrics {
			metrics[name] = struct{}{}
		}
	}
	return runs, slices.Collect(maps.Keys(metrics))
}

type database struct {
	q        *query.Query
	pool     *sql.DB
	driver   config.DatabaseDriver
	verified atomic.Bool
	catalog  atomic.Pointer[map[string]int16]
}

func (d *database) Close() { _ = d.pool.Close() }

func (d *database) Ready(ctx context.Context) error {
	err := d.checkSchema(ctx)
	if pg, ok := errors.AsType[*pgconn.PgError](err); ok && (pg.Code == "42P01" || pg.Code == "42703") {
		return ErrSchema
	}
	if my, ok := errors.AsType[*mysql.MySQLError](err); ok && (my.Number == 1146 || my.Number == 1054) {
		return ErrSchema
	}
	if err != nil && d.driver == config.DatabaseDriverSQLite && (strings.Contains(err.Error(), "no such table") || strings.Contains(err.Error(), "no such column")) {
		return ErrSchema
	}
	return err
}

func (d *database) checkSchema(ctx context.Context) error {
	q := d.q
	if _, err := q.Run.WithContext(ctx).Select(q.Run.LastPointAt, q.Run.GroupName).Limit(0).Find(); err != nil {
		return err
	}
	if _, err := q.Eval.WithContext(ctx).Select(q.Eval.Name, q.Eval.Value, q.Eval.N).Limit(0).Find(); err != nil {
		return err
	}
	if d.driver == config.DatabaseDriverPostgres {
		ok, err := q.Run.WithContext(ctx).CurrentSchema()
		if err == nil && !ok {
			return ErrSchema
		}
		return err
	}
	return checkVersion(q.SchemaVersion.WithContext(ctx).Where(q.SchemaVersion.ID.Eq(1)))
}

func checkVersion(v query.ISchemaVersionDo) error {
	row, err := v.Take()
	if errors.Is(err, gorm.ErrRecordNotFound) || (err == nil && row.Version != 5) {
		return ErrSchema
	}
	return err
}

func (d *database) Write(ctx context.Context, items []Iteration) (int64, error) {
	if !d.verified.Load() {
		if err := d.Ready(ctx); err != nil {
			return 0, err
		}
		d.verified.Store(true)
	}
	var count int64
	var fresh map[string]int16
	err := d.q.UnderlyingDB().WithContext(ctx).Transaction(func(db *gorm.DB) error {
		tx := d.q.ForWrite(db)
		runs, names := collect(items)
		ids, err := d.resolveRuns(ctx, tx, runs)
		if err != nil {
			return err
		}
		catalog := d.cached(names)
		if catalog == nil && len(names) != 0 {
			catalog, err = d.register(ctx, tx, names)
			if err != nil {
				return err
			}
			fresh = catalog
		}
		changed := make(map[int32]bool)
		for remaining := items; len(remaining) > 0; {
			group := recordGroup(remaining)
			remaining = remaining[len(group):]
			n, err := writeGroup(ctx, tx, ids, catalog, group)
			if err != nil {
				return err
			}
			if n > 0 {
				changed[ids[group[0].Run.Name]] = true
				count += n
			}
		}
		if len(changed) > 0 {
			now := time.Now().UTC()
			r := tx.Run
			_, err = r.WithContext(ctx).Where(r.ID.In(slices.Collect(maps.Keys(changed))...)).Where(r.WithContext(ctx).Where(r.LastPointAt.IsNull()).Or(r.LastPointAt.Lt(now))).Update(r.LastPointAt, now)
		}
		return err
	})
	if pg, ok := errors.AsType[*pgconn.PgError](err); ok && strings.HasPrefix(pg.Code, "22") {
		return 0, ErrInvalidValue
	}
	if my, ok := errors.AsType[*mysql.MySQLError](err); ok && my.Number == 1406 {
		return 0, ErrInvalidValue
	}
	if err != nil {
		return 0, err
	}
	if fresh != nil {
		d.catalog.Store(&fresh)
	}
	return count, nil
}

func (d *database) resolveRuns(ctx context.Context, tx *query.Query, runs map[string]Run) (map[string]int32, error) {
	if d.driver == config.DatabaseDriverMySQL {
		v := tx.SchemaVersion
		if err := checkVersion(v.WithContext(ctx).Clauses(clause.Locking{Strength: "UPDATE"}).Where(v.ID.Eq(1))); err != nil {
			return nil, err
		}
	}
	ids := make(map[string]int32, len(runs))
	for _, name := range slices.Sorted(maps.Keys(runs)) {
		if d.driver == config.DatabaseDriverPostgres {
			if err := tx.Run.WithContext(ctx).LockName(name); err != nil {
				return nil, err
			}
		}
		id, err := resolve(ctx, tx, runs[name])
		if err != nil {
			return nil, err
		}
		ids[name] = id
	}
	return ids, nil
}

func resolve(ctx context.Context, tx *query.Query, in Run) (int32, error) {
	r := tx.Run
	rows, err := r.WithContext(ctx).Where(r.Name.Eq(in.Name)).Limit(2).Find()
	if err != nil {
		return 0, err
	}
	if len(rows) > 1 {
		return 0, ErrAmbiguousRun
	}
	if len(rows) == 0 {
		now := time.Now().UTC()
		params, err := json.Marshal(in.Params)
		if err != nil {
			return 0, err
		}
		row := model.Run{Name: in.Name, Host: in.Host, GroupName: in.Group, Started: &now, Params: params, Tags: append(model.Tags{}, in.Tags...)}
		err = r.WithContext(ctx).Create(&row)
		return row.ID, err
	}
	row := rows[0]
	if in.Group == nil && in.Host == nil && in.Tags == nil && len(in.Params) == 0 {
		return row.ID, nil
	}
	before := *row
	if in.Group != nil {
		row.GroupName = in.Group
	}
	if in.Host != nil {
		row.Host = in.Host
	}
	if in.Tags != nil {
		row.Tags = in.Tags
	}
	if len(in.Params) > 0 {
		var params map[string]jsontext.Value
		if err = json.Unmarshal(row.Params, &params); err != nil {
			return 0, err
		}
		maps.Copy(params, in.Params)
		row.Params, err = json.Marshal(params)
		if err != nil {
			return 0, err
		}
	}
	if sameString(before.GroupName, row.GroupName) && sameString(before.Host, row.Host) &&
		slices.Equal(before.Tags, row.Tags) && sameJSON(before.Params, row.Params) {
		return row.ID, nil
	}
	_, err = r.WithContext(ctx).Where(r.ID.Eq(row.ID)).Select(r.GroupName, r.Host, r.Params, r.Tags).Updates(row)
	return row.ID, err
}
