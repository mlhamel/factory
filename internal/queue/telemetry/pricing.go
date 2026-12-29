// pricing.go is the per-model rate table behind the stats cost lens:
// one JSON file — pricing.json beside the queue's per-repo state —
// carrying USD prices per million tokens. Nothing here invents a
// price: a missing file leaves tokens as the only currency (the
// documented contract — no rate configured, no cost figure), and a
// broken file falls back to the empty table with a warning the cost
// section renders, so a typo never double-bills a row silently. A
// record is priced by exact model name, else by the optional
// fallback entry, else it is unpriced and says so.

package telemetry

import (
	"encoding/json"
	"fmt"
	"github.com/mlhamel/factory/internal/queue/config"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"time"
)

// pricingEntry carries one model's rate pair: USD per million tokens,
// in and out. Real bills also weigh cache reads and tier discounts;
// costs.jsonl records plain in/out token totals, so the table
// estimates against exactly what is recorded.
type pricingEntry struct {
	In  float64 `json:"in"`
	Out float64 `json:"out"`
}

// pricingTable is the loaded rate table. Currency names the unit the
// table's prices carry (rendered with the totals, USD by default);
// Fallback prices models the table does not name when present.
// Path is the file the table came from — "" marks the embedded
// default (nothing on disk). Warnings list what the loader skipped
// so the render can say why a session went unpriced.
type pricingTable struct {
	Currency string                  `json:"currency"`
	Models   map[string]pricingEntry `json:"models"`
	Fallback *pricingEntry           `json:"fallback"`
	Path     string                  `json:"-"`
	Warnings []string                `json:"-"`
}

// pricingFilename is the rate table's canonical name in the queue
// state base.
const pricingFilename = "pricing.json"

// pricingPath resolves the table's location: QUEUE_PRICING_FILE
// wins outright (a leading ~ expands), else the queue state base —
// the parent of every per-repo state root, so one file prices them
// all and sits beside the costs.jsonl it estimates.
func pricingPath() string {
	if f := config.PathMaybeHome(os.Getenv("QUEUE_PRICING_FILE"), ""); f != "" {
		return f
	}
	return filepath.Join(config.StateQueueBase(), pricingFilename)
}

// pricingDefaults is the empty table: no prices anywhere, so every
// estimate-aware view stays exactly as token-only as it reads today.
func pricingDefaults() *pricingTable {
	return &pricingTable{Currency: "USD", Models: map[string]pricingEntry{}}
}

// loadPricing reads the rate table. A missing file is the quiet
// default state — the empty table, no warnings; a present file that
// fails to parse falls back to the same empty table plus a warning
// rendered by the cost section (visible, not fatal — one JSON typo
// must not take the rest of the stats output with it). Entries with
// negative or unparsable rates are skipped individually with their
// own warnings; nothing mutates whatever file it read.
func loadPricing() *pricingTable {
	path := pricingPath()
	raw, err := os.ReadFile(path)
	if err != nil {
		if os.IsNotExist(err) {
			return pricingDefaults()
		}
		return pricingDefaults().withWarning(path, fmt.Sprintf("unreadable (%v)", err))
	}
	t := pricingDefaults()
	t.Path = path
	if err := json.Unmarshal(raw, t); err != nil {
		return pricingDefaults().withWarning(path, fmt.Sprintf("malformed JSON (%v) — using no rates", err))
	}
	// Rebuild the model map: bad entries and empty keys skip with a
	// warning, keys trim so a padded JSON key matches the record's
	// trimmed lookup.
	models := map[string]pricingEntry{}
	for model, en := range t.Models {
		if msg := pricingBadEntry(en); msg != "" {
			t.Warnings = append(t.Warnings, fmt.Sprintf("model %q: %s — skipped", model, msg))
			continue
		}
		key := strings.TrimSpace(model)
		if key == "" {
			t.Warnings = append(t.Warnings, fmt.Sprintf("model %q: empty key — skipped", model))
			continue
		}
		models[key] = en
	}
	t.Models = models
	if t.Fallback != nil {
		if msg := pricingBadEntry(*t.Fallback); msg != "" {
			t.Fallback = nil
			t.Warnings = append(t.Warnings, "fallback: "+msg+" — skipped")
		}
	}
	if c := strings.TrimSpace(t.Currency); c != "" {
		t.Currency = c
	} else {
		t.Currency = "USD"
	}
	return t
}

