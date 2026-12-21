package store

import (
	"context"
	"encoding/json/v2"
	"slices"

	"github.com/USA-RedDragon/trainsink/internal/store/model"
	"github.com/USA-RedDragon/trainsink/internal/store/query"
	"gorm.io/gen/field"
	"gorm.io/gorm/clause"
)

// Keep eight-column inserts below 1,000 binds on SQLite.
const recordLimit = 120

func conflict(keys []field.Expr, values ...field.Expr) clause.OnConflict {
	columns := make([]clause.Column, len(keys))
	for i, name := range keys {
		columns[i].Name = name.ColumnName().String()
	}
	names := make([]string, len(values))
	for i, v := range values {
		names[i] = v.ColumnName().String()
	}
	return clause.OnConflict{Columns: columns, DoUpdates: clause.AssignmentColumns(names)}
}

// Combine adjacent records of the same kind. Iterations with metrics
// always stand alone, so writeGroup reports point changes for one run.
func recordGroup(items []Iteration) []Iteration {
	first := items[0]
	if len(first.Metrics) != 0 || (first.Artifact == nil && len(first.Evals) == 0) {
		return items[:1]
	}
	n := 1
	for n < len(items) && n < recordLimit {
		next := items[n]
		if len(next.Metrics) != 0 || (next.Artifact == nil) != (first.Artifact == nil) {
			break
		}
		n++
	}
	return items[:n]
}

func writeGroup(ctx context.Context, q *query.Query, ids map[string]int32, catalog map[string]int16, group []Iteration) (int64, error) {
	item := group[0]
	if item.Artifact != nil {
		return 0, writeArtifacts(ctx, q, ids, group)
	}
	if len(item.Evals) != 0 {
		if err := writeEvals(ctx, q, ids, group); err != nil {
			return 0, err
		}
	}
	if len(item.Metrics) == 0 {
		return 0, nil
	}
	return writePoints(ctx, q, ids[item.Run.Name], *item.Step, catalog, item.Metrics)
}

func writeArtifacts(ctx context.Context, q *query.Query, ids map[string]int32, items []Iteration) error {
	rows := make([]model.Artifact, len(items))
	for i, item := range items {
		a := item.Artifact
		meta, err := json.Marshal(a.Meta)
		if err != nil {
			return err
		}
		rows[i] = model.Artifact{RunID: ids[item.Run.Name], Step: *item.Step, Kind: a.Kind, URI: a.URI, Bytes: *a.Bytes, SHA256: a.SHA256, Meta: meta}
	}
	return upsertArtifacts(ctx, q, rows)
}

func writeEvals(ctx context.Context, q *query.Query, ids map[string]int32, items []Iteration) error {
	size := 0
	for _, item := range items {
		size += len(item.Evals)
	}
	rows := make([]model.Eval, 0, min(size, recordLimit))
	for _, item := range items {
		for _, e := range item.Evals {
			if len(rows) == recordLimit {
				if err := upsertEvals(ctx, q, rows); err != nil {
					return err
				}
				rows = rows[:0]
			}
			details, err := json.Marshal(e.Details)
			if err != nil {
				return err
			}
			rows = append(rows, model.Eval{RunID: ids[item.Run.Name], Step: *item.Step, Name: e.Name, Value: *e.Value, Lo: e.Lo, Hi: e.Hi, N: e.N, Details: details})
		}
	}
	return upsertEvals(ctx, q, rows)
}

// The run lock makes this comparison stable. MySQL counts updates twice and cannot filter its conflict clause.
func writePoints(ctx context.Context, q *query.Query, id int32, step int64, catalog map[string]int16, metrics map[string]*float64) (int64, error) {
	p := q.Point
	wanted := make(map[int16]float64, len(metrics))
	keys := make([]int16, 0, len(metrics))
	for name, value := range metrics {
		key := catalog[name]
		wanted[key] = *value
		keys = append(keys, key)
	}
	for batch := range slices.Chunk(keys, batchSize) {
		if err := removeUnchanged(ctx, q, id, step, batch, wanted); err != nil {
			return 0, err
		}
	}
	if len(wanted) == 0 {
		return 0, nil
	}
	changes := make([]*model.Point, 0, len(wanted))
	for key, value := range wanted {
		changes = append(changes, &model.Point{RunID: id, MetricID: key, Step: step, Value: value})
	}
	upsert := conflict([]field.Expr{p.MetricID, p.RunID, p.Step}, p.Value)
	// The SQLite driver scans the argument list for every bind. Keep
	// four-column inserts below the 2,000-parameter quadratic hot spot.
	limit := batchSize
	if len(changes) > 250 && q.UnderlyingDB().Name() == "sqlite" {
		limit = 250
	}
	return int64(len(changes)), p.WithContext(ctx).Clauses(upsert).CreateInBatches(changes, limit)
}

func removeUnchanged(ctx context.Context, q *query.Query, id int32, step int64, keys []int16, wanted map[int16]float64) error {
	p := q.Point
	rows, err := p.WithContext(ctx).Select(p.MetricID, p.Value).Where(p.RunID.Eq(id), p.Step.Eq(step), p.MetricID.In(keys...)).Rows()
	if err != nil {
		return err
	}
	defer rows.Close()
	var key int16
	var value float64
	for rows.Next() {
		if err := rows.Scan(&key, &value); err != nil {
			return err
		}
		if wanted[key] == value {
			delete(wanted, key)
		}
	}
	return rows.Err()
}
