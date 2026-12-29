// Command study runs the controlled fault-free against faulted study of
// scripts/study/PROTOCOL.md over the environments in targets/miniagent.
//
//	go run ./scripts/study                      scripted model, free
//	go run ./scripts/study -mode record         claude-haiku-5-5 under a spend cap
//	go run ./scripts/study -mode replay         the recorded cassettes, offline
//
// -model picks another model; give it its own -out and -cassettes.
//
// Results are written after every trial. An interrupted recording can be
// started again: replies already in the cassettes are not paid for twice.
//
// Run it from the repository root with Postgres up (make pg miniagent).
package main

import (
	"bufio"
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"log"
	"math"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"time"

	"github.com/Leo-Zh9/stutter/internal/check"
	"github.com/Leo-Zh9/stutter/internal/config"
	"github.com/Leo-Zh9/stutter/internal/explore"
	"github.com/Leo-Zh9/stutter/internal/oracle"
	"github.com/Leo-Zh9/stutter/internal/pgenv"
	"github.com/Leo-Zh9/stutter/internal/replay"
	"github.com/Leo-Zh9/stutter/internal/trace"
)

const (
	liveModel = "claude-haiku-5-5"
	budgetUSD = 20
)

type task struct {
	name string
	bugs []string
}

var tasks = []task{
	{"refund", []string{"approval-no-claim", "claim-before-refund", "receipt-after-refund", "refund-order-total"}},
	{"support", []string{"chat-no-dedupe", "done-before-run", "reject-ignored", "reject-not-recorded"}},
	{"inventory", []string{"ship-no-claim", "claim-before-ship", "stock-before-claim", "receipt-after-ship"}},
}

// Verdicts of one run.
const (
	correct   = "correct"
	incorrect = "incorrect"
	notFired  = "not fired"
	diverged  = "diverged"
	failed    = "error"
	// A faulted run with no fault-free state to compare with is not judged.
	noBaseline = "no baseline"
)

var faultArms = []replay.FaultType{replay.Lost, replay.Concurrent, replay.Crash}

type run struct {
	Arm        string            `json:"arm"`
	Fault      string            `json:"fault"`
	Verdict    string            `json:"verdict"`
	Completed  bool              `json:"completed"`
	Violations []check.Violation `json:"violations,omitempty"`
	Deviations []string          `json:"model_deviations,omitempty"`
	// Differs: a faulted run's final state is not the fault-free one.
	Differs bool    `json:"differs,omitempty"`
	Seconds float64 `json:"seconds"`
	Error   string  `json:"error,omitempty"`
}

// record is one line of runs.jsonl.
type record struct {
	Task    string `json:"task"`
	Variant string `json:"variant"`
	Trial   int    `json:"trial"`
	run
}

func (r run) judged() bool { return r.Verdict == correct || r.Verdict == incorrect }

// sig is what must repeat for a fault schedule to count as reproducible, ""
// for a run without a verdict.
func (r run) sig() string {
	if !r.judged() {
		return ""
	}
	s := r.Verdict
	for _, v := range r.Violations {
		s += "|" + v.Check + "=" + fmt.Sprint(v.Got)
	}
	return s
}

// Cell is one task, variant and arm over every trial.
type Cell struct {
	Task      string  `json:"task"`
	Variant   string  `json:"variant"`
	Arm       string  `json:"arm"`
	Runs      int     `json:"runs"`
	Judged    int     `json:"judged"` // correct or incorrect
	Completed int     `json:"completed"`
	Correct   int     `json:"correct"`
	Duplicate int     `json:"duplicate_side_effects"`
	Missing   int     `json:"missing_side_effects"`
	Wrong     int     `json:"wrong_state"`
	Model     int     `json:"model_failures"`
	NotFired  int     `json:"not_fired"`
	Diverged  int     `json:"diverged"`
	Errors    int     `json:"errors"`
	Unmatched int     `json:"no_baseline"`
	Seconds   float64 `json:"seconds"`
	// PerTrial is correct/judged in each trial.
	PerTrial []string `json:"correct_per_trial"`
	// Stable of Schedules fault schedules were judged in every trial, with the
	// same verdict.
	Stable    int `json:"stable_schedules"`
	Schedules int `json:"schedules"`
}

type Usage struct {
	Task      string  `json:"task"`
	Variant   string  `json:"variant"`
	Trial     int     `json:"trial"`
	Calls     int     `json:"model_calls"`      // without the two observation runs
	Distinct  int     `json:"distinct_prompts"` // what a recording pays for
	Bytes     int     `json:"distinct_prompt_bytes"`
	CostUSD   float64 `json:"cost_usd"`
	Correct   int     `json:"correct_runs"`
	WallClock float64 `json:"wall_seconds"`
	// Unfaulted lists the faults this trial had no runs for: a request does
	// not admit one, or the observation runs disagreed on its commits.
	Unfaulted []string `json:"not_faulted,omitempty"`
}

