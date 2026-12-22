// Package models defines the shared data structures used across Yata.
// Tracker-specific metadata does NOT live here — it lives in external JSON
// definition files loaded by internal/defs.
package models

import "strings"

// TypeUnknown is the type key for a tracker Yata has no definition for and
// whose software the user hasn't identified yet. It fetches and scrapes
// nothing — see defs/types/unknown.json.
const TypeUnknown = "unknown"

// TypeManual is the type key for a tracker Yata deliberately never contacts:
// its stats are typed in by hand. Distinct from TypeUnknown, which also
// fetches nothing but means "we don't know what this is yet" — a state to be
// resolved, not a choice. See defs/types/manual.json.
const TypeManual = "manual"

// Tracker is a user-configured tracker account, stored in config.json.
type Tracker struct {
	ID            string `json:"id"`
	Name          string `json:"name"` // display name; defaults to def name
	URL           string `json:"url"`  // base URL, e.g. https://seedpool.org
	Type          string `json:"type"` // tracker type key, e.g. "unit3d"
	APIKey        string `json:"api_key"`
	SessionCookie string `json:"session_cookie"`
	Username      string `json:"username"`
	Enabled       bool   `json:"enabled"`

	// MinScrapeIntervalMinutes is the user's per-tracker scrape interval
	// override. 0 = unset. The effective interval is the maximum across the
	// whole cascade (global floor, global setting, type def, tracker def, this).
	MinScrapeIntervalMinutes int `json:"min_scrape_interval_minutes,omitempty"`
	// MaxScrapesPerDay is the user's per-tracker UTC-day cap. 0 = unset. The
	// effective cap is the most restrictive non-zero value across the cascade.
	MaxScrapesPerDay int `json:"max_scrapes_per_day,omitempty"`
	// AutoInterval derives the per-tracker interval from MaxScrapesPerDay
	// (1440/cap) when both are set, mirroring the global option.
	AutoInterval bool `json:"auto_interval,omitempty"`
	// APIOnly disables HTML profile scraping for THIS tracker only (the global
	// api_only_mode forces it for all). Cannot re-enable scraping a def forbids.
	APIOnly bool `json:"api_only,omitempty"`

	// Targets maps canonical stat field names to target values entered by the
	// user (or loaded from a group definition), e.g. {"uploaded": "10 TiB",
	// "ratio": "1.05"}. Values are human-readable strings parsed by the UI.
	Targets map[string]string `json:"targets,omitempty"`

	// TargetGroup is the group name whose requirements were loaded as targets.
	// "" = targets entered manually.
	TargetGroup string `json:"target_group,omitempty"`

	// TargetDeadlines maps a target field key to an optional "reach it by"
	// date (YYYY-MM-DD) — goal pacing (see internal/api/pacing.go). Account
	// age ("days") can never carry one: hitting an age by a date isn't
	// something the user controls. Sanitized on save (internal/api/trackers.go):
	// an entry survives only while its field still has a target value.
	TargetDeadlines map[string]string `json:"target_deadlines,omitempty"`

	// MockScenario selects the demo dataset for trackers of a "demo" kind type.
	MockScenario string `json:"mock_scenario,omitempty"`

	// JoinDate is a user-entered account creation date (YYYY-MM-DD). It is a
	// last-resort source for the join_date stat — used only when neither the
	// API nor a profile scrape reports one (e.g. MyAnonamouse, which exposes
	// no join date). Entered once at setup; a join date never changes.
	JoinDate string `json:"join_date,omitempty"`

	// ManualStats are stat values typed in by the user, keyed by canonical
	// field name ({"uploaded": "5.50 TiB", "ratio": "1.05"}). They feed the
	// lowest-priority "manual" stats layer, so on a tracker Yata can fetch
	// they fill only what the API and a scrape both leave empty, and on a
	// "manual" type — a tracker Yata never contacts at all — they are the
	// stats. Stored as the human-readable strings the rest of the app already
	// handles, so a typed figure and a fetched one are indistinguishable
	// downstream. Kept on the tracker rather than only in the stats layer
	// because that layer is rebuilt from scratch on every save.
	ManualStats map[string]string `json:"manual_stats,omitempty"`

	// LastLoginAt is the user's own record of when they last logged in to this
	// tracker (RFC3339 UTC), set by the "I've logged in" action. It feeds the
	// last_login stat, which is what the inactivity countdown reads.
	//
	// It exists because almost no tracker API reports a login time — of 22
	// probed on 2026-09-02, one did. Without this the countdown would be a
	// feature for a single tracker.
	//
	// Yata never observes a login and never could: this is only ever what the
	// user told it, which is the standing position on issue #32 and the thing
	// that makes the feature acceptable rather than surveillance.
	LastLoginAt string `json:"last_login_at,omitempty"`
}

