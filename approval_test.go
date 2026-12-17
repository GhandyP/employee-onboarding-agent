package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/GhandyP/employee-onboarding-agent/adapters"
)

type failingReader struct {
	err error
}

func (r failingReader) Read(_ []byte) (int, error) {
	return 0, r.err
}

type failingTaskWriter struct {
	err    error
	called bool
}

func (w *failingTaskWriter) CreateTasks(_ context.Context, _ []adapters.TaskRecord) error {
	w.called = true
	return w.err
}

type spyAckWriter struct {
	called bool
	acks   []adapters.AcknowledgementRecord
	err    error
}

func (w *spyAckWriter) CreateAcknowledgements(_ context.Context, acks []adapters.AcknowledgementRecord) error {
	w.called = true
	if w.err != nil {
		return w.err
	}
	w.acks = append(w.acks, acks...)
	return nil
}

type errorOnSubstringWriter struct {
	target string
	err    error
	buf    strings.Builder
}

func (w *errorOnSubstringWriter) Write(p []byte) (int, error) {
	if strings.Contains(string(p), w.target) {
		return 0, w.err
	}
	return w.buf.Write(p)
}

type shortOnSubstringWriter struct {
	target string
	buf    strings.Builder
}

func (w *shortOnSubstringWriter) Write(p []byte) (int, error) {
	if strings.Contains(string(p), w.target) {
		if len(p) == 0 {
			return 0, nil
		}
		return len(p) - 1, nil
	}
	return w.buf.Write(p)
}

type shortWriter struct{}

func (shortWriter) Write(p []byte) (int, error) {
	if len(p) == 0 {
		return 0, nil
	}
	return len(p) - 1, nil
}

func sampleValidPlan() OnboardingPlan {
	return OnboardingPlan{
		Employee: EmployeeRole{
			Role:      "Backend Engineer",
			Location:  "Austin, TX",
			StartDate: "2026-06-01",
		},
		Owner: "People Operations",
		Steps: []OnboardingStep{
			{
				ID:               "step-sec-01",
				Title:            "Complete Security Baseline Training",
				Description:      "Complete required security onboarding training modules.",
				Owner:            "Security Team",
				DueDate:          "2026-06-05",
				SourceType:       SourceTypePolicy,
				PolicyID:         "POL-SEC-001",
				PolicyURL:        "https://policies.example.com/sec/001",
				PolicyVersion:    "2.1",
				InternalGuidance: false,
			},
			{
				ID:               "step-team-02",
				Title:            "Meet Engineering Buddy",
				Description:      "Schedule an introductory walkthrough with your assigned team buddy.",
				Owner:            "Engineering Manager",
				DueDate:          "2026-06-03",
				SourceType:       SourceTypeInternalGuidance,
				InternalGuidance: true,
			},
		},
		Links: []PolicyRef{
			{
				ID:      "POL-SEC-001",
				Title:   "Information Security Policy",
				Version: "2.1",
				Status:  PolicyStatusCurrent,
				URL:     "https://policies.example.com/sec/001",
				Owner:   "Security Team",
			},
		},
		Acknowledgements: []Acknowledgement{
			{
				ID:           "ack-handbook-01",
				Title:        "Employee Handbook Acknowledgement",
				PolicyID:     "POL-SEC-001",
				Owner:        "People Operations",
				DueDate:      "2026-06-05",
				Required:     true,
				Acknowledged: false,
			},
		},
		HRReviewRequired: true,
		Notice:           DefaultNonHRSystemNotice,
	}
}

