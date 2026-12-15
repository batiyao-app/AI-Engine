// Command batiyao-engine is the Batiyao AI Engine app.
//
//	batiyao-engine enrol    ask Batiyao for this instance's name (approve in the browser)
//	batiyao-engine run      stay connected and do the work Batiyao sends
//	batiyao-engine version
package main

import (
	"context"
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
		fmt.Fprintln(os.Stderr, "usage: batiyao-engine enrol | run | version")
		os.Exit(2)
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	switch os.Args[1] {
	case "version":
		fmt.Println("batiyao-engine", engine.Version, engine.ReleaseHash())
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