// ManualLayer is everything this tracker contributes to the lowest-priority
// "manual" stats layer: the typed-in stat values, plus the join date from its
// own dedicated input. An empty result is meaningful — it clears the layer.
//
// One function because the layer is REPLACED wholesale wherever it is written
// (tracker save, startup, config import), so any caller building it from a
// subset of these fields silently deletes the rest.
func (t Tracker) ManualLayer() map[string]any {
	out := make(map[string]any, len(t.ManualStats)+1)
	for field, v := range t.ManualStats {
		if field != "" && v != "" {
			out[field] = v
		}
	}
	// Ratio and buffer follow from uploaded and downloaded unless typed.
	for field, v := range DerivedManualStats(t.ManualStats) {
		out[field] = v
	}
	// Last: the dedicated Join Date input owns join_date outright.
	if jd := strings.TrimSpace(t.JoinDate); jd != "" {
		out["join_date"] = jd
	}
	// Same for the recorded login, and on exactly the same terms: the manual
	// layer is the last resort, so a tracker that reports its own last_login
	// always wins — the tracker's API is the source of truth about the
	// tracker's account, stale or not. This value is what drives the countdown
	// on the trackers that report nothing, which is nearly all of them.
	if ll := strings.TrimSpace(t.LastLoginAt); ll != "" {
		out["last_login"] = ll
	}
	return out
}

