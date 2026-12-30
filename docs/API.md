# Yata API reference

Yata exposes a small **HTTP API** for integrations: homelab
dashboards ([Homepage](https://gethomepage.dev/), [Homarr](https://homarr.dev/)),
monitoring, Grafana, or your own scripts. It serves the same numbers the
dashboard shows, straight from Yata's local database.

Two things to know up front:

- **Polling Yata never contacts a tracker.** The integration endpoints serve
  stored data; Yata's own background refresh loop keeps it fresh (default every
  30 minutes). Poll as often as you like — you're only talking to your own box.
- **You choose what each API token may do.** A token only works on the
  endpoints documented here that you ticked for it. The one thing a token
  can write, if you ticked it, is "logged in just now"; none can change a
  setting or read tracker credentials (API keys, session cookies), which need
  the login session.

Base URL: `http://<your-yata-host>:8420` (default port).

---

## Authentication

Create a token in **Settings → Integrations → API access**. The full token
(`yata_` + 40 hex characters) is shown **once** at creation — copy it then.
Tokens don't expire; revoke them from the same screen at any time. The list
shows each token's name, prefix, when it was last used and what it may do,
which **Change access** edits without replacing the token:

| Tick | Lets a token use |
|---|---|
| Summary | `GET /api/summary` |
| Highlights | `GET /api/highlights` |
| History | `GET /api/history/series` |
| Standing | `GET /api/standing` |
| Record logins | `POST /api/logins` |

A new token has all but the last ticked. One made before a permission existed
doesn't have it: tick it with **Change access**.

Send the token with every request, one of three ways (in order of preference):

```
Authorization: Bearer yata_e0f5…            # recommended
X-Api-Token: yata_e0f5…                     # for tools without header control over Authorization
GET /api/summary?token=yata_e0f5…           # last resort — query strings end up in logs
```

Notes:

- If **login protection is off** (no account configured), the whole app —
  including these endpoints — is open, and no token is needed. Tokens matter
  once you've set up a login; create them either way so your integrations keep
  working when you do.
- A normal browser login session also works on these endpoints.
- Unauthorized requests get `401 {"error": "unauthorized"}`. A valid token that
  wasn't given that access gets `403 {"error": "token_lacks_access"}`, even with
  login protection off.

---

## Endpoints

### `GET /api/version` — public

No auth required.

```json
{ "version": "Beta-20260921" }
```

### `GET /api/summary` — the homelab endpoint

Everything a dashboard widget needs in one call: overall totals, per-tracker
one-liners, and health.

```json
{
  "version": "Beta-20260921",
  "generated_at": 1783958400,
  "totals": {
    "trackers": 5,
    "enabled": 5,
    "ok": 4,
    "issues": 1,
    "no_api": 0,
    "uploaded_gib": 10543.2,
    "downloaded_gib": 2811.7,
    "buffer_gib": 7731.5,
    "ratio": 3.75
  },
  "trackers": [
    {
      "id": "71bf71f14e7e02c3",
      "name": "Hawke-uno",
      "abbr": "HUNO",
      "url": "https://hawke.uno",
      "enabled": true,
      "status": "ok",
      "username": "someuser",
      "group": "Iron Fleet",
      "group_style": { "color": "#8f9aa8", "icon": "fas fa-ship" },
      "uploaded": "1.00 TiB",
      "downloaded": "512.00 GiB",
      "buffer": "512.00 GiB",
      "uploaded_gib": 1024,
      "downloaded_gib": 512,
      "buffer_gib": 512,
      "ratio": 2,
      "seeding": 421,
      "bonus_points": 1500,
      "unread_mail": false,
      "unread_notifications": false,
      "updated_at": 1783958100
    }
  ]
}
```

A tracker whose operator has asked not to be supported isn't listed or counted
here, and no endpoint returns its stats, history or alerts.
`GET /api/trackers` still names it, so it can be deleted. An alert from a
tracker deleted before Yata kept addresses with its alerts is matched by name,
so it can stay listed if the tracker had a custom name.

Field notes:

| Field | Meaning |
|---|---|
| `status` | `ok` \| `error` \| `disabled` \| `retired` \| `no_api` \| `unknown`. Reports on the API only. `retired` = the tracker has shut down (stored stats are kept, nothing is fetched, and it counts as disabled). `no_api` = the tracker's type has no API: scrape-only, hand-entered, or not yet given a type. `unknown` = Yata has not contacted its API yet. The last outcome, by a refresh or a Test, is kept over a restart. |
| `totals` | Covers enabled trackers; one that is disabled or has shut down counts only in `trackers`. |
| `totals.ok` / `totals.issues` / `totals.no_api` | Enabled trackers whose `status` is `ok` / `error` / `no_api`. `ok` can be below `enabled` with nothing wrong: compare `ok + no_api` with `enabled`. |
| `error_kind` | Present when `status` is `error`: `http_401`, `http_403`, `http_NNN`, `connection_error`, `timeout`, `parse_error`, `api_error`, `no_key`, … the same kinds the Trackers table shows. |
| `group_style` | How the tracker shows your rank: `color` (CSS), `icon` ([Font Awesome](https://fontawesome.com/icons) classes) and `sparkle` (`true` when it glitters there), each only where Yata knows it. The colours are made for the tracker's own background. Some icons are only in Font Awesome Pro, so have a stand-in for one that doesn't draw. |
| `uploaded` / `downloaded` / `buffer` / `seed_size` | Display strings as the tracker reports them (`"1.40 TiB"`, or `"1.40 TB"` on sites that label binary sizes that way) — template these directly. The *Size units* display setting does not apply here. |
| `*_gib` | The same sizes as numbers, in GiB — use these for math and thresholds. Same conversion the history charts use. |
| `ratio`, `seeding`, `leeching`, `bonus_points`, `hit_and_runs`, `warnings` | Numbers. A field the tracker doesn't report is omitted. `totals.ratio` is omitted when nothing has been downloaded yet. |
| `unread_mail` / `unread_notifications` | Booleans, updated by API/scrape — at most one refresh interval stale. |
| `updated_at` | When `uploaded`, `downloaded` or `ratio` was last read from the tracker or typed in, in unix seconds; for a tracker with none of those, its other stats. `0` = never. What your torrent client counts doesn't change it. |

### `GET /api/highlights` — what needs attention

The ranked lists for a dashboard card with one card's worth of room: which
trackers are closest to finishing their targets, and which pathway targets
you could reach. Kept out of `/api/summary` so that shape stays stable; fetch
both and fall back to totals-only against an older Yata.

Query: `limit` (default 5, max 25) caps each list; the `*_count` fields are
the full lengths before capping, so a card can say "5 of 12".

```json
{
  "generated_at": 1783958400,
  "limit": 5,
  "targets": [
    { "tracker_id": "71bf71f14e7e02c3", "name": "Hawke-uno", "abbr": "HUNO", "met": 4, "total": 6, "remaining": 2 }
  ],
  "target_count": 12,
  "pathways": [
    { "name": "Aither", "abbr": "ATH", "routes": 2, "ready_from": 1, "ready": true, "eta_days": 0, "has_unknown": false, "pace_days": 0, "from": "Blutopia" }
  ],
  "pathway_count": 7,
  "pathways_available": true
}
```

`targets` is ordered fewest-remaining first (a fully met set ranks first —
it's the most actionable row); trackers that are disabled or have shut down are
left out. `pathways`
lists targets you don't have yet, ready ones first, then by `pace_days`, the
best route's time at your recent pace (-1: none, past two years or no join date;
a floor when `pace_unknown` is true). `eta_days` is the account age still
needed, a floor when `has_unknown` is true, and targets you've marked
*not interested* in the Pathways view are excluded. `pathways_available` is
false when the routes dataset isn't loaded.

### `GET /api/history/series` — chart data

Per-tracker, per-field time series — the same data behind Yata's growth
charts. Useful for Grafana (JSON API datasource) or custom graphs.

Query parameters (all optional):

| Param | Values | Default |
|---|---|---|
| `trackers` | comma-separated tracker IDs (from `/api/summary`) | all |
| `fields` | comma-separated field names (below) | all recorded |
| `range` | `48h`, `7d`, `14d`, `30d`, `90d`, `365d`, `all` | `30d` |
| `granularity` | `auto`, `fine`, `daily` | `auto` |

Recorded fields: `uploaded`, `downloaded`, `buffer`, `seed_size`,
`total_transfer` (GiB) · `ratio` · `seeding`, `leeching`, `hit_and_runs`,
`bonus_points`, `uploads_approved` (count) · `avg_seed_time`,
`total_seedtime` (seconds).

One synthetic field, `uptime` (percent), is available on request only — daily
connection success per tracker, from the same record the Health card uses —
and is never included in an unfiltered response.

Granularity `auto` picks fine points (5-minute cadence, kept 14 days) for
ranges up to 14 days and daily rollups (kept ~2 years by default) beyond.

```json
{
  "range": { "from": 1781366400, "to": 1783958400, "granularity": "daily" },
  "series": [
    {
      "tracker_id": "71bf71f14e7e02c3",
      "field": "uploaded",
      "unit": "GiB",
      "points": [[1781366400, 980.5], [1781452800, 991.2]]
    }
  ]
}
```

Points are `[unixSeconds, value]` tuples, oldest first.

`rank` is synthetic too: it adds `ranks`, each stretch (`rank`, `from`, `to`)
spent in one rank, whatever the range. `at_least` marks one that began before
the tracker's history does; `at_most`, one a change of rank Yata didn't see falls
inside, so the rank began somewhere in it.

The response also has `events` (rank changes, and a tracker going down or coming
back) and `outages`: each stretch (`from`, `to`, `reason`) in which a tracker
couldn't be reached, so nothing was recorded.

### `GET /api/standing` — for apps that help you download

Where your account stands on each tracker, and what that is measured against:
your rank and what it gives, the tracker's own rules, and what your goal still
needs. Facts only; what makes a good download is for your app to say. One call is enough, with no copy of
Yata's definitions to keep.

```json
{
  "generated_at": 1783958400,
  "trackers": [
    {
      "id": "71bf71f14e7e02c3",
      "name": "Example",
      "abbr": "EX",
      "hosts": ["tracker.example", "mirror.example"],
      "status": "ok",
      "updated_at": 1783958100,
      "uploaded_gib": 10240,
      "downloaded_gib": 8192,
      "ratio": 1.25,
      "buffer_gib": 17408,
      "seed_size_gib": 4300,
      "uploaded_gib_per_day": 12.5,
      "rank": {
        "name": "Dolphin",
        "min_ratio": 1,
        "perks": { "freeleech": 100, "hnr_immune": true },
        "style": { "color": "#4fc3f7", "icon": "fas fa-fish" }
      },
      "rules": { "min_ratio": 0.4, "min_seed_days": 3 },
      "goal": {
        "rank": "Whale",
        "source": "target_group",
        "style": { "color": "#ba68c8", "icon": "fas fa-water", "sparkle": true },
        "met": 1,
        "total": 3,
        "requirements": [
          { "field": "ratio", "label": "Ratio", "unit": "ratio", "current": 1.25, "target": 1, "met": true },
          { "field": "avg_seed_time", "label": "Avg Seed Time", "unit": "seconds", "current": null, "target": 2592000, "met": false }
        ],
        "any_of": [
          [{ "field": "uploaded", "label": "Uploaded", "unit": "GiB", "current": 10240, "target": 25600, "met": false }],
          [{ "field": "seed_size", "label": "Seed Size", "unit": "GiB", "current": 4300, "target": 6144, "met": false }]
        ]
      }
    }
  ]
}
```

**A field that isn't there means Yata doesn't know.** Never read it as "no" or
"none". Many trackers publish only part of what a rank gives, so a rank without
`freeleech` may still have it. A tracker whose staff asked Yata to leave it out
isn't listed at all.

| Field | Meaning |
|---|---|
| `hosts` | Every domain the tracker is known by, without `www.`. Match an indexer, a result or a torrent's announce address by host, subdomains included. |
| `status`, `error_kind`, `updated_at`, `*_gib`, `ratio` | As in `/api/summary`. `ratio` is left out when nothing has been downloaded. |
| `uploaded_gib_per_day` | Your average over the last two weeks. |
| `rank.name` | The rank you hold. One Yata has no details of is sent with its name alone. |
| `rank.min_ratio` | The ratio your rank asks for. Not every tracker takes a rank back when you fall under it. |
| `rank.perks.freeleech` | The percent of every download that isn't counted, `100` for all of it. When a release is discounted too, use the better of the two; don't add them. |
| `rank.perks.upload_multiplier` | How many times each upload counts: `2` for double upload. |
| `rank.perks.hnr_immune` | No *automatic* hit and run warnings. The seeding rule still stands. |
| `rank.style`, `goal.style` | How the tracker shows that rank, as `group_style` in `/api/summary`. |
| `rules.min_ratio` | The ratio you have to keep: the one the tracker reports for your account where it does, else its general rule. |
| `rules.ratioless` | The tracker asks for no ratio. Never sent together with `rules.min_ratio`. |
| `rules.min_seed_*`, `rules.max_seed_days` | How long to seed each torrent. `min_seed_days_episode` and `min_seed_days_season` come first where a tracker has them, then `min_seed_hours`, then `min_seed_days`. Add `min_seed_hours_per_gib` for each GiB of the torrent above `min_seed_hours_over_gib`; `max_seed_days` is the most it comes to. |
| `rules.seed_exempt_ratio` | A torrent at this ratio no longer has to be seeded. |
| `goal` | What you are working toward. Left out when there is nothing to reach, or nothing Yata can measure. |
| `goal.source` | `target_group`: the rank you chose. `targets`: targets you typed in, so there is no `rank`. `next_rank`: you chose nothing, so it is the next rank you haven't earned yet, the one the Detail page's coach names. |
| `goal.met`, `goal.total` | Requirements met, counted as in `/api/highlights`. |
| `goal.requirements` | All of these are needed. |
| `goal.any_of` | One of these lists is needed too, with everything in it. It counts as one requirement. |

A requirement:

| Field | Meaning |
|---|---|
| `field`, `label` | The stat, named as in `/api/history/series`, or `account_age`; and its name to show. |
| `unit` | `GiB`, `ratio`, `seconds`, `days`, `percent` or `count`, for both numbers. |
| `current` | `null` when there is no number: the tracker doesn't report the stat, or it is a ratio with nothing downloaded. |
| `met` | Go by this, not by comparing the numbers: a seed time Yata estimates from your torrent client reads high, so it never counts as met. |

How much you can still download before reaching a ratio, only where that ratio is
above 0:

```
uploaded_gib / rules.min_ratio - downloaded_gib
```

Use this rather than `buffer_gib`, which each tracker works out in its own way.
Many trackers report sizes rounded to two decimals, so a total in TiB can be
5 GiB out: leave a margin near the limit.

Other apps rely on this endpoint, so it only gains fields: none is renamed or
removed, or comes to mean something else.

### `POST /api/logins` — record a login

Marks you as logged in to a tracker now, like the button on its page, for
trackers that don't report it themselves.

```json
{ "url": "https://tracker.example/any/page" }
```

The address is matched by host, subdomains included; send `"tracker_id"` (from
`/api/summary`) instead to name the tracker. It answers:

```json
{ "ok": true, "tracker_id": "71bf71f14e7e02c3", "name": "Hawke-uno", "last_login_at": "2026-07-13T16:00:00Z" }
```

Within an hour of the last recorded login it changes nothing, so a script can
call it on every page. `404` means no tracker is on that site, `409` that
several are.

**Only report a login you know is real.** One sent from a page you were logged
out of hides the warning that your account needs a login.

---

## Errors

Errors are JSON with an `error` key and a matching HTTP status:

| Status | Body | When |
|---|---|---|
| `401` | `{"error": "unauthorized"}` | Missing/invalid/revoked token (and no login session). |
| `403` | `{"error": "token_lacks_access"}` | The token wasn't given access to this. |
| `404` | `{"error": "not_found"}` | Unknown resource. |
| `400` | `{"error": "…"}` | A bad parameter, e.g. a `limit` that is not a positive integer. |
| `500` | `{"error": "store_error"}` | Database problem — check Settings → Logs. |

---

## Examples

### curl

```bash
curl -H "Authorization: Bearer yata_e0f5…" http://yata.local:8420/api/summary
curl -H "Authorization: Bearer yata_e0f5…" \
  "http://yata.local:8420/api/history/series?fields=uploaded,ratio&range=90d"
```

### Homepage ([custom API widget](https://gethomepage.dev/widgets/services/customapi/))

```yaml
- Yata:
    icon: mdi-chart-line
    href: http://yata.local:8420
    widget:
      type: customapi
      url: http://yata.local:8420/api/summary
      headers:
        Authorization: Bearer yata_e0f5…
      mappings:
        - field:
            totals: uploaded_gib
          label: Uploaded
          format: number
          suffix: " GiB"
        - field:
            totals: ratio
          label: Ratio
          format: float
        - field:
            totals: ok
          label: Healthy
```

### Homarr

Use an API/custom widget pointing at `/api/summary` with the
`Authorization: Bearer …` header, or an iframe of the dashboard itself.

### Recording logins from your browser

A userscript (Tampermonkey, Violentmonkey) can tell Yata when you use a
tracker's site. Give it a token with only **Record logins** ticked, and list
your trackers under `@match`:

```js
// ==UserScript==
// @name     Tell Yata I'm logged in
// @match    https://tracker.example/*
// @grant    GM_xmlhttpRequest
// @connect  yata.local
// ==/UserScript==

// A logout link means you're logged in. Change this if your tracker differs.
if (document.querySelector('[href*="logout"], [action*="logout"]')) {
  GM_xmlhttpRequest({
    method: 'POST',
    url: 'http://yata.local:8420/api/logins',
    headers: {
      'Authorization': 'Bearer yata_e0f5…',
      'Content-Type': 'application/json',
    },
    data: JSON.stringify({ url: location.origin }),
  });
}
```

### Uptime Kuma (health check)

Monitor `http://yata.local:8420/api/summary?token=yata_e0f5…` as an HTTP(s)
keyword check — e.g. alert when the body contains `"issues": 1` (or use a JSON
query on `totals.issues` > 0 in tools that support it).

---

## Guarantees & scope

- Tokens are stored **hashed** (SHA-256) in Yata's database; the plaintext
  exists only in the creation response. `config.json` never contains tokens.
- The most a token can be given is `/api/summary`, `/api/highlights`,
  `/api/history/series`, `/api/standing` and `/api/logins` (plus the public
  `/api/version`).
  Everything else — trackers, settings, config export, scraping — rejects
  tokens and requires the login session.
- Revocation is immediate.
- Tokens survive `-reset-auth` (which removes only the login account); revoke
  them from Settings → Integrations if that's not what you want.

Want more endpoints exposed to tokens? Open an issue — the surface is deliberately small until real
use-cases ask for more.
