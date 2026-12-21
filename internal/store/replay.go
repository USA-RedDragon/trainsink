package store

import (
	"bytes"
	"context"
	"database/sql"
	"database/sql/driver"
	"encoding/json/jsontext"
	"errors"
	"fmt"
	"io"
	"strconv"
	"strings"

	"github.com/USA-RedDragon/trainsink/internal/config"
	"github.com/USA-RedDragon/trainsink/internal/store/model"
	"github.com/USA-RedDragon/trainsink/internal/store/query"
	sqlite "github.com/glebarez/go-sqlite"
	"gorm.io/gen/field"
	"gorm.io/gorm/clause"
)

// The driver installs functions on new connections only. Register once
// before any pools can open, not concurrently with a driver.Open call.
func init() { //nolint:gochecknoinits // Registration mutates the driver's global function map.
	sqlite.MustRegisterDeterministicScalarFunction("trainsink_same_json", 2, func(_ *sqlite.FunctionContext, args []driver.Value) (driver.Value, error) {
		a, okA := args[0].(string)
		b, okB := args[1].(string)
		return okA && okB && sameJSON(jsontext.Value(a), jsontext.Value(b)), nil
	})
}

// PostgreSQL compares jsonb natively. SQLite json() removes whitespace
// but preserves key order and numeric spelling. Only call Go if the compact
// texts differ. MySQL has no DO UPDATE WHERE, so keep its locked comparison.
func upsertEvals(ctx context.Context, q *query.Query, rows []model.Eval) error {
	f := q.Eval
	upsert := conflict([]field.Expr{f.RunID, f.Step, f.Name}, f.Value, f.Lo, f.Hi, f.N, f.Details)
	switch dialect := config.DatabaseDriver(q.UnderlyingDB().Name()); dialect {
	case config.DatabaseDriverPostgres:
		upsert.Where = changed(`(evals.value,evals.lo,evals.hi,evals.n,evals.details) IS DISTINCT FROM (excluded.value,excluded.lo,excluded.hi,excluded.n,excluded.details)`)
		type key struct {
			run  int32
			step int64
			name string
		}
		return createDistinct(rows, func(r *model.Eval) key { return key{r.RunID, r.Step, r.Name} }, func(batch []*model.Eval) error {
			return f.WithContext(ctx).Clauses(upsert).Create(batch...)
		})
	case config.DatabaseDriverSQLite:
		upsert.Where = changed(`(value,lo,hi,n) IS NOT (excluded.value,excluded.lo,excluded.hi,excluded.n)
			OR (json(details) IS NOT json(excluded.details) AND NOT trainsink_same_json(details,excluded.details))`)
		return f.WithContext(ctx).Clauses(upsert).Create(pointers(rows)...)
	case config.DatabaseDriverMySQL:
		for i := range rows {
			row := &rows[i]
			lookup := f.WithContext(ctx).Select(f.Details).Where(f.RunID.Eq(row.RunID), f.Step.Eq(row.Step), f.Name.Eq(row.Name)).
				Where(field.NewUnsafeFieldRaw(`value <=> ? AND lo <=> ? AND hi <=> ? AND n <=> ?`, row.Value, row.Lo, row.Hi, row.N))
			same, err := matchesJSON(lookup.Row(), row.Details)
			if err != nil {
				return err
			}
			if !same {
				if err := f.WithContext(ctx).Clauses(upsert).Create(row); err != nil {
					return err
				}
			}
		}
		return nil
	default:
		return fmt.Errorf("unsupported database driver: %s", dialect)
	}
}

