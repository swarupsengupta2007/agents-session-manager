# agents-session-manager

A TUI (Go, Bubble Tea) and CLI that lists chat sessions of every supported
agent CLI on a machine — **Claude Code**, **Codex CLI**, **Grok CLI**,
**Antigravity CLI (`agy`)**, **Qwen Code**, **Muse Code** — then remaps,
renames, exports, deletes, and resumes them.

These agents key storage to the project path. Move a folder and
`claude --resume`, `codex resume`, `grok --resume`, `agy --conversation`,
`qwen --resume` and `muse resume` no longer show those sessions. This
tool flags **orphans** (recorded cwd missing on disk) and remaps them
to the new path. It also copies a transcript from one agent into
another, changes display titles, and hands off to the agent's own
resume command.

## Features

- **Unified session list** — one table for all six agents: orphan flag,
  lock/active marker, last updated, message count, model, project path,
  title. Extra homes appear as `agent@<basename>` tabs. Orphans sort
  first. Parallel scan (4 workers per agent).
- **Filters** — `/` search (title, ID, cwd, model, store), `tab` /
  `shift+tab` agent tabs, `o` orphans only, `enter`/`d`/`?` detail pane.
- **Remap** — `m` (or `remap`) rewrites the project path for **every**
  session of that agent that shares the selected cwd, so the agent's
  own resume command finds them again. Preview of every action, then
  `y`.
- **Rename** — `n` (or `rename --id` / `--name` / `--session`) changes
  the **display title / session name**. The UUID is never rewritten.
- **Export / migrate between agents** — `e` then `c` to **export**
  (copy) or `m` to **migrate** (copy, then archive the source). CLI:
  `export --from --to [--move]`. The copy gets a new UUID; turns are
  rewritten into the target's native files. An export from agy copies
  each user prompt and assistant reply out of the conversation database.
  An import into agy writes that database plus a summary row. A home that
  has never launched agy gets the summary database and the default CLI
  project config.
- **Export / import a file** — `e` then `f` writes the selected session
  to a portable `.session.json` file. Copy that file to another machine
  and `i` imports it into any agent there. The file does not need the
  source harness. CLI: `export-file --from --out` and
  `import-file --file --to [--cwd]`. It keeps the turns, title, model,
  and the original project path, and leaves out local artifact paths.
  Import assigns a new UUID and records a project directory that exists
  on this machine. An agy file carries the same user and assistant turns.
  Claude and Codex files also carry each tool call with its result.
- **Soft delete** — `x` archives artifacts into the backup dir (never
  `rm`).
- **Resume handoff** — `r` suspends the TUI and runs the agent's resume
  command in the session cwd (`CLAUDE_CONFIG_DIR` / `CODEX_HOME` / … set
  for extra stores). Allowed even while that agent is locked. Orphans
  must be remapped first.
- **Extra homes** — Claude, Codex, Grok, Qwen, and Muse can keep
  sessions outside the default path. TUI `a` on that agent's tab, or
  `config add-dir` / `--<agent>-dir`. Agy has no relocatable home.
- **Live locks** — a running writer turns that agent's tab red and
  shows `LOCKED  PID …` on the selected tab. Remap / rename / delete /
  export / migrate are refused; resume is not. Re-detected every
  second (`L` to refresh now). Stale marker PIDs that now belong to
  another process are ignored.
- **Safe writes** — preview, backup, copy-modify-swap, lock probes
  around the swap, then a delta check. A mismatch warns about possible
  concurrent-writer corruption.
- **Headless CLI** — `scan`, `remap`, `rename`, `export`, `export-file`,
  `import-file`, `config` (see below).
- **Builds and releases** — Linux, Windows, macOS × amd64 and arm64,
  `CGO_ENABLED=0`. GitHub Releases from a `v*` tag via GoReleaser.

## Session storage