func samplePlanWithAllWarnings() OnboardingPlan {
	return OnboardingPlan{
		Employee: EmployeeRole{
			Role:      "Product Manager",
			Location:  "Remote - US",
			StartDate: "2026-07-15",
		},
		Owner: "", // triggers MISSING_PLAN_OWNER
		Steps: []OnboardingStep{
			{
				ID:            "step-outdated-01",
				Title:         "Configure Legacy VPN",
				Description:   "Set up VPN using the referenced networking policy.",
				Owner:         "TBD", // triggers MISSING_OWNER
				DueDate:       "TBD", // triggers MISSING_DUE_DATE
				SourceType:    SourceTypePolicy,
				PolicyID:      "POL-NET-OLD",
				PolicyURL:     "https://policies.example.com/net/old",
				PolicyVersion: "1.0",
			},
			{
				ID:               "step-guidance-02",
				Title:            "Review Product Roadmap Notes",
				Description:      "Read team-maintained onboarding guide.",
				Owner:            "Product Operations",
				DueDate:          "2026-07-20",
				InternalGuidance: true, // triggers INTERNAL_GUIDANCE
			},
		},
		Links: []PolicyRef{
			{
				ID:           "POL-NET-OLD",
				Title:        "Legacy Remote Access Policy",
				Version:      "1.0",
				Status:       PolicyStatusSuperseded, // triggers OUTDATED_POLICY
				URL:          "https://policies.example.com/net/old",
				SupersededBy: "POL-NET-2026",
				Owner:        "IT Infrastructure",
			},
		},
		Acknowledgements: []Acknowledgement{
			{
				ID:       "ack-01",
				Title:    "Code of Conduct Acknowledgement",
				PolicyID: "POL-NET-OLD",
				Owner:    "People Operations",
				DueDate:  "2026-07-22",
				Required: true,
			},
		},
		Diagnostics: []PlanDiagnostic{
			{
				Code:     DiagRedactedSensitive,
				Severity: "warning",
				Target:   "handbook",
				Message:  "Sensitive compensation reference was redacted from source notes.",
			},
		},
	}
}

func TestFormatHRReviewSummary(t *testing.T) {
	t.Run("highlights all warning categories and pending write counts without mutating caller plan", func(t *testing.T) {
		plan := samplePlanWithAllWarnings()
		origStepsLen := len(plan.Steps)
		origStep0WarningsLen := len(plan.Steps[0].Warnings)
		origDiagsLen := len(plan.Diagnostics)

		summary := FormatHRReviewSummary(plan)

		// Verify caller plan was not mutated.
		if len(plan.Steps) != origStepsLen || len(plan.Steps[0].Warnings) != origStep0WarningsLen || len(plan.Diagnostics) != origDiagsLen {
			t.Fatalf("FormatHRReviewSummary mutated caller plan slices")
		}

		requiredSnippets := []string{
			"Product Manager",
			"Remote - US",
			"2026-07-15",
			DefaultNonHRSystemNotice,
			DiagMissingPlanOwner,
			DiagMissingOwner,
			DiagMissingDueDate,
			DiagOutdatedPolicy,
			DiagInternalGuidance,
			DiagRedactedSensitive,
			"Missing Owners",
			"Missing/Invalid Due Dates",
			"Outdated/Superseded Policies",
			"Internal Guidance Items",
			"Sensitive HR Redactions",
			"2 onboarding task(s)",
			"1 acknowledgement(s)",
		}

		for _, snippet := range requiredSnippets {
			if !strings.Contains(summary, snippet) {
				t.Errorf("summary missing expected snippet %q\nfull summary:\n%s", snippet, summary)
			}
		}
	})

	t.Run("clean plan displays employee details notice and zero warnings", func(t *testing.T) {
		plan := sampleValidPlan()
		// Keep only policy-backed step so zero diagnostics exist.
		plan.Steps = plan.Steps[:1]

		summary := FormatHRReviewSummary(plan)

		for _, snippet := range []string{
			"Backend Engineer",
			"Austin, TX",
			"2026-06-01",
			"People Operations",
			DefaultNonHRSystemNotice,
			"1 onboarding task(s)",
			"1 acknowledgement(s)",
			"None",
		} {
			if !strings.Contains(summary, snippet) {
				t.Errorf("clean summary missing expected snippet %q\nfull summary:\n%s", snippet, summary)
			}
		}
	})
}

