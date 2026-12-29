// Package hunt runs every single fault a trace admits against a target,
// shrinks each failure, groups identical minimal reproductions, and writes a
// report plus a repro script per finding.
package hunt

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"sort"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/Leo-Zh9/stutter/internal/check"
	"github.com/Leo-Zh9/stutter/internal/config"
	"github.com/Leo-Zh9/stutter/internal/explore"
	"github.com/Leo-Zh9/stutter/internal/oracle"
	"github.com/Leo-Zh9/stutter/internal/pgenv"
	"github.com/Leo-Zh9/stutter/internal/replay"
	"github.com/Leo-Zh9/stutter/internal/target"
	"github.com/Leo-Zh9/stutter/internal/trace"
)

type Finding struct {
	ID         int               `json:"id"`
	Minimal    replay.Schedule   `json:"minimal"`
	Steps      []string          `json:"steps"`
	Delivery   []string          `json:"delivery_order"`
	Diff       []oracle.DiffLine `json:"diff"`
	OneMinimal bool              `json:"one_minimal_verified"`
	// Unjudged counts single removals that could not fail (their fault did
	// not fire or their run left the model script): 1-minimal holds over
	// the others.
	Unjudged  int `json:"one_minimal_unjudged_removals"`
	Replayed  int `json:"reproduced_in_replays"`
	CurlRepro int `json:"reproduced_by_repro_sh"`
	// Diverged and CurlDiverged count the replays and repro.sh trials that
	// asked the model something not recorded, so they were not judged.
	Diverged     int `json:"replays_diverged,omitempty"`
	CurlDiverged int `json:"repro_sh_diverged,omitempty"`
	// CurlError is why repro.sh could not be tried to the end.
	CurlError string   `json:"repro_sh_error,omitempty"`
	ReplayOf  int      `json:"replays"`
	FoundBy   []string `json:"found_by_single_faults"`
	Dir       string   `json:"dir"`
}

type Result struct {
	Target    string            `json:"target"`
	When      string            `json:"when"`
	Requests  int               `json:"trace_requests"`
	Preflight string            `json:"preflight"`
	Schedules int               `json:"single_fault_schedules"`
	ByType    map[string]*Tally `json:"by_fault_type"`
	NoOpPairs []string          `json:"no_op_reorder_pairs"`
	// ReorderSkipped names deliveries no reorder fault could be placed on.
	ReorderSkipped string `json:"reorder_skipped,omitempty"`
	// RetriedAfterError lists schedules whose first run failed with a tool
	// error (such as a request timeout) and were run once more.
	RetriedAfterError []string            `json:"retried_after_error,omitempty"`
	Crash             *explore.CrashSpace `json:"crash,omitempty"`
	Inference         *oracle.Inference   `json:"id_inference,omitempty"`
	Findings          []Finding           `json:"findings"`
	// Checks is set when the config declares state checks.
	Checks  *Checks `json:"state_checks,omitempty"`
	Seconds float64 `json:"seconds"`
}

// Checks is what the config's state checks found.
type Checks struct {
	Normal check.Report `json:"normal_run"`
	// Faulted lists each fired, deterministic schedule that broke a check.
	Faulted []Broken `json:"faulted_runs,omitempty"`
}

type Broken struct {
	Fault      string            `json:"fault"`
	Violations []check.Violation `json:"violations"`
}

// Failed reports whether any check broke.
func (c *Checks) Failed() bool {
	return c != nil && (len(c.Normal.Violations) > 0 || len(c.Faulted) > 0)
}

type Tally struct {
	Run      int `json:"run"`
	Fired    int `json:"n_fired"`
	NotFired int `json:"n_not_fired"`
	Failed   int `json:"failed"`
	NoOp     int `json:"no_op_passes,omitempty"`
	// Diverged runs left the model script or recording; they are neither
	// passes nor failures. Nondetermined crash faults gave different outcomes
	// in their two runs (async checkpoint writes can race the kill); they are
	// not findings.
	Diverged      int `json:"diverged,omitempty"`
	Nondetermined int `json:"nondetermined,omitempty"`
	// Why groups the faults that did not fire by reason (held commits only).
	Why map[string][]string `json:"not_fired_reasons,omitempty"`
}

const replays = 10

// NothingFired is the error for a run that would otherwise read as a pass.
const NothingFired = "no fault could be judged, because none fired or the model was asked something not recorded: this is not a pass"

// Fired counts the faults that fired and got a verdict.
func (r *Result) Fired() int {
	n := 0
	for _, t := range r.ByType {
		n += t.Fired
	}
	return n
}

// Redactor takes the credentials in the trace and the config out of text that
// goes to a report or a log.
func Redactor(cfg *config.Config, tr []trace.Entry) *trace.Redactor {
	extra := []string{cfg.Webhooks.Secret}
	for k, v := range cfg.ResolvedHeaders() {
		if !trace.PlainHeader(k, cfg.KeyHeader) {
			extra = append(extra, v)
		}
	}
	return trace.NewRedactor(tr, cfg.KeyHeader, extra...)
}