// TrackerView is the safe public representation of a Tracker sent to the
// frontend. Credentials are masked/boolean-ised.
type TrackerView struct {
	ID              string            `json:"id"`
	Name            string            `json:"name"`
	Abbr            string            `json:"abbr"`    // from def; "" for manual trackers
	DefKey          string            `json:"def_key"` // matched def key; "" for manual
	URL             string            `json:"url"`
	Type            string            `json:"type"`
	TypeLabel       string            `json:"type_label,omitempty"` // the type's name ("UNIT3D"), for the Type filter
	Enabled         bool              `json:"enabled"`
	HasKey          bool              `json:"has_key"`
	APIKeyMasked    string            `json:"api_key_masked"`
	HasSession      bool              `json:"has_session"`
	Username        string            `json:"username"`
	Targets         map[string]string `json:"targets"`
	TargetGroup     string            `json:"target_group"`
	TargetDeadlines map[string]string `json:"target_deadlines"`
	JoinDate        string            `json:"join_date"` // user-entered fallback (YYYY-MM-DD)
	// LastLoginAt is the user's own recorded login time (RFC3339 UTC, "" =
	// never recorded). Sent so the UI can show when it was set and offer to
	// clear it — a mistaken tap would otherwise be uncorrectable until the
	// deadline passed.
	LastLoginAt string `json:"last_login_at"`
	// ManualStats are the user's typed-in stat values (canonical field →
	// human-readable value). No omitempty: an absent key and an empty object
	// must look the same to the form, or clearing the last row would read as
	// "unchanged" and the row would come back on reload.
	ManualStats map[string]string `json:"manual_stats"`

	MinScrapeIntervalMinutes int    `json:"min_scrape_interval_minutes"`
	MaxScrapesPerDay         int    `json:"max_scrapes_per_day"`
	AutoInterval             bool   `json:"auto_interval"`
	APIOnly                  bool   `json:"api_only"`
	MockScenario             string `json:"mock_scenario,omitempty"`

	// TrackerMinInterval / TrackerMaxPerDay are the def-level operator requests
	// (0 = none) so the form can show them and enforce the floor.
	TrackerMinInterval int `json:"tracker_min_interval"`
	TrackerMaxPerDay   int `json:"tracker_max_per_day"`

	// SupportsHTMLScrape is false when the type architecturally cannot scrape
	// (skip_html_scrape) OR the tracker operator forbids it (disable_scraping).
	SupportsHTMLScrape bool `json:"supports_html_scrape"`
	// NoAPI is true when the tracker's type has no API (scrape-only, manual,
	// undefined), so the UI can say so instead of implying a broken one. A
	// retired tracker is excluded: it had an API, and its last data still came
	// from it.
	NoAPI bool `json:"no_api,omitempty"`
	// ScrapeDisabledByTracker is true when the tracker def itself disables
	// scraping (operator request) — shown distinctly in the UI.
	ScrapeDisabledByTracker bool `json:"scrape_disabled_by_tracker"`
	// ScrapeNotApproved is true when scraping is off because no def records
	// an approval from the tracker's staff (no def at all counts as none).
	ScrapeNotApproved bool `json:"scrape_not_approved,omitempty"`
	// APIKeyHint is custom hint text for where to find the API key/token.
	APIKeyHint string `json:"api_key_hint,omitempty"`
	// ProfileURL is the user's profile page on the tracker ("" when unknown).
	ProfileURL string `json:"profile_url,omitempty"`
	// RequiredFields lists extra config fields this tracker's type needs
	// (e.g. gazelle requires "username"), minus any the tracker def's API
	// already provides. No omitempty: an empty list must reach the UI as []
	// so it doesn't fall back to the type-level default.
	RequiredFields []string `json:"required_fields"`
	// Capabilities is what this tracker can report, as resolved from its def.
	// Serialised opaquely (the API layer owns the shape) so models stays free
	// of presentation concerns.
	Capabilities any `json:"capabilities,omitempty"`
	// MinRatio is the tracker's account-wide required ratio (0 = unknown).
	// The UI colors the ratio red only below this when set.
	MinRatio float64 `json:"min_ratio,omitempty"`
	// MinSeedDays is the tracker's minimum per-torrent seed time in days
	// (0 = unknown). Display-only reference from the def — no calculations.
	MinSeedDays int `json:"min_seed_days,omitempty"`
	// MinSeedHours is used when the exact rule is not a whole number of days.
	MinSeedHours int `json:"min_seed_hours,omitempty"`
	// Category-specific minimum seed times take precedence over MinSeedDays
	// when a tracker distinguishes episode and season torrents.
	MinSeedDaysEpisode int `json:"min_seed_days_episode,omitempty"`
	MinSeedDaysSeason  int `json:"min_seed_days_season,omitempty"`
	// MaxLoginGapDays is how long the account may go without a login before
	// the tracker disables or prunes it (0 = no policy known). Unlike the
	// other rules here it is not purely display: it is also what
	// login_days_remaining counts down to. Sent regardless of whether the
	// tracker reports a login time, because the policy is worth reading on
	// its own — it is the number that tells you how often to visit.
	MaxLoginGapDays int `json:"max_login_gap_days,omitempty"`
	// LoginImmuneFromGroup is the rank from which that policy stops applying
	// (a perk on several Gazelle sites); "" = no exemption declared. Whether
	// THIS account is exempt is the login_immune stat, derived from its group.
	LoginImmuneFromGroup string `json:"login_immune_from_group,omitempty"`
	// RuleNote is concise fine print supplied by the tracker definition.
	RuleNote string `json:"rule_note,omitempty"`
	// SecondRank is the def's second rank (defs.SecondRank): which stat holds
	// it and how its values are shown. Absent when the def has none.
	SecondRank any `json:"second_rank,omitempty"`
	// DefApproval is the def's staff-approval status (approved | informal |
	// pending | unknown). Manual trackers (no def) report "unknown" — the UI
	// warns for anything but "approved". Who/when details are never exposed.
	DefApproval     string `json:"def_approval"`
	DefApprovalNote string `json:"def_approval_note,omitempty"` // informal-OK note

	// OptedOut is true when this already-configured tracker's host is now on
	// defs/optout.json — the operator has asked not to be supported. Yata
	// stops all API + scrape traffic to it and shows nothing of it, so only
	// this, ID and Name are set: Settings → Trackers keeps a bare row to say
	// why it went and to delete it. OptOutNote carries the public note, if any.
	OptedOut   bool   `json:"opted_out,omitempty"`
	OptOutNote string `json:"opted_out_note,omitempty"`

	// Retired is set when this tracker's def records that the site has shut
	// down. Distinct from OptedOut: nobody asked Yata to stop, there is simply
	// nothing left to ask. Stats already collected stay visible, and it counts
	// as disabled.
	Retired     bool   `json:"retired,omitempty"`
	RetiredDate string `json:"retired_date,omitempty"`
	RetiredNote string `json:"retired_note,omitempty"`
}