| Agent | Storage | Path encoding | What a remap does |
|---|---|---|---|
| Claude Code | `~/.claude/projects/<dir>/<uuid>.jsonl` | cwd sanitized into the dir name (every non-alphanumeric → `-`) | rewrite `cwd` fields in transcripts, move them (plus `memory/` and per-session sidecar dirs) into the dir encoded for the new path |
| Codex CLI | `~/.codex/sessions/YYYY/MM/DD/rollout-*.jsonl` | none on disk; `cwd` lives in the `session_meta` record | rewrite the `cwd` field in place |
| Grok CLI | `~/.grok/sessions/<url-encoded-cwd>/<session-id>/` | URL-encoded cwd | move session dirs (+ `prompt_history.jsonl`), rewrite `summary.json`, update the `session_docs.cwd` rows in `session_search.sqlite` |
| Antigravity CLI (`agy`) | `~/.gemini/antigravity-cli/conversations/<uuid>.db` + `conversation_summaries.db` | none on disk; workspace is a `file://` URI | rewrite `workspace_uris`, `history.jsonl` workspace, and the `~/.gemini/projects.json` key. Conversation dbs stay put (they are keyed by UUID). |
| Qwen Code | `~/.qwen/projects/<dir>/chats/<uuid>.jsonl` | same as Claude (every non-alphanumeric → `-`) | rewrite `cwd` and `.runtime.json` `work_dir`, move chats + `memory/` into the dir encoded for the new path |
| Muse Code | `~/.local/share/muse/sessions/YYYY/MM/DD/<uuid>/session.jsonl` | none on disk; `workspace_root` in the log and `session-index.db` | rewrite `workspace_root`/`cwd` in place, update the sqlite index, remap `~/.config/muse/trust.json` |

A session is **orphaned** when the project path recorded in its transcript
no longer exists on disk.

## Install

