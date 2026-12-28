package main

import (
	"database/sql"
	"errors"
	"path/filepath"
	"testing"
	"time"
)

func newQueue(t *testing.T, path string) queue {
	t.Helper()
	db, err := openDB(path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := db.Close(); err != nil {
			t.Error(err)
		}
	})
	return queue{db}
}

func review() Workflow {
	return Workflow{Name: "review", Title: "Review clip", Agent: "publisher", Fields: []Field{
		{ID: "take", Type: "select", Label: "Take", Options: []string{"A", "B"}},
		{ID: "note", Type: "textarea", Label: "Note"},
		{ID: "ok", Type: "checkbox", Label: "Approved", Required: true},
	}}
}

func TestFormAndDedup(t *testing.T) {
	q := newQueue(t, filepath.Join(t.TempDir(), "queue.db"))
	w := review()
	if err := q.register(w); err != nil {
		t.Fatal(err)
	}
	f := newForm(w, "{}")
	f.key("right", "")
	f.key("tab", "")
	f.typeText("Try\nthis")
	f.key("tab", "")
	f.key("tab", "")
	f.key("enter", "")
	if f.submitted || f.message == "" {
		t.Fatal("accepted unchecked approval")
	}
	f.key("up", "")
	f.key("space", " ")
	f.key("enter", "")
	f.key("enter", "")
	if !f.submitted || f.values["take"] != "B" || f.values["note"] != "Try\nthis" {
		t.Fatal(f.values)
	}
	ctx := map[string]any{"event_id": "clip", "revision": 1}
	if _, err := q.enqueue(w, ctx, f.values, true); err != nil {
		t.Fatal(err)
	}
	if _, err := q.enqueue(w, ctx, f.values, true); err == nil {
		t.Fatal("accepted duplicate")
	}
	ctx["revision"] = 2
	if _, err := q.enqueue(w, ctx, f.values, true); err != nil {
		t.Fatal(err)
	}
	w.Title = "Updated"
	if err := q.register(w); err != nil {
		t.Fatal(err)
	}
	if _, err := q.enqueue(review(), ctx, f.values, false); err == nil {
		t.Fatal("submitted obsolete form")
	}
	if _, err := q.enqueue(w, ctx, answers{"take": "unknown", "ok": true}, false); err == nil {
		t.Fatal("accepted invalid option")
	}
}

func TestConcurrentClaimAndRecovery(t *testing.T) {
	path := filepath.Join(t.TempDir(), "queue.db")
	q := newQueue(t, path)
	q2 := newQueue(t, path)
	w := review()
	if err := q.register(w); err != nil {
		t.Fatal(err)
	}
	r, err := q.enqueue(w, nil, answers{"ok": true}, false)
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now()
	if _, err = q.claim("other", now, time.Minute); !errors.Is(err, sql.ErrNoRows) {
		t.Fatal(err)
	}
	type outcome struct {
		r   request
		err error
	}
	results := make(chan outcome, 2)
	for _, db := range []queue{q, q2} {
		go func() { work, e := db.claim(w.Agent, now, time.Minute); results <- outcome{work, e} }()
	}
	first, second := <-results, <-results
	if first.err != nil {
		first, second = second, first
	}
	if first.err != nil || !errors.Is(second.err, sql.ErrNoRows) || first.r.ID != r.ID {
		t.Fatal(first, second)
	}
	next, err := q.claim(w.Agent, now.Add(time.Minute), time.Minute)
	if err != nil || next.Attempts != 2 || next.Token == first.r.Token {
		t.Fatal(next, err)
	}
	if _, err = q.finish(r.ID, first.r.Token, false, []byte("null")); err == nil {
		t.Fatal("stale worker acknowledged request")
	}
	done, err := q.finish(r.ID, next.Token, false, []byte(`{"accepted":true}`))
	if err != nil || done.State != "done" || done.Token != "" {
		t.Fatal(done, err)
	}
	if _, err = q.claim(w.Agent, now.Add(time.Hour), time.Minute); !errors.Is(err, sql.ErrNoRows) {
		t.Fatal("completed request redelivered")
	}
}

func TestDispatchFailure(t *testing.T) {
	q := newQueue(t, filepath.Join(t.TempDir(), "work.db"))
	w := review()
	if err := q.register(w); err != nil {
		t.Fatal(err)
	}
	r, err := q.enqueue(w, nil, answers{"ok": true, "note": "quoted ' $HOME"}, false)
	if err != nil {
		t.Fatal(err)
	}
	leased, err := q.claim(w.Agent, time.Now(), time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = dispatch(q, leased, []string{"/bin/false"}); err == nil {
		t.Fatal("handler failure ignored")
	}
	failed, err := q.get(r.ID)
	if err != nil || failed.State != "failed" {
		t.Fatal(failed, err)
	}
}
