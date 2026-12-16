// Command batiyao-engine gives a supplier's machine its Batiyao identity and
// connects the supplier's own MCP server to Batiyao.
//
//	batiyao-engine enrol                 this machine's identity (approve in the browser)
//	batiyao-engine add <url>             enrol the tools of an MCP server (Streamable HTTP): on this machine, or https elsewhere
//	batiyao-engine add -- <command...>   ... or one the engine starts (stdio)
//	batiyao-engine check                 try every enrolled tool with a sample request
//	batiyao-engine list                  the servers and tools enrolled
//	batiyao-engine remove <server>       forget a server and its tools
//	batiyao-engine run                   stay connected and pass Batiyao's calls to the tools
//	batiyao-engine version
package main

import (
	"context"
	"fmt"
	"log"
	"os"
	"os/signal"
	"strings"
	"syscall"

	"github.com/batiyao-app/AI-Engine/engine"
	"github.com/batiyao-app/AI-Engine/protocol"
)

const usage = `usage:
  batiyao-engine enrol                  this machine's identity (approve in the browser)
  batiyao-engine add [--name N] [--no-try] [--header "K: V"]... <url>
                                                          enrol an MCP server's tools (Streamable HTTP):
                                                          on this machine, or https on a server of yours elsewhere
  batiyao-engine add [--name N] [--no-try] -- <command>   ... or one the engine starts (stdio)
  batiyao-engine check                  try every enrolled tool with a sample request
  batiyao-engine list                   the servers and tools enrolled
  batiyao-engine remove <server>        forget a server and its tools
  batiyao-engine run                    stay connected and pass Batiyao's calls to the tools
  batiyao-engine version`

func main() {
	if len(os.Args) < 2 {
		fmt.Fprintln(os.Stderr, usage)
		os.Exit(2)
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	if os.Args[1] == "version" {
		fmt.Println("batiyao-engine", engine.Version, engine.ReleaseHash())
		return
	}
	e, err := engine.Open(engine.Home())
	if err != nil {
		log.Fatal(err)
	}
	say := func(s string) { fmt.Println(s) }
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
		fmt.Println("\nRestart the engine to offer them: systemctl --user restart batiyao-engine (or run: batiyao-engine run)")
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
		for _, s := range cfg.Servers {
			fmt.Printf("\n%s  %s\n", s.Name, s)
			for _, t := range cfg.Tools {
				if t.Server == s.Name {
					fmt.Printf("  %-18s %-28s %-24s %s\n", t.Kind, t.Model, t.Name, hostLabel(t.Host))
				}
			}
		}
		fmt.Printf("\nRequests at once: %d\n", e.Capacity())
	case "remove":
		if len(os.Args) < 3 {
			log.Fatal("say which server: batiyao-engine remove <server>")
		}
		if err := e.Remove(os.Args[2]); err != nil {
			log.Fatal(err)
		}
		fmt.Println("Removed", os.Args[2])
	case "run":
		if err := e.Run(ctx); err != nil {
			log.Fatal(err)
		}
	default:
		fmt.Fprintln(os.Stderr, "unknown command", os.Args[1], "\n\n"+usage)
		os.Exit(2)
	}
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
		if r.Seconds > 0 {
			line += fmt.Sprintf("  (%.1f s)", r.Seconds)
		}
		fmt.Println(line)
		if r.Problem != "" {
			fmt.Println("    " + r.Problem)
		}
	}
	fmt.Printf("\n%d of %d tool(s) passed.\n", ok, len(reports))
	return ok
}
