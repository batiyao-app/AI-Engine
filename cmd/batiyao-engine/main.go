// Command batiyao-engine gives a supplier's machine its Batiyao identity and
// connects the supplier's own MCP server to Batiyao.
//
//	batiyao-engine enrol                 this machine's identity (approve in the browser)
//	batiyao-engine add <url>             enrol the tools of an MCP server (Streamable HTTP): on this machine, or https elsewhere
//	batiyao-engine add -- <command...>   ... or one the engine starts (stdio)
//	batiyao-engine add chatgpt          connect your ChatGPT plan (built-in adapter)
//	batiyao-engine add comfyui ...      offer a ComfyUI workflow of yours (built-in adapter)
//	batiyao-engine add plugin <address>  add an AI plugin from its GitHub repository (built-in adapter)
//	batiyao-engine check                 try every enrolled tool with a sample request
//	batiyao-engine selftest [server]     try tools with every combination of inputs they claim
//	batiyao-engine list                  the servers and tools enrolled
//	batiyao-engine remove <server>       forget a server and its tools
//	batiyao-engine run                   stay connected and pass Batiyao's calls to the tools
//	batiyao-engine version
package main

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"log"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/batiyao-app/AI-Engine/adapters/chatgpt"
	"github.com/batiyao-app/AI-Engine/adapters/comfyui"
	"github.com/batiyao-app/AI-Engine/adapters/plugin"
	"github.com/batiyao-app/AI-Engine/engine"
	"github.com/batiyao-app/AI-Engine/protocol"
	"github.com/batiyao-app/AI-Engine/spec"
)

const usage = `usage:
  batiyao-engine enrol                  this machine's identity (approve in the browser)
  batiyao-engine add [--name N] [--no-try] [--header "K: V"]... <url>
                                                          enrol an MCP server's tools (Streamable HTTP):
                                                          on this machine, or https on a server of yours elsewhere
  batiyao-engine add [--name N] [--no-try] -- <command>   ... or one the engine starts (stdio)
  batiyao-engine add --while-held [--name N] [--header "K: V"]... http://127.0.0.1:<port>/<path>
                                                          a server an app runs: its tools are offered only while
                                                          the app holds them open (control API; 0.24.0)
  batiyao-engine add chatgpt [--account LABEL] [--client-id ID [--redirect-uri U]] [--import FILE] [--device-code] [--refresh] [--no-try]
                                                          connect your ChatGPT plan (built-in adapter, off until you do);
                                                          --client-id only for an app you registered with OpenAI;
                                                          --device-code: a code on any device (not Sign in with ChatGPT; see its warning);
                                                          --refresh: enrol the account's tools again from its saved sign-in
  batiyao-engine add comfyui --dir DIR --workflow FILE --kind KIND --model TAG --output NODE
                             --bind NODE.INPUT=VALUE... --frames SECONDS=COUNT... [--unlink NODE.INPUT:VALUE]...
                             [--long-side N | --size SHAPE=WxH...] [--takes INPUT]... [--time SECONDS] [--time INPUT=SECONDS]...
                             [--url U] [--label L] [--no-try]
                                                          offer a ComfyUI workflow of yours on this machine as one tool
                                                          (built-in adapter; needs ffmpeg): video.animate or video.generate;
                                                          VALUE is prompt, seed, frames, width, height, first_image,
                                                          last_image or reference_images[N]; --takes only what it really takes;
                                                          --time says how long it usually takes: 60 for every request,
                                                          duration_s=12 for each second asked for
  batiyao-engine add plugin [--no-try] <https://github.com/owner/name>
                                                          add an AI plugin (developer.batiyao.com/ai-plugins): shows
                                                          what it is and contacts, and asks you first;
                                                          more ways: batiyao-engine plugin
  batiyao-engine plugin settings <name>  change a plugin's settings
  batiyao-engine plugin update <name>    look at a newer version of it, and take it if you agree
  batiyao-engine plugin sign-in|sign-out <name>  sign in to a service it uses, or out of it
  batiyao-engine plugin activity <name>  what it tried to reach, the newest first
  batiyao-engine check                  try every enrolled tool with a sample request
  batiyao-engine selftest [--json] [<server> | [--header "K: V"]... <url> | -- <command>]
                                        try each tool with every combination of inputs it claims
                                        (each optional input with and without, each list at 1 and at
                                        its limit, every frame), checked as Batiyao checks results;
                                        run it before you add: a server not added yet isn't enrolled
  batiyao-engine plan check <file>      check an AI Template's plan (several AI steps, one price) as Batiyao
                                        does; nothing is sent (0.34.0)
  batiyao-engine list                   the servers and tools enrolled
  batiyao-engine notes [--json]         what Batiyao told this machine about its tools, as last sent (0.26.0)
  batiyao-engine notes dismiss <id>     dismiss one (open it again on Batiyao)
  batiyao-engine pause <server>         stop offering a server's tools, keeping its setup (0.24.0)
  batiyao-engine resume <server>        offer them again (no new check)
  batiyao-engine remove <server>        forget a server and its tools (remove chatgpt[-LABEL] also revokes and deletes its sign-in;
                                        remove comfyui[-LABEL] also deletes its workflow mapping;
                                        remove plugin-<name> also deletes its files, settings and what it kept)
  batiyao-engine run [--max-call SIZE] [--no-auto-update]
                                        stay connected and pass Batiyao's calls to the tools
                                        (one per machine; it waits for an identity and tools,
                                        picks up changes, and installs new releases Batiyao
                                        signed by itself, about hourly);
                                        --max-call: the largest call to take, 64MB to 1.2GB
                                        (default an eighth of memory, 256MB to 1.2GB);
                                        --no-auto-update: not this run (to pin: update --auto off)
  batiyao-engine update [--check]       install the latest release now; the running engine restarts into it
  batiyao-engine update --auto on|off   whether the running engine installs new releases by itself (on by default)
  batiyao-engine licences               the licences of what the engine is built with
  batiyao-engine version`