// withWarning builds the defaults table carrying one warning — the
// loader's shared shape for its failure paths (unreadable, malformed).
func (t *pricingTable) withWarning(path, msg string) *pricingTable {
	t.Path = path
	t.Warnings = append(t.Warnings, msg)
	return t
}

// pricingBadEntry names why a rate pair is unusable; empty means it
// prices fine.
func pricingBadEntry(en pricingEntry) string {
	var bad []string
	for _, f := range []struct {
		label string
		v     float64
	}{{"in", en.In}, {"out", en.Out}} {
		if v := strconv.FormatFloat(f.v, 'f', -1, 64); v == "NaN" || v == "+Inf" || v == "-Inf" {
			bad = append(bad, f.label+" is not a finite number")
		} else if f.v < 0 {
			bad = append(bad, f.label+" is negative")
		}
	}
	return strings.Join(bad, ", ")
}

// price looks one model up: exact match first, else the fallback
// when the table carries one. ok=false marks an unpriced model.
func (t *pricingTable) price(model string) (pricingEntry, bool) {
	m := strings.TrimSpace(model)
	if t == nil {
		return pricingEntry{}, false
	}
	if m != "" {
		if en, ok := t.Models[m]; ok {
			return en, true
		}
	}
	if t.Fallback != nil {
		return *t.Fallback, true
	}
	return pricingEntry{}, false
}

// pricedUsd estimates one record's spend: in/out tokens over the
// per-Mtok rates. ok=false when the model has no rate.
func (t *pricingTable) pricedUsd(model string, tokIn, tokOut int64) (float64, bool) {
	en, ok := t.price(model)
	if !ok {
		return 0, false
	}
	return (float64(tokIn)*en.In + float64(tokOut)*en.Out) / 1e6, true
}

// costRecordUSD prices one costEntry: tokens read either-JSONly (the
// nullable spelling) and priced against the table. ok=false means no
// token data (nothing to price, not an unpriced model) or an
// unpriced model with no fallback.
func costRecordUSD(t *pricingTable, en *costEntry) (usd float64, priced bool) {
	ti, to := rollupParseInt(stringOrEmpty(en.TokensIn)), rollupParseInt(stringOrEmpty(en.TokensOut))
	if en.TokensIn == nil && en.TokensOut == nil {
		return 0, false
	}
	return t.pricedUsd(en.Model, ti, to)
}

// stringOrEmpty reads a nullable json.Number spelling leniently.
func stringOrEmpty(n *json.Number) string {
	if n == nil {
		return ""
	}
	return string(*n)
}

// ---- #1176 window accrual: the stats cost lens' working set ----

// costIssue is one repo#issue's window state for the rework proxy:
// the last pass-kind stamp (repairs, PRs, retries) and the last PR
// stamp. A clean PR is a single-PR issue whose last pass is the PR
// itself — a later repair pass after a PR is rework, and two PR
// sessions for one issue always are.
type costIssue struct {
	key       string    // repo#issue
	name      string    // rendered label ("#N" or the raw text)
	n         int       // window sessions for the issue
	prStamp   time.Time // latest pr-outcome stamp, zero when none
	passStamp time.Time // latest pass-kind stamp (the PR one included)
	prN       int       // pr-outcome sessions
	usd       float64   // priced spend for the issue
	priced    bool      // the issue has ≥1 priced session
}

// costModel is one recorded model's priced spend.
type costModel struct {
	name string
	usd  float64
	n    int
	tokI int64
	tokO int64
}

// statsCost is the window's estimate accrual over the kept records:
// priced totals and counts, the per-model rows, and the per-issue
// states the success/clean rates read.
type statsCost struct {
	sessions  int                   // kept session-count denominator
	prs       int                   // pr outcome numerator for success
	models    map[string]*costModel // priced models
	issues    map[string]*costIssue // per-issue lens
	usd       float64               // priced session spend only
	pricedN   int                   // sessions priced
	unpricedN int                   // sessions with tokens but no rate
}

// newStatsCost seeds the accrual; table is carried by statsData, here
// only the maps start non-nil so every keep is a plain map write.
func newStatsCost() *statsCost {
	return &statsCost{
		models: map[string]*costModel{},
		issues: map[string]*costIssue{},
	}
}

