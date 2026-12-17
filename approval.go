package main

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"strings"
	"time"
	"unicode"

	"github.com/GhandyP/employee-onboarding-agent/adapters"
)

// ErrHRApprovalRejected is returned whenever HR review is rejected or lacks
// explicit approval, guaranteeing zero side-effect writes were performed.
var ErrHRApprovalRejected = errors.New("hr review rejected or unapproved: zero side-effect writes performed")

// writeFull writes s completely or reports an error. A writer that returns a
// short write with a nil error is treated as io.ErrShortWrite so callers can
// fail closed before approval or persistence.
func writeFull(w io.Writer, s string) error {
	if w == nil {
		return errors.New("output writer must not be nil")
	}
	n, err := io.WriteString(w, s)
	if err != nil {
		return err
	}
	if n != len(s) {
		return io.ErrShortWrite
	}
	return nil
}

// ApprovalDecision records the outcome of the HR review and explicit approval gate.
type ApprovalDecision struct {
	Approved   bool      `json:"approved"`
	Reviewer   string    `json:"reviewer,omitempty"`
	Mode       string    `json:"mode"`
	Reason     string    `json:"reason,omitempty"`
	ReviewedAt time.Time `json:"reviewedAt"`
}

// PublishResult captures the approval decision, highlighted warning count, and
// counts of persisted least-privilege tasks and acknowledgements.
type PublishResult struct {
	Decision                ApprovalDecision `json:"decision"`
	TasksCreated            int              `json:"tasksCreated"`
	AcknowledgementsCreated int              `json:"acknowledgementsCreated"`
	WarningsHighlighted     int              `json:"warningsHighlighted"`
}

// HRApprovalGate enforces a two-phase HR review and explicit approval boundary
// before invoking any task or acknowledgement write adapters.
type HRApprovalGate struct {
	tasks adapters.TaskWriter
	acks  adapters.AcknowledgementWriter
	now   func() time.Time
}

// NewHRApprovalGate constructs an HRApprovalGate wired to dedicated write adapters.
func NewHRApprovalGate(tasks adapters.TaskWriter, acks adapters.AcknowledgementWriter) *HRApprovalGate {
	return &HRApprovalGate{
		tasks: tasks,
		acks:  acks,
		now: func() time.Time {
			return time.Now().UTC()
		},
	}
}

// WithClock overrides the clock used to timestamp approval decisions.
func (g *HRApprovalGate) WithClock(now func() time.Time) *HRApprovalGate {
	if g != nil && now != nil {
		g.now = now
	}
	return g
}

func (g *HRApprovalGate) currentTime() time.Time {
	if g != nil && g.now != nil {
		return g.now()
	}
	return time.Now().UTC()
}