// Settings holds application-level configuration.
type Settings struct {
	Theme           string `json:"theme"`             // theme id; "" = default
	TrackerNameMode string `json:"tracker_name_mode"` // "name" | "both" | "abbr"
	GroupNameStyle  string `json:"group_name_style"`  // "plain" | "styled"
	UsernameStyle   string `json:"username_style"`    // "plain" | "group"
	PrivateMode     bool   `json:"private_mode"`      // blur usernames
	ShowFavicons    bool   `json:"show_favicons"`
	ShowStatSources bool   `json:"show_stat_sources"` // per-stat api/scrape origin dot

	// ShowPathwayEtas toggles "estimated time to reach" chips in the
	// Pathways view (path/class headers + exact account-age countdowns).
	// nil = true. Progress bars always show.
	ShowPathwayEtas *bool `json:"show_pathway_etas"`
	// ShowTrendEstimates toggles the per-stat trend projections (upload/
	// seed size/bonus "≈ N at your recent rate" chips), independently of
	// ShowPathwayEtas. nil = true.
	ShowTrendEstimates *bool `json:"show_trend_estimates"`
	// ShowTargetEtas toggles the dashboard TARGETS time estimates (per-target
	// "≈ N" / account-age "in N" chips + the "Next group ≈ N" promotion
	// headline), independently of the Pathways toggles. nil = true.
	ShowTargetEtas *bool `json:"show_target_etas"`
	// ShowRateHovers toggles the per-day trend tooltips shown on hover over
	// stat values (uploaded/downloaded/buffer/bonus/uploads — e.g.
	// "≈ 245.3 GiB per day"), like the ratio hover's tracker minimum. nil = true.
	ShowRateHovers *bool `json:"show_rate_hovers"`
	// ShowUnreadMail / ShowUnreadNotifications toggle the unread envelope/bell
	// icons on dashboard cards and in the detail table's expanded info
	// (scraped header presence flags — Unit3D inbox/bell dots). Separate
	// toggles: many users care about mail but not notifications. nil = true.
	ShowUnreadMail          *bool `json:"show_unread_mail"`
	ShowUnreadNotifications *bool `json:"show_unread_notifications"`
	// ShowTrackerRules toggles the compact rules line at the bottom of grid
	// cards (min ratio / min seed time from the def — display-only). nil =
	// true. The Detail view's Rules section always shows.
	ShowTrackerRules *bool `json:"show_tracker_rules"`
	// HighlightHnR toggles red colouring for a nonzero hit-and-run count
	// (cards, table, expanded stat rows) and the highlight on trackers whose
	// hit and runs need attention. nil = true.
	HighlightHnR *bool `json:"highlight_hnr"`
	// HnRHighlightDays is how long a rise in a lifetime hit and run count
	// stays highlighted. Trackers that report open ones stay highlighted
	// while any are open instead. 0/unset → 7.
	HnRHighlightDays int `json:"hnr_highlight_days"`
	// LoginResetOnLinkClick makes opening a tracker's link from Yata record a
	// login for it, feeding the inactivity countdown. Default FALSE, and
	// deliberately so: a click quietly meaning something is exactly what
	// people object to, and the explicit "I've logged in" action works with
	// this off. Opening the link is also only evidence that you went to the
	// site, not that you signed in — which is fine for a countdown the user
	// owns, and would not be if Yata claimed to know.
	LoginResetOnLinkClick bool `json:"login_reset_on_link_click"`
	// HideLoginWarning suppresses the persistent "Login protection is off"
	// dashboard banner for users who deliberately run without login (trusted
	// LAN, etc.). Default false — the warning shows, since login is the safer
	// posture; this is the explicit opt-out for those who've decided otherwise.
	HideLoginWarning bool `json:"hide_login_warning"`
	// ShowGoalPacing toggles the full pacing line ("needs X/day · doing
	// Y/day · verdict") under each dated target row in the Tracker Detail
	// Targets section. nil = true. Independent of ShowGoalChips.
	ShowGoalPacing *bool `json:"show_goal_pacing"`
	// ShowGoalChips toggles the compact on-track/behind/overdue chip after a
	// dated target row's ETA chip on grid cards and the table's expanded
	// targets. nil = true. Independent of ShowGoalPacing.
	ShowGoalChips *bool `json:"show_goal_chips"`
	// ShowFilterBar toggles the filter chips above the grid and the table.
	// Hidden, they filter nothing. nil = true.
	ShowFilterBar *bool `json:"show_filter_bar"`
	// PathwayFavorites / PathwayNotInterested are pathway-target lists (by
	// dataset tracker name). Favourites sort first in the Pathways picker;
	// not-interested entries sort last and are excluded from the
	// requirements-met filter. Stored server-side so they survive browsers
	// and ride along in config export/import.
	PathwayFavorites     []string `json:"pathway_favorites,omitempty"`
	PathwayNotInterested []string `json:"pathway_not_interested,omitempty"`
	// PathwayPins are the user's chosen invite paths (PINNED_PATHWAYS_PLAN.md).
	// Names only: routes are re-resolved on every read, so a pin survives a
	// dataset sync and reports, rather than hides, a hop that has gone.
	PathwayPins []PathwayPin `json:"pathway_pins,omitempty"`
	// PathwaysIncludeDisabled lets DISABLED trackers act as pathway starting
	// points — imported/def-less trackers a user keeps purely as a "I'm a
	// member here" record. Their stats are ALWAYS treated as unknown (frozen
	// numbers must never claim a requirement is met), so those paths carry no
	// time estimate. Opt-in: default false.
	PathwaysIncludeDisabled bool `json:"pathways_include_disabled"`

	// TrustProxyHeaders makes Yata honor X-Forwarded-For (login rate
	// limiting — otherwise every proxied client shares the proxy's lockout
	// bucket) and X-Forwarded-Proto (Secure session cookie behind TLS-
	// terminating proxies). Enable ONLY behind a reverse proxy you control:
	// directly exposed, these headers are client-spoofable.
	TrustProxyHeaders bool `json:"trust_proxy_headers"`
	// AllowedHosts are extra hostnames this instance answers to, beyond IP
	// addresses and localhost — a reverse proxy's domain, a Tailscale MagicDNS
	// name. Empty is correct for anyone reaching Yata by IP or localhost.
	// See internal/api/hostguard.go for what it defends against.
	//
	// It lives in settings, beside TrustProxyHeaders, rather than in the
	// server block: it is the one network setting a user is likely to need
	// AFTER first run — set up on localhost today, add the domain before
	// going away tomorrow — and settings is what the UI can write. Changes
	// take effect immediately; the check reads this list per request.
	//
	// The wildcard "*" is deliberately NOT accepted here. Turning the check
	// off entirely is a deployment decision, so it requires --allowed-hosts
	// or YATA_ALLOWED_HOSTS, which need access to the host rather than just
	// a browser session.
	AllowedHosts []string `json:"allowed_hosts,omitempty"`
	// UpdateCheckAuto opts in to a DAILY check of versions.json on the repo
	// (contacts raw.githubusercontent.com). Default OFF — privacy stance: the
	// app contacts nothing the user didn't ask for. Manual checks always work.
	UpdateCheckAuto bool `json:"update_check_auto"`
	// DurationFormat controls duration rendering: "ym" (1Y 9M, default) or
	// "days" (694 days).
	DurationFormat string `json:"duration_format"`
	// SizeUnits controls how sizes are labelled: "reported" (default) keeps
	// each tracker's own label — "379.40 GB" on a TBDev site, "3.77 TiB" on a
	// UNIT3D one — while "binary" relabels and rescales everything to
	// KiB/MiB/GiB/TiB. A choice of spelling only: Yata reads GB and GiB
	// with the same 1024 factor (parse.sizeFactors), because tracker software
	// computes binary sizes whichever label it prints.
	SizeUnits string `json:"size_units"`

	// ── Automatic config backups (opt-in) ──────────────────────────────────
	BackupEnabled   bool   `json:"backup_enabled"`   // off by default
	BackupFrequency string `json:"backup_frequency"` // daily|weekly|monthly
	BackupKeep      int    `json:"backup_keep"`      // retain last N (default 5, max 99)

	// ── Scrape rate limiting (global layer of the cascade) ──────────────────
	APIOnlyMode           bool `json:"api_only_mode"`           // disable ALL scraping
	ScrapeIntervalMinutes int  `json:"scrape_interval_minutes"` // floor 60
	MaxScrapesPerDay      int  `json:"max_scrapes_per_day"`     // 0 = unlimited
	AutoInterval          bool `json:"auto_interval"`           // derive interval from daily max

	// ── Automatic refresh cadence (API polling, distinct from scraping) ─────
	// RefreshIntervalMinutes is how often stats are auto-refreshed from tracker
	// APIs while idle (the background loop + any open dashboards). Floor 15;
	// 0 = unset → treated as the 30-min default. Manual refresh (the button /
	// Tracker Test) always bypasses this — it's purely to cut idle load.
	RefreshIntervalMinutes int `json:"refresh_interval_minutes"`
	// QUIRefreshSeconds is how often qui (local qBittorrent) stat bars refresh
	// in an open dashboard. This data is local + time-sensitive, so it stays
	// fast. Floor 1; 0 = unset → 10-sec default. The qui toggle turns it off.
	QUIRefreshSeconds int `json:"qui_refresh_seconds"`

	// ── History retention ────────────────────────────────────────────────────
	// HistoryDailyRetentionDays is how long daily history rollups are kept —
	// the data behind long-range growth charts and trend rates. 0/unset →
	// 730-day default (~150 KB per tracker per year, so "years" is cheap).
	// Fine-grained history (sparklines) stays at 14 days regardless.
	HistoryDailyRetentionDays int `json:"history_daily_retention_days"`

	// ── Torrent clients ──────────────────────────────────────────────────────
	// TorrentClients are the clients Yata reads, in the order they were added.
	// What they hold is added up. The qui_* settings below cover all of them:
	// they are named after the first kind there was.
	TorrentClients []TorrentClient `json:"torrent_clients"`
	OldClientSettings
	// QUISeedsizeMode controls whether qui's per-tracker seeding totals feed
	// the seed_size stat. qui's number is a client-side calculation over the
	// torrents it can see — the tracker's own figure is the truth for
	// progression — so the strongest mode still loses to a tracker API:
	//   "off"     (default) — never used
	//   "missing" — fills in only when neither the API nor a scrape has it
	//   "prefer"  — beats scrapes, still loses to the tracker's API
	QUISeedsizeMode string `json:"qui_seedsize_mode"`
	// QUISeedTimeEstimate fills avg_seed_time in from qui where nothing else
	// has it. Off by default: qui averages the torrents it has now, where a
	// tracker usually averages every one there has been, so it reads high.
	QUISeedTimeEstimate bool `json:"qui_seed_time_estimate"`
	// QUIAlertsEnabled polls qui for per-tracker problem counts (unregistered,
	// tracker down/error, errored torrents) that alert rules can condition on,
	// and counts the torrents that still need seeding.
	// Off by default: a few extra requests per refresh.
	QUIAlertsEnabled bool `json:"qui_alerts_enabled"`

	// ── Indexer-manager imports (saved on first successful fetch so the
	//    import sections come prefilled; secrets are masked like QUIAPIKey) ──
	ProwlarrURL          string `json:"prowlarr_url"`
	ProwlarrAPIKey       string `json:"prowlarr_api_key"`
	JackettURL           string `json:"jackett_url"`
	JackettAdminPassword string `json:"jackett_admin_password"`
}

