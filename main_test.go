package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"iter"
	"strings"
	"testing"

	"github.com/GhandyP/employee-onboarding-agent/adapters"
	"google.golang.org/adk/v2/model"
	"google.golang.org/genai"
)

func mustLoadHandbookStore(t *testing.T) *adapters.HandbookPolicyStore {
	t.Helper()
	store, err := adapters.NewHandbookPolicyStoreFromFile("testdata/handbook.md")
	if err != nil {
		t.Fatalf("load testdata/handbook.md: %v", err)
	}
	return store
}

func TestPlannerRoleAndLocationDifferences(t *testing.T) {
	store := mustLoadHandbookStore(t)
	identity := &adapters.StaticIdentityAdapter{}

	tests := []struct {
		name               string
		role               EmployeeRole
		wantStepPolicyIDs  []string
		forbidPolicyIDs    []string
		wantAckPolicyIDs   []string
		wantOutdatedIDs    []string
		wantPlanOwner      string
		wantSessionSubstrs []string
	}{
		{
			name: "remote backend engineer gets engineering and remote policies",
			role: EmployeeRole{
				Role:      "backend engineer",
				Location:  "remote",
				StartDate: "2026-06-01",
			},
			wantStepPolicyIDs:  []string{"POL-SEC-001", "POL-ENG-002", "POL-REM-001", "POL-ONB-004", "GUIDE-ENG-001", "POL-HR-005"},
			forbidPolicyIDs:    []string{"POL-COM-003", "POL-ONS-001"},
			wantAckPolicyIDs:   []string{"POL-SEC-001", "POL-ENG-002"},
			wantOutdatedIDs:    []string{"POL-REM-000", "POL-ENG-001"},
			wantPlanOwner:      "Platform Engineering",
			wantSessionSubstrs: []string{"onboarding:backend-engineer:remote", "2026-06-01"},
		},
		{
			name: "onsite backend engineer gets onsite policy instead of remote policy",
			role: EmployeeRole{
				Role:      "backend engineer",
				Location:  "onsite",
				StartDate: "2026-06-15",
			},
			wantStepPolicyIDs:  []string{"POL-SEC-001", "POL-ENG-002", "POL-ONS-001", "POL-ONB-004", "GUIDE-ENG-001", "POL-HR-005"},
			forbidPolicyIDs:    []string{"POL-COM-003", "POL-REM-001"},
			wantAckPolicyIDs:   []string{"POL-SEC-001", "POL-ENG-002"},
			wantOutdatedIDs:    []string{"POL-REM-000", "POL-ENG-001"},
			wantPlanOwner:      "Platform Engineering",
			wantSessionSubstrs: []string{"onboarding:backend-engineer:onsite", "2026-06-15"},
		},
		{
			name: "remote sales gets CRM policy and excludes engineering policies",
			role: EmployeeRole{
				Role:      "sales",
				Location:  "remote",
				StartDate: "2026-07-01",
			},
			wantStepPolicyIDs:  []string{"POL-SEC-001", "POL-COM-003", "POL-REM-001", "POL-ONB-004", "POL-HR-005"},
			forbidPolicyIDs:    []string{"POL-ENG-002", "GUIDE-ENG-001", "POL-ONS-001"},
			wantAckPolicyIDs:   []string{"POL-SEC-001", "POL-COM-003"},
			wantOutdatedIDs:    []string{"POL-REM-000"},
			wantPlanOwner:      "Revenue Operations",
			wantSessionSubstrs: []string{"onboarding:sales:remote", "2026-07-01"},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			planner := NewOnboardingPlanner(store, identity, ADKConfig{Mode: ModeOffline})
			res, err := planner.GeneratePlan(context.Background(), tt.role)
			if err != nil {
				t.Fatalf("GeneratePlan() unexpected error: %v", err)
			}

			if !containsString(res.ToolCalls, "retrieve_approved_policies") {
				t.Errorf("ToolCalls = %v, want retrieve_approved_policies", res.ToolCalls)
			}
			for _, sub := range tt.wantSessionSubstrs {
				if !strings.Contains(res.SessionID, sub) {
					t.Errorf("SessionID = %q, want substring %q", res.SessionID, sub)
				}
			}
			if res.UserID == "" {
				t.Error("UserID must not be empty")
			}

			plan := res.Plan
			if plan.Owner != tt.wantPlanOwner {
				t.Errorf("plan.Owner = %q, want %q", plan.Owner, tt.wantPlanOwner)
			}
			if !plan.HRReviewRequired {
				t.Error("plan.HRReviewRequired = false, want true")
			}
			if plan.Notice != DefaultNonHRSystemNotice {
				t.Errorf("plan.Notice = %q, want %q", plan.Notice, DefaultNonHRSystemNotice)
			}

			stepPolicyIDs := make(map[string]OnboardingStep, len(plan.Steps))
			for _, s := range plan.Steps {
				stepPolicyIDs[s.PolicyID] = s
			}
			for _, wantID := range tt.wantStepPolicyIDs {
				if _, ok := stepPolicyIDs[wantID]; !ok {
					t.Errorf("expected step for policy %q, got steps for %v", wantID, mapKeys(stepPolicyIDs))
				}
			}
			for _, forbidID := range tt.forbidPolicyIDs {
				if _, ok := stepPolicyIDs[forbidID]; ok {
					t.Errorf("unexpected step for forbidden policy %q", forbidID)
				}
			}

			linkByID := make(map[string]PolicyRef, len(plan.Links))
			for _, l := range plan.Links {
				linkByID[l.ID] = l
			}
			for _, outID := range tt.wantOutdatedIDs {
				ref, ok := linkByID[outID]
				if !ok {
					t.Errorf("expected outdated policy %q in plan.Links", outID)
					continue
				}
				if ref.Status != PolicyStatusOutdated && ref.Status != PolicyStatusSuperseded {
					t.Errorf("policy %q status = %q, want outdated or superseded", outID, ref.Status)
				}
			}

			ackByPolicyID := make(map[string]Acknowledgement, len(plan.Acknowledgements))
			for _, a := range plan.Acknowledgements {
				ackByPolicyID[a.PolicyID] = a
				if a.Acknowledged {
					t.Errorf("acknowledgement %q must start unacknowledged before HR publishing", a.ID)
				}
			}
			for _, wantAckID := range tt.wantAckPolicyIDs {
				if _, ok := ackByPolicyID[wantAckID]; !ok {
					t.Errorf("expected acknowledgement for policy %q", wantAckID)
				}
			}
		})
	}
}

