package main

import (
	"encoding/json"
	"reflect"
	"strings"
	"testing"
	"time"

	"google.golang.org/adk/v2/agent/llmagent"
	"google.golang.org/genai"
)

func TestEmployeeRoleValidationAndNormalization(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name           string
		input          EmployeeRole
		wantNormalized EmployeeRole
		wantErrSubstr  string
		wantTime       time.Time
	}{
		{
			name: "valid role with clean fields",
			input: EmployeeRole{
				Role:      "Backend Engineer",
				Location:  "Remote - US",
				StartDate: "2026-05-04",
			},
			wantNormalized: EmployeeRole{
				Role:      "Backend Engineer",
				Location:  "Remote - US",
				StartDate: "2026-05-04",
			},
			wantTime: time.Date(2026, time.May, 4, 0, 0, 0, 0, time.UTC),
		},
		{
			name: "valid role trims surrounding whitespace",
			input: EmployeeRole{
				Role:      "  Staff Security Engineer \t",
				Location:  "\n Madrid, ES  ",
				StartDate: " 2024-02-29 ",
			},
			wantNormalized: EmployeeRole{
				Role:      "Staff Security Engineer",
				Location:  "Madrid, ES",
				StartDate: "2024-02-29",
			},
			wantTime: time.Date(2024, time.February, 29, 0, 0, 0, 0, time.UTC),
		},
		{
			name: "empty role fails validation",
			input: EmployeeRole{
				Role:      "   ",
				Location:  "Berlin",
				StartDate: "2026-05-04",
			},
			wantNormalized: EmployeeRole{
				Role:      "",
				Location:  "Berlin",
				StartDate: "2026-05-04",
			},
			wantErrSubstr: "role",
		},
		{
			name: "empty location fails validation",
			input: EmployeeRole{
				Role:      "Product Manager",
				Location:  "\t ",
				StartDate: "2026-05-04",
			},
			wantNormalized: EmployeeRole{
				Role:      "Product Manager",
				Location:  "",
				StartDate: "2026-05-04",
			},
			wantErrSubstr: "location",
		},
		{
			name: "empty startDate fails validation",
			input: EmployeeRole{
				Role:      "Backend Engineer",
				Location:  "London",
				StartDate: "  ",
			},
			wantNormalized: EmployeeRole{
				Role:      "Backend Engineer",
				Location:  "London",
				StartDate: "",
			},
			wantErrSubstr: "startDate",
		},
		{
			name: "slash date format fails validation",
			input: EmployeeRole{
				Role:      "Backend Engineer",
				Location:  "London",
				StartDate: "2026/05/04",
			},
			wantNormalized: EmployeeRole{
				Role:      "Backend Engineer",
				Location:  "London",
				StartDate: "2026/05/04",
			},
			wantErrSubstr: "YYYY-MM-DD",
		},
		{
			name: "non-existent calendar date fails validation",
			input: EmployeeRole{
				Role:      "Backend Engineer",
				Location:  "London",
				StartDate: "2026-02-30",
			},
			wantNormalized: EmployeeRole{
				Role:      "Backend Engineer",
				Location:  "London",
				StartDate: "2026-02-30",
			},
			wantErrSubstr: "startDate",
		},
		{
			name: "single-digit month fails strict ISO date validation",
			input: EmployeeRole{
				Role:      "Backend Engineer",
				Location:  "London",
				StartDate: "2026-5-04",
			},
			wantNormalized: EmployeeRole{
				Role:      "Backend Engineer",
				Location:  "London",
				StartDate: "2026-5-04",
			},
			wantErrSubstr: "YYYY-MM-DD",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			gotNorm := tt.input.Normalized()
			if gotNorm != tt.wantNormalized {
				t.Fatalf("Normalized() = %+v, want %+v", gotNorm, tt.wantNormalized)
			}

			err := tt.input.Validate()
			if tt.wantErrSubstr != "" {
				if err == nil {
					t.Fatalf("Validate() = nil, want error containing %q", tt.wantErrSubstr)
				}
				if !strings.Contains(strings.ToLower(err.Error()), strings.ToLower(tt.wantErrSubstr)) {
					t.Fatalf("Validate() error = %q, want substring %q", err.Error(), tt.wantErrSubstr)
				}
				if strings.Contains(strings.ToLower(tt.wantErrSubstr), "startdate") || strings.Contains(tt.wantErrSubstr, "YYYY-MM-DD") {
					if _, timeErr := tt.input.StartTime(); timeErr == nil {
						t.Fatalf("StartTime() = nil error for invalid startDate %q, want error", tt.input.StartDate)
					}
				}
				return
			}

			if err != nil {
				t.Fatalf("Validate() unexpected error: %v", err)
			}
			gotTime, err := tt.input.StartTime()
			if err != nil {
				t.Fatalf("StartTime() unexpected error: %v", err)
			}
			if !gotTime.Equal(tt.wantTime) {
				t.Fatalf("StartTime() = %v, want %v", gotTime, tt.wantTime)
			}
		})
	}
}

