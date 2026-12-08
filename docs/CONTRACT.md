# BegBegLatex — architecture and API contract

Local, single-user LaTeX editor with an Overleaf-like UI. Primary goal: **continuous recompilation that never stops as the project grows** (Overleaf free has a 10 s compile limit; we have none).

## Shape
- One Go binary (`begbeglatex`), Go 1.27, standard library first. The built web UI is embedded with `embed`. Cross-compiled from Windows to `darwin/arm64`, `darwin/amd64` and `windows/amd64` (CGO_ENABLED=0).
- On start it listens on `127.0.0.1:<free port>` and opens the default browser at `http://127.0.0.1:<port>/?t=<session token>`. Second launch focuses the running instance (lock file with port) instead of starting another.
- Mac delivery: `BegBegLatex.app` (Info.plist + universal or per-arch binary), zipped → `BegBegLatex-mac.zip`. Single file for the user.

## Layout
```
go.mod
cmd/begbeglatex/main.go          # [backend] startup, browser open, single instance, shutdown
internal/server/                 # [backend] HTTP routes, auth token, SSE
internal/project/                # [backend] projects, files, path guard, templates, zip import/export
internal/compile/                # [backend] scheduler, tectonic + latexmk runners, logparser, synctex
internal/history/ internal/comments/ internal/git/ internal/engine/ (tectonic download + detection)
web/                             # [frontend] UI source (from the previous renderer work), built by esbuild into web/dist (embedded)
scripts/                         # [devops] build + mac packaging
test fixtures next to packages (Go tests); web tests with vitest
```

## Storage
- Projects: `~/Documents/BegBegLatex/<project-id>/` (Windows: Documents too). Plain folders. Metadata in `<project>/.begbeg/` (project.json, history/, comments.json, build/). `.begbeg` hidden from the tree.
- App data: macOS `~/Library/Application Support/BegBegLatex/` (Windows `%APPDATA%\BegBegLatex`): prefs.json, registered external folders, `engine/` (tectonic binary), tectonic package cache stays in tectonic's own cache dir.
- Every client path is project-relative; server rejects absolute, `..`, symlink escapes, `.begbeg` and `.git`; on Windows also device names, trailing dots/spaces, `:` and 8.3 short names (any segment containing `~` followed by a digit).
- Served PDFs live in `.begbeg/build/.served-<buildId>.pdf` (+ `.synctex.gz`); `build/current` holds the current build ID. Unprefixed copies from older versions are renamed on first read.

## Engine
- Default **Tectonic** 0.17.x. If not present, download the official release asset for the current OS/arch from GitHub releases (`tectonic-typesetting/tectonic`, verify size + SHA-256 published in the release, or pin hashes in code) into `engine/` on first compile, with progress shown in UI. Packages are fetched on demand by tectonic and cached (least disk use).
- If TeX Live is present (`latexmk` in PATH, `/Library/TeX/texbin`, `/usr/local/texlive/*/bin/*`, `/opt/homebrew/bin`), the user may choose `latexmk` with pdflatex/xelatex/lualatex. Engine setting: `auto | tectonic | latexmk`; auto = tectonic.
- Tectonic flags: `-X compile <main> --outdir .begbeg/build --keep-intermediates --keep-logs --synctex -Z continue-on-errors` (untrusted mode on unless the project enables shell escape). Fast pass: `--reruns 0`. Full pass: default reruns (bibtex handled by tectonic).
- latexmk: argument arrays, `-interaction=nonstopmode -file-line-error -synctex=1 -outdir=<abs .begbeg/build>`, `-no-shell-escape` default. latexmk hands file names to `/bin/sh` inside double quotes, so with latexmk the main file path, the project folder path and the focus file must not contain any of `` ` $ " ' \ ; | & ( ) < > * ? [ ] ! `` or control characters: such a main or folder fails the compile with an error entry naming the characters (rename or use Tectonic); such a focus file only turns focus mode off (info entry).

## Known engine behaviour
- Tectonic 0.17 has no job-name option. Draft, focus and fast passes with a previous `.aux` compile through `.~begbeg-<main>`; `\jobname` stays `<main>` but build artefacts are named `.~begbeg-<main>.*`.
- Tectonic `--untrusted` still reads absolute paths (verified in container). latexmk runs with `openin_any=p`/`openout_any=p`.

## Continuous compile scheduler (core feature, unit tested)
- Triggers: file write via API, external file change (polling watcher, 500 ms, no extra deps unless justified), manual Recompile.
- While a compile runs and for 1 s after it, the watcher still publishes `fs` events but holds back recompiles: engine outputs (build extensions, minted/pythontex/externalize files and folders) are dropped; any other change triggers exactly one compile when the window ends. An edit is never dropped.
- Debounce (pref `compileDelayMs`, default 800). Never more than one compile per project. If a change arrives during a compile, mark dirty and start one more compile immediately after it finishes with the latest files (coalescing; no kill-restart loop, so big projects still produce PDFs).
- Two phases: while edits keep coming → fast pass; after `fullPassIdleMs` (default 3000) with no edits → full pass (reruns, bibliography). Manual Recompile = full pass.
- No timeout by default (pref `compileTimeoutSec`, 0 = none). Auto-compile is never disabled by the app itself.
- On error the last good PDF stays served; status shows errors.
- Options: draft images (`\PassOptionsToPackage{draft}{graphicx}` via a generated wrapper main file), focus mode (`\includeonly{<current file>}` via wrapper), stop-on-first-error.
- Every compile records duration; status event includes it.

## HTTP API (JSON unless noted; all require header `X-BegBeg-Token` except `/api/session`; no cookies; Host/Origin/Sec-Fetch-Site checked against 127.0.0.1:<port>)
```
POST /api/session {nonce}              -> {token}; unauthenticated; 401 spent/expired/unknown nonce, 429 over 10/min
     # (a nonce that is not 32 lower-case hex digits gets 401 without counting against the limit)