Download a binary from
[Releases](https://github.com/swarupsengupta2007/agents-session-manager/releases):
Linux, Windows, and macOS, each as amd64 and arm64. Archives are
`agents-session-manager_<version>_<os>_<arch>.tar.gz` (`.zip` on Windows),
with `checksums.txt` on the same release.

Pushing a `v*` tag (for example `v0.1.0`) runs tests and
[GoReleaser](https://goreleaser.com) on GitHub Actions, which publishes
that release. Local builds still use the scripts below.

### Release philosophy

Versions follow [semver](https://semver.org/). `main` is development;
a release is a `v*` tag.

- **v0.1.0** — first public cut
- **v0.1.1** — bugfix
- **v0.2.0** — features (export/migrate, rename, extra homes, …)

Patch (`0.1.x`) is for fixes that do not change behavior on purpose.
Minor (`0.2.0`, `0.3.0`, …) is for user-visible features. Breaking
changes wait for `1.0.0` or get a minor bump while we are still `0.x`.

## Build

Requires Go ≥ 1.23. `modernc.org/sqlite` is pure Go, so the scripts
build with `CGO_ENABLED=0` and can cross-compile.

```sh
# Linux / macOS / Git Bash
./build.sh            # host OS/arch → dist/<os>-<arch>/
./build.sh all        # linux, windows, macos (amd64 + arm64)
./build.sh linux      # linux/amd64 and linux/arm64
./build.sh windows    # windows/amd64 and windows/arm64
./build.sh macos      # darwin/arm64 and darwin/amd64

# macOS only (same binaries as ./build.sh macos)
./build-macos.sh          # darwin/arm64 and darwin/amd64
./build-macos.sh arm64    # Apple Silicon
./build-macos.sh amd64    # Intel
./build-macos.sh native   # this Mac's CPU
```

```bat
REM Windows cmd
build.cmd
build.cmd all
build.cmd linux
build.cmd windows
build.cmd macos
```

Or by hand:

```sh
go build -o agents-session-manager .
```

## Usage

### TUI

```sh
./agents-session-manager
```

Keys:

| Key | Action |
|---|---|
| `↑/↓` (`j/k`), `pgup/pgdn`, `g`/`G` | navigate |
| `/` | search titles, IDs, paths, models, stores |
| `tab` / `shift+tab` | next / previous agent tab (all, then each discovered store) |
| `o` | show orphaned sessions only |
| `enter` / `d` / `?` | session detail pane |
| `m` | remap: **all** sessions sharing the selected session's agent + project path. A directory picker opens for the new path |
| `n` | rename display title / session name (UUID unchanged) |
| `e` | export (copy) or migrate (copy + archive source) to another agent. Then `f` writes a portable `.session.json` file |
| `i` | import a `.session.json` transcript into an agent |
| `x` | delete (soft: artifacts archived to the backup dir) |
| `r` | resume handoff in the session's project dir (see resume commands below) |
| `a` | add an extra home for the **selected agent tab** (claude/codex/grok/qwen/muse). Same directory picker as remap, then a confirm |
| `L` | re-detect running agents now (also polled every second) |
| `R` | rescan |
| `q` / `esc` | quit (esc also closes detail, search, and status) |

Remap flow: select a session → `m` → a directory picker opens over the
list. Arrow keys move, `enter` opens the highlighted folder, `space`
selects it, and `←`/`backspace` go up. The `.` row at the top uses the
folder you are browsing. Every letter filters the list. `/` or `~`
starts a typed or pasted path; `~` expands to your home, and a relative
path is resolved against the folder you are browsing. A **preview of
every planned action** follows → `y` applies it. Adding an extra home
(`a`) uses the same picker, then asks for `y` before saving. It warns when
the folder has no sessions for that agent and refuses a folder that is
already one of its homes.

Rename flow: select a session → `n` → edit the title (prefilled) → enter
applies it. Lookup on the CLI is by GUID or by the current title.

Export / migrate: select a session → `e` → `c` to **export** (copy) or
`m` to **migrate** (copy, then archive the source) → pick the target
agent → preview → `y`. The copy gets a new UUID. Turns are converted to
the target's native transcript so this tool (and the target CLI, when it
scans the same files) can list them. An export from agy copies each user
prompt and assistant reply. An import into agy writes the conversation
database and a summary row, creating the summary database when the home
has never launched agy. Export onto the same store is a duplicate
with a new ID; migrate onto the same store is refused.

Export to a file: select a session → `e` → `f`. The same directory
picker opens. Choosing a directory writes `<title>.session.json` there;
`/` types a full file path. Preview → `y` writes the file. The source
session stays where it is. An existing file is overwritten, and the
previous bytes are copied to the backup dir first.

Tool calls and the import budget: a Claude or Codex export keeps every
tool call (name, input, result, error flag) on its assistant turn; the
file stores up to 8 KB of input and 16 KB of output per call. Imports
write tool calls as readable text inside the assistant turn
(`[Tool call: Bash]` … `[Tool result]` …), never as native tool records,
so the target model sees what was run and what came back. The imported
history is capped at 64 KB (`ASM_IMPORT_BUDGET`, in bytes, minimum
8192). Over the cap, tool inputs and results are shortened first; if it
still does not fit, whole exchanges are kept in this order: the last
one, the first one, then newest to oldest. A note at the start of the
history says what was left out. Thinking blocks, attachments, Claude
Code's own error notices and subagent sidechains are not exported.

Import from a file: `i` opens a file picker (directories and files).
Enter opens a directory or selects a `.session.json` file. Pick the
target agent, then the project directory **on this machine**. The path
saved in the file is only a default when that directory exists here, so
a file from another computer is not written at the other computer's
path. Preview → `y`. The copy gets a new UUID. `import-file --cwd` is
that local directory; omit it only when the recorded path is already a
directory on this machine.

Resume commands: `claude --resume <id>`, `codex resume <id>`,
`grok --resume <id>`, `agy --conversation <id>`, `qwen --resume <id>`,
`muse resume <id>`.

### Headless

```sh
# list everything
./agents-session-manager scan
./agents-session-manager scan --json --orphans

# rewrite one agent's sessions from an old project path to a new one
./agents-session-manager remap --agent claude --from /path/to/dir1 --to /path/to/dir2 [--yes]

# rename by GUID or by the current session name
./agents-session-manager rename --agent claude --id 0664494f-279a-4d7d-a398-2c83039d6885 --to "Widget v2" --yes
./agents-session-manager rename --agent grok --name "Fix the frobnicator" --to "Frobnicator v2"
./agents-session-manager rename --agent muse --session "update" --to "Ship it" --yes

# copy a session into another agent (--move archives the source)
./agents-session-manager export --from claude --to grok --id 0664494f-279a-4d7d-a398-2c83039d6885 --yes
./agents-session-manager export --from qwen --to claude --name "hi from qwen" --move --yes

# write a portable transcript, then load it into any agent
./agents-session-manager export-file --from claude --id 0664494f-279a-4d7d-a398-2c83039d6885 --out ~/sessions/widget.session.json --yes
./agents-session-manager import-file --file ~/sessions/widget.session.json --to grok --yes
./agents-session-manager import-file --file ~/sessions/widget.session.json --to qwen --cwd /path/to/project --yes

# extra homes (also: --claude-dir, --codex-dir, --grok-dir, --qwen-dir, --muse-dir)
./agents-session-manager config list
./agents-session-manager config add-dir grok /path/to/alt-grok
./agents-session-manager config rm-dir grok /path/to/alt-grok
```

`remap`, `rename`, `export`, `export-file`, and `import-file` print the
plan and ask for confirmation unless `--yes` is given. `--session`
accepts either a GUID or a title. `--id` / `--name` are the same
selectors spelled out. A title must match exactly one session
(case-insensitive). Multiple homes for the same agent need `--store`
(`remap`/`rename`), `--from-store` (`export` / `export-file`), or
`--to-store` (`export` / `import-file`).

## Safety model

- **Preview first** — remap, export/migrate, file export/import, and
  headless mutating commands show the full action list before anything
  touches disk.
- **Backup before every mutation** — originals are copied to
  `~/.agents-session-manager/backups/<timestamp>-<agent>/` (including the
  sqlite index) before the corresponding action runs. Deletes are *moves*
  into that backup dir, never `rm`.
- **Exact-match rewrites** — `cwd` values are rewritten only when the full
  JSON value matches (`/a/b` never clobbers `/a/b10`), preserving each
  file's formatting and mtime.
- **Active-session guard** — Grok sessions listed in
  `~/.grok/active_sessions.json` (pid still alive), agy conversations
  whose `presence/<id>.lock` is flocked, qwen `.runtime.json` pids that
  are still alive, and muse `.session.lock` files that are flocked are
  refused by remap/delete/rename/export/migrate. Export to a file is
  refused while the source agent is locked. Import from a file is
  refused while the target agent is locked.
- **Running-agent lock** — per agent. If `claude` / `codex` / `grok` /
  `agy` / `qwen` / `muse` is running (process `comm` match, including
  `muse-bin-*` prefix and `qwen-code` on a node cmdline, or a live
  activity marker), that agent's filter tab is red. Selecting the tab
  shows a short `LOCKED  PID …` line for that store only. Remap/delete/
  rename/export/migrate/file import into that agent are refused, as is
  export of its sessions to a file. Locks are re-detected every second
  while the TUI is open (and immediately after a scan, apply, resume, or
  `L`), so an agent that starts or exits after the manager launched is
  reflected without a restart. Stale marker PIDs that now belong to some
  other process are ignored. Resume handoff is still allowed. Headless
  `remap` / `rename` / `export` / `export-file` / `import-file` refuse
  too; `scan` does not.
- **Copy-modify-swap writes** — every in-place mutation is applied to a
  sibling work copy of a snapshot, then swapped over the original. The
  writer probes for a live agent before the snapshot, before the swap,
  and after the swap. After the swap the on-disk bytes are compared to
  the copy we just wrote; a mismatch (or an agent appearing after the
  swap) is a **WARNING** about possible concurrent-writer corruption.
  A probe that fails *before* the swap aborts and leaves the original
  untouched.
- **Conflict detection** — remapping into a project dir that already has a
  colliding `memory/`, sidecar dir, etc. fails before applying.
- No automatic rollback: if an apply fails mid-plan, stop and inspect —
  everything overwritten or moved has a pristine copy in the backup dir.

## Environment overrides

`CLAUDE_CONFIG_DIR`, `CODEX_HOME`, `GROK_HOME`, `GEMINI_HOME`,
`QWEN_HOME`, `MUSE_HOME` and `MUSE_CONFIG` are respected (used by the
test suite to run against sandboxed copies). Muse also honors
`XDG_DATA_HOME` / `XDG_CONFIG_HOME` when the dedicated overrides are unset.

### Extra agent homes

These CLIs can keep sessions outside the default path. Extra roots show
up as `agent@<basename>` tabs.

| Agent | Official override | Default |
|---|---|---|
| Claude | `CLAUDE_CONFIG_DIR` | `~/.claude` |
| Codex | `CODEX_HOME` | `~/.codex` |
| Grok | `GROK_HOME` | `~/.grok` |
| Qwen | `QWEN_HOME` | `~/.qwen` |
| Muse | `XDG_DATA_HOME/muse` (also `MUSE_HOME`) | `~/.local/share/muse` |
| Antigravity (`agy`) | none | `~/.gemini` only |

```sh
# persist — or in the TUI: select the agent tab, then `a`
./agents-session-manager config add-dir grok /path/to/alt-grok
./agents-session-manager config list
./agents-session-manager config rm-dir grok /path/to/alt-grok

# this run only
./agents-session-manager --grok-dir /path/to/alt-grok
./agents-session-manager scan --codex-dir /path/to/alt-codex
./agents-session-manager remap --agent qwen --store /path/to/alt-qwen \
    --from /old --to /new --yes
```

Settings live in `~/.agents-session-manager/config.json` (`ASM_CONFIG`
overrides the path). Resume sets the matching env var so the CLI hits
that store.

A running process only locks the home it is actually using (`CLAUDE_CONFIG_DIR`
/ `CODEX_HOME` / `GROK_HOME` / `QWEN_HOME` / `MUSE_HOME` or `XDG_DATA_HOME`
in `/proc/<pid>/environ`, Claude's `--json-path`, or open files under the
store). Unbound processes lock only the default home.

## Tests

```sh
go test ./...
```

Includes an end-to-end test that copies the machine's *real* agent data
into a temp sandbox, simulates a folder move, remaps every discovered
agent through the production code paths, and verifies the sessions come
back healthy (skips on machines without agent data). Claude's
path-encoding scheme is pinned against a directory name observed from an
actual `claude` run.

## Known limitations (v1)

- Linux-first; macOS shares the same storage paths and has darwin
  build targets, but the TUI is untested on a Mac.
- Codex transcripts keep their date-based location after a remap (only
  `cwd` changes), which matches how Codex resolves sessions.
- Grok's `events.jsonl`/`chat_history.jsonl` may mention the old path
  inside message *content*; those are conversation text, not resume state,
  and are left untouched.
- Agy conversation databases store workspace URIs inside protobuf blobs;
  those are not rewritten (a length change would corrupt the db). Resume
  listing uses `conversation_summaries.workspace_uris` and `projects.json`.
- Muse `session-index.search_text` may still mention the old path after a
  remap (picker search only). Resume-by-id uses `workspace_key`.
- Rename changes the **display title / session name**, never the UUID.
  Claude rewrites or appends an `ai-title` record; Grok updates
  `summary.json` plus the search index; Muse sets `title` and
  `session_name` (and bumps `session_name_revision`); Agy updates
  `conversation_summaries.title` and appends a history line. Codex has
  no official title field, so this tool writes a `<transcript>.title`
  sidecar that only this listing reads. Qwen writes `title` into
  `.runtime.json` (preferred by this listing; Qwen itself may still
  show the first user message).
- Resume handoff runs the agent binary found in `PATH` (or
  `~/.grok/bin/grok`); the TUI resumes when the agent exits.