func TestHRApprovalGate_NegativeAndUnapproved(t *testing.T) {
	fixedTime := time.Date(2026, 6, 1, 12, 0, 0, 0, time.UTC)

	tests := []struct {
		name         string
		stdin        io.Reader
		expectedMode string
	}{
		{
			name:         "nil stdin is unapproved",
			stdin:        nil,
			expectedMode: "unapproved",
		},
		{
			name:         "empty newline input is rejected",
			stdin:        strings.NewReader("\n"),
			expectedMode: "rejected",
		},
		{
			name:         "empty EOF input is rejected",
			stdin:        strings.NewReader(""),
			expectedMode: "rejected",
		},
		{
			name:         "no is rejected",
			stdin:        strings.NewReader("no\n"),
			expectedMode: "rejected",
		},
		{
			name:         "yes is rejected",
			stdin:        strings.NewReader("yes\n"),
			expectedMode: "rejected",
		},
		{
			name:         "y is rejected",
			stdin:        strings.NewReader("y\n"),
			expectedMode: "rejected",
		},
		{
			name:         "lowercase approve is rejected",
			stdin:        strings.NewReader("approve\n"),
			expectedMode: "rejected",
		},
		{
			name:         "mixed case Approve is rejected",
			stdin:        strings.NewReader("Approve\n"),
			expectedMode: "rejected",
		},
		{
			name:         "CANCEL is rejected",
			stdin:        strings.NewReader("CANCEL\n"),
			expectedMode: "rejected",
		},
		{
			name:         "APPROVE with trailing words is rejected",
			stdin:        strings.NewReader("APPROVE NOW\n"),
			expectedMode: "rejected",
		},
		{
			name:         "stdin read error is unapproved",
			stdin:        failingReader{err: errors.New("broken pipe")},
			expectedMode: "unapproved",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			taskStore := adapters.NewMemoryTaskStore()
			ackStore := adapters.NewMemoryAcknowledgementStore()

			// Pre-seed stores to verify rejected/unapproved runs leave existing state 100% untouched.
			existingTask := adapters.TaskRecord{
				ID:            "existing-task-1",
				EmployeeScope: "existing/scope/2026-01-01",
				Title:         "Pre-existing Task",
				Owner:         "IT Team",
				DueDate:       "2026-01-05",
				SourceType:    SourceTypeInternalGuidance,
			}
			existingAck := adapters.AcknowledgementRecord{
				ID:            "existing-ack-1",
				EmployeeScope: "existing/scope/2026-01-01",
				Title:         "Pre-existing Ack",
				Owner:         "People Operations",
				DueDate:       "2026-01-05",
				Required:      true,
			}
			if err := taskStore.CreateTasks(context.Background(), []adapters.TaskRecord{existingTask}); err != nil {
				t.Fatalf("seed task store: %v", err)
			}
			if err := ackStore.CreateAcknowledgements(context.Background(), []adapters.AcknowledgementRecord{existingAck}); err != nil {
				t.Fatalf("seed ack store: %v", err)
			}

			gate := NewHRApprovalGate(taskStore, ackStore).WithClock(func() time.Time { return fixedTime })
			var out bytes.Buffer

			res, err := gate.ReviewAndPublish(context.Background(), sampleValidPlan(), "", tt.stdin, &out)
			if !errors.Is(err, ErrHRApprovalRejected) {
				t.Fatalf("expected ErrHRApprovalRejected, got %v", err)
			}
			if res.Decision.Approved {
				t.Errorf("expected Approved=false, got true")
			}
			if res.Decision.Mode != tt.expectedMode {
				t.Errorf("expected Mode=%q, got %q", tt.expectedMode, res.Decision.Mode)
			}
			if res.Decision.Reason == "" {
				t.Errorf("expected non-empty rejection reason")
			}
			if !res.Decision.ReviewedAt.Equal(fixedTime) {
				t.Errorf("expected ReviewedAt=%v, got %v", fixedTime, res.Decision.ReviewedAt)
			}
			if res.TasksCreated != 0 {
				t.Errorf("expected TasksCreated=0, got %d", res.TasksCreated)
			}
			if res.AcknowledgementsCreated != 0 {
				t.Errorf("expected AcknowledgementsCreated=0, got %d", res.AcknowledgementsCreated)
			}
			if res.WarningsHighlighted == 0 {
				t.Errorf("expected WarningsHighlighted > 0 for sample plan with internal guidance step")
			}

			// Stores must remain completely unchanged.
			gotTasks := taskStore.ListTasks()
			if !reflect.DeepEqual(gotTasks, []adapters.TaskRecord{existingTask}) {
				t.Errorf("task store mutated on rejected run: got %+v", gotTasks)
			}
			gotAcks := ackStore.ListAcknowledgements()
			if !reflect.DeepEqual(gotAcks, []adapters.AcknowledgementRecord{existingAck}) {
				t.Errorf("ack store mutated on rejected run: got %+v", gotAcks)
			}

			// Summary and prompt must appear in output before rejection.
			output := out.String()
			if !strings.Contains(output, DefaultNonHRSystemNotice) {
				t.Errorf("expected HR review summary notice in output, got:\n%s", output)
			}
			if !strings.Contains(output, `Type "APPROVE" to create 2 task(s) and 1 acknowledgement(s)`) {
				t.Errorf("expected interactive approval prompt in output, got:\n%s", output)
			}
		})
	}
}

