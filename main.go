package main

import (
	"context"
	"log"
	"os"

	"github.com/GhandyP/adk-go-enterprise-cookbook/internal/adkhelper"
)

func main() {
	if err := adkhelper.Run(
		context.Background(),
		os.Args[1:],
		"case_55_employee_onboarding",
		"A text-only starting point for new-employee onboarding.",
		"Create a first-week onboarding checklist from the role and handbook text supplied by the user. Link to supplied sections and flag missing policy evidence.",
	); err != nil {
		log.Fatal(err)
	}
}