// Run hunts one target. The runner must already have a template.
func Run(ctx context.Context, cfg *config.Config, r *explore.Runner, outDir string, crash bool, say func(string)) (*Result, error) {
	t0 := time.Now()
	tr := r.Trace
	res := &Result{Target: cfg.Name, When: time.Now().UTC().Format(time.RFC3339), Requests: len(tr), ByType: map[string]*Tally{}}

	// Pre-flight: the recorded, in-order run must have accepted every
	// webhook, or a malformed event could pose as a finding.
	hooks := 0
	for _, e := range tr {
		if e.Kind != trace.Webhook {
			continue
		}
		hooks++
		if e.Status < 200 || e.Status >= 300 {
			return nil, fmt.Errorf("preflight: recorded delivery #%d got HTTP %d; fix the trace first", e.Seq, e.Status)
		}
	}
	res.Preflight = "every recorded webhook delivery got 2xx"
	if hooks == 0 {
		res.Preflight = "no webhook deliveries in the trace"
	}
	if err := r.Testable(); err != nil {
		return nil, err
	}
	say("stability check")
	if err := r.CheckStable(ctx); err != nil {
		return nil, err
	}
	full, err := r.Baseline(ctx, replay.Full(tr).Seqs)
	if err != nil {
		return nil, err
	}

	res.Inference = r.Inference()
	if cfg.Checks != nil {
		res.Checks = &Checks{Normal: r.Normal(replay.Full(tr).Seqs)}
	}
	// One observation pass serves crash points, held commits and resume
	// rules: it counts commit points per request and records whether an
	// interrupt was pending around each resume.
	sp := cfg.Space()
	var cs explore.CrashSpace
	if crash || cfg.Holds || hasResume(cfg.RetryRules) {
		say("observing commit points and pending interrupts")
		var err error
		if cs, err = r.CrashFaults(ctx, cfg.KeyHeader); err != nil {
			return nil, err
		}
		sp.Pending = cs.Pending
	}
	singles := replay.Faults(tr, sp)
	if res.ReorderSkipped = replay.ReorderNote(tr, sp); res.ReorderSkipped != "" {
		say(res.ReorderSkipped)
	}
	if crash {
		res.Crash = &cs
		singles = append(singles, cs.Faults...)
	}
	if cfg.Holds {
		singles = append(singles, cs.Holds...)
	} else {
		cs.HoldPoints, cs.HoldNondetermined = 0, nil // not run, so not reported
	}
	res.Schedules = len(singles)
	say(fmt.Sprintf("%d single-fault schedules", len(singles)))
	nondet := make([]bool, len(singles))
	retried := make([]bool, len(singles))
	outs := r.Parallel(len(singles), func(i int) explore.Outcome {
		o := r.Check(ctx, replay.Full(tr, singles[i]), r.Seed+int64(i))
		if o.Err != "" {
			// A request can time out when the machine is loaded. Run the
			// schedule once more on a fresh database before giving up.
			retried[i] = true
			o = r.Check(ctx, replay.Full(tr, singles[i]), r.Seed+int64(i)+104729)
		}
		twice := singles[i].Type == replay.Crash || singles[i].Type == replay.ConcurrentAt
		if !twice || o.Err != "" || o.Diverged || !o.Fired {
			return o
		}
		// Run twice: with async checkpoint writes the next node can race
		// the kill or the hold, so a crash or held-commit outcome counts
		// only if a second run agrees with the first.
		o2 := r.Check(ctx, replay.Full(tr, singles[i]), r.Seed+int64(i)+7919)
		if o2.Err != "" || o2.Diverged {
			return o2
		}
		if o2.Diverged || !o2.Fired || o2.Failed != o.Failed || fmt.Sprint(o2.Diff, o2.Violations) != fmt.Sprint(o.Diff, o.Violations) {
			nondet[i] = true
		}
		return o
	})
	var failing []explore.Outcome
	for i, o := range outs {
		if o.Err != "" {
			return nil, fmt.Errorf("%v: %s", singles[i], o.Err)
		}
		if retried[i] {
			res.RetriedAfterError = append(res.RetriedAfterError, singles[i].String())
		}
		ft := string(singles[i].Type)
		tl := res.ByType[ft]
		if tl == nil {
			tl = &Tally{}
			res.ByType[ft] = tl
		}
		tl.Run++
		if o.Diverged {
			tl.Diverged++
			continue
		}
		if !o.Fired {
			tl.NotFired++
			for _, w := range o.Why {
				if tl.Why == nil {
					tl.Why = map[string][]string{}
				}
				tl.Why[w] = append(tl.Why[w], singles[i].String())
			}
			continue
		}
		if nondet[i] {
			tl.Nondetermined++
			continue
		}
		tl.Fired++
		if res.Checks != nil && len(o.Violations) > 0 {
			res.Checks.Faulted = append(res.Checks.Faulted, Broken{singles[i].String(), o.Violations})
		}
		if o.Failed {
			tl.Failed++
			failing = append(failing, o)
		}
	}

	// A passing reorder pair is a no-op pair when dropping both events leaves
	// the end state unchanged: the handler ignored them, so the pass says
	// nothing about ordering. Failing pairs are never reclassified.
	failed := map[string]bool{}
	for _, o := range failing {
		failed[o.Schedule.Faults[0].String()] = true
	}
	for _, f := range singles {
		if f.Type != replay.Reorder || failed[f.String()] {
			continue
		}
		var seqs []int
		for _, e := range tr {
			if e.Seq != f.Seq && e.Seq != f.Seq2 {
				seqs = append(seqs, e.Seq)
			}
		}
		b, err := r.Baseline(ctx, seqs)
		if errors.Is(err, explore.ErrDiverged) {
			continue // cannot tell whether the pair is a no-op
		}
		if err != nil {
			return nil, err
		}
		if len(oracle.Diff(full, b)) == 0 {
			res.NoOpPairs = append(res.NoOpPairs, f.String())
			res.ByType[string(replay.Reorder)].NoOp++
		}
	}

	r.ModelErr() // those above were run again or returned

	// Shrink every failure and group identical minimal schedules.
	say(fmt.Sprintf("%d failing schedules; shrinking each", len(failing)))
	type group struct {
		min     replay.Schedule
		foundBy []string
	}
	groups := map[string]*group{}
	var order []string
	for _, o := range failing {
		min, _ := r.Shrink(ctx, o.Schedule, 3)
		if err := r.ModelErr(); err != nil {
			return nil, fmt.Errorf("shrinking %s: %w", o.Schedule.Faults[0], err)
		}
		k := fmt.Sprint(min)
		if groups[k] == nil {
			groups[k] = &group{min: min}
			order = append(order, k)
		}
		groups[k].foundBy = append(groups[k].foundBy, o.Schedule.Faults[0].String())
	}
	// An earlier run into the same directory may have had more findings.
	if err := removeFindings(outDir); err != nil {
		return nil, err
	}
	red := Redactor(cfg, tr)
	sort.SliceStable(order, func(i, j int) bool {
		a, b := groups[order[i]].min, groups[order[j]].min
		return len(a.Seqs)+len(a.Faults) < len(b.Seqs)+len(b.Faults)
	})
	for i, k := range order {
		g := groups[k]
		say(fmt.Sprintf("finding %d: verifying", i+1))
		f := Finding{ID: i + 1, Minimal: g.min, FoundBy: g.foundBy, ReplayOf: replays}
		f.Steps = describe(tr, g.min, cfg.KeyHeader)
		f.Delivery = deliveryOrder(tr, g.min)
		f.OneMinimal, f.Unjudged = r.MinimalCheck(ctx, g.min, 3)
		f.Diff = r.Check(ctx, g.min, r.Seed).Diff
		for i := range f.Steps {
			f.Steps[i] = red.Line(f.Steps[i])
		}
		for i := range f.Diff {
			f.Diff[i].Row = red.Line(f.Diff[i].Row)
		}
		for n := 0; n < replays; n++ {
			o := r.Check(ctx, g.min, r.Seed+100+int64(n))
			if o.Failed {
				f.Replayed++
			}
			if o.Diverged {
				f.Diverged++
			}
		}
		if err := r.ModelErr(); err != nil {
			return nil, fmt.Errorf("verifying finding %d: %w", f.ID, err)
		}
		f.Dir = filepath.Join(outDir, fmt.Sprintf("finding-%d", f.ID))
		if err := WriteRepro(f.Dir, cfg, tr, g.min, r.Cfg.Bands); err != nil {
			return nil, err
		}
		res.Findings = append(res.Findings, f)
	}
	res.Seconds = time.Since(t0).Seconds()
	return res, nil
}