func TestPlannerDiagnosticsAndSafetyInvariants(t *testing.T) {
	store := mustLoadHandbookStore(t)
	identity := &adapters.StaticIdentityAdapter{}

	t.Run("missing owner, missing due date, outdated policies, internal guidance, and HR redaction", func(t *testing.T) {
		planner := NewOnboardingPlanner(store, identity, ADKConfig{Mode: ModeOffline})
		res, err := planner.GeneratePlan(context.Background(), EmployeeRole{
			Role:      "backend engineer",
			Location:  "remote",
			StartDate: "2026-06-01",
		})
		if err != nil {
			t.Fatalf("GeneratePlan() error = %v", err)
		}

		plan := res.Plan

		var foundBuddyStep, foundGuideStep, foundSecStep bool
		for _, step := range plan.Steps {
			switch step.PolicyID {
			case "POL-ONB-004":
				foundBuddyStep = true
				if step.Owner != "" {
					t.Errorf("POL-ONB-004 Owner = %q, want empty so missing owner remains visible", step.Owner)
				}
				if step.DueDate != "" {
					t.Errorf("POL-ONB-004 DueDate = %q, want empty so missing due date remains visible", step.DueDate)
				}
				if len(step.Warnings) < 2 {
					t.Errorf("POL-ONB-004 Warnings = %v, want warnings for missing owner and missing due date", step.Warnings)
				}
			case "GUIDE-ENG-001":
				foundGuideStep = true
				if !step.InternalGuidance {
					t.Error("GUIDE-ENG-001 InternalGuidance = false, want true")
				}
				if step.SourceType != SourceTypeInternalGuidance {
					t.Errorf("GUIDE-ENG-001 SourceType = %q, want %q", step.SourceType, SourceTypeInternalGuidance)
				}
				if step.DueDate != "2026-06-04" {
					t.Errorf("GUIDE-ENG-001 DueDate = %q, want 2026-06-04", step.DueDate)
				}
			case "POL-SEC-001":
				foundSecStep = true
				if step.DueDate != "2026-06-04" {
					t.Errorf("POL-SEC-001 DueDate = %q, want 2026-06-04", step.DueDate)
				}
				if step.SourceType != SourceTypePolicy || step.InternalGuidance {
					t.Errorf("POL-SEC-001 should be classified as published policy, got sourceType=%q internalGuidance=%v", step.SourceType, step.InternalGuidance)
				}
			}
		}
		if !foundBuddyStep || !foundGuideStep || !foundSecStep {
			t.Fatalf("missing expected steps: buddy=%v guide=%v sec=%v", foundBuddyStep, foundGuideStep, foundSecStep)
		}

		diagCodes := make(map[string]bool)
		for _, d := range plan.Diagnostics {
			diagCodes[d.Code] = true
		}
		for _, wantCode := range []string{
			DiagMissingOwner,
			DiagMissingDueDate,
			DiagOutdatedPolicy,
			DiagInternalGuidance,
			DiagRedactedSensitive,
		} {
			if !diagCodes[wantCode] {
				t.Errorf("expected diagnostic code %q in plan.Diagnostics, got %+v", wantCode, plan.Diagnostics)
			}
		}

		// Verify zero sensitive HR secrets leak into serialized JSON or Markdown outputs.
		rawJSON, err := json.Marshal(plan)
		if err != nil {
			t.Fatalf("marshal plan: %v", err)
		}
		rendered := string(rawJSON) + "\n" + FormatPlanMarkdown(plan)
		forbiddenSecrets := []string{
			"123-45-6789",
			"$185,000",
			"HIPAA",
			"021000021",
			"9876543210",
		}
		for _, secret := range forbiddenSecrets {
			if strings.Contains(rendered, secret) {
				t.Errorf("sensitive HR secret %q leaked into plan output", secret)
			}
		}
	})

	t.Run("invalid role fails before session execution", func(t *testing.T) {
		planner := NewOnboardingPlanner(store, identity, ADKConfig{Mode: ModeOffline})
		_, err := planner.GeneratePlan(context.Background(), EmployeeRole{
			Role:      "",
			Location:  "remote",
			StartDate: "not-a-date",
		})
		if err == nil {
			t.Fatal("expected validation error for invalid EmployeeRole")
		}
	})

	t.Run("strips markdown JSON code fences from live-style LLM output and enforces normalization", func(t *testing.T) {
		fencedModel := &fencedPlannerModel{}

		planner := NewOnboardingPlanner(store, identity, ADKConfig{
			Mode:         ModeOffline,
			OfflineModel: fencedModel,
		})
		role := EmployeeRole{Role: "backend engineer", Location: "remote", StartDate: "2026-08-01"}
		res, err := planner.GeneratePlan(context.Background(), role)
		if err != nil {
			t.Fatalf("GeneratePlan() with fenced JSON error = %v", err)
		}
		if res.Plan.Employee != role {
			t.Errorf("plan.Employee = %+v, want %+v", res.Plan.Employee, role)
		}
		if res.Plan.Owner != "Platform Engineering" {
			t.Errorf("plan.Owner = %q, want Platform Engineering fallback", res.Plan.Owner)
		}
		if !res.Plan.HRReviewRequired {
			t.Error("expected HRReviewRequired enforced to true")
		}
		if res.Plan.Notice != DefaultNonHRSystemNotice {
			t.Errorf("plan.Notice = %q, want default non-HR notice", res.Plan.Notice)
		}
		if len(res.Plan.Steps) != 1 || !res.Plan.Steps[0].InternalGuidance {
			t.Errorf("expected step without policy URL normalized to internal guidance: %+v", res.Plan.Steps)
		}
	})
}

