package main

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"
	"unicode"
)

const schema = `
CREATE TABLE IF NOT EXISTS workflows(name TEXT PRIMARY KEY, spec TEXT NOT NULL);
CREATE TABLE IF NOT EXISTS requests(
 id TEXT PRIMARY KEY, agent TEXT NOT NULL, workflow TEXT NOT NULL, dedup TEXT UNIQUE,
 context TEXT NOT NULL, response TEXT NOT NULL, created_at TEXT NOT NULL,
 state TEXT NOT NULL DEFAULT 'queued', token TEXT, lease_until INTEGER,
 attempts INTEGER NOT NULL DEFAULT 0, result TEXT
);
CREATE INDEX IF NOT EXISTS by_agent ON requests(agent,state,created_at);`

type Field struct {
	ID       string   `json:"id"`
	Label    string   `json:"label"`
	Type     string   `json:"type"`
	Options  []string `json:"options,omitempty"`
	Required bool     `json:"required,omitempty"`
}

type Workflow struct {
	Name        string  `json:"name"`
	Agent       string  `json:"agent"`
	Title       string  `json:"title"`
	Description string  `json:"description,omitempty"`
	Fields      []Field `json:"fields,omitempty"`
	Submit      string  `json:"submit,omitempty"`
}

func clean(s string) bool {
	return strings.TrimSpace(s) != "" && strings.IndexFunc(s, func(r rune) bool { return !unicode.IsPrint(r) && r != '\u200d' }) < 0
}

func (w Workflow) validate() error {
	if !identifier.MatchString(w.Name) || !identifier.MatchString(w.Agent) || !clean(w.Title) {
		return errors.New("expected name, agent, and printable title")
	}
	if w.Description != "" && !clean(w.Description) || w.Submit != "" && !clean(w.Submit) {
		return errors.New("invalid description or submit label")
	}
	seen := map[string]bool{}
	for _, f := range w.Fields {
		if !identifier.MatchString(f.ID) || seen[f.ID] || !clean(f.Label) {
			return errors.New("each field needs a unique ID and printable label")
		}
		seen[f.ID] = true
		switch f.Type {
		case "text", "textarea", "checkbox":
			if len(f.Options) > 0 {
				return errors.New("only select fields accept options")
			}
		case "select":
			if len(f.Options) == 0 {
				return errors.New("select needs options")
			}
			for _, s := range f.Options {
				if !clean(s) {
					return errors.New("invalid option")
				}
			}
		default:
			return fmt.Errorf("unknown field type %q", f.Type)
		}
	}
	return nil
}

type answers map[string]any

func (w Workflow) check(values answers) error {
	if values == nil {
		return errors.New("expected response object")
	}
	known := map[string]bool{}
	for _, f := range w.Fields {
		known[f.ID] = true
		v, ok := values[f.ID]
		if !ok && !f.Required {
			continue
		}
		if f.Type == "checkbox" {
			if b, valid := v.(bool); !valid || f.Required && !b {
				return fmt.Errorf("check %s", f.Label)
			}
			continue
		}
		s, ok := v.(string)
		if !ok || f.Required && strings.TrimSpace(s) == "" {
			return fmt.Errorf("enter %s", f.Label)
		}
		if f.Type == "select" && !slices.Contains(f.Options, s) {
			return fmt.Errorf("choose %s", f.Label)
		}
		if f.Type != "textarea" && strings.ContainsAny(s, "\r\n") {
			return fmt.Errorf("%s must be a single line", f.Label)
		}
	}
	for k := range values {
		if !known[k] {
			return fmt.Errorf("unknown field %q", k)
		}
	}
	return nil
}

type request struct {
	ID       string          `json:"id"`
	Agent    string          `json:"agent"`
	Workflow string          `json:"workflow"`
	Context  json.RawMessage `json:"context"`
	Response json.RawMessage `json:"response"`
	Created  string          `json:"created_at"`
	State    string          `json:"state"`
	Attempts int             `json:"attempts"`
	Result   json.RawMessage `json:"result,omitempty"`
	Token    string          `json:"token,omitempty"`
	Lease    int64           `json:"lease_until,omitempty"`
}

type queue struct{ *sql.DB }

func (q queue) register(w Workflow) error {
	if err := w.validate(); err != nil {
		return err
	}
	data, err := json.Marshal(w)
	if err != nil {
		return err
	}
	_, err = q.ExecContext(context.Background(), "INSERT INTO workflows VALUES(?,?) ON CONFLICT(name) DO UPDATE SET spec=excluded.spec", w.Name, string(data))
	return err
}