// costKeep prices one kept record: sessions without token data cost
// nothing to price (and ride no priced/unpriced count), records with
// tokens are priced by exact model else fallback else counted
// unpriced. Every sessional record — priced or not, issueless or not —
// counts toward success; every issueful one joins the issue lens, so
// the clean-PR proxy works with or without rates.
func (d *statsData) costKeep(en *costEntry, t time.Time) {
	c := d.cost
	if c == nil {
		return
	}
	c.sessions++
	if en.Outcome == "pr" {
		c.prs++
	}
	if key := costIssueKey(en); key != "" {
		ci := c.issues[key]
		if ci == nil {
			ci = &costIssue{key: key, name: statsIssueLabel(*en)}
			c.issues[key] = ci
		}
		ci.n++
		if strings.EqualFold(strings.TrimSpace(en.Kind), "pass") && t.After(ci.passStamp) {
			ci.passStamp = t
		}
		if en.Outcome == "pr" {
			ci.prN++
			if t.After(ci.prStamp) {
				ci.prStamp = t
			}
		}
	}
	if !statsHasTokens(en) {
		return // sessions without tokens are outside the estimate's reach
	}
	usd, priced := costRecordUSD(d.price, en)
	if !priced {
		c.unpricedN++
		return
	}
	c.pricedN++
	c.usd += usd
	row := c.models[en.Model]
	if row == nil {
		row = &costModel{name: en.Model}
		c.models[en.Model] = row
	}
	row.usd += usd
	row.n++
	row.tokI += rollupParseInt(stringOrEmpty(en.TokensIn))
	row.tokO += rollupParseInt(stringOrEmpty(en.TokensOut))
	if key := costIssueKey(en); key != "" {
		ci := c.issues[key]
		ci.usd += usd
		ci.priced = true
	}
}

// issuesPriced counts the issues with ≥1 priced window session.
func (c *statsCost) issuesPriced() int {
	n := 0
	for _, ci := range c.issues {
		if ci.priced {
			n++
		}
	}
	return n
}

// cleanPRs counts PR'd issues the window shows no rework for: a single
// pr-outcome session whose stamp is also the issue's last pass-kind
// stamp. One pr session with a later repair pass, or two pr sessions,
// are rework; the proxy reads only what the window recorded, so a PR
// whose repair history falls before the window stays clean — the
// documented hedge ("where derivable").
func (c *statsCost) cleanPRs() (clean, prIssues int) {
	for _, ci := range c.issues {
		if ci.prN == 0 {
			continue
		}
		prIssues++
		if ci.prN == 1 && ci.passStamp.Equal(ci.prStamp) {
			clean++
		}
	}
	return clean, prIssues
}

// costModelRows ranks the per-model rows USD-descending, ties by name.
func (c *statsCost) costModelRows() []*costModel {
	rows := make([]*costModel, 0, len(c.models))
	for _, m := range c.models {
		rows = append(rows, m)
	}
	sort.Slice(rows, func(i, j int) bool {
		if rows[i].usd != rows[j].usd {
			return rows[i].usd > rows[j].usd
		}
		return rows[i].name < rows[j].name
	})
	return rows
}

// costMoney renders an estimate at cents precision, currency-prefixed.
func costMoney(usd float64, currency string) string {
	return fmt.Sprintf("%s%.2f", currencyPrefix(currency), usd)
}

// currencyPrefix turns a table currency into a display prefix ("$" for
// USD, else the code itself).
func currencyPrefix(currency string) string {
	if strings.EqualFold(currency, "USD") {
		return "$"
	}
	return currency + " "
}

// costIssueKey is the rework/issue lens key: repo + "#" + the issue
// label, so two repos' issue 12 never share a bucket. Issueless
// records price into the totals but join no issue bucket.
func costIssueKey(en *costEntry) string {
	lbl := statsIssueLabel(*en)
	if lbl == "" {
		return ""
	}
	return statsRepoTxt(*en) + "#" + strings.TrimPrefix(lbl, "#")
}

// costSourceLabel names where the rates came from — rendered so the
// numbers always carry their provenance.
func (t *pricingTable) costSourceLabel() string {
	if t == nil || t.Path == "" {
		return "embedded defaults"
	}
	return t.Path
}