func main() {
	if len(os.Args) < 2 {
		fmt.Fprintln(os.Stderr, usage)
		os.Exit(2)
	}
	if help := []string{"help", "--help", "-h"}; slices.Contains(help, os.Args[1]) || len(os.Args) == 3 && slices.Contains(help[1:], os.Args[2]) {
		fmt.Println(usage) // before the engine's folder is made
		return
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	if os.Args[1] == "version" {
		fmt.Println("batiyao-engine", engine.Version, engine.ReleaseHash())
		return
	}
	if os.Args[1] == "licences" || os.Args[1] == "licenses" {
		fmt.Print(thirdParty)
		return
	}
	if os.Args[1] == "plan" {
		if err := planCommand(os.Args[2:], os.Stdin, os.Stdout); err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(1)
		}
		return
	}
	if os.Args[1] == "adapter" {
		// A built-in adapter as a stdio MCP server; the engine starts it.
		if len(os.Args) == 5 && os.Args[2] == "comfyui" {
			if err := comfyui.Serve(ctx, os.Args[3], os.Args[4], os.Stdin, os.Stdout); err != nil {
				fmt.Fprintln(os.Stderr, err)
				os.Exit(1)
			}
			return
		}
		if len(os.Args) > 2 && os.Args[2] == "plugin" {
			if err := plugin.Command(ctx, os.Args[3:], os.Stdin, os.Stdout, os.Stderr); err != nil {
				fmt.Fprintln(os.Stderr, err)
				os.Exit(1)
			}
			return
		}
		if len(os.Args) < 4 || len(os.Args) > 5 || os.Args[2] != "chatgpt" {
			os.Exit(2)
		}
		acct := chatgpt.Account{Home: os.Args[3], Name: chatgpt.DefaultName}
		if len(os.Args) == 5 {
			acct.Name = os.Args[4]
		}
		if err := chatgpt.Serve(ctx, acct, os.Stdin, os.Stdout); err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(1)
		}
		return
	}
	if os.Args[1] == "update" {
		update(ctx, os.Args[2:])
		return
	}
	e, err := engine.Open(engine.Home())
	if err != nil {
		log.Fatal(err)
	}
	say := func(s string) { fmt.Println(s) }
	in := bufio.NewReader(os.Stdin)
	cli := &pluginCLI{e: e, in: in, out: os.Stdout, hidden: func() (string, error) { return readHidden(in) }, asks: terminal(os.Stdin), open: openBrowser}
	addedPlugin := func(reports []engine.ToolReport, err error) {
		if err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(1)
		}
		if reports == nil { // it has nothing to offer, and has said so
			return
		}
		if printReports(reports) == 0 {
			fmt.Println("Nothing was added.")
			os.Exit(1)
		}
		printNotes(e.ListingNotes(nil))
		fmt.Println(applied)
	}
	switch os.Args[1] {
	case "enrol":
		if name, ok := e.Enrolled(); ok && !(len(os.Args) > 2 && os.Args[2] == "--again") {
			fmt.Printf("Already enrolled as %s. (To enrol again as a new instance: batiyao-engine enrol --again)\n", name)
			return
		}
		cert, err := e.Enrol(ctx, func(r protocol.EnrolStartReply) {
			fmt.Printf("\nApprove this machine with your Batiyao account:\n\n  %s\n\nCode: %s (valid until %s)\n\nWaiting...\n", r.ApproveURL, r.UserCode, r.ExpiresAt.Local().Format("15:04"))
		})
		if err != nil {
			log.Fatal(err)
		}
		fmt.Printf("Enrolled as %s. Now add your MCP server: batiyao-engine add <url>  (or: add -- <command>)\n", cert.Certificate.Name)
	case "add":
		if len(os.Args) > 2 && os.Args[2] == "chatgpt" {
			reports, err := addChatGPT(ctx, e, os.Args[3:], say, os.Stdout, os.Stdin)
			if err != nil {
				fmt.Fprintln(os.Stderr, err)
				os.Exit(1)
			}
			if printReports(reports) == 0 {
				os.Exit(1)
			}
			printNotes(e.ListingNotes(nil))
			fmt.Println(applied)
			return
		}
		if len(os.Args) > 2 && os.Args[2] == "comfyui" {
			m, live, err := parseComfyUI(os.Args[3:])
			if err != nil {
				fmt.Fprintln(os.Stderr, err, "\n\n"+usage)
				os.Exit(2)
			}
			reports, err := e.AddComfyUI(ctx, m, live, say)
			if err != nil {
				fmt.Fprintln(os.Stderr, err)
				os.Exit(1)
			}
			if printReports(reports) == 0 {
				os.Exit(1)
			}
			printNotes(e.ListingNotes(nil))
			fmt.Println(applied)
			return
		}
		if len(os.Args) > 2 && os.Args[2] == "plugin" {
			addedPlugin(cli.add(ctx, os.Args[3:]))
			return
		}
		srv, live, err := parseAdd(os.Args[2:])
		if err != nil {
			fmt.Fprintln(os.Stderr, err, "\n\n"+usage)
			os.Exit(2)
		}
		reports, err := e.Add(ctx, srv, live, say)
		if err != nil {
			log.Fatal(err)
		}
		if printReports(reports) == 0 {
			os.Exit(1)
		}
		printNotes(e.ListingNotes(nil))
		fmt.Println(applied)
	case "plugin":
		switch {
		case len(os.Args) > 2 && os.Args[2] == "settings":
			told(cli.settings(os.Args[3:]))
		case len(os.Args) > 2 && os.Args[2] == "update":
			addedPlugin(cli.update(ctx, os.Args[3:]))
		case len(os.Args) > 2 && os.Args[2] == "sign-in":
			told(cli.signInAgain(ctx, os.Args[3:]))
		case len(os.Args) > 2 && os.Args[2] == "sign-out":
			told(cli.signOut(os.Args[3:]))
		case len(os.Args) > 2 && os.Args[2] == "activity":
			told(cli.activity(os.Args[3:]))
		default:
			fmt.Fprintln(os.Stderr, pluginUsage)
			os.Exit(2)
		}
	case "selftest":
		selftest(ctx, e, os.Args[2:])
	case "notes":
		notesCommand(ctx, e, os.Args[2:])
	case "check":
		reports, err := e.Check(ctx, say)
		if err != nil {
			log.Fatal(err)
		}
		if printReports(reports) < len(reports) {
			os.Exit(1)
		}
	case "list":
		cfg := e.Config()
		if name, ok := e.Enrolled(); ok {
			fmt.Println("Enrolled as", name)
		} else {
			fmt.Println("Not enrolled yet (batiyao-engine enrol)")
		}
		plugins := pluginNotes(e)
		for _, s := range cfg.Servers {
			what := s.String()
			if p := plugins[s.Name]; p != "" {
				what = p
			}
			fmt.Printf("\n%s  %s%s\n", s.Name, what, serverNote(s))
			for _, t := range cfg.Tools {
				if t.Server == s.Name {
					fmt.Printf("  %-18s %-28s %-24s %s\n", t.Kind, t.Model, t.Name, hostLabel(t.Host))
				}
			}
		}
		fmt.Printf("\nRequests at once: %d\n", e.Capacity())
		if p := logPath(); p != "" {
			fmt.Println("Log:", p)
		}
		if n, set := e.MaxCall(); set {
			fmt.Printf("Largest call: %s (set with run --max-call)\n", engine.Size(n))
		} else {
			fmt.Printf("Largest call: %s (an eighth of this machine's memory; change with run --max-call <size>)\n", engine.Size(n))
		}
	case "remove":
		if len(os.Args) < 3 {
			log.Fatal("say which server: batiyao-engine remove <server>")
		}
		if chatgpt.IsAccountName(os.Args[2]) {
			revoked, err := e.RemoveChatGPT(ctx, os.Args[2])
			if err != nil {
				log.Fatal(err)
			}
			if !revoked {
				fmt.Println("OpenAI didn't confirm the sign-in was revoked; you can also disconnect the app at https://chatgpt.com/settings")
			}
			fmt.Println("Removed", os.Args[2], "and deleted its sign-in")
			fmt.Println(applied)
			return
		}
		if comfyui.IsServerName(os.Args[2]) {
			if err := e.RemoveComfyUI(os.Args[2]); err != nil {
				log.Fatal(err)
			}
			fmt.Println("Removed", os.Args[2], "and its workflow mapping")
			fmt.Println(applied)
			return
		}
		if e.IsPlugin(os.Args[2]) {
			if err := e.RemovePlugin(os.Args[2]); err != nil {
				log.Fatal(err)
			}
			fmt.Println("Removed", os.Args[2], "and deleted its files, its settings and what it kept")
			fmt.Println(applied)
			return
		}
		if err := e.Remove(os.Args[2]); err != nil {
			log.Fatal(err)
		}
		fmt.Println("Removed", os.Args[2])
		fmt.Println(applied)
	case "pause", "resume":
		if len(os.Args) < 3 {
			log.Fatalf("say which server: batiyao-engine %s <server>", os.Args[1])
		}
		if err := e.Pause(os.Args[2], os.Args[1] == "pause"); err != nil {
			log.Fatal(err)
		}
		if os.Args[1] == "pause" {
			fmt.Println("Paused", os.Args[2]+": its tools aren't offered until you run batiyao-engine resume", os.Args[2])
		} else {
			fmt.Println("Resumed", os.Args[2]+": its tools are offered again")
		}
		fmt.Println(applied)
	case "run":
		if n := reapInherited(); n > 0 {
			log.Printf("cleared %d servers an earlier version of the engine left behind", n)
		}
		args, auto := os.Args[2:], true
		for len(args) > 0 {
			switch {
			case args[0] == "--no-auto-update":
				auto, args = false, args[1:]
			case args[0] == "--max-call" && len(args) > 1:
				n, err := engine.ParseSize(args[1])
				if err == nil {
					err = e.SetMaxCall(n)
				}
				if err != nil {
					log.Fatal(err)
				}
				fmt.Printf("This engine now takes calls up to %s; Batiyao sends it nothing larger.\n", engine.Size(n))
				args = args[2:]
			default:
				fmt.Fprintln(os.Stderr, "run takes only --max-call <size> (for example --max-call 300MB) and --no-auto-update\n\n"+usage)
				os.Exit(2)
			}
		}
		run(ctx, e, auto)

	default:
		fmt.Fprintln(os.Stderr, "unknown command", os.Args[1], "\n\n"+usage)
		os.Exit(2)
	}
}