func upsertArtifacts(ctx context.Context, q *query.Query, rows []model.Artifact) error {
	f := q.Artifact
	upsert := conflict([]field.Expr{f.RunID, f.Step, f.Kind, f.URI}, f.Bytes, f.SHA256, f.Meta)
	switch dialect := config.DatabaseDriver(q.UnderlyingDB().Name()); dialect {
	case config.DatabaseDriverPostgres:
		upsert.Where = changed(`(artifacts.bytes,artifacts.sha256,artifacts.meta) IS DISTINCT FROM (excluded.bytes,excluded.sha256,excluded.meta)`)
		type key struct {
			run  int32
			step int64
			kind string
			uri  string
		}
		return createDistinct(rows, func(r *model.Artifact) key { return key{r.RunID, r.Step, r.Kind, r.URI} }, func(batch []*model.Artifact) error {
			return f.WithContext(ctx).Clauses(upsert).Create(batch...)
		})
	case config.DatabaseDriverSQLite:
		upsert.Where = changed(`(bytes,sha256) IS NOT (excluded.bytes,excluded.sha256)
			OR (json(meta) IS NOT json(excluded.meta) AND NOT trainsink_same_json(meta,excluded.meta))`)
		return f.WithContext(ctx).Clauses(upsert).Create(pointers(rows)...)
	case config.DatabaseDriverMySQL:
		for i := range rows {
			row := &rows[i]
			lookup := f.WithContext(ctx).Select(f.Meta).Where(f.RunID.Eq(row.RunID), f.Step.Eq(row.Step), f.Kind.Eq(row.Kind), f.URI.Eq(row.URI)).
				Where(field.NewUnsafeFieldRaw(`bytes <=> ? AND sha256 <=> ?`, row.Bytes, row.SHA256))
			same, err := matchesJSON(lookup.Row(), row.Meta)
			if err != nil {
				return err
			}
			if !same {
				if err := f.WithContext(ctx).Clauses(upsert).Create(row); err != nil {
					return err
				}
			}
		}
		return nil
	default:
		return fmt.Errorf("unsupported database driver: %s", dialect)
	}
}

func pointers[T any](rows []T) []*T {
	batch := make([]*T, len(rows))
	for i := range rows {
		batch[i] = &rows[i]
	}
	return batch
}

// PostgreSQL rejects a statement that affects a target row twice. Flush
// before each repeated key so corrections still execute in request order.
func createDistinct[T any, K comparable](rows []T, key func(*T) K, create func([]*T) error) error {
	batch := pointers(rows)
	seen := make(map[K]bool, len(rows))
	start := 0
	for i, row := range batch {
		k := key(row)
		if seen[k] {
			if err := create(batch[start:i]); err != nil {
				return err
			}
			clear(seen)
			start = i
		}
		seen[k] = true
	}
	return create(batch[start:])
}

func changed(predicate string) clause.Where {
	return clause.Where{Exprs: []clause.Expression{clause.Expr{SQL: predicate}}}
}

func matchesJSON(row *sql.Row, want jsontext.Value) (bool, error) {
	var raw []byte
	err := row.Scan(&raw)
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	return err == nil && sameJSON(raw, want), err
}

func sameString(a, b *string) bool {
	return a == b || (a != nil && b != nil && *a == *b)
}

// Reorder nested objects without converting arbitrary-precision JSON numbers
// to float64. Databases may change whitespace, key order and numeric spelling.
func sameJSON(a, b jsontext.Value) bool {
	if bytes.Equal(a, b) {
		return true
	}
	a, b = a.Clone(), b.Clone()
	order := jsontext.ReorderRawObjects(true)
	if a.Format(order) != nil || b.Format(order) != nil {
		return false
	}
	if bytes.Equal(a, b) {
		return true
	}
	x, y := jsontext.NewDecoder(bytes.NewReader(a)), jsontext.NewDecoder(bytes.NewReader(b))
	for {
		left, err := x.ReadToken()
		right, other := y.ReadToken()
		if err != nil || other != nil {
			return errors.Is(err, io.EOF) && errors.Is(other, io.EOF)
		}
		if left.Kind() != right.Kind() {
			return false
		}
		if left.String() != right.String() && (left.Kind() != '0' || decimal(left.String()) != decimal(right.String())) {
			return false
		}
	}
}

// Compare decimal mantissas and powers of ten without expanding an exponent.
func decimal(s string) string {
	mantissa, exp, ok := strings.Cut(strings.ToLower(s), "e")
	var power int64
	if ok {
		var err error
		power, err = strconv.ParseInt(exp, 10, 32)
		if err != nil {
			return s
		}
	}
	whole, frac, _ := strings.Cut(mantissa, ".")
	digits := strings.TrimLeft(strings.TrimPrefix(whole, "-")+frac, "0")
	if digits == "" {
		return "0"
	}
	trimmed := strings.TrimRight(digits, "0")
	power += int64(len(digits) - len(trimmed) - len(frac))
	if strings.HasPrefix(whole, "-") {
		trimmed = "-" + trimmed
	}
	return trimmed + "e" + strconv.FormatInt(power, 10)
}