// The kinds of TorrentClient.
const (
	ClientQUI         = "qui"
	ClientQBittorrent = "qbittorrent"
	ClientDeluge      = "deluge"
)

// TorrentClient is one torrent client: a qui, which manages qBittorrents, or a
// qBittorrent or Deluge read directly. Kept through /api/clients, which logs in
// before it saves: a few wrong logins lock Yata out of a qBittorrent.
type TorrentClient struct {
	ID       string `json:"id"`
	Kind     string `json:"kind"`
	Name     string `json:"name"`
	Enabled  bool   `json:"enabled"` // off: not read at all
	Bar      bool   `json:"bar"`     // shown on the dashboard
	URL      string `json:"url"`
	Username string `json:"username"`
	Password string `json:"password"` // or an API key, which needs no username; a qui has only that
	// Instances are those of a qui's that are read, each with a bar of its own.
	Instances []int `json:"instances"`
	// BackupFor is the client this one stands in for ("<id>", or "<id>/<n>" for
	// an instance of a qui): it is read only while that one isn't. "" = it
	// counts with the others.
	BackupFor string `json:"backup_for,omitempty"`
}

// OldClientSettings held one client of each kind, until TorrentClients replaced
// them (config.convertOldClients).
type OldClientSettings struct {
	QUIURL                string `json:"qui_url,omitempty"`
	QUIAPIKey             string `json:"qui_api_key,omitempty"`
	QUIEnabledInstances   []int  `json:"qui_enabled_instances,omitempty"`
	QUIBarsVisible        *bool  `json:"qui_bars_visible,omitempty"`
	QBittorrentURL        string `json:"qbittorrent_url,omitempty"`
	QBittorrentUsername   string `json:"qbittorrent_username,omitempty"`
	QBittorrentPassword   string `json:"qbittorrent_password,omitempty"`
	QBittorrentBarVisible *bool  `json:"qbittorrent_bar_visible,omitempty"`
	DelugeURL             string `json:"deluge_url,omitempty"`
	DelugePassword        string `json:"deluge_password,omitempty"`
	DelugeBarVisible      *bool  `json:"deluge_bar_visible,omitempty"`
}

