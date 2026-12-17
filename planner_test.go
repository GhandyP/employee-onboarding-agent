package main

import (
	"context"
	"encoding/json"
	"iter"
	"strings"
	"testing"

	"github.com/GhandyP/employee-onboarding-agent/adapters"
	"google.golang.org/adk/v2/model"
	"google.golang.org/genai"
)

type scriptedPlanner struct {
	offlinePlannerModel
	scenario string
}

func (m *scriptedPlanner) GenerateContent(_ context.Context, req *model.LLMRequest, _ bool) iter.Seq2[*model.LLMResponse, error] {
	return func(yield func(*model.LLMResponse, error) bool) {
		if m.scenario != "skip" && findFunctionResponse(req, retrievePoliciesToolName) == nil {
			yield(&model.LLMResponse{Content: &genai.Content{Role: genai.RoleModel, Parts: []*genai.Part{{FunctionCall: &genai.FunctionCall{Name: retrievePoliciesToolName, ID: "test", Args: map[string]any{"role": "sales", "location": "onsite", "includeOutdated": true}}}}}, TurnComplete: true}, nil)
			return
		}
		plan := OnboardingPlan{
			Steps: []OnboardingStep{{Title: "Welcome", InternalGuidance: true, SourceType: SourceTypeInternalGuidance}},
		}
		switch m.scenario {
		case "invent":
			plan.Steps = []OnboardingStep{{SourceType: SourceTypePolicy, PolicyID: "POL-SEC-001", PolicyVersion: "fake", PolicyURL: "https://invalid.example"}}
		case "sensitive":
			plan.Steps[0].Title = "123-45-6789"
		case "stale":
			plan.Steps = []OnboardingStep{{SourceType: SourceTypePolicy, PolicyID: "POL-REM-000", PolicyVersion: "v1.0", PolicyURL: "https://policies.example.com/archive/legacy-vpn-v1.0"}}
		case "forgedversion":
			plan.Steps = []OnboardingStep{{SourceType: SourceTypePolicy, PolicyID: "POL-SEC-001", PolicyVersion: "v9.9", PolicyURL: "https://policies.example.com/security/code-of-conduct-v2.4"}}
		case "forgedurl":
			plan.Steps = []OnboardingStep{{SourceType: SourceTypePolicy, PolicyID: "POL-SEC-001", PolicyVersion: "v2.4", PolicyURL: "https://invalid.example"}}
		case "forgedlink":
			plan.Links = []PolicyRef{{ID: "POL-FAKE-999", Title: "Forged", Version: "v9", Status: PolicyStatusCurrent, URL: "https://invalid.example"}}
		case "omitted":
			plan.Steps = []OnboardingStep{
				{
					Title:         "Information Security & Code of Conduct",
					Description:   "Complete security onboarding.",
					Owner:         "Security & Compliance",
					DueDate:       "2026-06-04",
					SourceType:    SourceTypePolicy,
					PolicyID:      "POL-SEC-001",
					PolicyVersion: "v2.4",
					PolicyURL:     "https://policies.example.com/security/code-of-conduct-v2.4",
				},
				{
					Title:            "Welcome",
					SourceType:       SourceTypeInternalGuidance,
					InternalGuidance: true,
				},
			}
		}
		b, _ := json.Marshal(plan)
		yield(&model.LLMResponse{Content: genai.NewContentFromText(string(b), genai.RoleModel), TurnComplete: true}, nil)
	}
}
func TestPlannerTrustBoundary(t *testing.T) {
	for _, scenario := range []string{"skip", "invent", "sensitive", "scope", "input", "stale", "forgedversion", "forgedurl", "forgedlink"} {
		t.Run(scenario, func(t *testing.T) {
			role := EmployeeRole{Role: "backend engineer", Location: "remote", StartDate: "2026-03-02"}
			if scenario == "input" {
				role.Role = "123-45-6789"
			}
			p := NewOnboardingPlanner(mustLoadHandbookStore(t), &adapters.StaticIdentityAdapter{}, ADKConfig{OfflineModel: &scriptedPlanner{scenario: scenario}})
			res, err := p.GeneratePlan(t.Context(), role)
			if scenario == "scope" {
				if err != nil {
					t.Fatal(err)
				}
				foundRemote := false
				for _, link := range res.Plan.Links {
					if link.ID == "POL-REM-001" {
						foundRemote = true
					}
					if link.ID == "POL-COM-003" || link.ID == "POL-ONS-001" {
						t.Fatalf("model-supplied query args leaked %s into trusted employee scope", link.ID)
					}
				}
				if !foundRemote {
					t.Fatal("missing trusted remote policy")
				}
				return
			}
			if err == nil || strings.Contains(err.Error(), "123-45-6789") || len(res.Plan.Steps) > 0 {
				t.Fatal("expected safe rejection")
			}
		})
	}
}

func TestPlannerTrustBoundaryMergesTrustedReferencesAndPreservesDiagnosticsWhenModelOmitsLinks(t *testing.T) {
	role := EmployeeRole{Role: "backend engineer", Location: "remote", StartDate: "2026-03-02"}
	p := NewOnboardingPlanner(mustLoadHandbookStore(t), &adapters.StaticIdentityAdapter{}, ADKConfig{OfflineModel: &scriptedPlanner{scenario: "omitted"}})
	res, err := p.GeneratePlan(t.Context(), role)
	if err != nil {
		t.Fatalf("GeneratePlan() unexpected error: %v", err)
	}

	links := make(map[string]PolicyRef, len(res.Plan.Links))
	for _, link := range res.Plan.Links {
		links[link.ID] = link
	}
	for _, id := range []string{
		"POL-SEC-001", "POL-ENG-002", "POL-REM-001", "POL-ONB-004", "GUIDE-ENG-001", "POL-HR-005", "POL-REM-000", "POL-ENG-001",
	} {
		if _, ok := links[id]; !ok {
			t.Errorf("plan.Links missing trusted reference %q", id)
		}
	}
	if retired, ok := links["POL-REM-000"]; ok && retired.SupersededBy != "POL-REM-001" {
		t.Errorf("POL-REM-000 SupersededBy = %q, want POL-REM-001", retired.SupersededBy)
	}

	diagCodes := make(map[string]bool)
	for _, d := range res.Plan.Diagnostics {
		diagCodes[d.Code] = true
	}
	for _, want := range []string{
		DiagOutdatedPolicy, DiagInternalGuidance, DiagMissingOwner, DiagMissingDueDate, DiagRedactedSensitive,
	} {
		if !diagCodes[want] {
			t.Errorf("plan.Diagnostics missing %q: %+v", want, res.Plan.Diagnostics)
		}
	}
}
