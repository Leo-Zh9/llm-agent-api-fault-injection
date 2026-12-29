// Command stutter records API traffic and replays it under retry faults,
// flagging any fault that changes the final database state.
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"log"
	"net"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strings"

	"github.com/Leo-Zh9/stutter/internal/bench"
	"github.com/Leo-Zh9/stutter/internal/config"
	"github.com/Leo-Zh9/stutter/internal/explore"
	"github.com/Leo-Zh9/stutter/internal/hunt"
	"github.com/Leo-Zh9/stutter/internal/modelproxy"
	"github.com/Leo-Zh9/stutter/internal/pgenv"
	"github.com/Leo-Zh9/stutter/internal/replay"
	"github.com/Leo-Zh9/stutter/internal/target"
	"github.com/Leo-Zh9/stutter/internal/trace"
)

const usage = `stutter: find retry bugs by replaying traffic under faults

  stutter record  -config stutter.json [-out TRACE] -- WORKLOAD...
  stutter explore -config stutter.json [-trace TRACE] [-env K=V,...] [-random N] [-lanes N] [-no-barrier]
  stutter hunt    -config stutter.json [-out DIR] [-env K=V,...]   every single fault, shrink, report, repro scripts
  stutter check   -config stutter.json -fault 'crash(#3@commit2)' [-env K=V,...] [-n N]
                  one schedule against the fault-free run: fired, diverged, diff
  stutter model   -config stutter.json   serve the config's model until killed; prints its base URL
  stutter bench   [-config targets/minipay/stutter.json] [-out results]

In WORKLOAD, {proxy} is replaced with the recording proxy's base URL.
Exit codes: 0 no failure found, 1 failure found, 2 no verdict (tool error, or nothing was tested).
`

func main() {
	log.SetFlags(0)
	if len(os.Args) < 2 {
		fmt.Fprint(os.Stderr, usage)
		os.Exit(2)
	}
	root, _ := os.Getwd()
	ctx := context.Background()
	switch os.Args[1] {
	case "record":
		record(ctx, root, os.Args[2:])
	case "explore":
		exploreCmd(ctx, root, os.Args[2:])
	case "bench":
		benchCmd(ctx, root, os.Args[2:])
	case "hunt":
		huntCmd(ctx, root, os.Args[2:])
	case "check":
		checkCmd(ctx, root, os.Args[2:])
	case "model":
		modelCmd(os.Args[2:])
	default:
		fmt.Fprint(os.Stderr, usage)
		os.Exit(2)
	}
	exit(0)
}

func splitEnv(s string) []string {
	if s == "" {
		return nil
	}
	return strings.Split(s, ",")
}

func record(ctx context.Context, root string, args []string) {
	fs := flag.NewFlagSet("record", flag.ExitOnError)
	cfgPath := fs.String("config", "stutter.json", "target config")
	out := fs.String("out", "", "trace file to write (default: the config's trace)")
	envs := fs.String("env", "", "extra env for the service, comma separated")
	fs.Parse(args)
	workload := fs.Args()
	if len(workload) == 0 {
		fail("record needs a workload command after --")
	}
	cfg := load(*cfgPath)
	if *out == "" {
		*out = cfg.Path(cfg.Trace)
	}
	env, err := pgenv.FromRepo(root)
	must(err)
	extra := splitEnv(*envs)
	tpl := cfg.TemplateName("record")
	must(cfg.PrepareTemplate(ctx, env, tpl, extra))
	db, err := env.Clone(ctx, tpl)
	must(err)
	ok := func(err error) { // fail exits without running defers
		if err != nil {
			env.Drop(ctx, db)
			fail(err.Error())
		}
	}
	dbFor := target.DB{DSN: env.DSN(db), URL: env.URL(db), SocketURL: env.SocketURL(db)}
	modelDone := func() error { return nil }
	if cfg.Model != nil {
		url, done, err := cfg.StartModel(tpl)
		ok(err)
		modelDone = done
		dbFor.Vars = map[string]string{"{MODEL_URL}": url}
	}
	proc, err := target.Start(ctx, cfg.Spec(extra), dbFor)
	ok(err)
	up, _ := url.Parse(proc.BaseURL)
	var supplied []string
	for h := range cfg.Headers {
		supplied = append(supplied, h)
	}
	if cfg.Webhooks.Header != "" && cfg.Webhooks.Signing != "" {
		supplied = append(supplied, cfg.Webhooks.Header)
	}
	rec := trace.NewRecorder(up, cfg.Webhooks.Prefix, supplied...)
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		proc.Stop()
	}
	ok(err)
	go http.Serve(l, rec)
	proxy := "http://" + l.Addr().String()
	for i, a := range workload {
		workload[i] = strings.ReplaceAll(a, "{proxy}", proxy)
	}
	cmd := exec.Command(workload[0], workload[1:]...)
	cmd.Env = target.InheritedEnv()
	cmd.Stdout, cmd.Stderr = os.Stdout, os.Stderr
	err = cmd.Run()
	// Waits for replies still being paid for.
	proc.Stop()
	env.Drop(ctx, db)
	modelErr := modelDone()
	if modelErr != nil && cfg.Proxy() != nil {
		fail("model: " + modelErr.Error())
	}
	if modelErr != nil {
		fmt.Fprintf(os.Stderr, "warning: %v; the trace will not replay\n", modelErr)
	}
	must(err)
	entries := rec.Entries()
	if len(entries) == 0 {
		fail("the workload sent nothing through the proxy; have it use {proxy} as the service's base URL")
	}
	must(trace.Write(*out, entries))
	fmt.Printf("recorded %d requests to %s\n", len(entries), *out)
}