// applied tells the supplier how a change reaches the running engine.
var applied = "\nThe running engine picks this up within a few seconds, after finishing what it's doing. (Not running? Start it: " + startHint() + ")"

// run keeps the one engine of this home running. If one already runs, a
// second run changes nothing (standard §7): in a Terminal it says so and
// ends; started by launchd, systemd or Task Scheduler it waits quietly and
// takes over if that one stops, so the service never restarts in a loop.
func run(ctx context.Context, e *engine.Engine, auto bool) {
	logs := newLogRing(500)
	log.SetOutput(io.MultiWriter(os.Stderr, logs))
	var ctl *control
	var updater sync.Once
	serve := func(x *engine.Engine) {
		x.OnLock = func(x *engine.Engine) {
			// Only the engine that runs looks for updates, once per process.
			updater.Do(func() {
				go tendPlugins(ctx, engine.Home())
				if !auto {
					log.Printf("updating by itself is off for this run (--no-auto-update)")
					return
				}
				home := engine.Home()
				go engine.AutoUpdate(ctx, func() (string, bool) { return engine.UpdateSettings(home) }, log.Printf)
			})
			if ctl == nil {
				var err error
				if ctl, err = startControl(ctx, engine.Home(), logs); err != nil {
					log.Printf("control API not started: %v", err)
					return
				}
			}
			ctl.cur.Store(x)
		}
	}
	serve(e)
	told := false
	for {
		err := e.Run(ctx)
		var busy *engine.ErrRunning
		if errors.As(err, &busy) {
			if interactive() && os.Getenv(takeOver) == "" {
				fmt.Printf("This machine's engine is already running (pid %d). It picks up changes to its tools and updates by itself; nothing else to do. Only one engine runs per machine.\n", busy.PID)
				return
			}
			if !told {
				log.Printf("this machine's engine is already running (pid %d); waiting to take over if it stops", busy.PID)
				told = true
			}
			select {
			case <-ctx.Done():
				return
			case <-time.After(engine.WatchEvery):
			}
			continue
		}
		told = false
		r, ok := engine.IsReload(err)
		if !ok {
			if err != nil {
				log.Fatal(err)
			}
			return
		}
		if r.Program {
			// Servers started for a single call may still be ending: the
			// program that replaces this one couldn't reap them.
			engine.WaitServers(6 * time.Second)
			rerr := restartProgram()
			if errors.Is(rerr, errHandedOver) {
				return // the new program takes over once this one ends
			}
			if rerr != nil {
				log.Printf("can't start the new version (%v); restart the engine to use it", rerr)
			}
		}
		if e, err = engine.Open(engine.Home()); err != nil {
			log.Fatal(err)
		}
		serve(e)
	}
}

