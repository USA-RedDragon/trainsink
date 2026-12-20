package store

import (
	"bytes"
	"context"
	"encoding/json/v2"
	"slices"

	"github.com/USA-RedDragon/trainsink/internal/store/model"
	"github.com/USA-RedDragon/trainsink/internal/store/query"
	"gorm.io/gen/field"
	"gorm.io/gorm/clause"
)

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

func writeItem(ctx context.Context, q *query.Query, id int32, catalog map[string]int16, item Iteration) (int64, error) {
	if a := item.Artifact; a != nil {
		meta, err := json.Marshal(a.Meta)
		if err != nil {
			return 0, err
		}
		row := model.Artifact{RunID: id, Step: *item.Step, Kind: a.Kind, URI: a.URI, Bytes: *a.Bytes, SHA256: a.SHA256, Meta: meta}
		f := q.Artifact
		existing, err := f.WithContext(ctx).Where(f.RunID.Eq(id), f.Step.Eq(row.Step), f.Kind.Eq(row.Kind), f.URI.Eq(row.URI)).Limit(1).Find()
		if err != nil {
			return 0, err
		}
		if len(existing) == 1 && existing[0].SHA256 == row.SHA256 && existing[0].Bytes == row.Bytes && bytes.Equal(existing[0].Meta, meta) {
			return 0, nil
		}
		upsert := conflict([]field.Expr{f.RunID, f.Step, f.Kind, f.URI}, f.Bytes, f.SHA256, f.Meta)
		return 0, q.Artifact.WithContext(ctx).Clauses(upsert).Create(&row)
	}
	for _, e := range item.Evals {
		details, err := json.Marshal(e.Details)
		if err != nil {
			return 0, err
		}
		row := model.Eval{RunID: id, Step: *item.Step, Name: e.Name, Value: *e.Value, Lo: e.Lo, Hi: e.Hi, N: e.N, Details: details}
		f := q.Eval
		upsert := conflict([]field.Expr{f.RunID, f.Step, f.Name}, f.Value, f.Lo, f.Hi, f.N, f.Details)
		if err = q.Eval.WithContext(ctx).Clauses(upsert).Create(&row); err != nil {
			return 0, err
		}
	}
	if len(item.Metrics) == 0 {
		return 0, nil
	}
	return writePoints(ctx, q, id, *item.Step, catalog, item.Metrics)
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
		rows, err := p.WithContext(ctx).Where(p.RunID.Eq(id), p.Step.Eq(step), p.MetricID.In(batch...)).Find()
		if err != nil {
			return 0, err
		}
		for _, row := range rows {
			if wanted[row.MetricID] == row.Value {
				delete(wanted, row.MetricID)
			}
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
	return int64(len(changes)), p.WithContext(ctx).Clauses(upsert).CreateInBatches(changes, batchSize)
}