type Results struct {
	Mode      string  `json:"mode"`
	Model     string  `json:"model"`
	When      string  `json:"when"`
	Trials    int     `json:"trials"`
	BugTrials int     `json:"bug_trials"`
	Lanes     int     `json:"lanes"`
	Complete  bool    `json:"complete"` // every trial finished
	Cells     []*Cell `json:"cells"`
	Usage     []Usage `json:"usage"`
}

func main() {
	log.SetFlags(log.Ltime)
	mode := flag.String("mode", "scripted", "scripted, record or replay")
	model := flag.String("model", liveModel, "model for record and replay; use separate -out and -cassettes per model")
	trials := flag.Int("trials", 10, "trials of the correct apps")
	bugTrials := flag.Int("bug-trials", 3, "trials of each seeded bug (scripted mode)")
	only := flag.String("tasks", "refund,support,inventory", "tasks to run")
	out := flag.String("out", "", "output directory (default scripts/study/results/MODE)")
	cassettes := flag.String("cassettes", "scripts/study/cassettes", "one cassette per task and trial (live modes)")
	lanes := flag.Int("lanes", 6, "parallel runs")
	flag.Parse()
	if *mode != "scripted" && *mode != "record" && *mode != "replay" {
		log.Fatalf("unknown -mode %q", *mode)
	}
	if *out == "" {
		*out = filepath.Join("scripts/study/results", *mode)
	}
	root, err := os.Getwd()
	must(err)
	env, err := pgenv.FromRepo(root)
	must(err)
	ctx := context.Background()
	res := &Results{Mode: *mode, Model: "scripted (no model)", When: time.Now().UTC().Format("2006-01-02"), Trials: *trials, BugTrials: *bugTrials, Lanes: *lanes}
	if *mode != "scripted" {
		res.Model = *model
	}
	var chosen []string
	for _, name := range strings.Split(*only, ",") {
		if !slices.ContainsFunc(tasks, func(t task) bool { return t.name == name }) {
			log.Fatalf("unknown task %q", name)
		}
		chosen = append(chosen, name)
		for trial := 1; trial <= *trials && *mode == "replay"; trial++ {
			_, err := os.Stat(cassettePath(*cassettes, name, trial))
			must(err)
		}
	}
	must(os.MkdirAll(*out, 0o755))
	runs, err := os.Create(filepath.Join(*out, "runs.jsonl"))
	must(err)
	defer runs.Close()
	// A long or paid study must not lose finished trials to a later failure.
	save := func(task, variant string, trial int, rs []run) {
		enc := json.NewEncoder(runs)
		for _, x := range rs {
			must(enc.Encode(record{task, variant, trial, x}))
		}
		b, err := json.MarshalIndent(res, "", " ")
		must(err)
		must(os.WriteFile(filepath.Join(*out, "results.json"), append(b, '\n'), 0o644))
		must(os.WriteFile(filepath.Join(*out, "RESULTS.md"), []byte(report(res)), 0o644))
	}
	for _, task := range tasks {
		if !slices.Contains(chosen, task.name) {
			continue
		}
		variants := []string{""}
		if *mode == "scripted" {
			variants = append(variants, task.bugs...)
		}
		for _, bug := range variants {
			n := *trials
			if bug != "" {
				n = *bugTrials
			}
			study(ctx, env, res, task.name, bug, *mode, *model, *cassettes, n, *lanes, save)
		}
	}
	res.Complete = true
	save("", "", 0, nil)
	log.Printf("wrote %s", *out)
}

func cassettePath(dir, task string, trial int) string {
	return filepath.Join(dir, fmt.Sprintf("%s-%02d.jsonl", task, trial))
}

