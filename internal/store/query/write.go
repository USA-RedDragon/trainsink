package query

import (
	"github.com/USA-RedDragon/trainsink/internal/store/model"
	"gorm.io/gorm"
)

// ForWrite reuses the generated column descriptors and binds private models
// to a transaction. A plain Gen transaction clone shares mutable models, while
// ReplaceDB alone loses the model metadata required by column updates.
func (q *Query) ForWrite(tx *gorm.DB) *Query {
	w := q.ReplaceDB(tx)
	w.Artifact.artifactDo.UseModel(&model.Artifact{})
	w.Eval.evalDo.UseModel(&model.Eval{})
	w.Metric.metricDo.UseModel(&model.Metric{})
	w.Point.pointDo.UseModel(&model.Point{})
	w.Run.runDo.UseModel(&model.Run{})
	w.SchemaVersion.schemaVersionDo.UseModel(&model.SchemaVersion{})
	return w
}