func TestFormatPlanMarkdown(t *testing.T) {
	plan := OnboardingPlan{
		Employee: EmployeeRole{
			Role:      "backend engineer",
			Location:  "remote",
			StartDate: "2026-06-01",
		},
		Owner: "Platform Engineering",
		Steps: []OnboardingStep{
			{
				ID:            "STEP-01",
				Title:         "Information Security & Code of Conduct",
				Description:   "Enable hardware MFA and complete security training.",
				Owner:         "Security & Compliance",
				DueDate:       "2026-06-04",
				SourceType:    SourceTypePolicy,
				PolicyID:      "POL-SEC-001",
				PolicyURL:     "https://policies.example.com/security/code-of-conduct-v2.4",
				PolicyVersion: "v2.4",
			},
			{
				ID:            "STEP-02",
				Title:         "Team Buddy & Architecture Walkthrough",
				Description:   "Meet your onboarding buddy.",
				Owner:         "",
				DueDate:       "",
				SourceType:    SourceTypePolicy,
				PolicyID:      "POL-ONB-004",
				PolicyURL:     "https://policies.example.com/onboarding/team-buddy-walkthrough-v1.1",
				PolicyVersion: "v1.1",
			},
			{
				ID:               "STEP-03",
				Title:            "First-Week Local Dev Setup Tips",
				Description:      "Bootstrap Go toolchain.",
				Owner:            "Developer Experience",
				DueDate:          "2026-06-04",
				SourceType:       SourceTypeInternalGuidance,
				PolicyID:         "GUIDE-ENG-001",
				PolicyVersion:    "v1.0",
				InternalGuidance: true,
			},
		},
		Links: []PolicyRef{
			{
				ID:      "POL-SEC-001",
				Title:   "Information Security & Code of Conduct",
				Version: "v2.4",
				Status:  PolicyStatusCurrent,
				URL:     "https://policies.example.com/security/code-of-conduct-v2.4",
				Owner:   "Security & Compliance",
			},
			{
				ID:           "POL-REM-000",
				Title:        "Legacy Corporate VPN Setup Guide",
				Version:      "v1.0",
				Status:       PolicyStatusSuperseded,
				URL:          "https://policies.example.com/archive/legacy-vpn-v1.0",
				SupersededBy: "POL-REM-001",
				Owner:        "IT Infrastructure",
			},
		},
		Acknowledgements: []Acknowledgement{
			{
				ID:           "ACK-POL-SEC-001",
				Title:        "Information Security & Code of Conduct",
				PolicyID:     "POL-SEC-001",
				Owner:        "Security & Compliance",
				DueDate:      "2026-06-04",
				Required:     true,
				Acknowledged: false,
			},
		},
		Diagnostics: []PlanDiagnostic{
			{
				Code:     DiagRedactedSensitive,
				Severity: "info",
				Target:   "policy_retrieval",
				Message:  "Redacted sensitive HR items.",
			},
		},
	}
	NormalizeAndDiagnose(&plan)

	md := FormatPlanMarkdown(plan)
	wantSubstrings := []string{
		"backend engineer",
		"remote",
		"2026-06-01",
		"Platform Engineering",
		DefaultNonHRSystemNotice,
		DiagMissingOwner,
		DiagMissingDueDate,
		DiagOutdatedPolicy,
		DiagInternalGuidance,
		DiagRedactedSensitive,
		"[MISSING OWNER]",
		"[MISSING DUE DATE]",
		"POL-SEC-001",
		"v2.4",
		"https://policies.example.com/security/code-of-conduct-v2.4",
		"[Internal Guidance]",
		"POL-REM-000",
		"POL-REM-001",
		"ACK-POL-SEC-001",
		"HR Review Required: yes",
	}

	for _, want := range wantSubstrings {
		if !strings.Contains(md, want) {
			t.Errorf("FormatPlanMarkdown() missing expected substring %q\nOutput:\n%s", want, md)
		}
	}
}