POST /api/launch-nonce                 -> {nonce}   # single use, 60 s; used by a second launch of the app
POST /api/quit                         -> 204, then the server shuts down
GET  /api/info                         -> {version, os, arch, engines:{tectonic:{installed,version}, latexmk:{found,path}}, git:bool}
GET/PUT /api/prefs                     # {theme,fontSize,keymap,wrap,autoCompile,compileDelayMs,fullPassIdleMs,compileTimeoutSec,spellcheck,pdfDarkMode}
GET  /api/projects                     -> [{id,name,path,updatedAt,mainFile}]
POST /api/projects {name,template}     # templates: blank, article, report, beamer, letter, cv, thesis, book, poster
POST /api/projects/{id}/rename {name} | /duplicate | DELETE /api/projects/{id} (to OS trash where possible, else .begbeg-trash)
POST /api/projects/open-folder {path}  # register an existing folder (UI asks for path; no native dialog)
POST /api/projects/import (multipart zip, zip-slip safe) | GET /api/projects/{id}/export (zip, excludes .begbeg)
GET/PUT /api/projects/{id}/settings    # {mainFile, engine, compiler, stopOnFirstError, shellEscape, draft, focusMode, focusFile, bibcmd}
POST /api/projects/{id}/watch | /unwatch  # UI calls on open/close; enables the polling watcher
     # optional X-BegBeg-Client: <hello clientId> ties the watch to that SSE stream (released 10 s after it
     # closes); without it, watches are released 10 s after the last SSE stream closes
GET  /api/projects/{id}/tree           -> [{path,type,size,mtime}]
GET  /api/projects/{id}/file?path=     # raw bytes with content-type; text files utf-8
PUT  /api/projects/{id}/file?path=     # body = content (text or binary); triggers scheduler
POST /api/projects/{id}/file/mkdir|rename|delete {path,to?}
POST /api/projects/{id}/upload?dir=    # multipart, multiple files
POST /api/projects/{id}/compile {full?:bool} | POST /api/projects/{id}/compile/stop
GET  /api/projects/{id}/status         -> {state:'idle'|'queued'|'running'|'done'|'error', phase, buildId, durationMs, counts, lastGoodBuildId}
GET  /api/projects/{id}/pdf[?v=<buildId>]  # header X-BegBeg-Build: <buildId served>; without v: last good PDF; with v: that build
     # while it is kept (the current and the previous good build), else 404; CSP "default-src 'none'; sandbox"
GET  /api/projects/{id}/log            -> {raw, entries:[{level,file,line,message}]}
GET  /api/projects/{id}/synctex/forward?file=&line=&col= -> {page,x,y,w,h}
GET  /api/projects/{id}/synctex/inverse?page=&x=&y=      -> {file,line}
     # parse .synctex(.gz) in Go (tectonic has no synctex CLI)