// interactive says whether run was started in a Terminal rather than by a
// background service (whose output goes to a file or the journal).
func interactive() bool { return terminal(os.Stdout) }

func terminal(f *os.File) bool {
	fi, err := f.Stat()
	return err == nil && fi.Mode()&os.ModeCharDevice != 0
}

// startHint is how to start the background service on this system.
func startHint() string {
	switch runtime.GOOS {
	case "darwin":
		return "launchctl kickstart gui/$(id -u)/com.batiyao.engine, or batiyao-engine run"
	case "windows":
		return "Start-ScheduledTask -TaskName 'Batiyao AI Engine', or batiyao-engine run"
	}
	return "systemctl --user start batiyao-engine, or batiyao-engine run"
}

// logPath is where the background engine writes its log on a Mac.
func logPath() string {
	if runtime.GOOS != "darwin" {
		return ""
	}
	h, _ := os.UserHomeDir()
	return filepath.Join(h, "Library", "Logs", "batiyao-engine.log")
}

func update(ctx context.Context, args []string) {
	checkOnly := len(args) == 1 && args[0] == "--check"
	if len(args) == 2 && args[0] == "--auto" && (args[1] == "on" || args[1] == "off") {
		e, err := engine.Open(engine.Home())
		if err != nil {
			log.Fatal(err)
		}
		if err := e.SetAutoUpdate(args[1] == "on"); err != nil {
			log.Fatal(err)
		}
		if args[1] == "on" {
			fmt.Println("This engine installs new releases Batiyao signed by itself, within about an hour of Batiyao signing them.")
			if why := engine.NoAutoUpdate(); why != "" {
				fmt.Println("Except this one never does:", why+".")
			}
		} else {
			fmt.Printf("This engine stays at %s until you update it: batiyao-engine update\n", engine.Version)
		}
		return
	}
	if len(args) > 0 && !checkOnly {
		fmt.Fprintln(os.Stderr, "update takes only --check, or --auto on|off\n\n"+usage)
		os.Exit(2)
	}
	server, _ := engine.UpdateSettings(engine.Home())
	l, err := engine.CheckSigned(ctx, server)
	if err != nil {
		log.Fatal(err)
	}
	if !l.Newer {
		fmt.Printf("Up to date: %s (the newest release Batiyao accepts is %s).\n", engine.Version, l.Version)
		return
	}
	if checkOnly {
		fmt.Printf("%s is out (this is %s). Install it: batiyao-engine update\n", l.Version, engine.Version)
		return
	}
	exe, err := engine.Update(ctx, l)
	if err != nil {
		log.Fatal(err)
	}
	fmt.Printf("Updated %s to %s (checked against Batiyao's signature and its list of accepted builds).\n", exe, l.Version)
	fmt.Println("A running engine restarts into it within a few seconds, after finishing what it's doing.")
}