func TestCLI(t *testing.T) {
	tests := []struct {
		name               string
		args               []string
		publishErr         error
		nilPublishFn       bool
		wantExit           int
		wantPublishCalled  bool
		wantApprover       string
		wantStdoutSubstrs  []string
		wantEmptyStdout    bool
		wantStderrSubstrs  []string
		wantEmptyStderr    bool
		checkValidJSONPlan bool
	}{
		{
			name:              "help flag prints usage to stdout and exits 0",
			args:              []string{"--help"},
			wantExit:          0,
			wantPublishCalled: false,
			wantStdoutSubstrs: []string{"Usage:", "--role", "--location", "--start-date", "--publish"},
			wantEmptyStderr:   true,
		},
		{
			name:               "json output round-trips valid OnboardingPlan with zero side effects",
			args:               []string{"--role", "backend engineer", "--location", "remote", "--start-date", "2026-06-01", "--format", "json"},
			wantExit:           0,
			wantPublishCalled:  false,
			wantEmptyStderr:    true,
			checkValidJSONPlan: true,
		},
		{
			name:              "markdown output renders readable plan with zero side effects",
			args:              []string{"--role", "sales", "--location", "onsite", "--start-date", "2026-06-01", "--format", "markdown"},
			wantExit:          0,
			wantPublishCalled: false,
			wantStdoutSubstrs: []string{"sales", "onsite", "POL-COM-003", "POL-ONS-001", "[MISSING OWNER]", "[MISSING DUE DATE]", DefaultNonHRSystemNotice, "HR Review Required: yes"},
			wantEmptyStderr:   true,
		},
		{
			name:              "missing required flags exits 2 with clean stdout/stderr separation",
			args:              []string{"--role", "backend engineer"},
			wantExit:          2,
			wantPublishCalled: false,
			wantEmptyStdout:   true,
			wantStderrSubstrs: []string{"location", "startDate"},
		},
		{
			name:              "invalid start-date exits 2",
			args:              []string{"--role", "backend engineer", "--location", "remote", "--start-date", "06/01/2026"},
			wantExit:          2,
			wantPublishCalled: false,
			wantEmptyStdout:   true,
			wantStderrSubstrs: []string{"startDate"},
		},
		{
			name:              "invalid format exits 2",
			args:              []string{"--role", "backend engineer", "--location", "remote", "--start-date", "2026-06-01", "--format", "yaml"},
			wantExit:          2,
			wantPublishCalled: false,
			wantEmptyStdout:   true,
			wantStderrSubstrs: []string{"format"},
		},
		{
			name:              "invalid mode exits 2",
			args:              []string{"--role", "backend engineer", "--location", "remote", "--start-date", "2026-06-01", "--mode", "turbo"},
			wantExit:          2,
			wantPublishCalled: false,
			wantEmptyStdout:   true,
			wantStderrSubstrs: []string{"mode"},
		},
		{
			name:              "approve-hr without publish exits 2",
			args:              []string{"--role", "backend engineer", "--location", "remote", "--start-date", "2026-06-01", "--approve-hr", "hr-lead@acme.com"},
			wantExit:          2,
			wantPublishCalled: false,
			wantEmptyStdout:   true,
			wantStderrSubstrs: []string{"--approve-hr", "--publish"},
		},
		{
			name:              "missing handbook file exits 1",
			args:              []string{"--role", "backend engineer", "--location", "remote", "--start-date", "2026-06-01", "--handbook", "testdata/does-not-exist.md"},
			wantExit:          1,
			wantPublishCalled: false,
			wantEmptyStdout:   true,
			wantStderrSubstrs: []string{"handbook"},
		},
		{
			name:              "publish without wired publishFn exits 1",
			args:              []string{"--role", "backend engineer", "--location", "remote", "--start-date", "2026-06-01", "--publish"},
			nilPublishFn:      true,
			wantExit:          1,
			wantPublishCalled: false,
			wantStdoutSubstrs: []string{"HR Review Required: yes"},
			wantStderrSubstrs: []string{"publish"},
		},
		{
			name:              "publish invokes publishFn with approver and exits 0",
			args:              []string{"--role", "backend engineer", "--location", "remote", "--start-date", "2026-06-01", "--publish", "--approve-hr", "hr-reviewer@acme.com"},
			wantExit:          0,
			wantPublishCalled: true,
			wantApprover:      "hr-reviewer@acme.com",
			wantStdoutSubstrs: []string{"POL-ENG-002", "HR Review Required: yes"},
			wantEmptyStderr:   true,
		},
		{
			name:              "publish propagates publishFn error and exits 1",
			args:              []string{"--role", "backend engineer", "--location", "remote", "--start-date", "2026-06-01", "--publish"},
			publishErr:        errors.New("HR approval rejected"),
			wantExit:          1,
			wantPublishCalled: true,
			wantStdoutSubstrs: []string{"HR Review Required: yes"},
			wantStderrSubstrs: []string{"HR approval rejected"},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var stdout, stderr bytes.Buffer
			publishCalled := false
			gotApprover := ""
			var gotPlan OnboardingPlan

			var deps cliDeps
			if !tt.nilPublishFn {
				deps.publishFn = func(_ context.Context, plan OnboardingPlan, approver string, _ io.Reader, _, _ io.Writer) error {
					publishCalled = true
					gotApprover = approver
					gotPlan = plan
					return tt.publishErr
				}
			}

			exitCode := runCLI(context.Background(), tt.args, strings.NewReader(""), &stdout, &stderr, deps)
			if exitCode != tt.wantExit {
				t.Fatalf("runCLI() exit = %d, want %d\nstdout:\n%s\nstderr:\n%s", exitCode, tt.wantExit, stdout.String(), stderr.String())
			}

			if publishCalled != tt.wantPublishCalled {
				t.Errorf("publishCalled = %v, want %v", publishCalled, tt.wantPublishCalled)
			}
			if tt.wantPublishCalled {
				if gotApprover != tt.wantApprover {
					t.Errorf("approver = %q, want %q", gotApprover, tt.wantApprover)
				}
				if len(gotPlan.Steps) == 0 {
					t.Error("expected non-empty plan passed to publishFn")
				}
			}

			if tt.wantEmptyStdout && stdout.Len() != 0 {
				t.Errorf("expected empty stdout, got:\n%s", stdout.String())
			}
			for _, sub := range tt.wantStdoutSubstrs {
				if !strings.Contains(stdout.String(), sub) {
					t.Errorf("stdout missing %q\nstdout:\n%s", sub, stdout.String())
				}
			}

			if tt.wantEmptyStderr && stderr.Len() != 0 {
				t.Errorf("expected empty stderr, got:\n%s", stderr.String())
			}
			for _, sub := range tt.wantStderrSubstrs {
				if !strings.Contains(stderr.String(), sub) {
					t.Errorf("stderr missing %q\nstderr:\n%s", sub, stderr.String())
				}
			}

			if tt.checkValidJSONPlan {
				var parsed OnboardingPlan
				if err := json.Unmarshal(stdout.Bytes(), &parsed); err != nil {
					t.Fatalf("stdout is not valid OnboardingPlan JSON: %v\nstdout:\n%s", err, stdout.String())
				}
				if parsed.Employee.Role != "backend engineer" || parsed.Employee.Location != "remote" {
					t.Errorf("unexpected parsed employee: %+v", parsed.Employee)
				}
				if !parsed.HRReviewRequired {
					t.Error("expected hrReviewRequired=true in JSON output")
				}
				if len(parsed.Steps) == 0 {
					t.Error("expected non-empty steps in JSON output")
				}
			}
		})
	}
}