var (
	findingDir = regexp.MustCompile(`^finding-[0-9]+$`)
	reproInput = regexp.MustCompile(`^([0-9]+\.(json|headers|credentials)|id[0-9]+(\.credentials)?|webhook\.credentials)$`)
)

const reproMark = "# Minimal reproduction generated by stutter"

// removeFindings deletes the files stutter wrote into outDir/finding-N, and
// each directory that leaves empty. A directory is taken as stutter's only if
// its repro.sh says so, and any other file in it stays.
func removeFindings(outDir string) error {
	entries, err := os.ReadDir(outDir)
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	for _, e := range entries {
		if !e.IsDir() || !findingDir.MatchString(e.Name()) {
			continue
		}
		dir := filepath.Join(outDir, e.Name())
		script, err := os.ReadFile(filepath.Join(dir, "repro.sh"))
		if err != nil || !strings.Contains(string(script), reproMark) {
			continue
		}
		files, err := os.ReadDir(dir)
		if err != nil {
			return err
		}
		left := 0
		for _, f := range files {
			if f.Name() != "repro.sh" && !reproInput.MatchString(f.Name()) || f.IsDir() {
				left++
				continue
			}
			if err := os.Remove(filepath.Join(dir, f.Name())); err != nil {
				return err
			}
		}
		if left == 0 {
			if err := os.Remove(dir); err != nil {
				return err
			}
		}
	}
	return nil
}

func hasResume(rules []trace.Rule) bool {
	for _, r := range rules {
		if r.Resume != nil {
			return true
		}
	}
	return false
}

func describe(tr []trace.Entry, s replay.Schedule, keyHeader string) []string {
	by := map[int]trace.Entry{}
	for _, e := range tr {
		by[e.Seq] = e
	}
	var out []string
	for _, q := range s.Seqs {
		out = append(out, Describe(by[q], keyHeader))
	}
	for _, f := range s.Faults {
		out = append(out, "fault "+f.String())
	}
	return out
}