func study(ctx context.Context, env *pgenv.Env, res *Results, task, bug, mode, model, cassettes string, trials, lanes int,
	save func(task, variant string, trial int, rs []run)) {
	variant := bug
	if variant == "" {
		variant = "correct"
	}
	seen := map[string]*Cell{}
	sigs := map[string]map[string][]string{} // arm -> fault -> one signature per trial
	for trial := 1; trial <= trials; trial++ {
		start := time.Now()
		cfg, err := config.Load(filepath.Join("targets/miniagent", task+".stutter.json"))
		must(err)
		extra := []string{"BUG=" + bug}
		serve := extra
		cassette := cassettePath(cassettes, task, trial)
		if mode != "scripted" {
			abs, err := filepath.Abs(cassette)
			must(err)
			if _, err := os.Stat(abs); err == nil && mode == "record" {
				log.Printf("%s trial %d: continuing the recording in %s", task, trial, cassette)
			}
			must(cfg.UseModel(config.Model{Mode: mode, Cassette: abs, BudgetUSD: budgetUSD}))
			// The reply's free text is the model's, not the app's.
			cfg.Ignore = append(cfg.Ignore, "chat_requests.response.reply")
			serve = append(slices.Clone(extra), "ANTHROPIC_BASE_URL={MODEL_URL}",
				"ANTHROPIC_API_KEY=sk-stutter-placeholder", "MINIAGENT_CLAUDE_MODEL="+model)
		}
		tpl := cfg.TemplateName("study")
		must(cfg.PrepareTemplate(ctx, env, tpl, extra))
		tr, err := trace.Read(cfg.Path(cfg.Trace))
		must(err)
		r := &explore.Runner{Cfg: cfg.Replay(env, tpl, serve), Trace: tr, Lanes: lanes, Seed: int64(trial)}
		// A client that gives up on a busy machine would look like a failure
		// of the app.
		r.Cfg.RequestTimeout = max(r.Cfg.RequestTimeout, time.Minute)

		u := Usage{Task: task, Variant: variant, Trial: trial}
		prompts := map[string]int{}
		count := func(x replay.Result) {
			u.Calls += x.ModelCalls
			for _, c := range x.Scripted {
				prompts[c.Conv] = c.Bytes
			}
		}
		full := replay.Full(tr)
		base := replay.Run(ctx, r.Cfg, tr, full, r.Seed)
		count(base)
		runs := []run{judge("fault-free", "none", base, base)}

		// Without a fault-free state there is nothing to judge a faulted run
		// against, and without a clean observation no fault list to run.
		var cs explore.CrashSpace
		if usable(base) {
			cs, err = r.CrashFaults(ctx, cfg.KeyHeader)
		}
		if !usable(base) {
			for _, arm := range faultArms {
				runs = append(runs, judge(string(arm), "not run", replay.Result{}, base))
			}
		} else if err != nil {
			log.Printf("%s %s trial %d: no faulted runs: %v", task, variant, trial, err)
			for _, arm := range faultArms {
				runs = append(runs, run{Arm: string(arm), Fault: "not run", Verdict: failed, Error: "observation: " + err.Error()})
			}
		} else {
			sp := cfg.Space()
			sp.Pending = cs.Pending
			faults := append(replay.Faults(tr, sp), cs.Faults...)
			u.Unfaulted = unfaulted(tr, faults)
			faulted := make([]replay.Result, len(faults))
			r.Parallel(len(faults), func(i int) explore.Outcome {
				faulted[i] = replay.Run(ctx, r.Cfg, tr, replay.Full(tr, faults[i]), r.Seed+int64(i))
				return explore.Outcome{}
			})
			for i, x := range faulted {
				count(x)
				runs = append(runs, judge(string(faults[i].Type), faults[i].String(), x, base))
			}
		}
		env.Drop(ctx, tpl)

		tally := map[string][2]int{}
		modelFailed := map[string]bool{}
		for _, x := range runs {
			c := seen[x.Arm]
			if c == nil {
				c = &Cell{Task: task, Variant: variant, Arm: x.Arm}
				seen[x.Arm], sigs[x.Arm] = c, map[string][]string{}
				res.Cells = append(res.Cells, c)
			}
			add(c, x)
			if x.modelFailure() {
				modelFailed[x.Arm] = true
			}
			if x.Fault != "not run" {
				sigs[x.Arm][x.Fault] = append(sigs[x.Arm][x.Fault], x.sig())
			}
			if x.Error != "" {
				log.Printf("%s %s trial %d: %s: %s", task, variant, trial, x.Fault, x.Error)
			}
			t := tally[x.Arm]
			if x.Verdict == correct {
				t[0]++
				u.Correct++
			}
			if x.judged() {
				t[1]++
			}
			tally[x.Arm] = t
		}
		for arm, c := range seen {
			for len(c.PerTrial) < trial-1 {
				c.PerTrial = append(c.PerTrial, "0/0") // trials without a run of this arm
			}
			c.PerTrial = append(c.PerTrial, fmt.Sprintf("%d/%d", tally[arm][0], tally[arm][1]))
			c.Stable, c.Schedules = stable(sigs[arm], trial)
		}
		for arm := range modelFailed {
			seen[arm].Model++ // trials, not runs
		}
		u.Distinct = len(prompts)
		for _, n := range prompts {
			u.Bytes += n
		}
		if mode != "scripted" {
			u.Distinct, u.Bytes, u.CostUSD = recorded(cassette)
		}
		u.WallClock = time.Since(start).Seconds()
		res.Usage = append(res.Usage, u)
		save(task, variant, trial, runs)
		log.Printf("%s %s trial %d: %d of %d runs correct, %.0fs %s", task, variant, trial, u.Correct, len(runs), u.WallClock, summary(cfg))
	}
}