// FormatHRReviewSummary renders a structured HR Review Gate summary showing
// employee context, the mandatory non-HR disclaimer, categorized diagnostics,
// and the pending side-effect write counts before any confirmation prompt.
func FormatHRReviewSummary(plan OnboardingPlan) string {
	localPlan := cloneOnboardingPlan(plan)
	NormalizeAndDiagnose(&localPlan)

	ownerDisplay := strings.TrimSpace(localPlan.Owner)
	if ownerDisplay == "" {
		ownerDisplay = "(unassigned)"
	}

	var (
		missingOwners     []PlanDiagnostic
		missingDueDates   []PlanDiagnostic
		outdatedPolicies  []PlanDiagnostic
		internalGuidance  []PlanDiagnostic
		sensitiveRedacted []PlanDiagnostic
		otherDiagnostics  []PlanDiagnostic
	)

	for _, d := range localPlan.Diagnostics {
		switch d.Code {
		case DiagMissingPlanOwner, DiagMissingOwner:
			missingOwners = append(missingOwners, d)
		case DiagMissingDueDate:
			missingDueDates = append(missingDueDates, d)
		case DiagOutdatedPolicy:
			outdatedPolicies = append(outdatedPolicies, d)
		case DiagInternalGuidance:
			internalGuidance = append(internalGuidance, d)
		case DiagRedactedSensitive:
			sensitiveRedacted = append(sensitiveRedacted, d)
		default:
			otherDiagnostics = append(otherDiagnostics, d)
		}
	}

	var b strings.Builder
	b.WriteString("=== HR Review Gate Summary ===\n")
	fmt.Fprintf(&b, "Employee Role: %s\n", localPlan.Employee.Role)
	fmt.Fprintf(&b, "Location:      %s\n", localPlan.Employee.Location)
	fmt.Fprintf(&b, "Start Date:    %s\n", localPlan.Employee.StartDate)
	fmt.Fprintf(&b, "Plan Owner:    %s\n", ownerDisplay)
	fmt.Fprintf(&b, "Notice:        %s\n\n", localPlan.Notice)

	fmt.Fprintf(&b, "Highlighted Warnings & Diagnostics (%d total):\n", len(localPlan.Diagnostics))
	if len(localPlan.Diagnostics) == 0 {
		b.WriteString("  - None\n")
	} else {
		writeDiagnosticCategory(&b, "Missing Owners", missingOwners)
		writeDiagnosticCategory(&b, "Missing/Invalid Due Dates", missingDueDates)
		writeDiagnosticCategory(&b, "Outdated/Superseded Policies", outdatedPolicies)
		writeDiagnosticCategory(&b, "Internal Guidance Items", internalGuidance)
		writeDiagnosticCategory(&b, "Sensitive HR Redactions", sensitiveRedacted)
		if len(otherDiagnostics) > 0 {
			writeDiagnosticCategory(&b, "Other Diagnostics", otherDiagnostics)
		}
	}

	b.WriteString("\nPending Side-Effect Writes (created ONLY if HR explicitly approves):\n")
	fmt.Fprintf(&b, "  - %d onboarding task(s)\n", len(localPlan.Steps))
	fmt.Fprintf(&b, "  - %d acknowledgement(s)\n", len(localPlan.Acknowledgements))

	return b.String()
}