// hostLabel is where a tool runs, as `list` shows it.
func hostLabel(h string) string {
	switch {
	case h == "":
		return "this machine"
	case strings.HasPrefix(h, "external:"):
		return "via " + strings.TrimPrefix(h, "external:")
	}
	return h
}

// serverNote says, in list, when a server's tools aren't always offered.
func serverNote(s engine.MCPServer) string {
	switch {
	case s.Paused:
		return "  (paused: batiyao-engine resume " + s.Name + ")"
	case s.WhileHeld:
		return "  (offered only while the app that runs it holds it open)"
	}
	return ""
}

func parseAdd(args []string) (engine.MCPServer, bool, error) {
	var s engine.MCPServer
	live := true
	for len(args) > 0 {
		switch a := args[0]; {
		case a == "--name" && len(args) > 1:
			s.Name, args = args[1], args[2:]
		case a == "--header" && len(args) > 1:
			k, v, ok := strings.Cut(args[1], ":")
			if k = strings.TrimSpace(k); !ok || k == "" || strings.ContainsAny(k, " \t") {
				return s, live, fmt.Errorf("--header takes \"Name: value\", e.g. \"Authorization: Bearer $MY_TOKEN\"")
			}
			if s.Headers == nil {
				s.Headers = map[string]string{}
			}
			s.Headers[k], args = strings.TrimSpace(v), args[2:]
		case a == "--no-try":
			live, args = false, args[1:]
		case a == "--while-held":
			s.WhileHeld, args = true, args[1:]
		case a == "--":
			if len(s.Headers) > 0 {
				return s, live, fmt.Errorf("--header is for a server reached by URL; a command gets its credentials from its own environment")
			}
			if len(args) < 2 {
				return s, live, fmt.Errorf("give the command after --")
			}
			s.Command = args[1:]
			return s, live, nil
		case strings.HasPrefix(a, "http://") || strings.HasPrefix(a, "https://"):
			s.URL, args = a, args[1:]
		default:
			return s, live, fmt.Errorf("unknown argument %q", a)
		}
	}
	if s.URL == "" {
		return s, live, fmt.Errorf("give the MCP server's URL, or -- and the command that starts it")
	}
	return s, live, s.CheckURL()
}