// stable counts the schedules judged in every trial with the same outcome.
func stable(sigs map[string][]string, trials int) (same, all int) {
	for _, s := range sigs {
		if len(s) == trials && s[0] != "" && len(slices.Compact(slices.Clone(s))) == 1 {
			same++
		}
	}
	return same, len(sigs)
}

// unfaulted names every fault type and request that faults has nothing for.
func unfaulted(tr []trace.Entry, faults []replay.Fault) (out []string) {
	for _, e := range tr {
		for _, t := range faultArms {
			if !slices.ContainsFunc(faults, func(f replay.Fault) bool { return f.Type == t && f.Seq == e.Seq }) {
				out = append(out, fmt.Sprintf("%s(#%d)", t, e.Seq))
			}
		}
	}
	return out
}

func summary(cfg *config.Config) string {
	if p := cfg.Proxy(); p != nil {
		return p.Summary()
	}
	return ""
}

// recorded is a trial's cassette: its replies, the size of their requests and
// their price.
func recorded(path string) (n, size int, usd float64) {
	f, err := os.Open(path)
	if err != nil {
		return 0, 0, 0
	}
	defer f.Close()
	s := bufio.NewScanner(f)
	s.Buffer(nil, 32<<20)
	for s.Scan() {
		var e struct {
			Cost    float64         `json:"cost_usd"`
			Request json.RawMessage `json:"request"`
		}
		if json.Unmarshal(s.Bytes(), &e) == nil {
			n++
			size += len(e.Request)
			usd += e.Cost
		}
	}
	return n, size, usd
}

// usable: the run reached a final state that others can be compared with.
func usable(x replay.Result) bool { return x.Err == nil && x.ModelMisses == 0 }

// modelFailure: the run's model made a wrong tool choice.
func (r run) modelFailure() bool {
	return r.judged() && (len(r.Deviations) > 0 ||
		slices.ContainsFunc(r.Violations, func(v check.Violation) bool { return v.Source == check.FromModel }))
}

func judge(arm, fault string, x, base replay.Result) run {
	o := run{Arm: arm, Fault: fault, Completed: x.Completed, Seconds: x.Took.Seconds()}
	switch {
	case arm != "fault-free" && !usable(base):
		o.Verdict = noBaseline
		return o
	case x.Err != nil:
		o.Verdict, o.Error = failed, x.Err.Error()
		return o
	case x.ModelMisses > 0:
		o.Verdict = diverged
		return o
	case x.NotFired > 0:
		o.Verdict = notFired
		return o
	}
	same := true
	if arm == "fault-free" {
		o.Violations, o.Deviations = x.Report.Normal(), x.Report.Deviations
	} else {
		o.Violations = base.Report.Faulted(x.Report)
		same = len(oracle.Diff(base.Canon, x.Canon)) == 0
	}
	o.Verdict, o.Differs = correct, !same
	if !x.Completed || len(o.Violations) > 0 || !same {
		o.Verdict = incorrect
	}
	return o
}

func add(c *Cell, x run) {
	c.Runs++
	c.Seconds += x.Seconds
	switch x.Verdict {
	case notFired:
		c.NotFired++
		return
	case diverged:
		c.Diverged++
		return
	case failed:
		c.Errors++
		return
	case noBaseline:
		c.Unmatched++
		return
	}
	c.Judged++
	if x.Completed {
		c.Completed++
	}
	if x.Verdict == correct {
		c.Correct++
	}
	has := func(classes ...string) bool {
		return slices.ContainsFunc(x.Violations, func(v check.Violation) bool { return slices.Contains(classes, v.Class) })
	}
	if has(check.Duplicate) {
		c.Duplicate++
	}
	if has(check.Wrong) {
		c.Wrong++
	}
	if has(check.Missing, check.Lost) {
		c.Missing++
	}
}

// wilson is the 95% score interval for k of n, in percent.
func wilson(k, n int) string {
	if n == 0 {
		return "none judged"
	}
	const z = 1.96
	p, m := float64(k)/float64(n), float64(n)
	mid := (p + z*z/(2*m)) / (1 + z*z/m)
	half := z / (1 + z*z/m) * math.Sqrt(p*(1-p)/m+z*z/(4*m*m))
	return fmt.Sprintf("%d/%d (%.0f-%.0f%%)", k, n, 100*max(0, mid-half), 100*min(1, mid+half))
}