// ReviewAndPublish runs the two-phase HR review and explicit approval flow,
// persisting least-privilege task and acknowledgement records only after
// explicit approval and atomic sensitive-HR-data validation succeed.
func (g *HRApprovalGate) ReviewAndPublish(
	ctx context.Context,
	plan OnboardingPlan,
	nonInteractiveApprover string,
	stdin io.Reader,
	out io.Writer,
) (PublishResult, error) {
	if g == nil {
		return PublishResult{}, errors.New("hr approval gate must not be nil")
	}
	if ctx != nil && ctx.Err() != nil {
		return PublishResult{}, ctx.Err()
	}
	if out == nil {
		return PublishResult{}, errors.New("hr review output writer must not be nil: refusing approval without visible review")
	}
	if err := plan.Employee.Validate(); err != nil {
		return PublishResult{}, fmt.Errorf("invalid employee role: %w", err)
	}

	localPlan := cloneOnboardingPlan(plan)
	NormalizeAndDiagnose(&localPlan)

	res := PublishResult{
		WarningsHighlighted: len(localPlan.Diagnostics),
	}

	if err := writeFull(out, FormatHRReviewSummary(localPlan)+"\n"); err != nil {
		res.Decision = ApprovalDecision{
			Approved:   false,
			Mode:       "unapproved",
			Reason:     "failed to emit HR review summary before approval",
			ReviewedAt: g.currentTime(),
		}
		return res, fmt.Errorf("emit HR review summary: %w", err)
	}

	// Phase 2: Explicit Approval Gate.
	if reviewer := strings.TrimSpace(nonInteractiveApprover); reviewer != "" {
		if err := adapters.ValidateNoSensitiveHRData(map[string]string{
			"reviewer": nonInteractiveApprover,
		}); err != nil {
			res.Decision = ApprovalDecision{
				Approved:   false,
				Mode:       "rejected",
				Reason:     "non-interactive approver failed sensitive HR data validation",
				ReviewedAt: g.currentTime(),
			}
			return res, fmt.Errorf("non-interactive approver rejected: %w", err)
		}
		res.Decision = ApprovalDecision{
			Approved:   true,
			Reviewer:   reviewer,
			Mode:       "non-interactive",
			ReviewedAt: g.currentTime(),
		}
	} else {
		prompt := fmt.Sprintf(
			"HR Approval Required: Type \"APPROVE\" to create %d task(s) and %d acknowledgement(s) (anything else cancels): ",
			len(localPlan.Steps),
			len(localPlan.Acknowledgements),
		)
		if err := writeFull(out, prompt); err != nil {
			res.Decision = ApprovalDecision{
				Approved:   false,
				Mode:       "unapproved",
				Reason:     "failed to emit HR approval prompt before reading confirmation",
				ReviewedAt: g.currentTime(),
			}
			return res, fmt.Errorf("emit HR approval prompt: %w", err)
		}

		if stdin == nil {
			res.Decision = ApprovalDecision{
				Approved:   false,
				Mode:       "unapproved",
				Reason:     "no interactive input available",
				ReviewedAt: g.currentTime(),
			}
			return res, ErrHRApprovalRejected
		}

		line, readErr := bufio.NewReader(stdin).ReadString('\n')
		if readErr != nil && !errors.Is(readErr, io.EOF) {
			res.Decision = ApprovalDecision{
				Approved:   false,
				Mode:       "unapproved",
				Reason:     fmt.Sprintf("failed to read interactive approval input: %v", readErr),
				ReviewedAt: g.currentTime(),
			}
			return res, fmt.Errorf("%w: %v", ErrHRApprovalRejected, readErr)
		}

		confirmation := strings.TrimSpace(line)
		if confirmation != "APPROVE" {
			reason := `explicit "APPROVE" confirmation was not provided`
			if confirmation == "" {
				reason = `empty confirmation input; explicit "APPROVE" required`
			}
			res.Decision = ApprovalDecision{
				Approved:   false,
				Mode:       "rejected",
				Reason:     reason,
				ReviewedAt: g.currentTime(),
			}
			return res, ErrHRApprovalRejected
		}

		res.Decision = ApprovalDecision{
			Approved:   true,
			Reviewer:   "interactive-hr-reviewer",
			Mode:       "interactive",
			ReviewedAt: g.currentTime(),
		}
	}

	// Verify write adapters are configured before attempting any write.
	if g.tasks == nil || g.acks == nil {
		return res, errors.New("cannot publish onboarding plan: both task and acknowledgement write adapters must be configured")
	}

	employeeScope := buildEmployeeScope(localPlan.Employee)

	taskRecords := make([]adapters.TaskRecord, 0, len(localPlan.Steps))
	for _, step := range localPlan.Steps {
		taskRecords = append(taskRecords, adapters.TaskRecord{
			ID:            step.ID,
			EmployeeScope: employeeScope,
			Title:         step.Title,
			Owner:         step.Owner,
			DueDate:       step.DueDate,
			PolicyID:      step.PolicyID,
			PolicyURL:     step.PolicyURL,
			SourceType:    step.SourceType,
		})
	}

	ackRecords := make([]adapters.AcknowledgementRecord, 0, len(localPlan.Acknowledgements))
	for _, ack := range localPlan.Acknowledgements {
		ackRecords = append(ackRecords, adapters.AcknowledgementRecord{
			ID:            ack.ID,
			EmployeeScope: employeeScope,
			Title:         ack.Title,
			PolicyID:      ack.PolicyID,
			Owner:         ack.Owner,
			DueDate:       ack.DueDate,
			Required:      ack.Required,
		})
	}

	// Atomic pre-write sensitive HR data validation across BOTH batches.
	if err := validateWriteBatches(employeeScope, localPlan.Steps, taskRecords, ackRecords); err != nil {
		return res, fmt.Errorf("side-effect write blocked: %w", err)
	}

	if len(taskRecords) > 0 {
		if err := g.tasks.CreateTasks(ctx, taskRecords); err != nil {
			return res, fmt.Errorf("create onboarding tasks: %w", err)
		}
		res.TasksCreated = len(taskRecords)
	}

	if len(ackRecords) > 0 {
		if err := g.acks.CreateAcknowledgements(ctx, ackRecords); err != nil {
			return res, fmt.Errorf("create onboarding acknowledgements: %w", err)
		}
		res.AcknowledgementsCreated = len(ackRecords)
	}

	receipt := fmt.Sprintf(
		"HR approval recorded (%s by %s): created %d task(s) and %d acknowledgement(s).\n",
		res.Decision.Mode,
		res.Decision.Reviewer,
		res.TasksCreated,
		res.AcknowledgementsCreated,
	)
	if err := writeFull(out, receipt); err != nil {
		return res, fmt.Errorf(
			"HR approval receipt failed after side-effect writes (tasks=%d acknowledgements=%d created; no rollback performed): %w",
			res.TasksCreated,
			res.AcknowledgementsCreated,
			err,
		)
	}

	return res, nil
}