func TestHRApprovalGate_PositiveInteractive(t *testing.T) {
	fixedTime := time.Date(2026, 6, 1, 14, 30, 0, 0, time.UTC)

	tests := []struct {
		name  string
		input string
	}{
		{
			name:  "exact APPROVE with newline",
			input: "APPROVE\n",
		},
		{
			name:  "exact APPROVE with surrounding spaces and CRLF",
			input: "  APPROVE \r\n",
		},
		{
			name:  "exact APPROVE at EOF without trailing newline",
			input: "APPROVE",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			taskStore := adapters.NewMemoryTaskStore()
			ackStore := adapters.NewMemoryAcknowledgementStore()
			gate := NewHRApprovalGate(taskStore, ackStore).WithClock(func() time.Time { return fixedTime })

			plan := sampleValidPlan()
			var out bytes.Buffer

			res, err := gate.ReviewAndPublish(context.Background(), plan, "", strings.NewReader(tt.input), &out)
			if err != nil {
				t.Fatalf("unexpected error: %v", err)
			}

			if !res.Decision.Approved {
				t.Errorf("expected Approved=true")
			}
			if res.Decision.Mode != "interactive" {
				t.Errorf("expected Mode=interactive, got %q", res.Decision.Mode)
			}
			if res.Decision.Reviewer != "interactive-hr-reviewer" {
				t.Errorf("expected Reviewer=interactive-hr-reviewer, got %q", res.Decision.Reviewer)
			}
			if !res.Decision.ReviewedAt.Equal(fixedTime) {
				t.Errorf("expected ReviewedAt=%v, got %v", fixedTime, res.Decision.ReviewedAt)
			}
			if res.TasksCreated != 2 {
				t.Errorf("expected TasksCreated=2, got %d", res.TasksCreated)
			}
			if res.AcknowledgementsCreated != 1 {
				t.Errorf("expected AcknowledgementsCreated=1, got %d", res.AcknowledgementsCreated)
			}
			if res.WarningsHighlighted != 1 {
				t.Errorf("expected WarningsHighlighted=1, got %d", res.WarningsHighlighted)
			}

			wantScope := "backend-engineer/austin-tx/2026-06-01"
			wantTasks := []adapters.TaskRecord{
				{
					ID:            "step-sec-01",
					EmployeeScope: wantScope,
					Title:         "Complete Security Baseline Training",
					Owner:         "Security Team",
					DueDate:       "2026-06-05",
					PolicyID:      "POL-SEC-001",
					PolicyURL:     "https://policies.example.com/sec/001",
					SourceType:    SourceTypePolicy,
				},
				{
					ID:            "step-team-02",
					EmployeeScope: wantScope,
					Title:         "Meet Engineering Buddy",
					Owner:         "Engineering Manager",
					DueDate:       "2026-06-03",
					PolicyID:      "",
					PolicyURL:     "",
					SourceType:    SourceTypeInternalGuidance,
				},
			}
			if got := taskStore.ListTasks(); !reflect.DeepEqual(got, wantTasks) {
				t.Errorf("persisted tasks mismatch:\ngot:  %+v\nwant: %+v", got, wantTasks)
			}

			wantAcks := []adapters.AcknowledgementRecord{
				{
					ID:            "ack-handbook-01",
					EmployeeScope: wantScope,
					Title:         "Employee Handbook Acknowledgement",
					PolicyID:      "POL-SEC-001",
					Owner:         "People Operations",
					DueDate:       "2026-06-05",
					Required:      true,
				},
			}
			if got := ackStore.ListAcknowledgements(); !reflect.DeepEqual(got, wantAcks) {
				t.Errorf("persisted acknowledgements mismatch:\ngot:  %+v\nwant: %+v", got, wantAcks)
			}

			output := out.String()
			summaryIdx := strings.Index(output, DefaultNonHRSystemNotice)
			promptIdx := strings.Index(output, `HR Approval Required: Type "APPROVE"`)
			confirmIdx := strings.Index(output, "created 2 task(s) and 1 acknowledgement(s)")
			if summaryIdx < 0 || promptIdx < 0 || confirmIdx < 0 || !(summaryIdx < promptIdx && promptIdx < confirmIdx) {
				t.Errorf("expected summary -> prompt -> confirmation ordering in output:\n%s", output)
			}
		})
	}
}

