package web

import (
	"encoding/json/jsontext"
	"encoding/json/v2"
	"errors"
	"io"
	"maps"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"sync"

	"github.com/USA-RedDragon/trainsink/internal/store"
)

var (
	uriPattern = regexp.MustCompile(`^[a-zA-Z][a-zA-Z0-9+.-]*:([a-zA-Z0-9._~!$&'()*+,;=:@/\[\]-]|%[a-fA-F0-9]{2})+$`)
	shaPattern = regexp.MustCompile(`^[0-9a-f]{64}$`)
)

func validate(item store.Iteration) string {
	if strings.TrimSpace(item.Run.Name) == "" || (item.Run.Group != nil && strings.TrimSpace(*item.Run.Group) == "") || item.Step == nil {
		return "run.name and integer step required; group must not be blank"
	}
	if a := item.Artifact; a != nil {
		if strings.TrimSpace(a.Kind) == "" || a.Bytes == nil || *a.Bytes < 0 {
			return "artifact requires kind and nonnegative bytes"
		}
		u, err := url.Parse(a.URI)
		if err != nil || u.User != nil || !uriPattern.MatchString(a.URI) {
			return "expected an absolute URI without userinfo, query or fragment"
		}
		if !shaPattern.MatchString(a.SHA256) {
			return "expected a lowercase SHA-256 digest"
		}
		return ""
	}
	if len(item.Metrics) == 0 && len(item.Evals) == 0 {
		return "metrics or evals required"
	}
	for _, e := range item.Evals {
		if strings.TrimSpace(e.Name) == "" || e.Value == nil || (e.N != nil && *e.N < 0) {
			return "eval requires name, finite value and nonnegative n if supplied"
		}
	}
	for name, value := range item.Metrics {
		if strings.TrimSpace(name) == "" || value == nil {
			return "metrics require nonempty names and finite numbers"
		}
	}
	return ""
}

func parse[T any](decoders *sync.Pool, data io.Reader) ([]T, error) {
	dec, _ := decoders.Get().(*jsontext.Decoder)
	if dec == nil {
		dec = jsontext.NewDecoder(data)
	} else {
		dec.Reset(data)
	}
	strict := json.RejectUnknownMembers(true)
	var rows []T
	if dec.PeekKind() == '{' {
		rows = make([]T, 1)
		if err := json.UnmarshalDecode(dec, &rows[0], strict); err != nil {
			return nil, err
		}
	} else if err := json.UnmarshalDecode(dec, &rows, strict); err != nil {
		return nil, err
	}
	if _, err := dec.ReadToken(); !errors.Is(err, io.EOF) || errors.Unwrap(err) != nil {
		return nil, errors.New("expected end of JSON input")
	}
	if dec.InputOffset() <= 128<<10 {
		dec.Reset(http.NoBody)
		decoders.Put(dec)
	}
	return rows, nil
}

func (s *server) decode(path string, data io.Reader) ([]store.Iteration, error) {
	if path == artifactsPath {
		rows, err := parse[struct {
			Run  store.Run `json:"run"`
			Step *int64    `json:"step"`
			store.Artifact
		}](&s.decoders, data)
		if err != nil {
			return nil, err
		}
		items := make([]store.Iteration, len(rows))
		for i := range rows {
			row := &rows[i]
			items[i] = store.Iteration{Run: row.Run, Step: row.Step, Artifact: &row.Artifact}
		}
		return items, nil
	}
	if path == evalsPath {
		rows, err := parse[struct {
			Run  store.Run `json:"run"`
			Step *int64    `json:"step"`
			store.Eval
		}](&s.decoders, data)
		if err != nil {
			return nil, err
		}
		items := make([]store.Iteration, len(rows))
		evals := make([]store.Eval, len(rows))
		for i, row := range rows {
			evals[i] = row.Eval
			items[i] = store.Iteration{Run: row.Run, Step: row.Step, Evals: evals[i : i+1 : i+1]}
		}
		return items, nil
	}
	return parse[store.Iteration](&s.decoders, data)
}
func validateBatch(items []store.Iteration) string {
	type key struct {
		run  string
		step int64
	}
	type seen struct {
		metrics map[string]*float64
		owned   bool
	}
	steps := make(map[key]seen)
	for _, item := range items {
		if message := validate(item); message != "" {
			return message
		}
		if len(item.Metrics) == 0 {
			continue
		}
		k := key{item.Run.Name, *item.Step}
		prev, ok := steps[k]
		if !ok {
			steps[k] = seen{metrics: item.Metrics}
			continue
		}
		if !prev.owned {
			prev.metrics = maps.Clone(prev.metrics)
			prev.owned = true
			steps[k] = prev
		}
		for name, value := range item.Metrics {
			if old, exists := prev.metrics[name]; exists && *old != *value {
				return "conflicting values for the same run, step and metric"
			}
			prev.metrics[name] = value
		}
	}
	return ""
}
