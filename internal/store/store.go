// Package store writes iterations to the trainmetrics schema.
package store

import (
	"context"
	"encoding/json/jsontext"
	"encoding/json/v2"
	"errors"
	"maps"
	"slices"
	"strings"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
)

// Run describes the metadata recorded on the first write.
type Run struct {
	Name   string                    `json:"name"`
	Lane   string                    `json:"lane"`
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

func resolve(ctx context.Context, tx pgx.Tx, run Run) (int32, error) {
	rows, err := tx.Query(ctx, `SELECT id FROM public.runs WHERE name=$1`, run.Name)
	if err != nil {
		return 0, err
	}
	id, err := pgx.CollectExactlyOneRow(rows, pgx.RowTo[int32])
	if err != nil && !errors.Is(err, pgx.ErrNoRows) {
		return 0, err
	}
	params, marshalErr := json.Marshal(run.Params)
	if marshalErr != nil {
		return 0, marshalErr
	}
	if err == nil {
		_, err = tx.Exec(ctx, `UPDATE public.runs SET lane=$2, host=coalesce($3,host),
 params=params || $4::jsonb, tags=coalesce($5,tags)
 WHERE id=$1 AND (lane,host,params,tags) IS DISTINCT FROM
 ($2,coalesce($3,host),params || $4::jsonb,coalesce($5,tags))`, id, run.Lane, run.Host, params, run.Tags)
		return id, err
	}
	err = tx.QueryRow(ctx, `INSERT INTO public.runs (name,lane,host,params,tags,started)
 VALUES ($1,$2,$3,$4,coalesce($5::text[], '{}'),now()) RETURNING id`, run.Name, run.Lane, run.Host, params, run.Tags).Scan(&id)
	return id, err
}

var (
	ErrSchema       = errors.New("missing runs.last_point_at: apply migrations/002.sql")
	ErrCatalogFull  = errors.New("metric catalog full")
	ErrAmbiguousRun = errors.New("ambiguous run name")
	ErrInvalidValue = errors.New("invalid value")
)

func register(ctx context.Context, tx pgx.Tx, names []string) error {
	const missing = `SELECT n FROM unnest($1::text[]) AS names(n)
 WHERE NOT EXISTS (SELECT FROM public.metrics WHERE name=n)`
	var needed bool
	if err := tx.QueryRow(ctx, `SELECT EXISTS (`+missing+`)`, names).Scan(&needed); err != nil || !needed {
		return err
	}
	// Recheck under the lock: even a conflicting INSERT consumes a smallint ID.
	if _, err := tx.Exec(ctx, `LOCK TABLE public.metrics IN SHARE ROW EXCLUSIVE MODE`); err != nil {
		return err
	}
	var fits bool
	if err := tx.QueryRow(ctx, `SELECT (SELECT count(*) FROM (`+missing+`) AS pending)
 <= 32767 - last_value + CASE WHEN is_called THEN 0 ELSE 1 END FROM public.metrics_id_seq`, names).Scan(&fits); err != nil {
		return err
	}
	if !fits {
		return ErrCatalogFull
	}
	_, err := tx.Exec(ctx, `INSERT INTO public.metrics(name) `+missing, names)
	return err
}

func collect(items []Iteration) (map[string]Run, []string) {
	runs := make(map[string]Run)
	metrics := make(map[string]struct{})
	for _, item := range items {
		run := item.Run
		if old, ok := runs[run.Name]; ok {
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

// Write returns the number of new or changed points after commit.
func (p *Postgres) Write(ctx context.Context, items []Iteration) (int64, error) {
	runs, names := collect(items)
	var count int64
	err := pgx.BeginTxFunc(ctx, p.pool, pgx.TxOptions{IsoLevel: pgx.ReadCommitted}, func(tx pgx.Tx) error {
		ids := make(map[string]int32, len(runs))
		// runs.name has no unique constraint. All writers lock names in the same order.
		for _, name := range slices.Sorted(maps.Keys(runs)) {
			if _, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock(hashtextextended($1,0))`, name); err != nil {
				return err
			}
			id, err := resolve(ctx, tx, runs[name])
			if err != nil {
				return err
			}
			ids[name] = id
		}
		if len(names) > 0 {
			if err := register(ctx, tx, names); err != nil {
				return err
			}
		}
		changed := make(map[int32]bool)
		for _, item := range items {
			id := ids[item.Run.Name]
			n, err := writeItem(ctx, tx, id, item)
			if err != nil {
				return err
			}
			if n > 0 {
				changed[id] = true
				count += n
			}
		}
		if len(changed) > 0 {
			_, err := tx.Exec(ctx, `UPDATE public.runs SET last_point_at=greatest(last_point_at,now()) WHERE id=ANY($1::int[])`, slices.Collect(maps.Keys(changed)))
			return err
		}
		return nil
	})
	if errors.Is(err, pgx.ErrTooManyRows) {
		return 0, ErrAmbiguousRun
	}
	if pg, ok := errors.AsType[*pgconn.PgError](err); ok && strings.HasPrefix(pg.Code, "22") {
		return 0, ErrInvalidValue
	}
	if err != nil {
		return 0, err
	}
	return count, nil
}

func writeItem(ctx context.Context, tx pgx.Tx, id int32, item Iteration) (int64, error) {
	if item.Artifact != nil {
		return 0, writeArtifact(ctx, tx, id, *item.Step, item.Artifact)
	}
	for _, e := range item.Evals {
		if err := writeEval(ctx, tx, id, *item.Step, e); err != nil {
			return 0, err
		}
	}
	if len(item.Metrics) == 0 {
		return 0, nil
	}
	names := make([]string, 0, len(item.Metrics))
	values := make([]float64, 0, len(item.Metrics))
	for name, value := range item.Metrics {
		names = append(names, name)
		values = append(values, *value)
	}
	tag, err := tx.Exec(ctx, `INSERT INTO public.points (run_id,metric_id,step,value)
 SELECT $1,m.id,$2,p.value FROM unnest($3::text[],$4::float8[]) p(name,value)
 JOIN public.metrics m USING (name)
 ON CONFLICT (metric_id,run_id,step) DO UPDATE SET value=excluded.value
 WHERE points.value IS DISTINCT FROM excluded.value`, id, *item.Step, names, values)
	return tag.RowsAffected(), err
}

// Eval is one opponent and mode result.
type Eval struct {
	Opponent string                    `json:"opponent"`
	Mode     string                    `json:"mode"`
	Score    *float64                  `json:"score"`
	Lo       *float64                  `json:"lo"`
	Hi       *float64                  `json:"hi"`
	Games    *int32                    `json:"games"`
	Details  map[string]jsontext.Value `json:"details"`
}

func writeEval(ctx context.Context, tx pgx.Tx, id int32, step int64, e Eval) error {
	details, err := json.Marshal(e.Details)
	if err != nil {
		return err
	}
	_, err = tx.Exec(ctx, `INSERT INTO public.evals (run_id,step,opponent,mode,score,lo,hi,games,details)
 VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9)
 ON CONFLICT (run_id,step,opponent,mode) DO UPDATE SET
 (score,lo,hi,games,details)=(excluded.score,excluded.lo,excluded.hi,excluded.games,excluded.details)
 WHERE (evals.score,evals.lo,evals.hi,evals.games,evals.details) IS DISTINCT FROM
 (excluded.score,excluded.lo,excluded.hi,excluded.games,excluded.details)`, id, step, e.Opponent, e.Mode, e.Score, e.Lo, e.Hi, e.Games, details)
	return err
}

// Artifact references an object already uploaded by a trainer.
type Artifact struct {
	Kind   string                    `json:"kind"`
	URI    string                    `json:"uri"`
	SHA256 string                    `json:"sha256"`
	Bytes  *int64                    `json:"bytes"`
	Meta   map[string]jsontext.Value `json:"meta"`
}

func writeArtifact(ctx context.Context, tx pgx.Tx, id int32, step int64, a *Artifact) error {
	meta, err := json.Marshal(a.Meta)
	if err != nil {
		return err
	}
	_, err = tx.Exec(ctx, `INSERT INTO public.artifacts (run_id,step,kind,uri,sha256,bytes,meta)
 VALUES ($1,$2,$3,$4,$5,$6,$7)
 ON CONFLICT (run_id,step,kind,uri) DO UPDATE SET
 (sha256,bytes,meta)=(excluded.sha256,excluded.bytes,excluded.meta)
 WHERE (artifacts.sha256,artifacts.bytes,artifacts.meta) IS DISTINCT FROM
 (excluded.sha256,excluded.bytes,excluded.meta)`, id, step, a.Kind, a.URI, a.SHA256, a.Bytes, meta)
	return err
}