func TestOnboardingPlanJSONRoundTrip(t *testing.T) {
	t.Parallel()

	original := OnboardingPlan{
		Employee: EmployeeRole{
			Role:      "Backend Engineer",
			Location:  "Remote - EU",
			StartDate: "2026-06-01",
		},
		Owner: "People Operations",
		Steps: []OnboardingStep{
			{
				ID:               "step-1",
				Title:            "Configure SSO and hardware security key",
				Description:      "Complete workstation enrollment and MFA registration.",
				Owner:            "IT Security",
				DueDate:          "2026-06-02",
				SourceType:       SourceTypePolicy,
				PolicyID:         "POL-SEC-01",
				PolicyURL:        "https://handbook.internal/policies/sec-01",
				PolicyVersion:    "v2.1",
				InternalGuidance: false,
			},
			{
				ID:               "step-2",
				Title:            "Schedule team coffee chat",
				Description:      "Meet peer engineers on the platform team.",
				Owner:            "Engineering Manager",
				DueDate:          "2026-06-05",
				SourceType:       SourceTypeInternalGuidance,
				InternalGuidance: true,
				Warnings:         []string{"Internal guidance item without published policy URL."},
			},
		},
		Links: []PolicyRef{
			{
				ID:      "POL-SEC-01",
				Title:   "Endpoint Security Policy",
				Version: "v2.1",
				Status:  PolicyStatusCurrent,
				URL:     "https://handbook.internal/policies/sec-01",
				Owner:   "Security Team",
			},
			{
				ID:           "POL-VPN-00",
				Title:        "Legacy VPN Guide",
				Version:      "v1.0",
				Status:       PolicyStatusSuperseded,
				URL:          "https://handbook.internal/policies/vpn-00",
				SupersededBy: "POL-SEC-01",
			},
		},
		Acknowledgements: []Acknowledgement{
			{
				ID:           "ack-1",
				Title:        "Acceptable Use Policy Acknowledgement",
				PolicyID:     "POL-SEC-01",
				Owner:        "People Operations",
				DueDate:      "2026-06-05",
				Required:     true,
				Acknowledged: false,
			},
		},
		Diagnostics: []PlanDiagnostic{
			{
				Code:     DiagInternalGuidance,
				Severity: "info",
				Target:   "step-2",
				Message:  "Step uses internal guidance.",
			},
		},
		HRReviewRequired: true,
		Notice:           DefaultNonHRSystemNotice,
	}

	raw, err := json.Marshal(original)
	if err != nil {
		t.Fatalf("json.Marshal() error = %v", err)
	}

	var rawMap map[string]any
	if err := json.Unmarshal(raw, &rawMap); err != nil {
		t.Fatalf("json.Unmarshal(map) error = %v", err)
	}

	requiredTopKeys := []string{
		"employee", "owner", "steps", "links", "acknowledgements",
		"diagnostics", "hrReviewRequired", "notice",
	}
	for _, key := range requiredTopKeys {
		if _, ok := rawMap[key]; !ok {
			t.Errorf("marshaled JSON missing top-level key %q: %s", key, string(raw))
		}
	}

	var decoded OnboardingPlan
	if err := json.Unmarshal(raw, &decoded); err != nil {
		t.Fatalf("json.Unmarshal(OnboardingPlan) error = %v", err)
	}

	if !reflect.DeepEqual(decoded, original) {
		t.Fatalf("round-trip mismatch:\ngot:  %+v\nwant: %+v", decoded, original)
	}

	// Verify omitempty behavior for optional fields.
	minimal := OnboardingPlan{
		Employee:         EmployeeRole{Role: "Analyst", Location: "NYC", StartDate: "2026-06-01"},
		Owner:            "HR Lead",
		Steps:            []OnboardingStep{{ID: "s1", Title: "Intro", Description: "Welcome", Owner: "HR", DueDate: "2026-06-01", SourceType: SourceTypeInternalGuidance, InternalGuidance: true}},
		Links:            []PolicyRef{{ID: "P1", Title: "Handbook", Version: "v1", Status: PolicyStatusCurrent, URL: "https://handbook.internal/p1"}},
		Acknowledgements: []Acknowledgement{{ID: "a1", Title: "Code of Conduct", Owner: "HR", DueDate: "2026-06-05", Required: true}},
		HRReviewRequired: true,
		Notice:           DefaultNonHRSystemNotice,
	}
	minRaw, err := json.Marshal(minimal)
	if err != nil {
		t.Fatalf("json.Marshal(minimal) error = %v", err)
	}
	var minMap map[string]any
	if err := json.Unmarshal(minRaw, &minMap); err != nil {
		t.Fatalf("json.Unmarshal(minimal map) error = %v", err)
	}
	if _, exists := minMap["diagnostics"]; exists {
		t.Errorf("expected empty diagnostics to be omitted from JSON")
	}
}