func (q queue) lookup(name string) (Workflow, error) {
	var raw []byte
	if err := q.QueryRowContext(context.Background(), "SELECT spec FROM workflows WHERE name=?", name).Scan(&raw); err != nil {
		return Workflow{}, fmt.Errorf("workflow %q unavailable: %w", name, err)
	}
	var w Workflow
	if err := json.Unmarshal(raw, &w); err != nil {
		return w, err
	}
	return w, w.validate()
}

const columns = "id,agent,workflow,context,response,created_at,state,attempts,result,coalesce(lease_until,0)"

func scan(row interface{ Scan(...any) error }) (request, error) {
	var r request
	var ctx, body, result []byte
	err := row.Scan(&r.ID, &r.Agent, &r.Workflow, &ctx, &body, &r.Created, &r.State, &r.Attempts, &result, &r.Lease)
	r.Context = ctx
	r.Response = body
	r.Result = result
	return r, err
}

func (q queue) get(id string) (request, error) {
	return scan(q.QueryRowContext(context.Background(), "SELECT "+columns+" FROM requests WHERE id=?", id))
}

func (q queue) enqueue(w Workflow, ctx map[string]any, values answers, once bool) (request, error) {
	if err := w.check(values); err != nil {
		return request{}, err
	}
	c, err := json.Marshal(ctx)
	if err != nil {
		return request{}, err
	}
	v, err := json.Marshal(values)
	if err != nil {
		return request{}, err
	}
	var key any
	if once {
		key = fmt.Sprintf("%s:%x", w.Name, sha256.Sum256(c))
	}
	spec, err := json.Marshal(w)
	if err != nil {
		return request{}, err
	}
	id := rand.Text()
	row := q.QueryRowContext(context.Background(), `INSERT INTO requests(id,agent,workflow,dedup,context,response,created_at)
 SELECT ?,?,?,?,?,?,? WHERE EXISTS(SELECT 1 FROM workflows WHERE name=? AND spec=?)
 ON CONFLICT(dedup) DO NOTHING RETURNING `+columns, id, w.Agent, w.Name, key, string(c), string(v), time.Now().UTC().Format(time.RFC3339Nano), w.Name, string(spec))
	r, err := scan(row)
	if errors.Is(err, sql.ErrNoRows) {
		err = errors.New("already submitted or workflow changed, check inbox")
	}
	return r, err
}

func (q queue) inbox(agent string) ([]request, error) {
	rows, err := q.QueryContext(context.Background(), "SELECT "+columns+" FROM requests WHERE ?='' OR agent=? ORDER BY rowid", agent, agent)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []request{}
	for rows.Next() {
		r, err := scan(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

// One atomic write leases a request. Reclaiming an expired lease rotates the
// token so a late worker can never acknowledge the newer worker's attempt.
func (q queue) claim(agent string, now time.Time, lease time.Duration) (request, error) {
	if lease < time.Second || !identifier.MatchString(agent) {
		return request{}, errors.New("need agent and lease >= 1s")
	}
	token := rand.Text()
	r, err := scan(q.QueryRowContext(context.Background(), `UPDATE requests SET state='running',attempts=attempts+1,token=?,lease_until=?
 WHERE id=(SELECT id FROM requests WHERE agent=? AND (state='queued' OR (state='running' AND lease_until<=?))
 ORDER BY rowid LIMIT 1) RETURNING `+columns, token, now.Add(lease).UnixMilli(), agent, now.UnixMilli()))
	if err == nil {
		r.Token = token
	}
	return r, err
}

func (q queue) finish(id, token string, failed bool, result json.RawMessage) (request, error) {
	state := "done"
	if failed {
		state = "failed"
	}
	if !json.Valid(result) {
		return request{}, errors.New("result must be JSON")
	}
	r, err := scan(q.QueryRowContext(context.Background(), `UPDATE requests SET state=?,token=NULL,lease_until=NULL,result=?
 WHERE id=? AND state='running' AND token=? AND lease_until>? RETURNING `+columns, state, string(result), id, token, time.Now().UnixMilli()))
	if errors.Is(err, sql.ErrNoRows) {
		err = errors.New("unknown request or expired lease token")
	}
	return r, err
}
