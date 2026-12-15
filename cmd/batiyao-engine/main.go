// Command batiyao-engine is the Batiyao AI Engine app.
//
//	batiyao-engine setup    find this machine's AI servers and write config.json
//	batiyao-engine enrol    ask Batiyao for this instance's name (approve in the browser)
//	batiyao-engine run      stay connected and do the work Batiyao sends
//	batiyao-engine version
package main

import (
	"context"
	"flag"
	"fmt"
	"log"
	"os"
	"os/signal"
	"syscall"

	"github.com/batiyao-app/AI-Engine/engine"
	"github.com/batiyao-app/AI-Engine/protocol"
)

func main() {
	if len(os.Args) < 2 {
		fmt.Fprintln(os.Stderr, "usage: batiyao-engine setup | enrol | run | version")
		os.Exit(2)
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	switch os.Args[1] {
	case "version":
		fmt.Println("batiyao-engine", engine.Version, engine.ReleaseHash())
		return
	case "setup":
		fs := flag.NewFlagSet("setup", flag.ExitOnError)
		var o engine.SetupOptions
		fs.StringVar(&o.Server, "server", "", "Batiyao API origin (default https://api.batiyao.com)")
		fs.StringVar(&o.TextURL, "text-url", "", "OpenAI-compatible text server, e.g. http://127.0.0.1:11434")
		fs.StringVar(&o.TextModel, "text-model", "", "model name on that server")
		fs.StringVar(&o.TextKeyEnv, "text-key-env", "", "environment variable holding its API key")
		fs.StringVar(&o.ComfyURL, "comfyui-url", "", "ComfyUI server, e.g. http://127.0.0.1:8188")
		fs.StringVar(&o.ComfyWorkflow, "comfyui-workflow", "", "API-format workflow with placeholders")
		fs.StringVar(&o.ComfyModel, "comfyui-model", "", "name of the picture model the workflow runs")
		fs.StringVar(&o.Features, "features", "", "what to offer, e.g. text,pictures (default: ask, or all that can run here)")
		fs.BoolVar(&o.Yes, "yes", false, "don't ask; offer every feature that can run here")
		fs.BoolVar(&o.Force, "force", false, "replace an existing config.json")
		_ = fs.Parse(os.Args[2:])
		if err := engine.Setup(engine.Home(), o, func(s string) { fmt.Println(s) }); err != nil {
			log.Fatal(err)
		}
		return
	case "enrol", "run":
	default:
		fmt.Fprintln(os.Stderr, "unknown command", os.Args[1])
		os.Exit(2)
	}
	e, err := engine.Open(engine.Home())
	if err != nil {
		log.Fatal(err)
	}
	switch os.Args[1] {
	case "enrol":
		if name, ok := e.Enrolled(); ok && !(len(os.Args) > 2 && os.Args[2] == "--again") {
			fmt.Printf("Already enrolled as %s. (To enrol again as a new instance: batiyao-engine enrol --again)\n", name)
			return
		}
		cert, err := e.Enrol(ctx, func(r protocol.EnrolStartReply) {
			fmt.Printf("\nApprove this instance with your Batiyao account:\n\n  %s\n\nCode: %s (valid until %s)\n\nWaiting...\n", r.ApproveURL, r.UserCode, r.ExpiresAt.Local().Format("15:04"))
		})
		if err != nil {
			log.Fatal(err)
		}
		fmt.Printf("Enrolled as %s. Start it with: batiyao-engine run\n", cert.Certificate.Name)
	case "run":
		if err := e.Run(ctx); err != nil {
			log.Fatal(err)
		}
	}
}