// Describe renders one trace entry; Stripe events show type, customer, subscription and status.
func Describe(e trace.Entry, keyHeader string) string {
	if e.Kind == trace.Webhook {
		var ev struct {
			ID   string `json:"id"`
			Type string `json:"type"`
			Data struct {
				Object map[string]any `json:"object"`
			} `json:"data"`
		}
		json.Unmarshal(e.Body, &ev)
		extra := ""
		if o := ev.Data.Object; o != nil {
			for _, k := range []string{"customer", "id", "status"} {
				if v, ok := o[k].(string); ok {
					extra += " " + k + "=" + v
				}
			}
		}
		return fmt.Sprintf("#%d webhook %s %s%s", e.Seq, ev.Type, ev.ID, extra)
	}
	if k := e.Key(keyHeader); k != "" {
		return fmt.Sprintf("#%d %s %s key=%s", e.Seq, e.Method, e.Path, k)
	}
	if b := e.Payload(); len(b) > 0 && len(b) <= 160 && e.BodyEncoding != "base64" && !strings.Contains(string(b), "\n") {
		return fmt.Sprintf("#%d %s %s %s", e.Seq, e.Method, e.Path, b)
	}
	return fmt.Sprintf("#%d %s %s", e.Seq, e.Method, e.Path)
}

// deliveryOrder is the faulted send order, as repro.sh performs it.
func deliveryOrder(tr []trace.Entry, s replay.Schedule) []string {
	steps := plan(s)
	var out []string
	for _, st := range steps {
		out = append(out, fmt.Sprintf("%s #%d", st.how, st.seq))
	}
	return out
}

type step struct {
	seq int
	how string // send | send-twice | send-concurrently
}

func plan(s replay.Schedule) []step {
	order := append([]int(nil), s.Seqs...)
	pos := map[int]int{}
	for i, q := range order {
		pos[q] = i
	}
	how := map[int]string{}
	for _, f := range s.Faults {
		switch f.Type {
		case replay.Reorder:
			i, j := pos[f.Seq], pos[f.Seq2]
			order[i], order[j] = order[j], order[i]
			pos[f.Seq], pos[f.Seq2] = j, i
		case replay.Lost:
			how[f.Seq] = "send-twice"
		case replay.Concurrent:
			how[f.Seq] = "send-concurrently"
		case replay.Crash:
			how[f.Seq] = fmt.Sprintf("send, kill the service after its commit %d, restart, resend", f.K)
		case replay.ConcurrentAt:
			how[f.Seq] = fmt.Sprintf("send, hold the ack of its commit %d, send a duplicate meanwhile, release", f.K)
		}
	}
	var out []step
	for _, q := range order {
		h := how[q]
		if h == "" {
			h = "send"
		}
		out = append(out, step{q, h})
	}
	return out
}

// reproHeaders splits the headers the replayer sends with a request into those
// anyone may read and those that may be credentials. It leaves out the ones the
// script fills in itself: a webhook signature, and config headers that name an
// environment variable.
func reproHeaders(cfg *config.Config, e trace.Entry) (plain, private []byte, names []string) {
	set := map[string]bool{} // lower-case names already supplied
	if e.Kind == trace.Webhook && cfg.Webhooks.Signing == "stripe" {
		set[strings.ToLower(signatureHeader(cfg))] = true
	}
	var open, secret strings.Builder
	add := func(from map[string]string) {
		for _, k := range slices.Sorted(maps.Keys(from)) {
			v, low := from[k], strings.ToLower(k)
			if set[low] {
				continue
			}
			set[low] = true
			if trace.PlainHeader(k, cfg.KeyHeader) || filledID.MatchString(v) {
				fmt.Fprintf(&open, "%s: %s\n", k, v)
			} else {
				fmt.Fprintf(&secret, "%s: %s\n", k, v)
				names = append(names, k)
			}
		}
	}
	literal := map[string]string{}
	for k, v := range cfg.Headers {
		if strings.Contains(v, "$") {
			set[strings.ToLower(k)] = true
		} else {
			literal[k] = v
		}
	}
	add(literal)
	add(e.Headers)
	if !set["content-type"] {
		open.WriteString("Content-Type:\n") // curl would add one of its own
	}
	return []byte(open.String()), []byte(secret.String()), names
}

// filledID is a header value that is only a placeholder, after a scheme or not.
var filledID = regexp.MustCompile(`^([A-Za-z]+ )?\{id[0-9]+\}$`)

func signatureHeader(cfg *config.Config) string {
	if cfg.Webhooks.Header != "" {
		return cfg.Webhooks.Header
	}
	return "Stripe-Signature"
}

