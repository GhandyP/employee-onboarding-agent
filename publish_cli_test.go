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

	"github.com/GhandyP/employee-onboarding-agent/adapters"
)

var demoArgs = []string{
	"--role", "backend engineer",
	"--location", "remote",
	"--start-date", "2026-03-02",
	"--format", "json",
}

func TestCLIPublishReview(t *testing.T) {
	var draftOut, draftErr bytes.Buffer
	if code := runCLI(t.Context(), demoArgs, strings.NewReader(""), &draftOut, &draftErr, defaultCLIDeps()); code != 0 {
		t.Fatalf("draft exit = %d, stderr = %s", code, draftErr.String())
	}
	if draftErr.Len() != 0 {
		t.Fatalf("draft stderr = %q, want empty", draftErr.String())
	}
	if !json.Valid(draftOut.Bytes()) {
		t.Fatalf("draft stdout is not valid JSON:\n%s", draftOut.String())
	}
	draftStdout := draftOut.String()

	tests := []struct {
		name        string
		input       string
		flags       []string
		wantExit    int
		wantSummary bool
		wantPrompt  bool
		wantReceipt bool
	}{
		{
			name:     "draft performs zero writes and emits only plan",
			flags:    nil,
			wantExit: 0,
		},
		{
			name:        "interactive rejection writes nothing and reports review on stderr",
			input:       "no\n",
			flags:       []string{"--publish"},
			wantExit:    1,
			wantSummary: true,
			wantPrompt:  true,
		},
		{
			name:        "empty interactive input is rejected",
			input:       "",
			flags:       []string{"--publish"},
			wantExit:    1,
			wantSummary: true,
			wantPrompt:  true,
		},
		{
			name:        "interactive APPROVE writes in-memory tasks and acks",
			input:       "APPROVE\n",
			flags:       []string{"--publish"},
			wantExit:    0,
			wantSummary: true,
			wantPrompt:  true,
			wantReceipt: true,
		},
		{
			name:        "explicit non-interactive approver writes in-memory tasks and acks",
			flags:       []string{"--publish", "--approve-hr", "reviewer"},
			wantExit:    0,
			wantSummary: true,
			wantReceipt: true,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			args := append([]string{}, demoArgs...)
			args = append(args, tc.flags...)

			var out, diag bytes.Buffer
			code := runCLI(t.Context(), args, strings.NewReader(tc.input), &out, &diag, defaultCLIDeps())
			if code != tc.wantExit {
				t.Fatalf("exit = %d, want %d\nstderr:\n%s", code, tc.wantExit, diag.String())
			}
			if out.String() != draftStdout {
				t.Errorf("stdout must remain just the plan:\ngot:\n%s\nwant:\n%s", out.String(), draftStdout)
			}
			if strings.Contains(out.String(), "HR Review Gate Summary") || strings.Contains(out.String(), "HR approval recorded") {
				t.Errorf("review output leaked into stdout:\n%s", out.String())
			}

			diagText := diag.String()
			if got := strings.Contains(diagText, "HR Review Gate Summary"); got != tc.wantSummary {
				t.Errorf("reported summary on stderr = %v, want %v\nstderr:\n%s", got, tc.wantSummary, diagText)
			}
			if got := strings.Contains(diagText, `HR Approval Required: Type "APPROVE"`); got != tc.wantPrompt {
				t.Errorf("reported prompt on stderr = %v, want %v\nstderr:\n%s", got, tc.wantPrompt, diagText)
			}
			if got := strings.Contains(diagText, "HR approval recorded"); got != tc.wantReceipt {
				t.Errorf("reported receipt on stderr = %v, want %v\nstderr:\n%s", got, tc.wantReceipt, diagText)
			}
			if tc.wantSummary && !strings.Contains(diagText, DefaultNonHRSystemNotice) {
				t.Errorf("stderr review summary missing non-HR notice:\n%s", diagText)
			}
			if !tc.wantSummary && diag.Len() != 0 {
				t.Errorf("expected empty stderr, got:\n%s", diagText)
			}
		})
	}
}

type brokenOutput struct{}

