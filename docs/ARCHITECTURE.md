# Architecture

A map of Yata for contributors and coding agents: where things live, how a
tracker's stats travel from its API to the screen, and the rules that keep the
pieces apart. It points at the code rather than repeating it, and each package
opens with a doc comment that has the detail.

Yata is a single Go binary with a TypeScript frontend. It serves one page, a
JSON API under `/api`, and runs a few background loops. State lives in two
files: `config.json` (what you configured) and `yata.db` (SQLite: what Yata
has learned and recorded).

## Repository layout

| Path | What lives there |
|---|---|
| `cmd/yata/main.go` | Startup: flags, config, defs, database, background loops, HTTP server. |
| `internal/api` | HTTP router, middleware and every JSON handler, one file per area. Also the refresh cycle (`stats.go`). |
| `internal/defs` | Loads tracker and type definitions from `defs/` and resolves what applies to a tracker. |
| `internal/defbundle` | The signed file that brings newer definitions and pathways data without a new Yata. |
| `internal/fetch` | API fetchers, chosen by a type's `api.kind`. All output uses canonical field names. |
| `internal/scrape` | Profile-page scraper and the scrape rate-limit policy. |
| `internal/stats` | The stats engine: stat layers, the merge, history, growth rates, derived account fields. |
| `internal/store` | SQLite: schema, layers, history, logs, auth, alerts. |
| `internal/config` | Owns `config.json`: in-memory copy behind a mutex, atomic saves, backups. |
| `internal/safetycopy` | Copies `config.json` and the database before a newer version first opens them. |
| `internal/notify` | Alert rule engine and notification destinations (generic webhook, Discord, Telegram, Gotify). |
| `internal/torrentclient` | What the torrent clients Yata reads directly have in common, and what trackers' messages about a torrent mean. |
| `internal/qbittorrent` | Reads a qBittorrent through its Web API. |
| `internal/deluge` | Reads a Deluge through its Web UI's JSON API. |
| `internal/pathways` | Invite-path engine over the community dataset in `defs/pathways/routes.json`. |
| `internal/models` | Shared structs. No tracker-specific data. |
| `internal/parse` | Size, duration and number parsing shared by fetch, stats and the API. |
| `internal/netguard`, `redact`, `fsperm`, `ident` | Outbound-request limits, credential redaction, file permissions, how Yata identifies itself to trackers. |
| `internal/logging`, `version` | Rolling logger with an in-memory tail for the Logs tab; the build version. |
| `web/src` | Frontend source (TypeScript, Vite). Built into `static/`. |
| `static/`, `templates/index.html` | Built frontend, CSS, icons, themes; the single HTML page. |
| `defs/` | Tracker definitions (`trackers/`), platform types (`types/`), pathways data, opt-outs, templates. |
| `tools/` | Dev tools: `pathsync` (pathways import; `-audit` lists route text the defs' ranks can't match), `genversions`, `defsdoc`, `defbundle` (builds and signs the definitions file for the `definitions` workflow; `-newkey` makes a key), `demoseed` (a demo instance whose trackers are made up), `screenshots.mjs` (the README's screenshots, taken from it) and `freeicons.mjs` (which icons free Font Awesome has: run it after changing the version in `templates/index.html`, or the look-alikes in `web/src/utils/lookAlikes.ts`). |

## The big picture

```mermaid
flowchart LR
  B[Browser<br/>web/src] -->|/api| R[Router<br/>hostGuard · auth · cross-site check]
  R --> H[Handlers<br/>internal/api]
  L[Background loops<br/>cmd/yata] --> RC[Refresh cycle<br/>api/stats.go]
  H --> RC
  RC --> F[fetch<br/>by api.kind]
  RC --> S[scrape<br/>policy-gated]
  F --> T[(Tracker APIs)]
  S --> T
  F --> E[stats engine]
  S --> E
  E --> DB[(yata.db)]
  H --> C[(config.json)]
  D[defs/*.json] --> REG[defs registry]
  REG --> F
  REG --> S
  REG --> E
  RC --> N[notify<br/>alert rules]
  N --> W[Webhook · Discord · Telegram · Gotify]
  N --> DB
```

## One refresh, start to finish

The server-side loop in `cmd/yata/main.go` calls `api.RunRefreshCycle` every
refresh interval (default 30 minutes, floor 15), whether or not a browser is
open. The UI's Refresh and Retry buttons run the same code at once through
`POST /api/stats/refresh` and `POST /api/stats/{id}/refresh`. Otherwise the page
reads `GET /api/stats`, which answers from what is stored and contacts nothing:
it reads it on load, every minute and every refresh interval. For each enabled
tracker, `refreshTracker` (`internal/api/stats.go`):

1. **Gates.** Opted-out, retired (shut-down) and manual-entry trackers are
   never contacted; the last two's stored stats are returned as they are. The loop's
   min-age guard skips a tracker that a Refresh fetched moments ago.
2. **Fetches.** `fetch.Client.Fetch` resolves the tracker's def and type,
   picks the fetcher for `api.kind`, then applies the def's `api_drop_fields`
   and `api_field_map` and normalises values. Lists and objects are dropped,
   except `active_events`. The result is a flat map of canonical fields.
3. **Saves the API layer** (`stats.SaveAPI`), records the connection outcome
   and the per-channel check status, compares returned fields against the
   def's declared capabilities (`capdrift.go`), and refreshes a tracker-served
   group ladder if the def has one (`groupladder.go`).
4. **Falls back to a scrape** only if the API failed, and only if the scrape
   policy allows it (`tryScrapeFallback`).
5. **Merges and records.** `stats.Merged` builds the view the UI shows, then
   `RecordHistory` stores numeric fields for sparklines and long-range charts.
6. **Notices changes.** A rank change is recorded as a tracker event.
7. **Evaluates alerts** (`notify`): connection rules, stat rules, target goals
   and pinned pathways. Matches are recorded for the in-app alerts panel and
   sent to any configured destinations.

Profile scrapes also run on their own, through `POST /api/scrape/{id}`, which
the frontend's per-tracker button and auto-sync call. Every scrape, whatever
triggered it, goes through the same policy check (`internal/scrape/policy.go`)
and the persistent `scrape_log`, so nothing can hammer a tracker's site. If the log can't be read,
the scrape is refused (`ledger_error`). A Test of a tracker that isn't saved yet never scrapes: it
has no log to count against. Nor is a tracker scraped without an approval from its staff in its def
(`approved_by`): `defs.ResolveScrape` turns scraping off for a tracker with no def or an unapproved
one, whatever its type allows, and the policy says `not_approved`.

## Stat layers and the merge

Each tracker's stats are stored as separate **layers** in `stat_layers`:

| Layer | Written by |
|---|---|
| `api` | The fetcher, on every successful refresh. Replaced whole each time. |
| `scrape` | The profile scraper. |
| `qui` | Seed size, average seed time, and problem and still-need-seeding counts from the torrent clients Yata reads, added up. One reached in two ways, through qui and directly, counts once. |
| `manual` | Values typed in by the user, seeded from `config.json` at startup. |

`stats.Merged` reads them in priority order, **api → scrape → manual**. The
qui setting slots `qui` in ("missing": after scrape; "prefer": before scrape;
never above the API); its average seed time, an estimate, comes after everything. The first layer with a meaningful value wins each field,
and each field keeps its source, which drives the coloured dots in the UI. Two
refinements:

- **A stale API is demoted.** If the API layer is over three days old and a
  newer scrape exists, the scrape moves above it (`demoteStaleAPI`).
- **A zero doesn't close a field.** Some APIs send 0 for fields they don't
  populate, so a real number from a lower layer still fills it.

After the merge, derived fields are added (account age, login countdown,
login immunity from rank, and whether hit and runs need attention) and
time-bound fields like events expire on read. Hit and runs need attention
while any are open, where the tracker reports open ones; where it keeps only
a lifetime count, for a set number of days after the count rises in the daily
history (`internal/stats/hnr.go`).

## Definitions: all tracker knowledge is data

Yata contains no tracker-specific code. Everything one tracker needs lives in
`defs/trackers/<key>.json`; everything a platform needs lives in
`defs/types/<type>.json`. A tracker can go away at any time, and removing it
should mean deleting one file.

- **Type defs** describe software (UNIT3D, a Gazelle fork, NexusPHP, …): which
  fetcher, its auth, stock field names and the baseline capabilities.
- **Tracker defs** describe one site: its URL, rank ladder (`groups`) with
  requirements and perks, account `rules` (ratio floor, seed days, login gap),
  invite requirements, scrape limits and labels, and its API differences from
  the type: `api_field_map`, `api_drop_fields`, `capabilities.api_stats_add` /
  `_omit`, or a full custom `api` block. On a UNIT3D def, an `api` block's
  path mappings (`field_map`, `byte_fields`, `age_fields`, …) read nested
  `/api/user` values and fill only fields the top level doesn't report.
- **Resolution** (`internal/defs/resolve.go`): built-in defaults → type →
  tracker → user config. Rate limits combine conservatively: the longest
  interval and the smallest daily cap win, and any disable flag wins.
- `defs/optout.json` lists trackers whose operators asked not to be supported.
  They can't be added, and one added earlier or by hand is hidden, its history
  included (`shownTrackers` in `internal/api/inuse.go`): only a row to delete it
  stays, in Settings → Trackers.
  `retired` marks a shut-down tracker: kept for its history, never contacted,
  and counted as disabled (`inUse` in `internal/api/inuse.go`).
- **Definition updates** (`internal/defs/published.go`): the `definitions` workflow
  publishes every def, the pathways data and the opt-outs as one signed file
  on the `definitions` branch, with the git ids of each file's earlier versions.
  A downloaded one is kept beside the database and laid over `defs/` in memory:
  it replaces only files Yata published itself, never one the user edited or a
  tracker they defined themselves, and never uses a def this build can't read
  without a warning. The dialog names each of the user's trackers whose key or
  cookie would go to a new address (`movedKeys`). So a def that needs
  a new Yata must use a new field or value, or raise `schema_version`. A type
  that the user's own def doesn't load with stays as installed.
- Templates documenting every field: `defs/templates/tracker.template.jsonc`
  and `type.template.jsonc`.

### Fetchers by `api.kind`

| Kind | Used by | Notes |
|---|---|---|
| `unit3d` | UNIT3D trackers | `/api/user`; byte counts converted; forks covered by def field maps. |
| `custom` | Custom APIs, Gazelle forks with tokens (`gazelle_antneb`), NexusPHP, Traxary | Path, auth, field map, byte fields, success check, all from the def. |
| `gazelle_json`, `gazelle_games` | Gazelle `ajax.php` sites, GazelleGames | Dedicated fetchers for those response shapes; an `ajax.php` def can add actions (`api.ajax_actions`) and map their fields. |
| `demo` | `test` type | Serves `test_data.json`; no network. |
| `none` | `manual`, `scrape_only`, `unknown` | No API request is made. |

A def with its own `api.path` always uses `custom`, whatever its type.

## Storage

| Where | What |
|---|---|
| `config.json` | Server settings, trackers (with API keys and cookies), targets, alert rules and destinations, display settings. Only `internal/config` reads or writes it. |
| `yata.db` → `stat_layers` | Current value of every field, per tracker and layer. |
| `history`, `history_daily` | Fine-grained points (14 days) and daily rollups (default about 2 years) for charts and growth rates. |
| `scrape_log` | Every scrape attempt (30 days); the persistent basis for scrape rate limits. |
| `tracker_events`, `connection_daily` | Rank changes and connection timeline; daily uptime rollups. |
| `tracker_checks` | Last outcome per channel (API, scrape) for the Status column and Test modal. |
| `group_ladders` | Ladders served by a tracker's own endpoint. |
| `client_memory` | Where each torrent client had torrents when it was last read, and each qui's last tracker customizations. |
| `alerts` | Recorded alerts for the in-app panel. |
| `auth`, `sessions`, `recovery_codes`, `api_tokens` | Login account, sessions, 2FA recovery codes, integration tokens. |

A housekeeping loop prunes these on their retention windows every six hours.

Settings are changed with `PATCH /api/settings`, which takes only the fields to change and applies
them under one lock (`config.PatchSettings`); a full-object `PUT` is refused. Code that changes a few
settings uses `PatchSettings` too, never "read `Settings()`, edit, `UpdateSettings`", which would put
back anything changed in between. The hostname list is edited by name for the same reason
(`allowed_hosts_add`, `allowed_hosts_remove`). Tracker edits follow the same rule: `PUT /api/trackers/{id}`
leaves any field missing from the body as stored, and the Edit form sends only the fields changed
since it opened. The one exception: a `url` on another origin clears a key or cookie that is
omitted or masked, so a credential never follows the tracker to a new host.

The reverse holds too: a typed key or cookie is meant for the address the form showed. The Edit
form sends that address as `expected_url`. If the stored address has since moved to another origin,
the write is refused with 409 and nothing changes (`config.EditTracker` checks under the same lock
as the save).

The torrent clients aren't saved with the settings. Each has an id, and `/api/clients` adds, changes
and removes one at a time, answering with the whole list. An address is stored only once Yata has
logged in at it, so a login is sent when Connect is pressed and never as it is typed: a few wrong
ones make qBittorrent block Yata's address.

One read directly can be the backup for another of the same software, or for an instance of a qui
(`backup_for`; `config.CanBackUp` has the rules). It is left alone while a pass can read that one,
and read in its place when it can't. When that one is switched off or removed, it counts with the
others. `GET /api/clients/{id}/same` finds the client it could be the backup for by comparing their
torrents, which the page does after a connect and under Edit.

A client that can't be read holds up only the trackers it had torrents on: their numbers stay as they
were, while the others follow the clients that answer. `client_memory` keeps those trackers, so it
works after a restart too (`api/clientmemory.go`). One that was never read at its address could have
torrents anywhere, so it holds up every tracker. One that was the same as another client holds up
none while that one is read.

Alerts work the same way. The editor saves with `PATCH /api/notifications`: the rules and
destinations it changed (whole items, matched by id), the ids it deleted, and the fields of the
digest and the client-down notice it changed. `config.PatchNotifications` applies them to the
stored config under the lock and keeps nothing if the save fails. `PUT /api/notifications` still
replaces everything it names, which is what Import means.

Every write to `config.json` works like that: if the save fails, the in-memory config is put back,
so a 500 is never followed by requests that use a change the disk never got. On the database side, a
refresh whose fetched stats can't be stored reports `store_error`, not a fresh success.

## Frontend

`web/src` is plain TypeScript built by Vite (`npm run build` in `web/`) into
`static/dashboard.js`, loaded by `templates/index.html`. There is no framework:
views render HTML strings and re-render on state changes.

- `main.ts`: boot (settings → trackers and ranks → stats → scrape status → render) and
  the 5-minute UI refresh. **Stale-data rule:** cached stats are merged, never
  blanked, so a failed refresh keeps showing the last good values.
- `utils/nav.ts`: every page's address (`#/grid`, `#/tracker/<id>`,
  `#/settings/alerts`). Only an address shows a page, so to change page call
  `go()`; `main.ts` (`showRoute`) draws it.