func TestHRApprovalGate_PositiveNonInteractive(t *testing.T) {
	fixedTime := time.Date(2026, 6, 2, 9, 15, 0, 0, time.UTC)
	taskStore := adapters.NewMemoryTaskStore()
	ackStore := adapters.NewMemoryAcknowledgementStore()
	gate := NewHRApprovalGate(taskStore, ackStore).WithClock(func() time.Time { return fixedTime })

	var out bytes.Buffer
	// Pass a failingReader to prove stdin is never read in non-interactive mode.
	res, err := gate.ReviewAndPublish(
		context.Background(),
		sampleValidPlan(),
		"  hr-lead@company.com  ",
		failingReader{err: errors.New("stdin must not be read")},
		&out,
	)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}

	if !res.Decision.Approved {
		t.Errorf("expected Approved=true")
	}
	if res.Decision.Mode != "non-interactive" {
		t.Errorf("expected Mode=non-interactive, got %q", res.Decision.Mode)
	}
	if res.Decision.Reviewer != "hr-lead@company.com" {
		t.Errorf("expected trimmed Reviewer, got %q", res.Decision.Reviewer)
	}
	if !res.Decision.ReviewedAt.Equal(fixedTime) {
		t.Errorf("expected ReviewedAt=%v, got %v", fixedTime, res.Decision.ReviewedAt)
	}
	if res.TasksCreated != 2 || res.AcknowledgementsCreated != 1 {
		t.Errorf("expected 2 tasks and 1 ack created, got tasks=%d acks=%d", res.TasksCreated, res.AcknowledgementsCreated)
	}
	if len(taskStore.ListTasks()) != 2 || len(ackStore.ListAcknowledgements()) != 1 {
		t.Errorf("unexpected persisted counts: tasks=%d acks=%d", len(taskStore.ListTasks()), len(ackStore.ListAcknowledgements()))
	}

	output := out.String()
	if !strings.Contains(output, DefaultNonHRSystemNotice) {
		t.Errorf("expected review summary in output, got:\n%s", output)
	}
	if strings.Contains(output, `Type "APPROVE"`) {
		t.Errorf("did not expect interactive prompt in non-interactive mode:\n%s", output)
	}
	if !strings.Contains(output, "hr-lead@company.com") {
		t.Errorf("expected reviewer in confirmation output:\n%s", output)
	}

	// Verify JSON tags serialize cleanly.
	raw, err := json.Marshal(res)
	if err != nil {
		t.Fatalf("marshal PublishResult: %v", err)
	}
	var decoded map[string]any
	if err := json.Unmarshal(raw, &decoded); err != nil {
		t.Fatalf("unmarshal PublishResult: %v", err)
	}
	for _, key := range []string{"decision", "tasksCreated", "acknowledgementsCreated", "warningsHighlighted"} {
		if _, ok := decoded[key]; !ok {
			t.Errorf("JSON output missing key %q: %s", key, string(raw))
		}
	}
}