func TestOnboardingPlanGenAISchema(t *testing.T) {
	t.Parallel()

	schema := OnboardingPlanGenAISchema()
	if schema == nil {
		t.Fatal("OnboardingPlanGenAISchema() returned nil")
	}
	if schema.Type != genai.TypeObject {
		t.Fatalf("schema.Type = %q, want %q", schema.Type, genai.TypeObject)
	}

	wantProps := map[string]genai.Type{
		"employee":         genai.TypeObject,
		"owner":            genai.TypeString,
		"steps":            genai.TypeArray,
		"links":            genai.TypeArray,
		"acknowledgements": genai.TypeArray,
		"diagnostics":      genai.TypeArray,
		"hrReviewRequired": genai.TypeBoolean,
		"notice":           genai.TypeString,
	}
	for prop, wantType := range wantProps {
		got, ok := schema.Properties[prop]
		if !ok {
			t.Errorf("schema missing property %q", prop)
			continue
		}
		if got.Type != wantType {
			t.Errorf("property %q type = %q, want %q", prop, got.Type, wantType)
		}
	}

	// Validate nested schemas are populated.
	nestedChecks := []struct {
		name   string
		sub    *genai.Schema
		fields []string
	}{
		{
			name:   "employee",
			sub:    schema.Properties["employee"],
			fields: []string{"role", "location", "startDate"},
		},
		{
			name:   "steps.items",
			sub:    schema.Properties["steps"].Items,
			fields: []string{"id", "title", "description", "owner", "dueDate", "sourceType", "policyId", "policyUrl", "policyVersion", "internalGuidance", "warnings"},
		},
		{
			name:   "links.items",
			sub:    schema.Properties["links"].Items,
			fields: []string{"id", "title", "version", "status", "url", "supersededBy", "owner"},
		},
		{
			name:   "acknowledgements.items",
			sub:    schema.Properties["acknowledgements"].Items,
			fields: []string{"id", "title", "policyId", "owner", "dueDate", "required", "acknowledged"},
		},
		{
			name:   "diagnostics.items",
			sub:    schema.Properties["diagnostics"].Items,
			fields: []string{"code", "severity", "target", "message"},
		},
	}

	for _, nc := range nestedChecks {
		t.Run(nc.name, func(t *testing.T) {
			if nc.sub == nil {
				t.Fatalf("%s schema is nil", nc.name)
			}
			if nc.sub.Type != genai.TypeObject {
				t.Fatalf("%s schema type = %q, want %q", nc.name, nc.sub.Type, genai.TypeObject)
			}
			for _, f := range nc.fields {
				if _, ok := nc.sub.Properties[f]; !ok {
					t.Errorf("%s schema missing field %q", nc.name, f)
				}
			}
		})
	}

	// Ensure ADK Go v2 llmagent accepts this OutputSchema.
	ag, err := llmagent.New(llmagent.Config{
		Name:         "schema_validation_agent",
		Description:  "Validates OnboardingPlanGenAISchema with ADK Go v2.",
		Model:        &StaticOfflineModel{modelName: "test-offline"},
		OutputSchema: schema,
	})
	if err != nil {
		t.Fatalf("llmagent.New with OnboardingPlanGenAISchema failed: %v", err)
	}
	if ag == nil {
		t.Fatal("llmagent.New returned nil agent")
	}
}