- `api.ts`, `types.ts`, `state.ts`: API calls, response types, shared state.
- `views/`: grid, table, the filter bar they share, tracker detail, history
  charts, pathways, summary cards.
- `components/`: the tracker panel (add or edit a tracker), the Settings page
  and its account section, alerts, targets, the torrent clients, the Test modal, logs, tokens,
  charts.
- `utils/`: formatting and parsing (keep `units.ts` in step with
  `internal/parse`), group requirements, pacing, history aggregation.

## Feature map

| Feature | Backend | Frontend |
|---|---|---|
| Targets and goal pacing | `api/targeteval.go`, `pacing.go`, `trends.go` | `components/targetsPopover.ts`, `utils/pacing.ts` |
| Rank ladder and capabilities | `defs/capabilities.go`, `api/groupladder.go` | `views/detail.ts`, `components/capabilities.ts` |
| Next rank (both sides tested with `api/testdata/next_rank.json`) | `api/goal.go` | `views/coach.ts` |
| Alerts and weekly digest | `internal/notify`, `api/alerts.go`, `digest.go` | `components/alertsPanel.ts`, `alertsTab.ts` |
| Pathways (invite routes) | `internal/pathways`, `api/pathways.go` | `views/pathways.ts`, `utils/pins.ts` |
| Dashboard filters | `api/stats.go` (a disabled tracker's stored stats) | `utils/filters.ts`, `views/filterBar.ts` |
| Torrent clients: qui, or qBittorrent and Deluge directly | `api/torrentsources.go`, `qui.go`, `quiseed.go`, `quiproblems.go`, `quineeds.go`, `clients.go`, `clientdown.go`, `clientmemory.go`, `internal/torrentclient`, `internal/qbittorrent`, `internal/deluge` | `components/clients.ts`, `qui.ts` |
| Import from Prowlarr or Jackett | `api/prowlarr.go`, `jackett.go` | Add-tracker modal |
| Alert: Prowlarr stopped using a tracker | `api/prowlarrstatus.go` | `components/alertsTab.ts` |
| Tracker test and type detection | `api/trackertest.go`, `trackerdetect.go` | `components/trackerTest.ts` |
| Login, 2FA, API tokens | `api/auth.go`, `auth_2fa.go`, `totp.go`, `tokens.go`, `logins.go` | `components/tokensTab.ts` |
| Config export, import and backups | `api/config.go`, `internal/config/backup.go` | Settings |
| Update check | `api/updates.go` (reads `versions.json`, and `CHANGELOG.md` for what is new) | Settings, `components/updateDialog.ts` |
| Definition updates | `api/defupdates.go`, `internal/defs/published.go`, `internal/defbundle` | the same |

## Background jobs

| Job | Cadence | Where |
|---|---|---|
| Refresh and alert evaluation | Refresh interval (default 30 min, floor 15), first run 20 s after start | `api.RunRefreshCycle` |
| Torrent client down or back | Each refresh cycle | `api.watchClients` |
| Weekly digest | Checked every 5 min | `api.RunDigestIfDue` |
| Config backups (opt-in) | Checked hourly | `runScheduledBackup` |
| Housekeeping (pruning) | Every 6 h | `cmd/yata/main.go` |
| Update check (opt-in) | Daily | `api.StartUpdateChecker` |

## Security boundaries

The detail is in [SECURITY.md](SECURITY.md). In the code:

- **Inbound:** `hostGuard` (allowed hostnames), `blockCrossSite` (rejects
  cross-site state changes), `requireAuth` / `requireAuthOrToken`. A token reaches
  only those of `/summary`, `/highlights`, `/history/series`, `/standing`
  (read-only) and `/logins` (records a login) that it was given.
- **Outbound:** `netguard` limits where server-side requests may go;
  `ident` sets how Yata identifies itself to trackers.
- **At rest and in logs:** `fsperm` keeps state files owner-only; `redact`
  strips credentials from errors and logs before they are written.

## Making changes

- **Support or fix a tracker:** edit its def. If the def needs something it
  can't express, add a generic def field and resolve it in `internal/defs`.
  Never branch on a tracker's name or URL in Go.
- **Add a canonical stat field:** add it where it's produced (fetcher or scrape
  labels), give it a history extractor in `internal/stats` if it's numeric,
  label and format it in the frontend, and list it in capabilities if a ladder
  requirement depends on it.
- **Add a platform:** a new type def, and a fetcher kind only if `custom`
  can't describe the API.
- **Tests:** `go vet ./... && go test ./...`, and `npx tsc --noEmit` in `web/`. Test mechanisms with a made-up def written in the
  test (see `unit3dForkRegistry` in `internal/fetch/fetch_test.go`), not with a
  real tracker's def. Type-level tests against `defs/types` are fine.
- After editing a def, reload definitions in Settings (or `POST /api/defs/reload`):
  load errors and warnings show as notices. A running Yata otherwise keeps the
  defs it loaded at startup.

More: [SETUP.md](SETUP.md) (running it), [API.md](API.md) (HTTP API),
[CONTRIBUTING.md](CONTRIBUTING.md) (workflow), [SECURITY.md](SECURITY.md).