func TestHRApprovalGate_SensitiveHRDataAtomicBlock(t *testing.T) {
	tests := []struct {
		name     string
		reviewer string
		mutate   func(*OnboardingPlan)
	}{
		{
			name:     "SSN in step title blocks both stores",
			reviewer: "hr-lead@company.com",
			mutate: func(p *OnboardingPlan) {
				p.Steps[0].Title = "Verify SSN 123-45-6789"
			},
		},
		{
			name:     "compensation in step owner blocks both stores",
			reviewer: "hr-lead@company.com",
			mutate: func(p *OnboardingPlan) {
				p.Steps[1].Owner = "Comp Team salary: $175,000"
			},
		},
		{
			name:     "salary in step description blocks both stores",
			reviewer: "hr-lead@company.com",
			mutate: func(p *OnboardingPlan) {
				p.Steps[0].Description = "Confirm base salary: $185,000 before day 1"
			},
		},
		{
			name:     "medical info in acknowledgement title blocks tasks and acks atomically",
			reviewer: "hr-lead@company.com",
			mutate: func(p *OnboardingPlan) {
				p.Acknowledgements[0].Title = "Sign medical records disclosure form"
			},
		},
		{
			name:     "banking info in acknowledgement owner blocks tasks and acks atomically",
			reviewer: "hr-lead@company.com",
			mutate: func(p *OnboardingPlan) {
				p.Acknowledgements[0].Owner = "Payroll routing number 021000021"
			},
		},
		{
			name:     "SSN in non-interactive reviewer blocks both stores",
			reviewer: "hr-reviewer 123-45-6789",
			mutate:   func(*OnboardingPlan) {},
		},
		{
			name:     "medical info in non-interactive reviewer blocks both stores",
			reviewer: "HIPAA medical leave coordinator",
			mutate:   func(*OnboardingPlan) {},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			taskStore := adapters.NewMemoryTaskStore()
			ackStore := adapters.NewMemoryAcknowledgementStore()
			gate := NewHRApprovalGate(taskStore, ackStore)

			plan := sampleValidPlan()
			tt.mutate(&plan)

			var out bytes.Buffer
			res, err := gate.ReviewAndPublish(context.Background(), plan, tt.reviewer, nil, &out)
			if err == nil {
				t.Fatalf("expected sensitive HR data error, got nil (res=%+v)", res)
			}
			if !strings.Contains(strings.ToLower(err.Error()), "sensitive hr data") {
				t.Errorf("expected descriptive sensitive HR data error, got: %v", err)
			}
			for _, secret := range []string{"123-45-6789", "$175,000", "$185,000", "021000021", "medical records disclosure"} {
				if strings.Contains(err.Error(), secret) {
					t.Errorf("safe error echoed sensitive value %q: %v", secret, err)
				}
			}
			if res.TasksCreated != 0 || res.AcknowledgementsCreated != 0 {
				t.Errorf("expected 0 writes reported, got tasks=%d acks=%d", res.TasksCreated, res.AcknowledgementsCreated)
			}
			if got := len(taskStore.ListTasks()); got != 0 {
				t.Errorf("atomic violation: expected 0 persisted tasks, got %d", got)
			}
			if got := len(ackStore.ListAcknowledgements()); got != 0 {
				t.Errorf("atomic violation: expected 0 persisted acknowledgements, got %d", got)
			}
		})
	}
}