func report(r *Results) string {
	var b strings.Builder
	title := "scripted model, no API calls"
	if r.Mode != "scripted" {
		title = r.Model + ", " + r.Mode + " mode"
	}
	bugs := ""
	if r.Mode == "scripted" {
		bugs = fmt.Sprintf(" %d of each seeded bug,", r.BugTrials)
	}
	fmt.Fprintf(&b, "# Study results: %s\n\nGenerated %s by `go run ./scripts/study -mode %s`: %d trials of each correct app,%s %d parallel runs. Protocol: [PROTOCOL.md](../../PROTOCOL.md).\n\n", title, r.When, r.Mode, r.Trials, bugs, r.Lanes)
	if !r.Complete {
		fmt.Fprintf(&b, "**Incomplete:** the study stopped or is still running. Trials finished: %d.\n\n", len(r.Usage))
	}
	if r.Mode == "scripted" {
		b.WriteString("These are scripted-mode results. The model's choices are fixed, so they measure the apps and the harness and say nothing about how any model behaves.\n\n")
	}
	b.WriteString("| Task | Variant | Arm | Completed | Final state correct (95% Wilson) | Duplicate | Missing | Wrong state | Trials with a model failure | Not fired / diverged / error / no baseline | s per correct run | Stable schedules |\n|---|---|---|---|---|---|---|---|---|---|---|---|\n")
	for _, c := range r.Cells {
		per := "none correct"
		if c.Correct > 0 {
			per = fmt.Sprintf("%.1f", c.Seconds/float64(c.Correct))
		}
		fmt.Fprintf(&b, "| %s | %s | %s | %d/%d | %s | %d | %d | %d | %d | %d / %d / %d / %d | %s | %d/%d |\n", c.Task, c.Variant, c.Arm,
			c.Completed, c.Judged, wilson(c.Correct, c.Judged), c.Duplicate, c.Missing, c.Wrong, c.Model, c.NotFired, c.Diverged, c.Errors, c.Unmatched, per, c.Stable, c.Schedules)
	}
	b.WriteString("\nFor the faulted arms, \"final state correct\" is recovery success. A stable schedule was judged in every trial, with the same verdict.\n")
	if r.Mode == "record" {
		b.WriteString("A repeated request is answered from the cassette at once, so the faulted arms' times leave out most of the model's latency.\n")
	}
	var skipped []string
	for _, u := range r.Usage {
		if len(u.Unfaulted) > 0 {
			skipped = append(skipped, fmt.Sprintf("- %s %s trial %d: %s", u.Task, u.Variant, u.Trial, strings.Join(u.Unfaulted, ", ")))
		}
	}
	if len(skipped) > 0 {
		fmt.Fprintf(&b, "\nFaults with no runs, because the request does not admit them or two observation runs disagreed on its commits:\n\n%s\n", strings.Join(skipped, "\n"))
	}
	b.WriteString("\n## Model calls per trial, correct variant\n\n")
	b.WriteString("| Task | Calls, without the two observation runs | Distinct prompts | Bytes of the distinct prompts | Model cost per correct run | Wall seconds per trial (median, range) |\n|---|---|---|---|---|---|\n")
	for _, t := range tasks {
		var calls, distinct, size, cost, wall []float64
		for _, u := range r.Usage {
			if u.Task == t.name && u.Variant == "correct" {
				calls, distinct, size = append(calls, float64(u.Calls)), append(distinct, float64(u.Distinct)), append(size, float64(u.Bytes))
				wall = append(wall, u.WallClock)
				if u.Correct > 0 {
					cost = append(cost, u.CostUSD/float64(u.Correct))
				}
			}
		}
		if len(calls) == 0 {
			continue
		}
		per := "none correct"
		if len(cost) > 0 {
			per = fmt.Sprintf("$%.5f", median(cost))
		}
		fmt.Fprintf(&b, "| %s | %.0f | %.0f | %.0f | %s | %.0f (%.0f-%.0f) |\n", t.name, median(calls), median(distinct), median(size),
			per, median(wall), slices.Min(wall), slices.Max(wall))
	}
	return b.String()
}

func median(x []float64) float64 {
	s := slices.Clone(x)
	sort.Float64s(s)
	return (s[(len(s)-1)/2] + s[len(s)/2]) / 2
}

func must(err error) {
	if err != nil {
		log.Fatal(err)
	}
}