// DefaultSettings returns the defaults for a fresh install.
func DefaultSettings() Settings {
	return Settings{
		Theme:           "",
		TrackerNameMode: "name",
		GroupNameStyle:  "styled",
		UsernameStyle:   "plain",
		// New-install default: a conservative 120 min. The HARD FLOOR is still
		// 60 (see scrape.HardFloorMinutes + the < 60 clamps) — users may lower
		// it to 60 but not below; unchanged, it stays at 120.
		ScrapeIntervalMinutes: 120,
		MaxScrapesPerDay:      0,
		// Idle API polling: 30 min by default (floor 15). The manual refresh
		// button and Tracker Test are unaffected — trackers' own API rate
		// limits still apply, this just lowers unattended background load.
		RefreshIntervalMinutes: 30,
		// qui is a local API with time-sensitive data (speed/free space) — keep
		// it snappy at 10 s (floor 1; the integration toggle turns it off).
		QUIRefreshSeconds: 10,
		// ~2 years of daily history — enough for the History view's long
		// ranges while keeping the database tiny.
		HistoryDailyRetentionDays: 730,
		HnRHighlightDays:          7,
		TorrentClients:            []TorrentClient{},
	}
}

// ServerConfig controls the listen address.
type ServerConfig struct {
	Host string `json:"host"` // default "0.0.0.0"
	Port int    `json:"port"` // default 8420
}

// Config is the top-level config.json structure.
type Config struct {
	Server        ServerConfig       `json:"server"`
	Trackers      []Tracker          `json:"trackers"`
	Settings      Settings           `json:"settings"`
	Notifications NotificationConfig `json:"notifications"`
}

