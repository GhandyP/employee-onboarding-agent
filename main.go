package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"strings"

	"github.com/GhandyP/employee-onboarding-agent/adapters"
)

// PublishFunc executes the post-generation HR review and approval gate before
// creating any external tasks or acknowledgements.
type PublishFunc func(ctx context.Context, plan OnboardingPlan, approver string, stdin io.Reader, stdout, stderr io.Writer) error

type cliDeps struct {
	publishFn PublishFunc
}

func defaultCLIDeps() cliDeps {
	gate := NewHRApprovalGate(
		adapters.NewMemoryTaskStore(),
		adapters.NewMemoryAcknowledgementStore(),
	)
	return cliDeps{
		publishFn: func(ctx context.Context, plan OnboardingPlan, approver string, stdin io.Reader, _, stderr io.Writer) error {
			_, err := gate.ReviewAndPublish(ctx, plan, approver, stdin, stderr)
			return err
		},
	}
}

func main() {
	os.Exit(runCLI(context.Background(), os.Args[1:], os.Stdin, os.Stdout, os.Stderr, defaultCLIDeps()))
}

func runCLI(ctx context.Context, args []string, stdin io.Reader, stdout, stderr io.Writer, deps cliDeps) int {
	fs := flag.NewFlagSet("employee-onboarding-agent", flag.ContinueOnError)
	fs.SetOutput(io.Discard)

	var (
		roleFlag      string
		locationFlag  string
		startDateFlag string
		handbookPath  string
		modeFlag      string
		modelFlag     string
		formatFlag    string
		publishFlag   bool
		approveHRFlag string
	)

	fs.StringVar(&roleFlag, "role", "", "New employee job role (required), e.g. \"backend engineer\"")
	fs.StringVar(&locationFlag, "location", "", "New employee work location (required), e.g. \"remote\" or \"onsite\"")
	fs.StringVar(&startDateFlag, "start-date", "", "New employee start date in YYYY-MM-DD format (required)")
	fs.StringVar(&handbookPath, "handbook", "testdata/handbook.md", "Path to the approved markdown onboarding handbook")
	fs.StringVar(&modeFlag, "mode", ModeOffline, "Execution mode: offline or live")
	fs.StringVar(&modelFlag, "model", "", "Optional Gemini model override (overrides ADK_MODEL in live mode)")
	fs.StringVar(&formatFlag, "format", "markdown", "Output format: markdown or json")
	fs.BoolVar(&publishFlag, "publish", false, "Run HR review & approval gate before creating tasks/acknowledgements (default false performs zero external writes)")
	fs.StringVar(&approveHRFlag, "approve-hr", "", "Explicit non-interactive HR approver identifier (requires --publish)")

	if err := fs.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			printCLIUsage(stdout, fs)
			return 0
		}
		fmt.Fprintf(stderr, "error: %v\n", err)
		fmt.Fprintln(stderr, "Run with --help for usage and examples.")
		return 2
	}

	if fs.NArg() > 0 {
		fmt.Fprintf(stderr, "error: unexpected positional arguments: %s\n", strings.Join(fs.Args(), " "))
		return 2
	}

	format := strings.ToLower(strings.TrimSpace(formatFlag))
	if format != "markdown" && format != "json" {
		fmt.Fprintf(stderr, "error: invalid --format %q: expected \"markdown\" or \"json\"\n", formatFlag)
		return 2
	}

	mode := strings.ToLower(strings.TrimSpace(modeFlag))
	if mode != ModeOffline && mode != ModeLive {
		fmt.Fprintf(stderr, "error: invalid --mode %q: expected %q or %q\n", modeFlag, ModeOffline, ModeLive)
		return 2
	}

	approver := strings.TrimSpace(approveHRFlag)
	if approver != "" && !publishFlag {
		fmt.Fprintln(stderr, "error: --approve-hr requires --publish (refusing to silently ignore explicit approval flag)")
		return 2
	}

	role := EmployeeRole{
		Role:      roleFlag,
		Location:  locationFlag,
		StartDate: startDateFlag,
	}.Normalized()
	if err := role.Validate(); err != nil {
		fmt.Fprintf(stderr, "error: invalid employee input: %v\n", err)
		return 2
	}

	store, err := adapters.NewHandbookPolicyStoreFromFile(handbookPath)
	if err != nil {
		fmt.Fprintf(stderr, "error: load onboarding handbook %q: %v\n", handbookPath, err)
		return 1
	}

	planner := NewOnboardingPlanner(
		store,
		&adapters.StaticIdentityAdapter{},
		ADKConfig{
			Mode:      mode,
			ModelName: modelFlag,
		},
	)

	res, err := planner.GeneratePlan(ctx, role)
	if err != nil {
		fmt.Fprintf(stderr, "error: generate onboarding plan: %v\n", err)
		return 1
	}

	var planOutput string
	switch format {
	case "json":
		encoded, err := json.MarshalIndent(res.Plan, "", "  ")
		if err != nil {
			fmt.Fprintf(stderr, "error: encode onboarding plan as JSON: %v\n", err)
			return 1
		}
		planOutput = string(encoded) + "\n"
	case "markdown":
		planOutput = FormatPlanMarkdown(res.Plan)
	}

	if err := writeFull(stdout, planOutput); err != nil {
		fmt.Fprintf(stderr, "error: write onboarding plan: %v\n", err)
		return 1
	}

	if !publishFlag {
		return 0
	}

	if deps.publishFn == nil {
		fmt.Fprintln(stderr, "error: publish gate is not configured; cannot execute HR approval publish flow")
		return 1
	}

	if err := deps.publishFn(ctx, res.Plan, approver, stdin, stdout, stderr); err != nil {
		fmt.Fprintf(stderr, "error: publish onboarding plan: %v\n", err)
		return 1
	}
	return 0
}

func printCLIUsage(w io.Writer, fs *flag.FlagSet) {
	fmt.Fprintln(w, "Usage: employee-onboarding-agent --role <role> --location <location> --start-date <YYYY-MM-DD> [options]")
	fmt.Fprintln(w)
	fmt.Fprintln(w, "Generate a text-only, policy-grounded employee onboarding plan with zero external writes by default.")
	fmt.Fprintln(w, DefaultNonHRSystemNotice)
	fmt.Fprintln(w)
	fmt.Fprintln(w, "Options:")
	fs.SetOutput(w)
	fs.PrintDefaults()
	fs.SetOutput(io.Discard)
	fmt.Fprintln(w)
	fmt.Fprintln(w, "Examples:")
	fmt.Fprintln(w, "  employee-onboarding-agent --role \"backend engineer\" --location remote --start-date 2026-06-01")
	fmt.Fprintln(w, "  employee-onboarding-agent --role sales --location onsite --start-date 2026-06-01 --format json")
	fmt.Fprintln(w, "  employee-onboarding-agent --role \"backend engineer\" --location remote --start-date 2026-06-01 --mode live --model gemini-flash-latest")
	fmt.Fprintln(w, "  employee-onboarding-agent --role \"backend engineer\" --location remote --start-date 2026-06-01 --publish --approve-hr hr-lead@example.com")
}