func TestHRApprovalGate_ValidationAndAdapterErrors(t *testing.T) {
	t.Run("invalid EmployeeRole fails with zero writes", func(t *testing.T) {
		tests := []struct {
			name string
			emp  EmployeeRole
		}{
			{
				name: "missing role",
				emp:  EmployeeRole{Role: "", Location: "Austin", StartDate: "2026-06-01"},
			},
			{
				name: "missing location",
				emp:  EmployeeRole{Role: "Backend Engineer", Location: "   ", StartDate: "2026-06-01"},
			},
			{
				name: "invalid start date",
				emp:  EmployeeRole{Role: "Backend Engineer", Location: "Austin", StartDate: "06/01/2026"},
			},
		}

		for _, tt := range tests {
			t.Run(tt.name, func(t *testing.T) {
				taskStore := adapters.NewMemoryTaskStore()
				ackStore := adapters.NewMemoryAcknowledgementStore()
				gate := NewHRApprovalGate(taskStore, ackStore)

				plan := sampleValidPlan()
				plan.Employee = tt.emp

				var out bytes.Buffer
				res, err := gate.ReviewAndPublish(context.Background(), plan, "hr-lead@company.com", nil, &out)
				if err == nil {
					t.Fatalf("expected validation error for invalid EmployeeRole, got nil")
				}
				if res.TasksCreated != 0 || res.AcknowledgementsCreated != 0 {
					t.Errorf("expected 0 writes on validation failure")
				}
				if len(taskStore.ListTasks()) != 0 || len(ackStore.ListAcknowledgements()) != 0 {
					t.Errorf("expected stores to remain empty on validation failure")
				}
			})
		}
	})

	t.Run("nil adapters fail with zero writes", func(t *testing.T) {
		tests := []struct {
			name  string
			tasks adapters.TaskWriter
			acks  adapters.AcknowledgementWriter
		}{
			{
				name:  "nil task writer",
				tasks: nil,
				acks:  adapters.NewMemoryAcknowledgementStore(),
			},
			{
				name:  "nil acknowledgement writer",
				tasks: adapters.NewMemoryTaskStore(),
				acks:  nil,
			},
			{
				name:  "both writers nil",
				tasks: nil,
				acks:  nil,
			},
		}

		for _, tt := range tests {
			t.Run(tt.name, func(t *testing.T) {
				gate := NewHRApprovalGate(tt.tasks, tt.acks)
				var out bytes.Buffer
				res, err := gate.ReviewAndPublish(context.Background(), sampleValidPlan(), "hr-lead@company.com", nil, &out)
				if err == nil {
					t.Fatalf("expected error for nil adapter, got nil")
				}
				if res.TasksCreated != 0 || res.AcknowledgementsCreated != 0 {
					t.Errorf("expected 0 writes when adapter is nil")
				}
				if ts, ok := tt.tasks.(*adapters.MemoryTaskStore); ok && len(ts.ListTasks()) != 0 {
					t.Errorf("expected 0 tasks written when ack adapter is nil")
				}
				if as, ok := tt.acks.(*adapters.MemoryAcknowledgementStore); ok && len(as.ListAcknowledgements()) != 0 {
					t.Errorf("expected 0 acks written when task adapter is nil")
				}
			})
		}
	})

	t.Run("task writer error aborts before calling acknowledgement writer", func(t *testing.T) {
		taskWriter := &failingTaskWriter{err: errors.New("task storage unavailable")}
		ackWriter := &spyAckWriter{}
		gate := NewHRApprovalGate(taskWriter, ackWriter)

		var out bytes.Buffer
		res, err := gate.ReviewAndPublish(context.Background(), sampleValidPlan(), "hr-lead@company.com", nil, &out)
		if err == nil {
			t.Fatalf("expected task writer error, got nil")
		}
		if !taskWriter.called {
			t.Errorf("expected task writer to be invoked")
		}
		if ackWriter.called {
			t.Errorf("expected acknowledgement writer NOT to be called after task writer failure")
		}
		if res.TasksCreated != 0 || res.AcknowledgementsCreated != 0 {
			t.Errorf("expected 0 writes on task writer failure, got tasks=%d acks=%d", res.TasksCreated, res.AcknowledgementsCreated)
		}
	})

	t.Run("cancelled context aborts with zero writes", func(t *testing.T) {
		ctx, cancel := context.WithCancel(context.Background())
		cancel()

		taskStore := adapters.NewMemoryTaskStore()
		ackStore := adapters.NewMemoryAcknowledgementStore()
		gate := NewHRApprovalGate(taskStore, ackStore)

		var out bytes.Buffer
		_, err := gate.ReviewAndPublish(ctx, sampleValidPlan(), "hr-lead@company.com", nil, &out)
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("expected context.Canceled, got %v", err)
		}
		if len(taskStore.ListTasks()) != 0 || len(ackStore.ListAcknowledgements()) != 0 {
			t.Errorf("expected zero writes on cancelled context")
		}
	})

	t.Run("approved empty plan succeeds without invoking write adapters", func(t *testing.T) {
		taskWriter := &failingTaskWriter{err: errors.New("must not be called for empty batch")}
		ackWriter := &spyAckWriter{err: errors.New("must not be called for empty batch")}
		gate := NewHRApprovalGate(taskWriter, ackWriter)

		plan := sampleValidPlan()
		plan.Steps = nil
		plan.Acknowledgements = nil

		var out bytes.Buffer
		res, err := gate.ReviewAndPublish(context.Background(), plan, "hr-lead@company.com", nil, &out)
		if err != nil {
			t.Fatalf("unexpected error for empty approved plan: %v", err)
		}
		if taskWriter.called || ackWriter.called {
			t.Errorf("expected write adapters not to be called when batches are empty")
		}
		if !res.Decision.Approved || res.TasksCreated != 0 || res.AcknowledgementsCreated != 0 {
			t.Errorf("unexpected result: %+v", res)
		}
	})
}