// ─────────────────────────────────────────────────────────────────────────────
// Alerts & notifications (webhooks)
// ─────────────────────────────────────────────────────────────────────────────

// NotificationConfig holds the webhook destinations and the alert rules that
// target them. Stored in config.json (so it's covered by export/backup).
type NotificationConfig struct {
	Destinations []NotifyDestination `json:"destinations"`
	Rules        []AlertRule         `json:"rules"`
	// SeededDefaultRules is the old form of SeedVersion, read only to migrate
	// it (config.migrateOldNotificationShapes) and never written.
	SeededDefaultRules bool `json:"seeded_default_rules,omitempty"`
	// SeedVersion is how many seeding batches have run for this install, so
	// each batch runs once for everyone and a deleted seeded rule stays
	// deleted (config.seedDefaultAlertRules).
	SeedVersion int `json:"seed_version,omitempty"`
	// Digest schedules the weekly summary notification (internal/api/digest.go).
	Digest DigestConfig `json:"digest"`
	// ClientDown is the notice that a torrent client stopped answering
	// (internal/api/clientdown.go).
	ClientDown ClientDownConfig `json:"client_down"`
}

// ClientDownConfig is on from the start, for the notification centre alone.
type ClientDownConfig struct {
	Enabled      *bool    `json:"enabled"`      // nil: never set (config.normalizeClientDown)
	Destinations []string `json:"destinations"` // destination IDs; empty = all enabled

	// Down holds the clients a notice is out for, so that a restart neither
	// repeats it nor forgets to say they are back. Server-maintained, as the
	// digest's state below is.
	Down []string `json:"down,omitempty"`
}

// DigestConfig schedules the weekly summary notification: per-tracker
// deltas, target/goal progress, this week's promotions/demotions, and newly
// requirements-met pathway targets, pushed through the existing webhook
// destinations.
type DigestConfig struct {
	Enabled      bool     `json:"enabled"`
	Weekday      int      `json:"weekday"`      // 0=Sunday … 6=Saturday; default 1 (Monday)
	Hour         int      `json:"hour"`         // 0-23 server-local; default 9
	Destinations []string `json:"destinations"` // destination IDs; empty = all enabled

	// Server-maintained state — the client never sends these; PUT
	// /api/notifications must carry the stored values forward (same rule as
	// SeedVersion).
	LastSentAt       int64    `json:"last_sent_at,omitempty"`       // unix seconds
	LastReadyTargets []string `json:"last_ready_targets,omitempty"` // pathway targets ready at last digest
}

// NotifyDestination is one webhook target. Type selects the payload format.
// InAppDestinationID is the fixed id of the notification centre, which is a
// DESTINATION like any webhook — that is what lets one rule go in-app only,
// another to Discord only, and the default (no destination picked) to both.
//
// A literal rather than a generated id so it is stable across configs, and one
// that cannot collide: every other destination id is 16 hex characters.
const InAppDestinationID = "in-app"

// InAppDestinationType marks the notification centre. Send() refuses it — it
// has no URL and nothing to POST to; the engine records it instead.
const InAppDestinationType = "in_app"

type NotifyDestination struct {
	ID      string `json:"id"`
	Name    string `json:"name"`
	Type    string `json:"type"`    // in_app | discord | telegram | gotify | generic
	URL     string `json:"url"`     // webhook URL (discord/generic) or base URL (gotify)
	Token   string `json:"token"`   // telegram bot token / gotify app token
	ChatID  string `json:"chat_id"` // telegram chat id
	Enabled bool   `json:"enabled"`
}

// IsInApp reports whether this destination is the notification centre.
func (d NotifyDestination) IsInApp() bool { return d.Type == InAppDestinationType }

// AlertRule fires a notification when its conditions become true for a tracker.
type AlertRule struct {
	ID           string      `json:"id"`
	Name         string      `json:"name"`
	Enabled      bool        `json:"enabled"`
	TrackerIDs   []string    `json:"tracker_ids"`          // trackers this rule includes/excludes
	TrackerMode  string      `json:"tracker_mode"`         // "include" (default) | "exclude"
	TrackerID    string      `json:"tracker_id,omitempty"` // old form of TrackerIDs, read only to migrate it
	Match        string      `json:"match"`                // "all" (AND) | "any" (OR)
	Conditions   []Condition `json:"conditions"`
	Destinations []string    `json:"destinations"` // destination IDs; empty = all enabled
	CooldownMins int         `json:"cooldown_minutes"`
}

// Matches reports whether the rule applies to the given tracker. Include mode
// with no trackers selected = all trackers; exclude mode = all but the listed.
func (r AlertRule) Matches(trackerID string) bool {
	ids := r.TrackerIDs
	in := false
	for _, id := range ids {
		if id == trackerID {
			in = true
			break
		}
	}
	if r.TrackerMode == "exclude" {
		return !in
	}
	return len(ids) == 0 || in
}

