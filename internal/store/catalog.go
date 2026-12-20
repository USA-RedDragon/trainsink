package store

import (
	"context"
	"math"
	"slices"

	"github.com/USA-RedDragon/trainsink/internal/config"
	"github.com/USA-RedDragon/trainsink/internal/store/model"
	"github.com/USA-RedDragon/trainsink/internal/store/query"
)

const batchSize = 500

func lookup(ctx context.Context, q *query.Query, names []string) (map[string]int16, error) {
	ids := make(map[string]int16, len(names))
	for batch := range slices.Chunk(names, batchSize) {
		rows, err := q.Metric.WithContext(ctx).Where(q.Metric.Name.In(batch...)).Find()
		if err != nil {
			return nil, err
		}
		for _, row := range rows {
			ids[row.Name] = row.ID
		}
	}
	return ids, nil
}

func (d *database) register(ctx context.Context, q *query.Query, names []string) (map[string]int16, error) {
	if len(names) > math.MaxUint16+1 {
		return nil, ErrCatalogFull
	}
	ids, err := lookup(ctx, q, names)
	if err != nil || len(ids) == len(names) {
		return ids, err
	}
	pg := d.driver == config.DatabaseDriverPostgres
	if pg {
		if err = q.Metric.WithContext(ctx).LockCatalog(); err != nil {
			return nil, err
		}
		ids, err = lookup(ctx, q, names)
		if err != nil || len(ids) == len(names) {
			return ids, err
		}
	}
	var floor int64
	if pg {
		floor, err = q.Metric.WithContext(ctx).SequenceFloor()
		if err != nil {
			return nil, err
		}
	}
	rows, err := q.Metric.WithContext(ctx).Order(q.Metric.ID.Desc()).Limit(1).Find()
	if err != nil {
		return nil, err
	}
	if len(rows) > 0 {
		floor = max(floor, int64(rows[0].ID))
	}
	if int64(len(names)-len(ids)) > math.MaxInt16-floor {
		return nil, ErrCatalogFull
	}
	additions := make([]*model.Metric, 0, len(names)-len(ids))
	for _, name := range names {
		if _, ok := ids[name]; ok {
			continue
		}
		floor++
		if floor < 1 || floor > math.MaxInt16 {
			return nil, ErrCatalogFull
		}
		ids[name] = int16(floor)
		additions = append(additions, &model.Metric{ID: ids[name], Name: name})
	}
	if err = q.Metric.WithContext(ctx).CreateInBatches(additions, batchSize); err != nil {
		return nil, err
	}
	if pg {
		err = q.Metric.WithContext(ctx).SyncSequence()
	}
	return ids, err
}