func TestHRApprovalGate_RejectsNilOutputWithoutApproval(t *testing.T) {
	tests := []struct {
		name     string
		approver string
		stdin    io.Reader
	}{
		{
			name:     "non-interactive approval requires visible review output",
			approver: "hr-lead@company.com",
		},
		{
			name:  "interactive APPROVE requires visible review output",
			stdin: strings.NewReader("APPROVE\n"),
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			taskStore := adapters.NewMemoryTaskStore()
			ackStore := adapters.NewMemoryAcknowledgementStore()
			existingTasks := []adapters.TaskRecord{{
				ID:            "existing-task-1",
				EmployeeScope: "existing/scope/2026-01-01",
				Title:         "Pre-existing Task",
				Owner:         "IT Team",
				DueDate:       "2026-01-05",
				SourceType:    SourceTypeInternalGuidance,
			}}
			existingAcks := []adapters.AcknowledgementRecord{{
				ID:            "existing-ack-1",
				EmployeeScope: "existing/scope/2026-01-01",
				Title:         "Pre-existing Ack",
				Owner:         "People Operations",
				DueDate:       "2026-01-05",
				Required:      true,
			}}
			if err := taskStore.CreateTasks(context.Background(), existingTasks); err != nil {
				t.Fatalf("seed task store: %v", err)
			}
			if err := ackStore.CreateAcknowledgements(context.Background(), existingAcks); err != nil {
				t.Fatalf("seed ack store: %v", err)
			}

			gate := NewHRApprovalGate(taskStore, ackStore).WithClock(func() time.Time {
				return time.Date(2026, 6, 1, 12, 0, 0, 0, time.UTC)
			})
			res, err := gate.ReviewAndPublish(context.Background(), sampleValidPlan(), tt.approver, tt.stdin, nil)
			if err == nil {
				t.Fatalf("expected nil review output to be rejected, got nil error")
			}
			if res.Decision.Approved {
				t.Errorf("expected Approved=false on nil review output, got true")
			}
			if res.TasksCreated != 0 || res.AcknowledgementsCreated != 0 {
				t.Errorf("expected zero reported writes, got tasks=%d acks=%d", res.TasksCreated, res.AcknowledgementsCreated)
			}
			if got := taskStore.ListTasks(); !reflect.DeepEqual(got, existingTasks) {
				t.Errorf("task store changed on nil review output: got %+v", got)
			}
			if got := ackStore.ListAcknowledgements(); !reflect.DeepEqual(got, existingAcks) {
				t.Errorf("ack store changed on nil review output: got %+v", got)
			}
		})
	}
}

func TestHRApprovalGate_ReceiptFailureAfterWrites(t *testing.T) {
	writeErr := errors.New("receipt sink unavailable")
	tests := []struct {
		name    string
		out     io.Writer
		wantErr error
	}{
		{
			name:    "receipt write error reports failure after persisted writes",
			out:     &errorOnSubstringWriter{target: "HR approval recorded", err: writeErr},
			wantErr: writeErr,
		},
		{
			name:    "receipt short write reports failure after persisted writes",
			out:     &shortOnSubstringWriter{target: "HR approval recorded"},
			wantErr: io.ErrShortWrite,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			taskStore := adapters.NewMemoryTaskStore()
			ackStore := adapters.NewMemoryAcknowledgementStore()
			gate := NewHRApprovalGate(taskStore, ackStore)

			res, err := gate.ReviewAndPublish(context.Background(), sampleValidPlan(), "hr-lead@company.com", nil, tt.out)
			if err == nil {
				t.Fatalf("expected receipt failure error, got nil")
			}
			if !errors.Is(err, tt.wantErr) {
				t.Errorf("expected error wrapping %v, got %v", tt.wantErr, err)
			}
			if !strings.Contains(strings.ToLower(err.Error()), "receipt") {
				t.Errorf("expected receipt failure to be reported accurately, got: %v", err)
			}
			if strings.Contains(strings.ToLower(err.Error()), "rollback succeeded") {
				t.Errorf("error must not pretend rollback succeeded: %v", err)
			}
			if !res.Decision.Approved {
				t.Errorf("expected Approved=true because writes completed")
			}
			if res.TasksCreated != 2 || res.AcknowledgementsCreated != 1 {
				t.Errorf("expected created counts retained as tasks=2 acks=1, got tasks=%d acks=%d", res.TasksCreated, res.AcknowledgementsCreated)
			}
			if got := len(taskStore.ListTasks()); got != 2 {
				t.Errorf("expected 2 persisted tasks after receipt failure, got %d", got)
			}
			if got := len(ackStore.ListAcknowledgements()); got != 1 {
				t.Errorf("expected 1 persisted acknowledgement after receipt failure, got %d", got)
			}
		})
	}
}