func validateWriteBatches(
	employeeScope string,
	steps []OnboardingStep,
	taskRecords []adapters.TaskRecord,
	ackRecords []adapters.AcknowledgementRecord,
) error {
	fields := map[string]string{
		"employee_scope": employeeScope,
	}

	for i, task := range taskRecords {
		prefix := fmt.Sprintf("task[%d]", i)
		fields[prefix+".id"] = task.ID
		fields[prefix+".employee_scope"] = task.EmployeeScope
		fields[prefix+".title"] = task.Title
		fields[prefix+".owner"] = task.Owner
		fields[prefix+".due_date"] = task.DueDate
		fields[prefix+".policy_id"] = task.PolicyID
		fields[prefix+".policy_url"] = task.PolicyURL
		fields[prefix+".source_type"] = task.SourceType
		if i < len(steps) {
			fields[prefix+".description"] = steps[i].Description
		}
	}

	for i, ack := range ackRecords {
		prefix := fmt.Sprintf("acknowledgement[%d]", i)
		fields[prefix+".id"] = ack.ID
		fields[prefix+".employee_scope"] = ack.EmployeeScope
		fields[prefix+".title"] = ack.Title
		fields[prefix+".policy_id"] = ack.PolicyID
		fields[prefix+".owner"] = ack.Owner
		fields[prefix+".due_date"] = ack.DueDate
	}

	return adapters.ValidateNoSensitiveHRData(fields)
}

func writeDiagnosticCategory(b *strings.Builder, label string, diags []PlanDiagnostic) {
	if len(diags) == 0 {
		return
	}
	fmt.Fprintf(b, "  [%s] (%d)\n", label, len(diags))
	for _, d := range diags {
		fmt.Fprintf(b, "    - [%s] (%s) %s: %s\n", d.Code, d.Severity, d.Target, d.Message)
	}
}

func cloneOnboardingPlan(plan OnboardingPlan) OnboardingPlan {
	cloned := plan

	if plan.Steps != nil {
		cloned.Steps = make([]OnboardingStep, len(plan.Steps))
		for i, step := range plan.Steps {
			stepCopy := step
			if step.Warnings != nil {
				stepCopy.Warnings = append([]string(nil), step.Warnings...)
			}
			cloned.Steps[i] = stepCopy
		}
	}

	if plan.Links != nil {
		cloned.Links = append([]PolicyRef(nil), plan.Links...)
	}

	if plan.Acknowledgements != nil {
		cloned.Acknowledgements = append([]Acknowledgement(nil), plan.Acknowledgements...)
	}

	if plan.Diagnostics != nil {
		cloned.Diagnostics = append([]PlanDiagnostic(nil), plan.Diagnostics...)
	}

	return cloned
}

func buildEmployeeScope(emp EmployeeRole) string {
	norm := emp.Normalized()
	return fmt.Sprintf(
		"%s/%s/%s",
		slugSegment(norm.Role),
		slugSegment(norm.Location),
		slugSegment(norm.StartDate),
	)
}

func slugSegment(s string) string {
	lower := strings.ToLower(strings.TrimSpace(s))
	var b strings.Builder
	b.Grow(len(lower))

	lastDash := false
	for _, r := range lower {
		switch {
		case unicode.IsLetter(r) || unicode.IsDigit(r):
			b.WriteRune(r)
			lastDash = false
		default:
			if !lastDash && b.Len() > 0 {
				b.WriteByte('-')
				lastDash = true
			}
		}
	}

	return strings.TrimRight(b.String(), "-")
}