func exploreCmd(ctx context.Context, root string, args []string) {
	fs := flag.NewFlagSet("explore", flag.ExitOnError)
	cfgPath := fs.String("config", "stutter.json", "target config")
	tracePath := fs.String("trace", "", "trace file (default: the config's trace)")
	random := fs.Int("random", 200, "random multi-fault schedules after the single-fault sweep")
	lanes := fs.Int("lanes", 8, "parallel replays")
	allow := fs.Bool("allow-status-changes", false, "accept a fault-free replay whose response statuses differ from the recorded ones")
	noBarrier := fs.Bool("no-barrier", false, "send concurrent duplicates without the lock barrier")
	envs := fs.String("env", "", "extra env for the service, comma separated (e.g. BUG=key-ignored)")
	seed := fs.Int64("seed", 1, "seed")
	fs.Parse(args)
	cfg := load(*cfgPath)
	if *tracePath == "" {
		*tracePath = cfg.Path(cfg.Trace)
	}
	env, err := pgenv.FromRepo(root)
	must(err)
	extra := splitEnv(*envs)
	tpl := cfg.TemplateName("explore")
	must(cfg.PrepareTemplate(ctx, env, tpl, extra))
	tr, err := trace.Read(*tracePath)
	must(err)
	rc := cfg.Replay(env, tpl, extra)
	rc.Barrier = !*noBarrier
	r := &explore.Runner{Cfg: rc, Trace: tr, Lanes: *lanes, Seed: *seed, AllowStatusChanges: *allow}
	must(r.Testable())
	must(r.CheckStable(ctx))
	sp := cfg.Space()
	for _, rule := range cfg.RetryRules {
		if rule.Resume != nil { // approvals are faulted only where an interrupt was observed pending
			cs, err := r.CrashFaults(ctx, cfg.KeyHeader)
			must(err)
			sp.Pending = cs.Pending
			break
		}
	}
	scheds := explore.Schedules(tr, sp, *seed, *random)
	fmt.Printf("%d requests, %d schedules\n", len(tr), len(scheds))
	if note := replay.ReorderNote(tr, sp); note != "" {
		fmt.Println(note)
	}
	idx, outs := r.FirstFailure(ctx, scheds)
	for _, o := range outs {
		if o.Err != "" {
			fail(o.Err)
		}
	}
	fired, diverged := 0, 0
	for _, o := range outs {
		if o.Fired {
			fired++
		}
		if o.Diverged {
			diverged++
		}
	}
	if idx < 0 {
		fmt.Printf("no fault changed the final state in %d runs (%d fired, %d did not fire, %d diverged)\n", len(outs), fired, len(outs)-fired-diverged, diverged)
		if fired == 0 {
			fail(hunt.NothingFired)
		}
		return
	}
	fmt.Printf("run %d of %d changed the final state; shrinking\n", idx+1, len(scheds))
	min, st := r.Shrink(ctx, outs[idx].Schedule, 3)
	fmt.Printf("shrunk %d -> %d elements (%d candidates)\n\n", st.ElementsBefore, st.ElementsAfter, st.Candidates)
	red := hunt.Redactor(cfg, tr)
	for _, l := range bench.Describe(tr, min, cfg.KeyHeader) {
		fmt.Println("  " + red.Line(l))
	}
	fmt.Println()
	for _, d := range r.Check(ctx, min, *seed).Diff {
		fmt.Printf("  %s %s x%d %s\n", d.Sign, d.Table, d.Count, red.Line(d.Row))
	}
	must(r.ModelErr())
	exit(1)
}