// Condition is one field/operator/value test within a rule.
type Condition struct {
	Field string `json:"field"` // ratio|buffer|warnings|hit_and_runs|freeleech_active|reachable|group|…
	Op    string `json:"op"`    // lt|lte|eq|ne|gt|gte|changed|is_true|is_false
	Value string `json:"value"` // numeric / size string; ignored for bool & changed ops
}

// ─────────────────────────────────────────────────────────────────────────────
// Stats
// ─────────────────────────────────────────────────────────────────────────────

// Source identifies where a stat value came from.
type Source string

const (
	SourceAPI    Source = "api"
	SourceScrape Source = "scrape"
	// SourceManual is user-entered data (e.g. a join date the tracker's API
	// doesn't provide). Lowest merge priority — only fills gaps API and
	// scrape both leave empty.
	SourceManual Source = "manual"
	// SourceQUI is client-side data computed by a linked qui instance
	// (seed_size and avg_seed_time). It's a calculation over the torrents qui
	// can see — not the tracker's own number — so whether it is used is a
	// setting (see Settings.QUISeedsizeMode and QUISeedTimeEstimate) and it
	// NEVER beats the tracker's API.
	SourceQUI Source = "qui"
)

// StatField is one merged stat value with provenance.
type StatField struct {
	Value     any    `json:"value"`
	Source    Source `json:"source"`
	UpdatedAt int64  `json:"updated_at"` // unix seconds
}

// MergedStats is the unified per-tracker stats view returned by /api/stats.
// Keys are canonical field names (see internal/stats/fields.go).
type MergedStats map[string]StatField

// Estimated reports whether a field is a guess that reads high, and so can't
// show that a requirement has been met.
func (m MergedStats) Estimated(field string) bool {
	return field == "avg_seed_time" && m[field].Source == SourceQUI
}

// ReadAt is when the account's totals were last read from the tracker, or typed
// in (unix seconds; 0 = never): the newest of uploaded, downloaded and ratio,
// or of the other stats when it has none of those. What qui counts is left
// out: it is written every few minutes, whether the tracker answers or not.
func (m MergedStats) ReadAt() int64 {
	var totals, others int64
	for name, f := range m {
		switch {
		case f.Source == SourceQUI:
		case name == "uploaded" || name == "downloaded" || name == "ratio":
			totals = max(totals, f.UpdatedAt)
		default:
			others = max(others, f.UpdatedAt)
		}
	}
	if totals > 0 {
		return totals
	}
	return others
}

// TrackerStatsResponse is the per-tracker entry in the /api/stats response.
type TrackerStatsResponse struct {
	TrackerID string      `json:"tracker_id"`
	OK        bool        `json:"ok"`
	Error     string      `json:"error,omitempty"`
	ErrorKind string      `json:"error_kind,omitempty"` // auth_error | connection_error | parse_error | disabled
	Fields    MergedStats `json:"fields"`
	// FetchedAt is when this refresh RAN — success or failure. It is the
	// freshness of the response, not of the numbers in it.
	FetchedAt int64 `json:"fetched_at"`
	// APIUpdatedAt is when the tracker's API last actually returned data (0 =
	// never). These diverge exactly when it matters: a tracker whose API has
	// been failing for a week while its profile scrape carries the stats is
	// still attempted every few minutes, so FetchedAt says "5 minutes ago"
	// about data that is seven days old.
	APIUpdatedAt int64 `json:"api_updated_at,omitempty"`
	// ManualEntry marks a response from a tracker Yata never contacts — its
	// numbers are the ones the user typed. The UI reads it to avoid labelling
	// them as fetched: "API 5:10 PM" under a hand-entered figure claims a
	// request that was never made.
	ManualEntry bool `json:"manual_entry,omitempty"`
	// Retired marks a tracker that has shut down. Its stats are whatever was
	// last stored and will never change again; the UI labels it rather than
	// showing a stale-looking success or an error for a site that is gone.
	Retired     bool   `json:"retired,omitempty"`
	RetiredDate string `json:"retired_date,omitempty"`
	RetiredNote string `json:"retired_note,omitempty"`
	// Rates is per-day growth for projectable fields (uploaded/downloaded/
	// seed_size in GiB; bonus_points raw), from the stable daily-rollup
	// average. The frontend uses it for target/promotion ETAs. A field with
	// no measurable growth is omitted.
	Rates map[string]float64 `json:"rates,omitempty"`
}

// PathwayPin is one pinned invite path: dataset tracker names, the user's
// starting tracker first and the destination last.
type PathwayPin struct {
	Hops []string `json:"hops"`
}
