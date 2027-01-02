package main

import (
	"errors"
	"fmt"
	"io"
	"os"
	"strings"

	"github.com/batiyao-app/AI-Engine/spec"
)

// AI Templates with several steps (Tool Spec 1.24): the check their author
// runs on this computer. It sends nothing and doesn't need the engine to be
// set up.

const planUsage = `usage:
  batiyao-engine plan check <file>   check an AI Template's plan (JSON) as Batiyao does; - reads it
                                     from standard input. Nothing is sent or kept`

// maxPlan is the largest plan file that is read.
const maxPlan = 1 << 20

var errPlan = errors.New("the plan isn't ready")

func planCommand(args []string, in io.Reader, out io.Writer) error {
	if len(args) != 2 || args[0] != "check" {
		return errors.New(planUsage)
	}
	if args[1] != "-" {
		f, err := os.Open(args[1])
		if err != nil {
			return err
		}
		defer f.Close()
		in = f
	}
	raw, err := io.ReadAll(io.LimitReader(in, maxPlan+1))
	if err != nil {
		return err
	}
	if len(raw) > maxPlan {
		return errors.New("a plan is at most 1 MB")
	}
	s, err := spec.Load()
	if err != nil {
		return err
	}
	p, problems := s.CheckPlan(raw)
	if len(problems) > 0 {
		fmt.Fprintf(out, "%d to fix:\n", len(problems))
		for _, x := range problems {
			fmt.Fprintln(out, "-", x)
		}
		return errPlan
	}
	fmt.Fprintf(out, "The plan is fine (Tool Spec %s).\n\n", spec.Version)
	for i, st := range p.Steps() {
		fmt.Fprintf(out, "%d. %s: %s\n", i+1, st.ID, st.Kind)
		if reads := append(st.Slots, st.Steps...); len(reads) > 0 {
			fmt.Fprintln(out, "   its maker sees:", strings.Join(reads, ", "))
		}
		switch {
		case st.MostChars > 0:
			fmt.Fprintf(out, "   later steps are chosen and priced for at most %d characters of it\n", st.MostChars)
			if st.Kind != "audio.transcribe" {
				fmt.Fprintln(out, "   (say the length in its words to the model too: a model doesn't know it)")
			}
		case st.MostSeconds > 0:
			fmt.Fprintf(out, "   later steps are chosen and priced for at most %g seconds of it\n", st.MostSeconds)
		}
		if st.ID == p.LookFirst() {
			fmt.Fprintln(out, "   the person may look at it before the steps after it are made")
		}
	}
	fmt.Fprintf(out, "\nResults: %s\n", strings.Join(p.Results(), ", "))
	if advice := s.PlanAdvice(p); len(advice) > 0 {
		fmt.Fprintln(out, "\nGood to know:")
		for _, a := range advice {
			fmt.Fprintln(out, "-", a)
		}
	}
	fmt.Fprintln(out, "\nWhether somebody can make every step right now, only Batiyao knows: it says so when you send the plan.")
	return nil
}