var shellName = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]*$`)

// shellExpand quotes a config header for the script, with its ${NAME}
// references left for the shell to fill in, and lists their names.
func shellExpand(v string) (quoted string, names []string) {
	marked := os.Expand(v, func(name string) string {
		if !shellName.MatchString(name) {
			return "" // as the replayer: no such variable
		}
		names = append(names, name)
		return "\x00" + name + "\x00"
	})
	for i, part := range strings.Split(marked, "\x00") {
		if i%2 == 1 {
			quoted += `"$` + part + `"`
		} else if part != "" {
			quoted += shellQuote(part)
		}
	}
	return quoted, names
}

// duplicates is how many copies repro.sh sends beside a request for a
// concurrent fault. The replayer holds locks so that two attempts overlap; curl
// cannot, and on a freshly started service one duplicate rarely does.
const duplicates = 31

// private ends the name of every file that holds a recorded credential. The
// GitHub Action leaves these files out of its artifact.
const private = ".credentials"

// notRun stands in repro.sh until NoteTrials says what running it showed.
const notRun = "# stutter has not run this script, so it is not known to show the difference.\n"

// WriteRepro writes repro.sh plus the body and the headers of each request. The
// script is POSIX sh and curl. Where a request sends an id the service made up
// in an earlier response, the file holds {idN} and the script reads the live
// value, as the replayer does. People paste the script into bug reports, so
// recorded headers, tokens and the webhook secret stay in files of their own.
func WriteRepro(dir string, cfg *config.Config, tr []trace.Entry, s replay.Schedule, bands []pgenv.Band) error {
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	if err := os.Chmod(dir, 0o700); err != nil {
		return err
	}
	by, ids, lost := replay.Templates(tr, s.Seqs, bands)
	minted := len(ids)
	ids = hidePathSecrets(by, s.Seqs, ids)
	write := func(name string, data []byte) error {
		return trace.WritePrivate(filepath.Join(dir, name), data, 0o600)
	}
	var need strings.Builder // private files the script cannot do without
	for _, q := range s.Seqs {
		plain, secret, names := reproHeaders(cfg, by[q])
		if err := write(fmt.Sprintf("%d.json", q), by[q].Payload()); err != nil {
			return err
		}
		if err := write(fmt.Sprintf("%d.headers", q), plain); err != nil {
			return err
		}
		if len(names) > 0 {
			if err := write(fmt.Sprintf("%d%s", q, private), secret); err != nil {
				return err
			}
			fmt.Fprintf(&need, "need %d%s %s\n", q, private, shellQuote("a 'Name: value' line for each of: "+strings.Join(names, ", ")))
		}
	}
	for i, m := range ids {
		if err := write(m.Name+private, []byte(m.Value)); err != nil {
			return err
		}
		if i >= minted {
			fmt.Fprintf(&need, "need %s%s 'the value of the URL parameter %s'\n", m.Name, private, m.Name)
		}
	}
	stripe := cfg.Webhooks.Signing == "stripe"
	var b strings.Builder
	needs := "curl"
	if stripe {
		needs = "curl and openssl (to sign webhooks)"
		if err := write("webhook"+private, []byte(cfg.Webhooks.Secret)); err != nil {
			return err
		}
		fmt.Fprintf(&need, "need webhook%s 'the secret the service checks webhook signatures with'\nSECRET=$(cat webhook%s)\n", private, private)
	}
	sig, static := "", ""
	if stripe {
		sig = " -H " + shellQuote(signatureHeader(cfg)+": ") + `"t=$t,v1=$sig"`
	}
	for _, k := range slices.Sorted(maps.Keys(cfg.Headers)) {
		if !strings.Contains(cfg.Headers[k], "$") {
			continue // in the header files
		}
		v, names := shellExpand(cfg.Headers[k])
		static += " -H " + shellQuote(k+": ") + v
		for _, n := range names {
			fmt.Fprintf(&need, ": \"${%s?set it: the %s header needs it}\"\n", n, strings.Map(wordRune, k))
		}
	}
	note := notRun
	for _, f := range s.Faults {
		if f.Type == replay.Crash || f.Type == replay.ConcurrentAt {
			note = fmt.Sprintf("# On its own this script does not show the finding: curl cannot stop a service\n# at a commit. Replay it with: stutter check -fault '%s'\n", f)
		}
	}
	fmt.Fprintf(&b, `#!/bin/sh
%s for %s.
# usage: BASE_URL=http://127.0.0.1:3000 ./repro.sh [faulted|clean]
#   faulted: the order stutter changed; clean: the original order.
# Run each on a fresh copy of the database and compare the rows.
%s# Needs %s. N.json and N.headers beside this script are the requests.
# Do not share the files ending in %s: they hold what was recorded.
set -eu
cd "$(dirname "$0")"
: "${BASE_URL:?set BASE_URL to the running service}"
export LC_ALL=C
command -v curl >/dev/null || { echo "repro.sh needs curl" >&2; exit 1; }
`, reproMark, strings.Join(strings.Fields(cfg.Name), " "), note, needs, private)
	if stripe {
		b.WriteString("command -v openssl >/dev/null || { echo \"repro.sh needs openssl\" >&2; exit 1; }\n")
	}
	if need.Len() > 0 {
		b.WriteString("need() { [ -f \"$1\" ] || { echo \"repro.sh: $1 is missing. Create it with $2\" >&2; exit 1; }; }\n" + need.String())
	}
	b.WriteString(`tmp=${TMPDIR:-/tmp}/repro.$$
mkdir -m 700 "$tmp"
trap 'rm -rf "$tmp"' EXIT

`)
	fill := "cat"
	if len(ids) > 0 {
		b.WriteString("# {id1} in a request stands for id1. If the service makes the value up, it differs\n# on every run, and follow reads the live one.\n")
		var subs []string
		for _, m := range ids {
			fmt.Fprintf(&b, "%s=$(cat %s%s 2>/dev/null || echo unknown)\n", m.Name, m.Name, private)
			subs = append(subs, fmt.Sprintf(`-e "s|{%s}|$(esc "$%s")|g"`, m.Name, m.Name))
		}
		b.WriteString(`esc() { printf '%s' "$1" | sed 's/[\\&|]/\\&/g'; }