func TestNormalizeAndDiagnose(t *testing.T) {
	t.Parallel()

	t.Run("nil plan does not panic", func(t *testing.T) {
		t.Parallel()
		if diags := NormalizeAndDiagnose(nil); diags != nil {
			t.Fatalf("NormalizeAndDiagnose(nil) = %v, want nil", diags)
		}
	})

	tests := []struct {
		name               string
		plan               *OnboardingPlan
		wantCodes          map[string]int
		wantNotice         string
		wantStepCount      int
		wantAckCount       int
		assertExtra        func(t *testing.T, plan *OnboardingPlan, diags []PlanDiagnostic)
	}{
		{
			name: "clean current plan sets HR review and default notice without warnings",
			plan: &OnboardingPlan{
				Employee: EmployeeRole{
					Role:      "  Backend Engineer ",
					Location:  " Remote ",
					StartDate: " 2026-07-01 ",
				},
				Owner: "People Ops",
				Steps: []OnboardingStep{
					{
						ID:            "step-1",
						Title:         "Set up workstation",
						Description:   "Install required tools.",
						Owner:         "IT Helpdesk",
						DueDate:       "2026-07-02",
						PolicyID:      "POL-IT-01",
						PolicyURL:     "https://handbook.internal/it-01",
						PolicyVersion: "v2.0",
					},
				},
				Links: []PolicyRef{
					{
						ID:      "POL-IT-01",
						Title:   "Workstation Policy",
						Version: "v2.0",
						Status:  PolicyStatusCurrent,
						URL:     "https://handbook.internal/it-01",
						Owner:   "IT Security",
					},
				},
				Acknowledgements: []Acknowledgement{
					{
						ID:       "ack-1",
						Title:    "Security Policy Acknowledgement",
						PolicyID: "POL-IT-01",
						Owner:    "People Ops",
						DueDate:  "2026-07-03",
						Required: true,
					},
				},
			},
			wantCodes:     map[string]int{},
			wantNotice:    DefaultNonHRSystemNotice,
			wantStepCount: 1,
			wantAckCount:  1,
			assertExtra: func(t *testing.T, plan *OnboardingPlan, diags []PlanDiagnostic) {
				if !plan.HRReviewRequired {
					t.Errorf("HRReviewRequired = false, want true")
				}
				if plan.Employee.Role != "Backend Engineer" || plan.Employee.Location != "Remote" || plan.Employee.StartDate != "2026-07-01" {
					t.Errorf("Employee not normalized: %+v", plan.Employee)
				}
				if plan.Steps[0].SourceType != SourceTypePolicy {
					t.Errorf("step[0].SourceType = %q, want %q", plan.Steps[0].SourceType, SourceTypePolicy)
				}
				if plan.Steps[0].InternalGuidance {
					t.Errorf("step[0].InternalGuidance = true, want false")
				}
				if len(diags) != 0 {
					t.Errorf("expected 0 diagnostics, got %+v", diags)
				}
			},
		},
		{
			name: "missing plan owner TBD preserves steps and acknowledgements",
			plan: &OnboardingPlan{
				Employee: EmployeeRole{Role: "SRE", Location: "Austin", StartDate: "2026-07-01"},
				Owner:    "tbd",
				Steps: []OnboardingStep{
					{
						ID:        "step-1",
						Title:     "Complete on-call training",
						Owner:     "UNASSIGNED",
						DueDate:   "TBD",
						PolicyURL: "https://handbook.internal/oncall",
						PolicyID:  "POL-ONCALL",
					},
				},
				Links: []PolicyRef{
					{
						ID:      "POL-ONCALL",
						Title:   "On-Call Policy",
						Version: "v1.2",
						Status:  PolicyStatusCurrent,
						URL:     "https://handbook.internal/oncall",
						Owner:   "TBD",
					},
				},
				Acknowledgements: []Acknowledgement{
					{
						ID:      "ack-1",
						Title:   "On-Call Escalation Acknowledgement",
						Owner:   "",
						DueDate: "2026-02-30",
					},
				},
				Notice: "Custom HR notice",
			},
			wantCodes: map[string]int{
				DiagMissingPlanOwner: 1,
				DiagMissingOwner:     3, // step-1, POL-ONCALL, ack-1
				DiagMissingDueDate:   2, // step-1, ack-1
			},
			wantNotice:    "Custom HR notice",
			wantStepCount: 1,
			wantAckCount:  1,
			assertExtra: func(t *testing.T, plan *OnboardingPlan, diags []PlanDiagnostic) {
				if len(plan.Steps[0].Warnings) < 2 {
					t.Errorf("expected at least 2 warnings on step-1 (missing owner & due date), got %v", plan.Steps[0].Warnings)
				}
				for _, d := range diags {
					if d.Severity != "warning" {
						t.Errorf("diagnostic %s severity = %q, want warning", d.Code, d.Severity)
					}
				}
			},
		},
		{
			name: "empty policy URL and internal guidance flag enforce internal_guidance classification",
			plan: &OnboardingPlan{
				Employee: EmployeeRole{Role: "Product Designer", Location: "Remote", StartDate: "2026-07-01"},
				Owner:    "Design Ops",
				Steps: []OnboardingStep{
					{
						ID:      "step-no-url",
						Title:   "Meet design buddy",
						Owner:   "Design Lead",
						DueDate: "2026-07-02",
					},
					{
						ID:               "step-explicit-internal",
						Title:            "Review team rituals",
						Owner:            "Design Lead",
						DueDate:          "2026-07-03",
						PolicyURL:        "https://wiki.internal/rituals",
						InternalGuidance: true,
					},
				},
			},
			wantCodes: map[string]int{
				DiagInternalGuidance: 2,
			},
			wantNotice:    DefaultNonHRSystemNotice,
			wantStepCount: 2,
			wantAckCount:  0,
			assertExtra: func(t *testing.T, plan *OnboardingPlan, diags []PlanDiagnostic) {
				for i, s := range plan.Steps {
					if !s.InternalGuidance {
						t.Errorf("step[%d].InternalGuidance = false, want true", i)
					}
					if s.SourceType != SourceTypeInternalGuidance {
						t.Errorf("step[%d].SourceType = %q, want %q", i, s.SourceType, SourceTypeInternalGuidance)
					}
				}
				for _, d := range diags {
					if d.Code == DiagInternalGuidance && d.Severity != "info" {
						t.Errorf("DiagInternalGuidance severity = %q, want info", d.Severity)
					}
				}
			},
		},
		{
			name: "outdated and superseded policy links flag both link and referencing step",
			plan: &OnboardingPlan{
				Employee: EmployeeRole{Role: "Backend Engineer", Location: "Berlin", StartDate: "2026-07-01"},
				Owner:    "Engineering Ops",
				Steps: []OnboardingStep{
					{
						ID:            "step-vpn",
						Title:         "Configure legacy VPN",
						Owner:         "IT Support",
						DueDate:       "2026-07-02",
						PolicyID:      "POL-VPN-01",
						PolicyURL:     "https://handbook.internal/vpn-01",
						PolicyVersion: "v1.0",
					},
					{
						ID:            "step-travel",
						Title:         "Read expense handbook",
						Owner:         "Finance",
						DueDate:       "2026-07-04",
						PolicyID:      "POL-EXP-01",
						PolicyURL:     "https://handbook.internal/exp-01",
						PolicyVersion: "v1.0",
					},
				},
				Links: []PolicyRef{
					{
						ID:           "POL-VPN-01",
						Title:        "VPN Access Policy",
						Version:      "v1.0",
						Status:       PolicyStatusSuperseded,
						URL:          "https://handbook.internal/vpn-01",
						SupersededBy: "POL-ZTNA-02",
						Owner:        "IT Security",
					},
					{
						ID:      "POL-EXP-01",
						Title:   "Travel Expense Policy",
						Version: "v1.0",
						Status:  PolicyStatusOutdated,
						URL:     "https://handbook.internal/exp-01",
						Owner:   "Finance Ops",
					},
				},
			},
			wantCodes: map[string]int{
				DiagOutdatedPolicy: 4, // 2 steps + 2 links
			},
			wantNotice:    DefaultNonHRSystemNotice,
			wantStepCount: 2,
			wantAckCount:  0,
			assertExtra: func(t *testing.T, plan *OnboardingPlan, diags []PlanDiagnostic) {
				if len(plan.Steps[0].Warnings) == 0 {
					t.Errorf("expected step-vpn to have outdated policy warning")
				}
				if len(plan.Steps[1].Warnings) == 0 {
					t.Errorf("expected step-travel to have outdated policy warning")
				}
				foundSupersededMention := false
				for _, d := range diags {
					if d.Code == DiagOutdatedPolicy && d.Target == "POL-VPN-01" && strings.Contains(d.Message, "POL-ZTNA-02") {
						foundSupersededMention = true
					}
				}
				if !foundSupersededMention {
					t.Errorf("expected POL-VPN-01 diagnostic to cite SupersededBy POL-ZTNA-02, got %+v", diags)
				}
			},
		},
		{
			name: "preserves existing diagnostics and deduplicates across repeated calls",
			plan: &OnboardingPlan{
				Employee: EmployeeRole{Role: "Backend Engineer", Location: "Remote", StartDate: "2026-07-01"},
				Owner:    "",
				Steps: []OnboardingStep{
					{
						ID:      "step-1",
						Title:   "Setup accounts",
						Owner:   "TBD",
						DueDate: "2026-07-02",
					},
				},
				Diagnostics: []PlanDiagnostic{
					{
						Code:     DiagRedactedSensitive,
						Severity: "warning",
						Target:   "handbook",
						Message:  "Redacted sensitive compensation data before planning.",
					},
					{
						Code:     DiagRedactedSensitive,
						Severity: "warning",
						Target:   "handbook",
						Message:  "Redacted sensitive compensation data before planning.",
					},
				},
			},
			wantCodes: map[string]int{
				DiagRedactedSensitive: 1,
				DiagMissingPlanOwner:  1,
				DiagMissingOwner:      1,
				DiagInternalGuidance:  1,
			},
			wantNotice:    DefaultNonHRSystemNotice,
			wantStepCount: 1,
			wantAckCount:  0,
			assertExtra: func(t *testing.T, plan *OnboardingPlan, firstDiags []PlanDiagnostic) {
				firstWarnings := append([]string(nil), plan.Steps[0].Warnings...)
				secondDiags := NormalizeAndDiagnose(plan)
				if !reflect.DeepEqual(secondDiags, firstDiags) {
					t.Fatalf("second NormalizeAndDiagnose() changed diagnostics:\nfirst:  %+v\nsecond: %+v", firstDiags, secondDiags)
				}
				if !reflect.DeepEqual(plan.Steps[0].Warnings, firstWarnings) {
					t.Fatalf("second NormalizeAndDiagnose() duplicated step warnings:\nfirst:  %v\nsecond: %v", firstWarnings, plan.Steps[0].Warnings)
				}
			},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			diags := NormalizeAndDiagnose(tt.plan)
			if !tt.plan.HRReviewRequired {
				t.Errorf("plan.HRReviewRequired = false, want true")
			}
			if tt.plan.Notice != tt.wantNotice {
				t.Errorf("plan.Notice = %q, want %q", tt.plan.Notice, tt.wantNotice)
			}
			if len(tt.plan.Steps) != tt.wantStepCount {
				t.Errorf("len(plan.Steps) = %d, want %d (must not drop steps)", len(tt.plan.Steps), tt.wantStepCount)
			}
			if len(tt.plan.Acknowledgements) != tt.wantAckCount {
				t.Errorf("len(plan.Acknowledgements) = %d, want %d (must not drop acknowledgements)", len(tt.plan.Acknowledgements), tt.wantAckCount)
			}
			if !reflect.DeepEqual(tt.plan.Diagnostics, diags) {
				t.Errorf("returned diagnostics differ from plan.Diagnostics")
			}

			gotCodes := make(map[string]int)
			for _, d := range diags {
				gotCodes[d.Code]++
			}
			if !reflect.DeepEqual(gotCodes, tt.wantCodes) {
				t.Errorf("diagnostic counts = %v, want %v\nfull diagnostics: %+v", gotCodes, tt.wantCodes, diags)
			}

			if tt.assertExtra != nil {
				tt.assertExtra(t, tt.plan, diags)
			}
		})
	}
}