type fencedPlannerModel struct{}

func (m *fencedPlannerModel) Name() string { return "mock-fenced-llm" }

func (m *fencedPlannerModel) Capabilities() model.Capabilities {
	return model.Capabilities{AcceptsOutputSchemaAndTools: true}
}

func (m *fencedPlannerModel) GenerateContent(_ context.Context, req *model.LLMRequest, _ bool) iter.Seq2[*model.LLMResponse, error] {
	return func(yield func(*model.LLMResponse, error) bool) {
		if findFunctionResponse(req, retrievePoliciesToolName) == nil {
			yield(&model.LLMResponse{Content: &genai.Content{Role: genai.RoleModel, Parts: []*genai.Part{{FunctionCall: &genai.FunctionCall{ID: "fenced-call", Name: retrievePoliciesToolName, Args: map[string]any{"role": "backend engineer", "location": "remote", "includeOutdated": true}}}}}, TurnComplete: true}, nil)
			return
		}
		const payload = "```json\n" + `{
					"employee": {"role": "wrong", "location": "wrong", "startDate": "2020-01-01"},
					"owner": "",
					"steps": [
						{
							"id": "STEP-01",
							"title": "Team Intro",
							"description": "Meet your team.",
							"owner": "",
							"dueDate": "",
							"sourceType": "policy",
							"internalGuidance": false
						}
					],
					"links": [],
					"acknowledgements": [],
					"hrReviewRequired": false,
					"notice": ""
				}` + "\n```"
		yield(&model.LLMResponse{Content: genai.NewContentFromText(payload, genai.RoleModel), TurnComplete: true}, nil)
	}
}

func containsString(items []string, target string) bool {
	for _, item := range items {
		if item == target {
			return true
		}
	}
	return false
}

func mapKeys(m map[string]OnboardingStep) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	return keys
}