`)
		fill = "sed " + strings.Join(subs, " \\\n    ")
	}
	for _, q := range lost {
		fmt.Fprintf(&b, "# A later request repeats a value from the answer to %d.json that is in no JSON\n# object field, so it cannot be read back and goes as recorded.\n", q)
	}
	fmt.Fprintf(&b, `fill() { %s; }

ready() { # FILE PATH: fill in the next request
  file=$1
  url=$BASE_URL$(printf '%%s' "$2" | fill)
  fill < "${1%%.json}.headers" > "$tmp/headers"
  if [ -f "${1%%.json}%s" ]; then
    fill < "${1%%.json}%s" >> "$tmp/headers"
  fi
  body=$1
  if grep -q '{id[0-9]*}' "$1"; then
    fill < "$1" > "$tmp/body"
    body=$tmp/body
  fi
`, fill, private, private)
	if stripe {
		b.WriteString(`  t=$(date +%s)
  sig=$({ printf '%s.' "$t"; cat "$body"; } | openssl dgst -sha256 -hmac "$SECRET" | awk '{print $NF}')
`)
	}
	fmt.Fprintf(&b, `}
post() { # METHOD [TAG]: send it; TAG keeps a duplicate's answer apart
  tag=${2-}
  case $1 in
    HEAD) set -- --head ;;
    *) set -- -X "$1" --data-binary @"$body" ;;
  esac
  curl -sS --globoff --path-as-is --max-time 60 -o "$tmp/response$tag" -w '%%{http_code}' "$@" \
    -H @"$tmp/headers"%s%s "$url" > "$tmp/code$tag"
  echo "$file $(cat "$tmp/code$tag")"
}
send() { ready "$1" "$2"; post "$3"; } # FILE PATH METHOD
`, sig, static)
	if minted > 0 {
		b.WriteString(`follow() { # NAME STATUS KEY N: NAME is the Nth "KEY" of a STATUS answer
  [ "$(cat "$tmp/code")" = "$2" ] || return 0
  value=$(tr '{}[],' '\n\n\n\n\n' < "$tmp/response" |
    sed -n "s/^[[:space:]]*\"$3\"[[:space:]]*:[[:space:]]*\"\{0,1\}\([^\"]*\)\"\{0,1\}[[:space:]]*\$/\1/p" |
    sed -n "$4p")
  [ -z "$value" ] || eval "$1=\$value"
}
`)
	}
	follow := func(q int) {
		for _, m := range ids[:minted] {
			if m.Seq == q {
				fmt.Fprintf(&b, "  follow %s %d %s %d\n", m.Name, by[q].Status, shellQuote(regexpLiteral.Replace(m.Key)), m.N)
			}
		}
	}
	method := func(q int) string { return shellQuote(by[q].Method) }
	line := func(q int) string {
		return fmt.Sprintf("%d.json %s %s", q, shellQuote(by[q].Path), method(q))
	}
	b.WriteString("\nif [ \"${1:-faulted}\" = clean ]; then\n")
	for _, q := range s.Seqs {
		fmt.Fprintf(&b, "  send %s\n", line(q))
		follow(q)
	}
	b.WriteString("else\n")
	for _, st := range plan(s) {
		q := st.seq
		switch st.how {
		case "send":
			fmt.Fprintf(&b, "  send %s\n", line(q))
		case "send-twice":
			fmt.Fprintf(&b, "  send %s\n  send %s\n", line(q), line(q))
		case "send-concurrently":
			fmt.Fprintf(&b, "  # stutter sent one duplicate. Without its locks one rarely lands in a gap of a\n  # few milliseconds, so this sends %d.\n", duplicates)
			fmt.Fprintf(&b, "  ready %d.json %s\n  post %s &\n", q, shellQuote(by[q].Path), method(q))
			fmt.Fprintf(&b, "  i=0; while [ $i -lt %d ]; do i=$((i+1)); post %s $i >/dev/null & done\n  wait\n", duplicates, method(q))
			if slices.ContainsFunc(ids[:minted], func(x replay.Minted) bool { return x.Seq == q }) {
				// As the replayer does: retry until the answer the ids come from is in.
				fmt.Fprintf(&b, "  [ \"$(cat \"$tmp/code\")\" = %d ] || post %s\n", by[q].Status, method(q))
			}
		default:
			fmt.Fprintf(&b, "  # %s: needs stutter's wire proxy; curl cannot stop a process at a commit\n  send %s\n", st.how, line(q))
		}
		follow(q)
	}
	b.WriteString("fi\n")
	return trace.WritePrivate(filepath.Join(dir, "repro.sh"), []byte(b.String()), 0o700)
}

// hidePathSecrets moves the values of credential-named URL parameters out of
// the paths, which the script spells out, and into ids of their own.
func hidePathSecrets(by map[int]trace.Entry, seqs []int, ids []replay.Minted) []replay.Minted {
	names := map[string]string{} // value -> id
	for _, q := range seqs {
		e := by[q]
		path, query, ok := strings.Cut(e.Path, "?")
		if !ok {
			continue
		}
		params := strings.Split(query, "&")
		for i, p := range params {
			k, v, _ := strings.Cut(p, "=")
			if v == "" || !trace.SecretName(k) || filledID.MatchString(v) {
				continue
			}
			if names[v] == "" {
				names[v] = fmt.Sprintf("id%d", len(ids)+1)
				ids = append(ids, replay.Minted{Name: names[v], Value: v, Seq: -1})
			}
			params[i] = k + "={" + names[v] + "}"
		}
		e.Path = path + "?" + strings.Join(params, "&")
		by[q] = e
	}
	return ids
}

// wordRune keeps text that lands inside a double-quoted shell word harmless.
func wordRune(r rune) rune {
	if r == '-' || r == '_' || r >= '0' && r <= '9' || r >= 'A' && r <= 'Z' || r >= 'a' && r <= 'z' {
		return r
	}
	return -1
}

// NoteTrials writes into repro.sh what running it showed, since the script
// travels without the report.
func NoteTrials(dir string, hit, diverged, of int, failed bool) error {
	p := filepath.Join(dir, "repro.sh")
	b, err := os.ReadFile(p)
	if err != nil {
		return err
	}
	note := fmt.Sprintf("# stutter ran both orders %d times: the final states differed %d times.\n", of, hit)
	if diverged > 0 {
		note += fmt.Sprintf("# %d of the runs could not be judged.\n", diverged)
	}
	if failed {
		note = "# This script failed to run to its end when stutter tried it.\n"
	} else if hit == 0 {
		note += "# So this script does not show the finding; only stutter's own replay did.\n"
	}
	return trace.WritePrivate(p, []byte(strings.Replace(string(b), notRun, note, 1)), 0o700)
}

// regexpLiteral escapes a JSON key for the sed expression in follow.
var regexpLiteral = strings.NewReplacer(`\`, `\\`, `.`, `\.`, `*`, `\*`, `[`, `\[`, `^`, `\^`, `$`, `\$`, `/`, `\/`)

func shellQuote(s string) string { return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'" }

func Markdown(r *Result) string {
	var b strings.Builder
	fmt.Fprintf(&b, "# stutter hunt: %s\n\nGenerated %s. Trace: %d requests. Pre-flight: %s.\n\n", r.Target, r.When, r.Requests, r.Preflight)
	b.WriteString("| Fault type | Schedules | Fired | Not fired | Diverged | Nondetermined | Changed the final state | No-op passes |\n|---|---|---|---|---|---|---|---|\n")
	var types []string
	for t := range r.ByType {
		types = append(types, t)
	}
	sort.Strings(types)
	for _, t := range types {
		x := r.ByType[t]
		fmt.Fprintf(&b, "| %s | %d | %d | %d | %d | %d | %d | %d |\n", t, x.Run, x.Fired, x.NotFired, x.Diverged, x.Nondetermined, x.Failed, x.NoOp)
	}
	for _, t := range types {
		var whys []string
		for w := range r.ByType[t].Why {
			whys = append(whys, w)
		}
		sort.Strings(whys)
		for _, w := range whys {
			fmt.Fprintf(&b, "\nNot fired (%s), %s: %s.\n", t, w, strings.Join(r.ByType[t].Why[w], ", "))
		}
	}
	if r.Fired() == 0 {
		b.WriteString("\n**No fault could be judged, because none fired or the model was asked something not recorded. This is not a pass.**\n")
	}
	fmt.Fprintf(&b, "\nNo-op reorder pairs (dropping both events leaves the state unchanged, so their pass says nothing about ordering): %d.\n\n", len(r.NoOpPairs))
	if r.ReorderSkipped != "" {
		b.WriteString(r.ReorderSkipped + "\n\n")
	}
	if len(r.RetriedAfterError) > 0 {
		fmt.Fprintf(&b, "Run twice after a tool error in their first run, such as a request timeout: %s. Each is counted by its second run.\n\n", strings.Join(r.RetriedAfterError, ", "))
	}
	if c := r.Checks; c != nil {
		b.WriteString("## State checks\n\n")
		if !c.Failed() {
			b.WriteString("Every check held after the fault-free run and after every fired, deterministic faulted run.\n\n")
		}
		for _, d := range c.Normal.Deviations {
			fmt.Fprintf(&b, "- fault-free run, model: %s\n", d)
		}
		for _, v := range c.Normal.Normal() {
			fmt.Fprintf(&b, "- fault-free run: %s\n", v)
		}
		for _, f := range c.Faulted {
			for _, v := range f.Violations {
				fmt.Fprintf(&b, "- %s: %s\n", f.Fault, v)
			}
		}
		b.WriteString("\n")
	}
	// Group findings by the state change they cause.
	effects := map[string][]int{}
	var effOrder []string
	for _, f := range r.Findings {
		var lines []string
		for _, d := range f.Diff {
			lines = append(lines, fmt.Sprintf("%s %s %s", d.Sign, d.Table, d.Row))
		}
		k := strings.Join(lines, "\n")
		if effects[k] == nil {
			effOrder = append(effOrder, k)
		}
		effects[k] = append(effects[k], f.ID)
	}
	fmt.Fprintf(&b, "## Effects: %d distinct end-state changes\n\n", len(effOrder))
	for i, k := range effOrder {
		fmt.Fprintf(&b, "%d. Findings %v:\n\n```\n%s\n```\n\n", i+1, effects[k], k)
	}
	fmt.Fprintf(&b, "## Findings: %d distinct minimal reproductions\n\n", len(r.Findings))
	for _, f := range r.Findings {
		how := "curl, fresh databases"
		if f.Minimal.HasConcurrent() {
			how += fmt.Sprintf(", %d duplicates at once where the replay sends one", duplicates)
		}
		curl := fmt.Sprintf("and by repro.sh (%s) in %d of %d trials", how, f.CurlRepro, f.ReplayOf)
		if f.CurlError != "" {
			curl += ", which stopped early because the script failed (see the log)"
		}
		if f.CurlRepro < 0 { // a crash or a held commit, see needsProxy
			var faults []string
			for _, x := range f.Minimal.Faults {
				faults = append(faults, x.String())
			}
			curl = fmt.Sprintf("(repro.sh cannot reproduce this one, which needs stutter's wire proxy; replay it with `stutter check -fault '%s'` and the same -config and -env)", strings.Join(faults, ","))
		}
		fmt.Fprintf(&b, "### Finding %d\n\nReproduced in %d of %d fresh replays %s; 1-minimal: %v (%d single removals could not fire and count as passing). Reached from %d single-fault schedules: %s.\n\n```\n%s\n```\n\nDelivery order: %s\n\nState diff (+ only in the faulted run, - only in the in-order run):\n\n```\n",
			f.ID, f.Replayed, f.ReplayOf, curl, f.OneMinimal, f.Unjudged, len(f.FoundBy), strings.Join(f.FoundBy, ", "), strings.Join(f.Steps, "\n"), strings.Join(f.Delivery, ", "))
		for _, d := range f.Diff {
			fmt.Fprintf(&b, "%s %s x%d %s\n", d.Sign, d.Table, d.Count, d.Row)
		}
		fmt.Fprintf(&b, "```\n\nRepro: `%s/repro.sh`\n\n", filepath.Base(f.Dir))
		if f.Diverged+f.CurlDiverged > 0 {
			fmt.Fprintf(&b, "Not judged, because the model was asked something not recorded: %d replays and %d repro.sh trials.\n\n", f.Diverged, f.CurlDiverged)
		}
	}
	fmt.Fprintf(&b, "Hunt time: %.0f s.\n", r.Seconds)
	return b.String()
}

