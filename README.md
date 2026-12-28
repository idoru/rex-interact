# rex-interact

Collect structured answers in terminal forms and deliver them to local agents. One CLI registers forms, renders them and manages a durable SQLite queue. It runs in any terminal with no Rex or calendar dependency.

![Draft review form with Revise selected, feedback entered and the review checkbox checked](docs/media/review.png)

[Queued response](docs/media/inbox.png) · [Worker claim](docs/media/claim.png) · [Download the demo (MP4, 23s)](https://raw.githubusercontent.com/idoru/rex-interact/main/docs/media/demo.mp4)

<details>
<summary>Watch a draft review reach the publishing agent</summary>

Select **Revise**, enter feedback and submit the form. The publisher can read the response from its inbox and claim the request when it is ready to work.

![Terminal demo submitting a revision request and inspecting the queued and running states with the CLI](docs/media/demo.gif)

</details>

## Install

Download the macOS or Linux archive for your architecture from [Releases](https://github.com/idoru/rex-interact/releases). Verify it as described below, extract it and put `rex-interact` on your `PATH`. Or use Go 1.27.5 or later.

```sh
go install github.com/idoru/rex-interact@latest
```

## Register and run a form

```sh
rex-interact register <<'JSON'
{
  "name": "review",
  "agent": "publisher",
  "title": "Review draft",
  "description": "Choose a decision and leave any instructions.",
  "fields": [
    {"id": "decision", "type": "select", "label": "Decision",
     "options": ["Revise", "Approve"], "required": true},
    {"id": "note", "type": "textarea", "label": "Feedback"},
    {"id": "checked", "type": "checkbox", "label": "I reviewed this draft", "required": true}
  ],
  "submit": "Send to publisher"
}
JSON
rex-interact run review --context '{"event_id":"teaser-2","revision":1}' --once
rex-interact inbox --agent publisher
```

Tab or Enter advances, Shift+Tab goes back, arrows change options, Space toggles checkboxes, Ctrl+J inserts a newline in a textarea and Ctrl+U clears text. Press Enter on the submit button to queue a response. Esc cancels without writing. The form needs at least 30 columns and 10 rows.

`register` replaces a named definition. `show NAME` returns its JSON. Names, agent identifiers and field IDs start with an ASCII letter or digit and allow letters, digits, dots, hyphens and underscores up to 128 characters. Field types are `text`, `textarea`, `select` and `checkbox`. A required checkbox must be checked. A select starts on its first option. Empty forms work as confirmation buttons.

To submit without a terminal, supply a JSON object keyed by field ID. Unknown fields are rejected. `--once` rejects a second submission for the same workflow and JSON context, even after completion. Use a fresh context for a new decision.

```sh
echo '{"decision":"Revise","note":"Use the live take","checked":true}' |
  rex-interact submit review --context '{"event_id":"teaser-3"}' --once
```

## Receive work

An agent can poll directly. With `jq` installed this example claims a request, prints it and acknowledges it without publishing anything.

```sh
set -e
job=$(rex-interact claim publisher --wait 10s --lease 5m)
if [ "$job" != null ]; then
  echo "$job" | jq '{id,workflow,context,response,attempts}'
  rex-interact finish "$(echo "$job" | jq -r .id)" \
    --token "$(echo "$job" | jq -r .token)" --result '{"reviewed":true}'
fi
```

Alternatively, have a worker call a trusted executable for one request.

```sh
rex-interact dispatch publisher --wait 30s -- /absolute/path/to/handler
```

- Both commands lease the oldest available request for that agent, returning `null` when idle. Run repeatedly from your agent or supervisor. There is no background daemon or automatic wake-up of an arbitrary chat.
- Dispatch sends the request as JSON on stdin without the claim token. The executable is chosen by the worker. It receives `id`, `agent`, `workflow`, `context`, `response`, `created_at`, `state`, `attempts` and `lease_until` (Unix milliseconds). Return one JSON value up to 1 MiB on stdout or leave stdout empty. Send diagnostics to stderr.
- `get ID` shows the result. Handler errors or `finish --failed` mark work failed. `retry ID` requeues failed work. After lease expiry another worker may claim it. The old token then fails.
- Delivery is at least once. Deduplicate external effects by request ID and choose a lease longer than the work. Validate context and authorization inside the handler. A queued response alone is not proof of human approval.

## Calendar integration

[rex-calendar](https://github.com/idoru/rex-calendar) can display named workflow buttons in its event details with `--interact`. It supplies `calendar`, `event_id`, `revision` and `action` in context. Use `rex-calendar get ID --calendar NAME` and compare revisions before acting. The calendar README has a complete example.

## Storage and trust

SQLite uses WAL on local disk at `$XDG_DATA_HOME/rex-interact/interact.db` (default `~/.local/share/rex-interact/interact.db`). Set `REX_INTERACT_DB` to override. Use one host per database. Definitions, requests and responses persist in plaintext, including failed and completed requests. Treat all local processes with access to the database as trusted. Use separate OS users or private paths for different trust domains. Avoid secrets in forms and command arguments.

## Verify a release

Download the archive, `SHA256SUMS` and `SHA256SUMS.sigstore.json` into one directory. With Cosign 3 and GitHub CLI installed, verify the signed manifest, the selected archive's hash, and its GitHub build provenance. Substitute your version and platform.

```sh
set -e
version=v0.1.0
archive="rex-interact_${version}_darwin_arm64.tar.gz"
cosign verify-blob --bundle SHA256SUMS.sigstore.json \
  --certificate-identity "https://github.com/idoru/rex-interact/.github/workflows/release.yml@refs/tags/$version" \
  --certificate-oidc-issuer https://token.actions.githubusercontent.com SHA256SUMS
grep -F "  ./$archive" SHA256SUMS | shasum -a 256 -c -
gh attestation verify "$archive" --repo idoru/rex-interact
```

## Develop

```sh
go mod download
go test -race ./...
go vet ./...
golangci-lint run
go build .
```

CI checks module hygiene, code, workflows and known vulnerabilities. After merging a passing PR, maintainers tag a commit on `main` with `vMAJOR.MINOR.PATCH`. Release checks run again before building. Only the separate publishing job receives signing and release permissions.

[MIT](LICENSE)