func benchCmd(ctx context.Context, root string, args []string) {
	fs := flag.NewFlagSet("bench", flag.ExitOnError)
	cfgPath := fs.String("config", "targets/minipay/stutter.json", "minipay config")
	out := fs.String("out", "results", "output directory")
	lanes := fs.Int("lanes", 8, "parallel replays")
	random := fs.Int("random", 200, "random multi-fault schedules")
	trials := fs.Int("trials", 100, "trials per arm in the barrier experiment")
	seed := fs.Int64("seed", 1, "seed")
	fs.Parse(args)
	cfg := load(*cfgPath)
	res, err := bench.Run(ctx, bench.Config{
		Root: root, Target: cfg, Lanes: *lanes, Random: *random,
		Trials: *trials, Seed: *seed, OutDir: *out,
		Progress: func(s string) { fmt.Fprintln(os.Stderr, "bench:", s) },
	})
	must(err)
	must(bench.Write(*out, res))
	fmt.Print(bench.Markdown(res))
}

func huntCmd(ctx context.Context, root string, args []string) {
	fs := flag.NewFlagSet("hunt", flag.ExitOnError)
	cfgPath := fs.String("config", "stutter.json", "target config")
	out := fs.String("out", "", "output directory (default: hunt/ next to the config)")
	lanes := fs.Int("lanes", 6, "parallel replays")
	seed := fs.Int64("seed", 1, "seed")
	allow := fs.Bool("allow-status-changes", false, "accept a fault-free replay whose response statuses differ from the recorded ones")
	noCrash := fs.Bool("no-crash", false, "skip crash-point faults")
	envs := fs.String("env", "", "extra env for the service, comma separated (e.g. BUG=approval-no-claim)")
	fs.Parse(args)
	extra := splitEnv(*envs)
	cfg := load(*cfgPath)
	if *out == "" {
		*out = cfg.Path("hunt")
	}
	env, err := pgenv.FromRepo(root)
	must(err)
	tpl := cfg.TemplateName("hunt")
	must(cfg.PrepareTemplate(ctx, env, tpl, extra))
	tr, err := trace.Read(cfg.Path(cfg.Trace))
	must(err)
	r := &explore.Runner{Cfg: cfg.Replay(env, tpl, extra), Trace: tr, Lanes: *lanes, Seed: *seed, AllowStatusChanges: *allow}
	say := func(s string) { fmt.Fprintln(os.Stderr, "hunt:", s) }
	res, err := hunt.Run(ctx, cfg, r, *out, !*noCrash, say)
	must(err)
	red := hunt.Redactor(cfg, tr)
	for i := range res.Findings {
		if needsProxy(res.Findings[i].Minimal) {
			res.Findings[i].CurlRepro = -1 // a crash point or a held commit cannot be reproduced with curl
			res.Findings[i].Dir, _ = filepath.Rel(*out, res.Findings[i].Dir)
			continue
		}
		say(fmt.Sprintf("finding %d: running repro.sh 10 times", i+1))
		n, diverged, err := hunt.VerifyRepro(ctx, cfg, env, tpl, res.Findings[i].Dir, 10, extra)
		if errors.Is(err, hunt.ErrScript) {
			// The finding stands on its replays; losing the report over this would hide it.
			res.Findings[i].CurlError = red.Line(err.Error())
			say(res.Findings[i].CurlError)
			err = nil
		}
		must(err)
		must(hunt.NoteTrials(res.Findings[i].Dir, n, diverged, 10, res.Findings[i].CurlError != ""))
		res.Findings[i].CurlRepro, res.Findings[i].CurlDiverged = n, diverged
		res.Findings[i].Dir, _ = filepath.Rel(*out, res.Findings[i].Dir)
	}
	must(hunt.Write(*out, res))
	fmt.Print(hunt.Markdown(res))
	if len(res.Findings) > 0 || res.Checks.Failed() {
		exit(1)
	}
	if res.Fired() == 0 {
		fail(hunt.NothingFired)
	}
}