// printReports prints each tool's outcome and returns how many passed.
// printSelfTest prints the tools that failed add's checks, then each case,
// and says whether everything passed (warnings don't fail).
func printSelfTest(reports []engine.ToolReport, cases []engine.CaseReport) bool {
	ok := true
	fmt.Println()
	for _, r := range reports {
		if r.Problem != "" {
			ok = false
			fmt.Printf("✗ %-20s %-18s %s\n    %s\n", r.Tool, r.Kind, r.Model, r.Problem)
		}
	}
	passed, warned, last := 0, 0, ""
	for _, c := range cases {
		if c.Tool != last {
			fmt.Printf("%s  %s  %s\n", c.Tool, c.Kind, c.Model)
			last = c.Tool
		}
		mark := "✓"
		switch {
		case !c.OK:
			mark, ok = "✗", false
		case c.Warning != "":
			mark, warned = "!", warned+1
		}
		if c.OK {
			passed++
		}
		line := "  " + mark + " " + c.Case
		if c.Case == "" {
			line = "  " + mark
		}
		if c.Seconds > 0 {
			line += fmt.Sprintf("  (%.1f s)", c.Seconds)
		}
		fmt.Println(line)
		if c.Problem != "" {
			fmt.Println("      " + c.Problem)
		}
		if c.Warning != "" {
			fmt.Println("      warning: " + c.Warning)
		}
	}
	fmt.Printf("\n%d of %d check(s) passed", passed, len(cases))
	if warned > 0 {
		fmt.Printf(", %d with a warning", warned)
	}
	fmt.Println(".")
	return ok && len(cases) > 0
}