func (brokenOutput) Write([]byte) (int, error) { return 0, io.ErrClosedPipe }

func seedGateStoreFixtures(t *testing.T) (*adapters.MemoryTaskStore, *adapters.MemoryAcknowledgementStore, []adapters.TaskRecord, []adapters.AcknowledgementRecord) {
	t.Helper()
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
	return taskStore, ackStore, existingTasks, existingAcks
}

func TestHRNoWriteWithoutVisibleReview(t *testing.T) {
	writeErr := errors.New("review output unavailable")

	gateTests := []struct {
		name       string
		approver   string
		input      string
		out        io.Writer
		wantErrIs  error
		wantOutput substringExpectation
	}{
		{
			name:      "non-interactive review rejects when summary write fails",
			approver:  "reviewer",
			out:       &errorOnSubstringWriter{target: "HR Review Gate Summary", err: writeErr},
			wantErrIs: writeErr,
		},
		{
			name:      "non-interactive review rejects on summary short write",
			approver:  "reviewer",
			out:       shortWriter{},
			wantErrIs: io.ErrShortWrite,
		},
		{
			name:       "interactive approval rejects when prompt write fails after summary",
			input:      "APPROVE\n",
			out:        &errorOnSubstringWriter{target: `HR Approval Required: Type "APPROVE"`, err: writeErr},
			wantErrIs:  writeErr,
			wantOutput: substringExpectation{want: "HR Review Gate Summary"},
		},
		{
			name:       "interactive approval rejects on prompt short write after summary",
			input:      "APPROVE\n",
			out:        &shortOnSubstringWriter{target: `HR Approval Required: Type "APPROVE"`},
			wantErrIs:  io.ErrShortWrite,
			wantOutput: substringExpectation{want: "HR Review Gate Summary"},
		},
	}

	for _, tc := range gateTests {
		t.Run(tc.name, func(t *testing.T) {
			taskStore, ackStore, existingTasks, existingAcks := seedGateStoreFixtures(t)
			gate := NewHRApprovalGate(taskStore, ackStore)

			res, err := gate.ReviewAndPublish(context.Background(), sampleValidPlan(), tc.approver, strings.NewReader(tc.input), tc.out)
			if err == nil {
				t.Fatalf("expected review output failure to prevent writes, got nil error")
			}
			if tc.wantErrIs != nil && !errors.Is(err, tc.wantErrIs) {
				t.Errorf("expected error wrapping %v, got %v", tc.wantErrIs, err)
			}
			if res.Decision.Approved {
				t.Errorf("expected Approved=false on review output failure")
			}
			if res.TasksCreated != 0 || res.AcknowledgementsCreated != 0 {
				t.Errorf("expected zero reported writes, got tasks=%d acks=%d", res.TasksCreated, res.AcknowledgementsCreated)
			}
			if got := taskStore.ListTasks(); !reflect.DeepEqual(got, existingTasks) {
				t.Errorf("task store changed on review output failure: got %+v", got)
			}
			if got := ackStore.ListAcknowledgements(); !reflect.DeepEqual(got, existingAcks) {
				t.Errorf("ack store changed on review output failure: got %+v", got)
			}
			if tc.wantOutput.want != "" {
				var buf strings.Builder
				switch w := tc.out.(type) {
				case *errorOnSubstringWriter:
					buf.WriteString(w.buf.String())
				case *shortOnSubstringWriter:
					buf.WriteString(w.buf.String())
				}
				if !strings.Contains(buf.String(), tc.wantOutput.want) {
					t.Errorf("expected already-emitted output to contain %q, got:\n%s", tc.wantOutput.want, buf.String())
				}
			}
		})
	}

	cliTests := []struct {
		name            string
		stdout          io.Writer
		wantStderrMatch string
	}{
		{
			name:            "CLI plan write failure exits 1 before publish",
			stdout:          brokenOutput{},
			wantStderrMatch: "write onboarding plan",
		},
		{
			name:            "CLI plan short write exits 1 before publish",
			stdout:          shortWriter{},
			wantStderrMatch: "write onboarding plan",
		},
	}

	for _, tc := range cliTests {
		t.Run(tc.name, func(t *testing.T) {
			publishCalled := false
			var diag bytes.Buffer
			deps := cliDeps{
				publishFn: func(context.Context, OnboardingPlan, string, io.Reader, io.Writer, io.Writer) error {
					publishCalled = true
					return nil
				},
			}
			args := append([]string{}, demoArgs...)
			args = append(args, "--publish", "--approve-hr", "reviewer")
			code := runCLI(t.Context(), args, nil, tc.stdout, &diag, deps)
			if code != 1 {
				t.Fatalf("exit = %d, want 1", code)
			}
			if publishCalled {
				t.Error("publish must not run when plan output fails")
			}
			if !strings.Contains(diag.String(), tc.wantStderrMatch) {
				t.Errorf("stderr = %q, want substring %q", diag.String(), tc.wantStderrMatch)
			}
			for _, forbidden := range []string{"HR Review Gate Summary", "HR approval recorded"} {
				if strings.Contains(diag.String(), forbidden) {
					t.Errorf("stderr must not contain %q before plan output succeeds:\n%s", forbidden, diag.String())
				}
			}
		})
	}

	cliReviewTests := []struct {
		name     string
		approver string
		input    string
		stderr   func() io.Writer
	}{
		{
			name:     "CLI review summary failure exits 1 with zero writes",
			approver: "reviewer",
			stderr:   func() io.Writer { return &errorOnSubstringWriter{target: "HR Review Gate Summary", err: writeErr} },
		},
		{
			name:  "CLI prompt failure exits 1 before approval with zero writes",
			input: "APPROVE\n",
			stderr: func() io.Writer {
				return &errorOnSubstringWriter{target: `HR Approval Required: Type "APPROVE"`, err: writeErr}
			},
		},
		{
			name:   "CLI prompt short write exits 1 before approval with zero writes",
			input:  "APPROVE\n",
			stderr: func() io.Writer { return &shortOnSubstringWriter{target: `HR Approval Required: Type "APPROVE"`} },
		},
	}

	for _, tc := range cliReviewTests {
		t.Run(tc.name, func(t *testing.T) {
			taskStore, ackStore, existingTasks, existingAcks := seedGateStoreFixtures(t)
			gate := NewHRApprovalGate(taskStore, ackStore)
			deps := cliDeps{
				publishFn: func(ctx context.Context, plan OnboardingPlan, approver string, stdin io.Reader, _, stderr io.Writer) error {
					_, err := gate.ReviewAndPublish(ctx, plan, approver, stdin, stderr)
					return err
				},
			}
			args := append([]string{}, demoArgs...)
			args = append(args, "--publish")
			if tc.approver != "" {
				args = append(args, "--approve-hr", tc.approver)
			}
			stderr := tc.stderr()
			var stdout bytes.Buffer
			code := runCLI(t.Context(), args, strings.NewReader(tc.input), &stdout, stderr, deps)
			if code != 1 {
				t.Fatalf("exit = %d, want 1", code)
			}
			if !json.Valid(stdout.Bytes()) {
				t.Errorf("stdout must still be just a valid plan JSON, got:\n%s", stdout.String())
			}
			if got := taskStore.ListTasks(); !reflect.DeepEqual(got, existingTasks) {
				t.Errorf("task store changed on CLI review output failure: got %+v", got)
			}
			if got := ackStore.ListAcknowledgements(); !reflect.DeepEqual(got, existingAcks) {
				t.Errorf("ack store changed on CLI review output failure: got %+v", got)
			}

			var emitted string
			switch w := stderr.(type) {
			case *errorOnSubstringWriter:
				emitted = w.buf.String()
			case *shortOnSubstringWriter:
				emitted = w.buf.String()
			}
			if !strings.Contains(emitted, "error: publish onboarding plan:") {
				t.Errorf("stderr must propagate the publish error, got:\n%s", emitted)
			}
			if strings.Contains(emitted, "HR approval recorded") {
				t.Errorf("receipt must not be emitted on a rejected run:\n%s", emitted)
			}
		})
	}
}

type substringExpectation struct {
	want string
}
