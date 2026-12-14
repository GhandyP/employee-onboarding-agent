package main

import (
	"context"
	"fmt"
	"log"
	"os"
	"strings"
)

func main() {
	prompt := strings.Join(os.Args[1:], " ")
	if strings.TrimSpace(prompt) == "" {
		prompt = "Create a first-week onboarding checklist for a backend engineer using only the supplied handbook excerpt."
	}

	mode := ModeOffline
	if strings.TrimSpace(os.Getenv("GOOGLE_API_KEY")) != "" {
		mode = ModeLive
	}

	res, err := RunADKSession(
		context.Background(),
		ADKConfig{
			AppName:     "employee_onboarding_agent",
			AgentName:   "case_55_employee_onboarding",
			Description: "A standalone ADK Go onboarding agent.",
			Instruction: "Create a first-week onboarding checklist from the role and handbook text supplied by the user. Link to supplied sections and flag missing policy evidence.",
			Mode:        mode,
		},
		"new-employee",
		"",
		nil,
		prompt,
	)
	if err != nil {
		log.Fatal(err)
	}
	fmt.Println(res.Text)
}