// printNotes prints Batiyao's listing notes for this machine (advice
// only: they never fail a command), most pressing first.
func printNotes(notes []spec.ListingNote) {
	if len(notes) == 0 {
		return
	}
	fmt.Println("\nWhat Batiyao will tell you about this machine's tools:")
	for _, level := range []string{spec.LevelAct, spec.LevelAdvice, spec.LevelInfo} {
		for _, n := range notes {
			if n.Level == level {
				fmt.Printf("  %-7s %s\n", n.Level, n.Text)
			}
		}
	}
	fmt.Println("  (Advice only: Batiyao lists and chooses tools the same either way.")
	fmt.Println("  Each one and how to fix it: https://developer.batiyao.com/ai-engine/notes)")
}

func printReports(reports []engine.ToolReport) int {
	ok := 0
	fmt.Println()
	for _, r := range reports {
		mark := "✗"
		if r.OK {
			mark, ok = "✓", ok+1
		}
		line := fmt.Sprintf("%s %-20s %-18s %s", mark, r.Tool, r.Kind, r.Model)
		if r.Host != "" {
			line += "  [" + hostLabel(r.Host) + "]"
		}
		switch {
		case r.Seconds > 0 && r.Language != "":
			line += fmt.Sprintf("  (%.1f s, tried in %s)", r.Seconds, r.Language)
		case r.Seconds > 0:
			line += fmt.Sprintf("  (%.1f s)", r.Seconds)
		}
		fmt.Println(line)
		if r.Problem != "" {
			fmt.Println("    " + plugin.Clean(r.Problem))
		}
		if r.Warning != "" {
			fmt.Println("    " + plugin.Clean(r.Warning))
		}
	}
	fmt.Printf("\n%d of %d tool(s) passed.\n", ok, len(reports))
	return ok
}

// addChatGPT signs in to ChatGPT (OpenAI registers the engine for the
// supplier, or with their own registered app) or takes a sign-in made on
// another machine, and enrols the adapter's tools for that account.
// told ends a command that went wrong.
func told(err error) {
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}