func checkCmd(ctx context.Context, root string, args []string) {
	fs := flag.NewFlagSet("check", flag.ExitOnError)
	cfgPath := fs.String("config", "stutter.json", "target config")
	faultArg := fs.String("fault", "", "faults, e.g. 'lost(#2)', 'concurrent(#1@commit2)' or 'crash(#0@commit3),concurrent(#4)'")
	envs := fs.String("env", "", "extra env for the service, comma separated")
	n := fs.Int("n", 1, "runs")
	allow := fs.Bool("allow-status-changes", false, "accept a fault-free replay whose response statuses differ from the recorded ones")
	seed := fs.Int64("seed", 1, "seed")
	fs.Parse(args)
	cfg := load(*cfgPath)
	env, err := pgenv.FromRepo(root)
	must(err)
	extra := splitEnv(*envs)
	tpl := cfg.TemplateName("check")
	must(cfg.PrepareTemplate(ctx, env, tpl, extra))
	tr, err := trace.Read(cfg.Path(cfg.Trace))
	must(err)
	var faults []replay.Fault
	for _, f := range strings.Split(*faultArg, ",") {
		if f = strings.TrimSpace(f); f == "" {
			continue
		}
		pf, err := replay.ParseFault(f)
		must(err)
		faults = append(faults, pf)
	}
	if len(faults) == 0 && cfg.Checks == nil {
		fail("check needs -fault")
	}
	r := &explore.Runner{Cfg: cfg.Replay(env, tpl, extra), Trace: tr, Lanes: 1, Seed: *seed, AllowStatusChanges: *allow}
	must(r.CheckStable(ctx))
	failed, fired := 0, 0
	normal := r.Normal(replay.Full(tr).Seqs)
	for _, d := range normal.Deviations {
		fmt.Println("fault-free run, model: " + d)
	}
	for _, v := range normal.Normal() {
		failed++
		fmt.Println("fault-free run: " + v.String())
	}
	red := hunt.Redactor(cfg, tr)
	for i := 0; i < *n; i++ {
		o := r.Check(ctx, replay.Full(tr, faults...), *seed+int64(i))
		if o.Err != "" {
			fail(o.Err)
		}
		fmt.Printf("run %d: fired=%v diverged=%v failed=%v\n", i+1, o.Fired, o.Diverged, o.Failed)
		if len(o.Why) > 0 {
			label := "not fired"
			if o.Diverged {
				label = "diverged"
			}
			fmt.Printf("  %s: %s\n", label, strings.Join(o.Why, "; "))
		}
		if o.Fired {
			fired++
		}
		if o.Failed || len(o.Violations) > 0 {
			failed++
		}
		for _, v := range o.Violations {
			fmt.Println("  " + v.String())
		}
		for _, d := range o.Diff {
			fmt.Printf("  %s %s x%d %s\n", d.Sign, d.Table, d.Count, red.Line(d.Row))
		}
	}
	if failed > 0 {
		exit(1)
	}
	if fired == 0 {
		fail(hunt.NothingFired)
	}
}

// claude is the loaded config's Claude proxy, if it uses one.
var claude *modelproxy.Proxy

func load(path string) *config.Config {
	cfg, err := config.Load(path)
	must(err)
	claude = cfg.Proxy()
	return cfg
}

// exit ends every command, however it went, with what the Claude proxy did and
// spent.
func exit(code int) {
	if claude != nil {
		fmt.Fprintln(os.Stderr, claude.Summary())
	}
	os.Exit(code)
}

// modelCmd serves a config's model, so a finding's repro.sh can be
// run by hand against a service started with its model base URL set to it.
func modelCmd(args []string) {
	fs := flag.NewFlagSet("model", flag.ExitOnError)
	cfgPath := fs.String("config", "stutter.json", "target config with a model")
	fs.Parse(args)
	cfg := load(*cfgPath)
	url, _, err := cfg.StartModel("")
	must(err)
	fmt.Println(url)
	select {}
}

// needsProxy: stopping a service at a commit takes stutter's wire proxy.
func needsProxy(s replay.Schedule) bool {
	for _, f := range s.Faults {
		if f.Type == replay.Crash || f.Type == replay.ConcurrentAt {
			return true
		}
	}
	return false
}

func fail(msg string) {
	fmt.Fprintln(os.Stderr, "stutter:", msg)
	exit(2)
}

func must(err error) {
	if err != nil {
		fail(err.Error())
	}
}