GET  /api/projects/{id}/history | POST .../history {label} | GET .../history/{snap} | POST .../history/{snap}/restore
GET/PUT /api/projects/{id}/comments    # [{id,type:'comment'|'change',file,from,to,quote,text,author,createdAt,resolved,replies[],change?}]
GET  /api/projects/{id}/git/status|log ; POST .../git/init|commit {message}|remote {url}|push|pull   # system git, GIT_TERMINAL_PROMPT=0
     # git runs with an empty app-owned core.hooksPath, core.fsmonitor=false, protocol.ext.allow=never,
     # submodule.recurse=false, status.submoduleSummary=false, diff.external=, commit.gpgsign=false,
     # tag.gpgsign=false; status uses --ignore-submodules=all, pull --no-recurse-submodules.
     # Repository config (local and worktree scope, `git config --list --show-scope --no-includes`) is
     # allowlisted: core.{repositoryformatversion,filemode,bare,logallrefupdates,ignorecase,
     # precomposeunicode,symlinks,autocrlf,eol}, remote.<n>.{url,pushurl} (must pass the remote URL rules),
     # remote.<n>.fetch, branch.<n>.{remote,merge,rebase}, user.{name,email}, init.defaultbranch,
     # pull.{rebase,ff}, extensions.objectformat. Any other key (extensions.worktreeConfig included) is
     # refused with 409 {code:'unsafe_repo_config', message:<key and reason>}. Init refuses a .gitignore
     # that is not a regular file.
GET  /api/events                        # SSE (max 32 streams, then 503); first event `event: hello`, `id: <clientId>`,
     # data {type:'hello', clientId}; Last-Event-ID: <clientId> on reconnect keeps the ID; ": ping" every 15 s
     # then: {type:'compile', projectId, state:'queued'|'running'|'done'|'error', phase, buildId, lastGoodBuildId?, durationMs, counts} | {type:'fs', projectId, paths} | {type:'engine', state, progress}
```

## Response shapes the UI relies on
- Errors: `{code, message}` (UI also accepts `{error:{code,message}}`).
- Compile event: `{type:'compile', projectId, state, phase:'fast'|'full', buildId, lastGoodBuildId?, durationMs, counts:{errors, warnings}}`.
- `buildId` is the compile the event or status is about, good or not. `lastGoodBuildId` is the build `GET .../pdf` serves; after a failed compile it differs from `buildId`. Status always fills it when a good build exists (this session or a previous one, `""` otherwise); compile events carry it once the session knows one (absent on the first queued/running events after a restart). Load the PDF with `GET .../pdf?v=<lastGoodBuildId>` and compare `X-BegBeg-Build`; a 404 means that build was pruned (two newer good builds), so refetch the status.
- Engine event: `{type:'engine', state:'downloading'|'verifying'|'ready'|'error', progress:0..1, message?}`.
- Info: `{version, os, arch, git, engines:{tectonic:{installed, version}, latexmk:{found, path}}}`.
- Git: status `{isRepo, branch, remote, files:[{path,status}]}`, log `[{hash,message,author,date}]`, actions `{output}`.
- History: list `[{id, createdAt, label?, auto?}]`, snapshot `{files:{path:text}}`.
- SyncTeX: forward `{page, x, y, w, h}` (points, top-left origin, y = baseline), inverse `{file, line, column?}`.

## Auth (revised after security review)
- The server keeps the 256-bit session token in memory (and in the 0600 lock file for the single-instance handshake only). No cookies.
- Launch: the server mints a one-time launch nonce (128-bit, single use, 60 s TTL) and opens `http://127.0.0.1:<port>/#n=<nonce>`. The fragment never reaches the server, Referer or logs; argv only ever shows a nonce that dies on first use.
- UI boot: read `n` from `location.hash`, immediately `history.replaceState` it away, `POST /api/session {nonce}` → `{token}`; store in `sessionStorage` (`begbeg.token`). On reload the stored token is reused. Without a valid token the UI shows "Open BegBegLatex from the app to continue".
- Every API request sends `X-BegBeg-Token`. `/api/session` is the only unauthenticated route (besides static files) and is rate limited.
- SSE: `GET /api/events` with the header, read through `fetch` + `ReadableStream` (EventSource can't send headers). On (re)connect the UI fetches `GET /api/projects/{id}/status` (`{state, phase, buildId, durationMs, counts, lastGoodBuildId}`) and reloads the log if buildId changed and the PDF if lastGoodBuildId changed.
- PDF and downloads (pdf, export zip): `fetch` with the header → `arrayBuffer`/`Blob` → pdf.js `data` / object URL. No token in URLs.
- Second launch: the new process reads the lock file (same user, 0600), calls `POST /api/launch-nonce` with the token header, and opens the browser with that nonce.

## Security baseline
Bind 127.0.0.1 only. Random 256-bit session token required on every API call; Host and Origin checks (DNS rebinding / CSRF). No CORS. Child processes with argument arrays only, never a shell. Shell escape off by default. Strict CSP on the UI (no remote scripts). Git credentials never read or stored. Tectonic download over HTTPS with hash check.