// addChatGPT signs a ChatGPT account in (or renews it) and enrols its
// tools. out gets what the person reads (the terminal, or a control API
// stream); pasted, when not nil, is read for a redirect address.
func addChatGPT(ctx context.Context, e *engine.Engine, args []string, say func(string), out io.Writer, pasted io.Reader) ([]engine.ToolReport, error) {
	var label, clientID, redirect, imp string
	live, device, refresh := true, false, false
	for len(args) > 0 {
		switch a := args[0]; {
		case a == "--account" && len(args) > 1:
			label, args = args[1], args[2:]
		case a == "--client-id" && len(args) > 1:
			clientID, args = args[1], args[2:]
		case a == "--redirect-uri" && len(args) > 1:
			redirect, args = args[1], args[2:]
		case a == "--import" && len(args) > 1:
			imp, args = args[1], args[2:]
		case a == "--no-try":
			live, args = false, args[1:]
		case a == "--device-code":
			device, args = true, args[1:]
		case a == "--refresh":
			refresh, args = true, args[1:]
		default:
			return nil, fmt.Errorf("unknown argument %q\n\n%s", a, usage)
		}
	}
	if refresh && (device || clientID != "" || redirect != "" || imp != "") {
		return nil, fmt.Errorf("--refresh uses the saved sign-in: it doesn't go with --client-id, --redirect-uri, --import or --device-code")
	}
	if device && (clientID != "" || redirect != "" || imp != "") {
		return nil, fmt.Errorf("--device-code doesn't go with --client-id, --redirect-uri or --import")
	}
	name, err := chatgpt.AccountName(label)
	if err != nil {
		return nil, err
	}
	if clientID != "" {
		if err := chatgpt.CheckClientID(clientID); err != nil {
			return nil, err
		}
	} else if redirect != "" {
		return nil, fmt.Errorf("--redirect-uri is only for an app you registered with OpenAI (--client-id)")
	}
	var c *chatgpt.Credentials
	if refresh {
		again := "batiyao-engine add chatgpt"
		if label != "" {
			again += " --account " + label
		}
		if c, err = chatgpt.Renew(ctx, chatgpt.Account{Home: engine.Home(), Name: name}); err != nil {
			if errors.Is(err, chatgpt.ErrSignedOut) {
				return nil, fmt.Errorf("%s's sign-in has expired or was revoked: sign in again: %s [--device-code]", name, again)
			}
			return nil, fmt.Errorf("%v: sign in again: %s [--device-code]", err, again)
		}
		if c.Route == chatgpt.RouteDevice {
			fmt.Fprintln(out, chatgpt.DeviceWarning)
		}
	} else if device {
		fmt.Fprintln(out, chatgpt.DeviceWarning)
		if c, err = chatgpt.DeviceLogin(ctx, out); err != nil {
			return nil, err
		}
	} else if imp != "" {
		// OpenAI's flow for a machine without a browser: sign in on another
		// machine, then bring its sign-in here over a secure channel. This
		// machine keeps its own host id.
		if c, err = chatgpt.Import(ctx, imp, clientID); err != nil {
			return nil, err
		}
	} else {
		o := chatgpt.LoginOptions{ClientID: clientID, RedirectURI: redirect, Home: engine.Home(), Out: out, Pasted: pasted, Open: openBrowser}
		if prev, err := e.ChatGPTSignIn(name); err == nil && clientID == "" && !prev.Registered && prev.Route == "" {
			o.Issued = prev.ClientID // sign in again with the ID OpenAI issued this account
		}
		if c, err = chatgpt.Login(ctx, o); err != nil {
			return nil, err
		}
	}
	fmt.Fprintln(out, chatgpt.Agreement)
	if c.Route == "" && !c.Registered {
		fmt.Fprintln(out, chatgpt.PaidUse)
	}
	who := ""
	if c.Email != "" {
		who = " as " + c.Email
	}
	fmt.Fprintf(out, "Signed in to ChatGPT%s (%s). Your plan offers %d model(s).\n", who, name, len(c.Models))
	if slices.ContainsFunc(c.Models, func(m chatgpt.Model) bool { return m.Window > 0 }) {
		fmt.Fprintln(out, "A question can be as long as the model reads, and a long one uses more of your plan.")
	}
	return e.AddChatGPT(ctx, name, c, live, say)
}

func openBrowser(url string) error {
	if os.Getenv("DISPLAY") == "" && os.Getenv("WAYLAND_DISPLAY") == "" && runtime.GOOS == "linux" {
		return fmt.Errorf("no display")
	}
	var cmd *exec.Cmd
	switch runtime.GOOS {
	case "darwin":
		cmd = exec.Command("open", url)
	case "windows":
		cmd = exec.Command("rundll32", "url.dll,FileProtocolHandler", url)
	default:
		cmd = exec.Command("xdg-open", url)
	}
	return cmd.Start()
}
