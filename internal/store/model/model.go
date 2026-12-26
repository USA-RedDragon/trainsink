// Package model maps the tables managed by the SQL migrations.
package model

import (
	"context"
	"encoding/json/jsontext"
	"encoding/json/v2"
	"time"

	"github.com/lib/pq"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

// Tags keeps the existing PostgreSQL array while other drivers store JSON.
type Tags []string

func (t *Tags) Scan(src any) error {
	var raw []byte
	switch v := src.(type) {
	case string:
		raw = []byte(v)
	case []byte:
		raw = v
	}
	if len(raw) > 0 && raw[0] == '{' {
		return (*pq.StringArray)(t).Scan(src)
	}
	return json.Unmarshal(raw, t)
}

func (t Tags) GormValue(_ context.Context, db *gorm.DB) clause.Expr {
	if db.Name() == "postgres" {
		return gorm.Expr("?", pq.StringArray(t))
	}
	data, err := json.Marshal(t)
	if err != nil {
		_ = db.AddError(err)
	}
	return gorm.Expr("?", string(data))
}

type Run struct {
	ID          int32
	Name        string
	GroupName   *string
	Host        *string
	Started     *time.Time
	Params      jsontext.Value `gorm:"serializer:json"`
	Tags        Tags           `gorm:"type:text"`
	LastPointAt *time.Time
	AimHash     *string `gorm:"column:aim_hash;->"`
}

type Metric struct {
	ID   int16 `gorm:"primaryKey;autoIncrement:false"`
	Name string
}

type Point struct {
	RunID    int32
	MetricID int16
	Step     int64
	Value    float64
}

type Eval struct {
	RunID   int32
	Step    int64
	Name    string
	Value   float64
	Lo      *float64
	Hi      *float64
	N       *int32
	Details jsontext.Value `gorm:"serializer:json"`
}

type Artifact struct {
	RunID  int32
	Step   int64
	Kind   string
	URI    string
	SHA256 string `gorm:"column:sha256"`
	Bytes  int64
	Meta   jsontext.Value `gorm:"serializer:json"`
}

type SchemaVersion struct {
	ID      int
	Version int
}

func (SchemaVersion) TableName() string { return "schema_version" }
