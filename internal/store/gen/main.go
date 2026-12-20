// Command gen derives the query package from the store models without connecting to a database.
package main

import (
	"github.com/USA-RedDragon/trainsink/internal/store/model"
	"gorm.io/gen"
)

type runQuerier interface {
	// SELECT pg_advisory_xact_lock(hashtextextended(@name,0))
	LockName(name string) error
	// SELECT EXISTS(SELECT 1 FROM pg_catalog.pg_constraint WHERE conrelid=to_regclass('public.artifacts') AND conname='artifacts_uri_check') AND to_regprocedure('public.sync_metric_sequence()') IS NOT NULL AND EXISTS(SELECT 1 FROM pg_catalog.pg_trigger WHERE tgrelid=to_regclass('public.metrics') AND tgname='metrics_permanent' AND tgenabled IN ('O','A'))
	CurrentSchema() (bool, error)
}

type metricQuerier interface {
	// SELECT pg_advisory_xact_lock(194723,1)
	LockCatalog() error
	// SELECT last_value - CASE WHEN is_called THEN 0 ELSE 1 END FROM public.metrics_id_seq
	SequenceFloor() (int64, error)
	// SELECT public.sync_metric_sequence()
	SyncSequence() error
}

func main() {
	g := gen.NewGenerator(gen.Config{OutPath: "./query", Mode: gen.WithGeneric | gen.WithQueryInterface})
	g.ApplyBasic(model.Run{}, model.Metric{}, model.Point{}, model.Eval{}, model.Artifact{}, model.SchemaVersion{})
	g.ApplyInterface(func(runQuerier) {}, model.Run{})
	g.ApplyInterface(func(metricQuerier) {}, model.Metric{})
	g.Execute()
}