func Write(dir string, r *Result) error {
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	b, _ := json.MarshalIndent(r, "", "  ")
	if err := os.WriteFile(filepath.Join(dir, "results.json"), append(b, '\n'), 0o644); err != nil {
		return err
	}
	return os.WriteFile(filepath.Join(dir, "REPORT.md"), []byte(Markdown(r)), 0o644)
}

// ErrScript marks a repro.sh that failed to run to its end.
var ErrScript = errors.New("repro.sh failed")

// VerifyRepro runs a finding's repro.sh, which uses curl rather than
// stutter's replayer, n times. Each trial gets two fresh clones of the
// template: one receives the clean order, one the faulted order. A trial
// reproduces when the two end states differ, and is diverged when either run
// asked the model something not recorded.
func VerifyRepro(ctx context.Context, cfg *config.Config, env *pgenv.Env, template, dir string, n int, extraEnv []string) (hit, diverged int, err error) {
	opts := cfg.Replay(env, template, extraEnv).Oracle
	run := func(mode string) (*oracle.Canon, error) {
		db, err := env.Clone(ctx, template)
		if err != nil {
			return nil, err
		}
		defer env.Drop(context.Background(), db)
		dbFor := target.DB{DSN: env.DSN(db), URL: env.URL(db), SocketURL: env.SocketURL(db)}
		modelDone := func() error { return nil }
		if cfg.Model != nil {
			url, done, err := cfg.StartModel(template)
			if err != nil {
				return nil, err
			}
			modelDone = done
			defer done()
			dbFor.Vars = map[string]string{"{MODEL_URL}": url}
		}
		proc, err := target.Start(ctx, cfg.Spec(extraEnv), dbFor)
		if err != nil {
			return nil, err
		}
		cmd := exec.Command(filepath.Join(dir, "repro.sh"), mode)
		cmd.Env = append(append(target.InheritedEnv(), cfg.HeaderEnv()...), "BASE_URL="+proc.BaseURL)
		out, err := cmd.CombinedOutput()
		proc.Stop()
		if err != nil {
			return nil, fmt.Errorf("%w (%s): %v\n%s", ErrScript, mode, err, out)
		}
		// A run the recording does not cover has no verdict. A refused or
		// failed call is an error, not a failed reproduction.
		if err := modelDone(); err != nil && cfg.Proxy() != nil {
			if errors.Is(err, config.ErrUncovered) {
				return nil, nil
			}
			return nil, err
		}
		conn, err := pgx.Connect(ctx, env.DSN(db))
		if err != nil {
			return nil, err
		}
		defer conn.Close(context.Background())
		st, err := oracle.Snapshot(ctx, conn, opts.Schemas)
		if err != nil {
			return nil, err
		}
		return oracle.Canonicalize(st.Without(opts.IgnoreTables), opts)
	}
	for i := 0; i < n; i++ {
		clean, err := run("clean")
		if err != nil {
			return hit, diverged, err
		}
		faulted, err := run("faulted")
		if err != nil {
			return hit, diverged, err
		}
		if clean == nil || faulted == nil {
			diverged++
		} else if len(oracle.Diff(clean, faulted)) > 0 {
			hit++
		}
	}
	return hit, diverged, nil
}
