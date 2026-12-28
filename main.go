// Command rex-interact collects workflow responses and delivers them to local agents.
package main

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	"github.com/spf13/cobra"
)

var version = "dev"

func main() {
	if err := command().Execute(); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}

type handler func(queue, []string) (any, error)

func command() *cobra.Command {
	root := &cobra.Command{Use: "rex-interact", Short: "Local forms and durable agent requests", Version: version, SilenceUsage: true, SilenceErrors: true}
	root.CompletionOptions.DisableDefaultCmd = true
	add := func(use, short string, argc cobra.PositionalArgs, fn handler) *cobra.Command {
		cmd := &cobra.Command{Use: use, Short: short, Args: argc, RunE: func(cmd *cobra.Command, a []string) error {
			path, err := dbPath()
			if err != nil {
				return err
			}
			db, err := openDB(path)
			if err != nil {
				return err
			}
			defer db.Close()
			result, err := fn(queue{db}, a)
			if err != nil || result == nil {
				return err
			}
			return json.NewEncoder(cmd.OutOrStdout()).Encode(result)
		}}
		root.AddCommand(cmd)
		return cmd
	}
	add("register", "Create or replace a workflow from JSON on stdin", cobra.NoArgs, func(q queue, _ []string) (any, error) {
		var w Workflow
		if err := readJSON(root.InOrStdin(), &w); err != nil {
			return nil, err
		}
		return w, q.register(w)
	})
	add("show NAME", "Show a registered workflow", cobra.ExactArgs(1), func(q queue, a []string) (any, error) { return q.lookup(a[0]) })
	var raw string
	var once bool
	for _, use := range []string{"run", "submit"} {
		cmd := add(use+" NAME", map[string]string{"run": "Open a form in this terminal", "submit": "Queue a validated JSON response from stdin"}[use], cobra.ExactArgs(1), func(q queue, a []string) (any, error) {
			w, err := q.lookup(a[0])
			if err != nil {
				return nil, err
			}
			var ctx map[string]any
			if err = readJSON(strings.NewReader(raw), &ctx); err != nil || ctx == nil {
				return nil, errors.New("--context must be a JSON object")
			}
			var values answers
			if use == "run" {
				values, err = prompt(w, ctx)
				if err != nil || values == nil {
					return nil, err
				}
			} else if err = readJSON(root.InOrStdin(), &values); err != nil {
				return nil, err
			}
			return q.enqueue(w, ctx, values, once)
		})
		cmd.Flags().StringVar(&raw, "context", "{}", "JSON object passed to the agent")
		cmd.Flags().BoolVar(&once, "once", false, "deduplicate by workflow and context")
	}
	var agent string
	inbox := add("inbox", "List requests and responses", cobra.NoArgs, func(q queue, _ []string) (any, error) { return q.inbox(agent) })
	inbox.Flags().StringVar(&agent, "agent", "", "filter by agent")
	add("get ID", "Inspect state and result", cobra.ExactArgs(1), func(q queue, a []string) (any, error) { return q.get(a[0]) })
	var lease, wait time.Duration
	for _, use := range []string{"claim", "dispatch"} {
		args := cobra.ExactArgs(1)
		usage := "claim AGENT"
		help := "Lease the oldest pending request"
		if use == "dispatch" {
			args = cobra.MinimumNArgs(2)
			usage = "dispatch AGENT -- /absolute/handler [args...]"
			help = "Deliver one request as JSON on a trusted handler's stdin"
		}
		cmd := add(usage, help, args, func(q queue, a []string) (any, error) {
			if use == "dispatch" && !filepath.IsAbs(a[1]) {
				return nil, errors.New("handler must be an absolute path")
			}
			until := time.Now().Add(wait)
			for {
				r, err := q.claim(a[0], time.Now(), lease)
				if errors.Is(err, sql.ErrNoRows) {
					if time.Now().Before(until) {
						time.Sleep(min(250*time.Millisecond, time.Until(until)))
						continue
					}
					return json.RawMessage("null"), nil
				}
				if err != nil || use == "claim" {
					return r, err
				}
				return dispatch(q, r, a[1:])
			}
		})
		cmd.Flags().DurationVar(&lease, "lease", 5*time.Minute, "maximum processing time")
		cmd.Flags().DurationVar(&wait, "wait", 0, "wait for an available request")
	}
	var failed bool
	var token, result string
	finish := add("finish ID", "Complete a leased request", cobra.ExactArgs(1), func(q queue, a []string) (any, error) {
		return q.finish(a[0], token, failed, json.RawMessage(result))
	})
	finish.Flags().StringVar(&token, "token", "", "claim token")
	finish.Flags().StringVar(&result, "result", "null", "JSON result")
	finish.Flags().BoolVar(&failed, "failed", false, "mark as failed")
	add("retry ID", "Return a failed request to the queue", cobra.ExactArgs(1), func(q queue, a []string) (any, error) {
		return scan(q.QueryRowContext(context.Background(), "UPDATE requests SET state='queued',result=NULL WHERE id=? AND state='failed' RETURNING "+columns, a[0]))
	})
	return root
}

// The worker chooses the executable. Workflow content only travels on stdin.
func dispatch(q queue, r request, args []string) (request, error) {
	token := r.Token
	r.Token = ""
	payload, err := json.Marshal(r)
	if err != nil {
		return request{}, err
	}
	ctx, cancel := context.WithDeadline(context.Background(), time.UnixMilli(r.Lease).Add(-250*time.Millisecond))
	defer cancel()
	cmd := exec.CommandContext(ctx, args[0], args[1:]...)
	cmd.Stdin = bytes.NewReader(payload)
	cmd.Stderr = os.Stderr
	cmd.WaitDelay = time.Second
	output, err := cmd.Output()
	if err == nil && len(output) == 0 {
		output = []byte("null")
	}
	if err == nil && (!json.Valid(output) || len(output) > 1<<20) {
		err = errors.New("handler must return JSON up to 1 MiB or no output")
	}
	if err != nil {
		output, _ = json.Marshal(err.Error())
	}
	done, saveErr := q.finish(r.ID, token, err != nil, output)
	return done, errors.Join(err, saveErr)
}
