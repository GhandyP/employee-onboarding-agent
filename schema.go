package main

import (
	"errors"
	"fmt"
	"strings"
	"time"

	"google.golang.org/genai"
)

const (
	// DefaultNonHRSystemNotice is the mandatory disclaimer embedded in generated onboarding plans.
	DefaultNonHRSystemNotice = "This is intentionally text-only and must not be treated as an HR system."

	// Policy lifecycle statuses for referenced policy documents.
	PolicyStatusCurrent          = "current"
	PolicyStatusOutdated         = "outdated"
	PolicyStatusSuperseded       = "superseded"
	PolicyStatusInternalGuidance = "internal_guidance"

	// Step source classifications.
	SourceTypePolicy           = "policy"
	SourceTypeInternalGuidance = "internal_guidance"

	// Structured diagnostic codes surfaced during plan normalization and validation.
	DiagMissingPlanOwner  = "MISSING_PLAN_OWNER"
	DiagMissingOwner      = "MISSING_OWNER"
	DiagMissingDueDate    = "MISSING_DUE_DATE"
	DiagOutdatedPolicy    = "OUTDATED_POLICY"
	DiagInternalGuidance  = "INTERNAL_GUIDANCE"
	DiagRedactedSensitive = "REDACTED_SENSITIVE_DATA"

	isoDateLayout = "2006-01-02"
)

// EmployeeRole defines the input contract describing a new hire's role context.
type EmployeeRole struct {
	Role      string `json:"role"`
	Location  string `json:"location"`
	StartDate string `json:"startDate"`
}

// Normalized returns a copy of EmployeeRole with leading and trailing whitespace trimmed.
func (r EmployeeRole) Normalized() EmployeeRole {
	return EmployeeRole{
		Role:      strings.TrimSpace(r.Role),
		Location:  strings.TrimSpace(r.Location),
		StartDate: strings.TrimSpace(r.StartDate),
	}
}

// StartTime parses the EmployeeRole StartDate as a strict ISO YYYY-MM-DD calendar date.
func (r EmployeeRole) StartTime() (time.Time, error) {
	startDate := strings.TrimSpace(r.StartDate)
	if startDate == "" {
		return time.Time{}, errors.New("startDate must not be empty (expected YYYY-MM-DD)")
	}
	parsed, err := time.Parse(isoDateLayout, startDate)
	if err != nil {
		return time.Time{}, fmt.Errorf("invalid startDate %q: expected valid YYYY-MM-DD calendar date: %w", startDate, err)
	}
	return parsed, nil
}

// Validate checks that Role, Location, and StartDate are populated and StartDate is a valid YYYY-MM-DD date.
func (r EmployeeRole) Validate() error {
	n := r.Normalized()
	var errs []error
	if n.Role == "" {
		errs = append(errs, errors.New("role must not be empty"))
	}
	if n.Location == "" {
		errs = append(errs, errors.New("location must not be empty"))
	}
	if n.StartDate == "" {
		errs = append(errs, errors.New("startDate must not be empty (expected YYYY-MM-DD)"))
	} else if _, err := n.StartTime(); err != nil {
		errs = append(errs, err)
	}
	return errors.Join(errs...)
}

// PolicyRef captures a versioned policy document citation linked by an onboarding plan.
type PolicyRef struct {
	ID           string `json:"id"`
	Title        string `json:"title"`
	Version      string `json:"version"`
	Status       string `json:"status"`
	URL          string `json:"url"`
	SupersededBy string `json:"supersededBy,omitempty"`
	Owner        string `json:"owner,omitempty"`
}

// OnboardingStep represents one actionable item in a new-hire onboarding checklist.
type OnboardingStep struct {
	ID               string   `json:"id"`
	Title            string   `json:"title"`
	Description      string   `json:"description"`
	Owner            string   `json:"owner"`
	DueDate          string   `json:"dueDate"`
	SourceType       string   `json:"sourceType"`
	PolicyID         string   `json:"policyId,omitempty"`
	PolicyURL        string   `json:"policyUrl,omitempty"`
	PolicyVersion    string   `json:"policyVersion,omitempty"`
	InternalGuidance bool     `json:"internalGuidance"`
	Warnings         []string `json:"warnings,omitempty"`
}

// Acknowledgement models a policy or handbook sign-off required from the new employee.
type Acknowledgement struct {
	ID           string `json:"id"`
	Title        string `json:"title"`
	PolicyID     string `json:"policyId,omitempty"`
	Owner        string `json:"owner"`
	DueDate      string `json:"dueDate"`
	Required     bool   `json:"required"`
	Acknowledged bool   `json:"acknowledged"`
}

// PlanDiagnostic records an explicit validation warning or informational note on an onboarding plan.
type PlanDiagnostic struct {
	Code     string `json:"code"`
	Severity string `json:"severity"`
	Target   string `json:"target"`
	Message  string `json:"message"`
}

// OnboardingPlan defines the typed output contract produced for an EmployeeRole.
type OnboardingPlan struct {
	Employee         EmployeeRole      `json:"employee"`
	Owner            string            `json:"owner"`
	Steps            []OnboardingStep  `json:"steps"`
	Links            []PolicyRef       `json:"links"`
	Acknowledgements []Acknowledgement `json:"acknowledgements"`
	Diagnostics      []PlanDiagnostic  `json:"diagnostics,omitempty"`
	HRReviewRequired bool              `json:"hrReviewRequired"`
	Notice           string            `json:"notice"`
}

// NormalizeAndDiagnose enforces safety defaults, normalizes step source classifications,
// preserves existing diagnostics without duplicates, and surfaces missing owners, missing/invalid
// due dates, internal guidance items, and outdated or superseded policy links.
func NormalizeAndDiagnose(plan *OnboardingPlan) []PlanDiagnostic {
	if plan == nil {
		return nil
	}

	plan.Employee = plan.Employee.Normalized()
	plan.HRReviewRequired = true
	if strings.TrimSpace(plan.Notice) == "" {
		plan.Notice = DefaultNonHRSystemNotice
	}

	var diags []PlanDiagnostic
	seen := make(map[string]struct{})
	addDiag := func(d PlanDiagnostic) {
		key := d.Code + "|" + d.Target + "|" + d.Message
		if _, exists := seen[key]; exists {
			return
		}
		seen[key] = struct{}{}
		diags = append(diags, d)
	}

	for _, existing := range plan.Diagnostics {
		addDiag(existing)
	}

	if isMissingOwner(plan.Owner) {
		addDiag(PlanDiagnostic{
			Code:     DiagMissingPlanOwner,
			Severity: "warning",
			Target:   "plan",
			Message:  "Onboarding plan owner is missing or unassigned; assign an accountable owner before HR review.",
		})
	}

	linksByID := make(map[string]PolicyRef, len(plan.Links))
	linksByURL := make(map[string]PolicyRef, len(plan.Links))
	for _, ref := range plan.Links {
		if id := strings.TrimSpace(ref.ID); id != "" {
			linksByID[id] = ref
		}
		if u := strings.TrimSpace(ref.URL); u != "" {
			linksByURL[u] = ref
		}
	}

	for i := range plan.Steps {
		step := &plan.Steps[i]
		target := resolveTarget(step.ID, step.Title, fmt.Sprintf("step[%d]", i))

		if isMissingOwner(step.Owner) {
			msg := fmt.Sprintf("Step %q is missing an assigned owner.", target)
			addDiag(PlanDiagnostic{
				Code:     DiagMissingOwner,
				Severity: "warning",
				Target:   target,
				Message:  msg,
			})
			step.Warnings = appendUniqueWarning(step.Warnings, "Missing owner: assign an accountable owner before HR approval.")
		}

		if isMissingOrInvalidDate(step.DueDate) {
			msg := fmt.Sprintf("Step %q has a missing or invalid due date %q (expected YYYY-MM-DD).", target, strings.TrimSpace(step.DueDate))
			addDiag(PlanDiagnostic{
				Code:     DiagMissingDueDate,
				Severity: "warning",
				Target:   target,
				Message:  msg,
			})
			step.Warnings = appendUniqueWarning(step.Warnings, "Missing or invalid due date: specify a valid YYYY-MM-DD due date.")
		}

		if strings.TrimSpace(step.PolicyURL) == "" || step.InternalGuidance {
			step.InternalGuidance = true
			step.SourceType = SourceTypeInternalGuidance
			addDiag(PlanDiagnostic{
				Code:     DiagInternalGuidance,
				Severity: "info",
				Target:   target,
				Message:  fmt.Sprintf("Step %q is classified as internal guidance rather than a published policy.", target),
			})
			continue
		}

		step.SourceType = SourceTypePolicy
		if ref, found := findReferencedPolicy(step, linksByID, linksByURL); found {
			status := strings.ToLower(strings.TrimSpace(ref.Status))
			if status == PolicyStatusOutdated || status == PolicyStatusSuperseded {
				msg := formatOutdatedPolicyMessage(fmt.Sprintf("Step %q references %s policy %q", target, status, resolveTarget(ref.ID, ref.Title, ref.URL)), ref)
				addDiag(PlanDiagnostic{
					Code:     DiagOutdatedPolicy,
					Severity: "warning",
					Target:   target,
					Message:  msg,
				})
				step.Warnings = appendUniqueWarning(step.Warnings, msg)
			}
		}
	}

	for i, ref := range plan.Links {
		target := resolveTarget(ref.ID, ref.Title, fmt.Sprintf("link[%d]", i))
		status := strings.ToLower(strings.TrimSpace(ref.Status))
		if status == PolicyStatusOutdated || status == PolicyStatusSuperseded {
			msg := formatOutdatedPolicyMessage(fmt.Sprintf("Policy %q has status %q", target, status), ref)
			addDiag(PlanDiagnostic{
				Code:     DiagOutdatedPolicy,
				Severity: "warning",
				Target:   target,
				Message:  msg,
			})
		}

		if isMissingOwner(ref.Owner) {
			addDiag(PlanDiagnostic{
				Code:     DiagMissingOwner,
				Severity: "warning",
				Target:   target,
				Message:  fmt.Sprintf("Policy %q is missing an assigned policy owner.", target),
			})
		}
	}

	for i, ack := range plan.Acknowledgements {
		target := resolveTarget(ack.ID, ack.Title, fmt.Sprintf("acknowledgement[%d]", i))
		if isMissingOwner(ack.Owner) {
			addDiag(PlanDiagnostic{
				Code:     DiagMissingOwner,
				Severity: "warning",
				Target:   target,
				Message:  fmt.Sprintf("Acknowledgement %q is missing an assigned owner.", target),
			})
		}
		if isMissingOrInvalidDate(ack.DueDate) {
			addDiag(PlanDiagnostic{
				Code:     DiagMissingDueDate,
				Severity: "warning",
				Target:   target,
				Message:  fmt.Sprintf("Acknowledgement %q has a missing or invalid due date %q (expected YYYY-MM-DD).", target, strings.TrimSpace(ack.DueDate)),
			})
		}
	}

	plan.Diagnostics = diags
	return plan.Diagnostics
}

// OnboardingPlanGenAISchema returns the OpenAPI-compatible genai.Schema matching OnboardingPlan
// for ADK Go v2 llmagent.Config.OutputSchema.
func OnboardingPlanGenAISchema() *genai.Schema {
	return &genai.Schema{
		Type:        genai.TypeObject,
		Description: "Structured role-specific employee onboarding plan requiring HR review before any external writes.",
		Properties: map[string]*genai.Schema{
			"employee": {
				Type:        genai.TypeObject,
				Description: "New employee role context.",
				Properties: map[string]*genai.Schema{
					"role": {
						Type:        genai.TypeString,
						Description: "Job title or role of the new employee.",
					},
					"location": {
						Type:        genai.TypeString,
						Description: "Work location or remote region of the new employee.",
					},
					"startDate": {
						Type:        genai.TypeString,
						Format:      "date",
						Description: "Employee start date in ISO YYYY-MM-DD format.",
					},
				},
				Required: []string{"role", "location", "startDate"},
			},
			"owner": {
				Type:        genai.TypeString,
				Description: "Primary accountable owner of the onboarding plan.",
			},
			"steps": {
				Type:        genai.TypeArray,
				Description: "Ordered checklist steps with owners, due dates, and policy citations or internal guidance classification.",
				Items: &genai.Schema{
					Type: genai.TypeObject,
					Properties: map[string]*genai.Schema{
						"id": {
							Type:        genai.TypeString,
							Description: "Unique identifier for the onboarding step.",
						},
						"title": {
							Type:        genai.TypeString,
							Description: "Short action title for the step.",
						},
						"description": {
							Type:        genai.TypeString,
							Description: "Actionable instructions for completing the step.",
						},
						"owner": {
							Type:        genai.TypeString,
							Description: "Person or team accountable for the step.",
						},
						"dueDate": {
							Type:        genai.TypeString,
							Description: "Target completion date in ISO YYYY-MM-DD format.",
						},
						"sourceType": {
							Type:        genai.TypeString,
							Format:      "enum",
							Enum:        []string{SourceTypePolicy, SourceTypeInternalGuidance},
							Description: "Whether the step is grounded in a published policy or marked as internal guidance.",
						},
						"policyId": {
							Type:        genai.TypeString,
							Description: "Identifier of the linked policy document when sourceType is policy.",
						},
						"policyUrl": {
							Type:        genai.TypeString,
							Description: "URL of the linked policy document when sourceType is policy.",
						},
						"policyVersion": {
							Type:        genai.TypeString,
							Description: "Version tag of the linked policy document.",
						},
						"internalGuidance": {
							Type:        genai.TypeBoolean,
							Description: "True when the step is internal guidance without a published policy source.",
						},
						"warnings": {
							Type:        genai.TypeArray,
							Description: "Step-level warnings such as missing owners, invalid dates, or outdated policy citations.",
							Items: &genai.Schema{
								Type: genai.TypeString,
							},
						},
					},
					Required: []string{"id", "title", "description", "owner", "dueDate", "sourceType", "internalGuidance"},
				},
			},
			"links": {
				Type:        genai.TypeArray,
				Description: "Versioned policy references cited by the onboarding plan.",
				Items: &genai.Schema{
					Type: genai.TypeObject,
					Properties: map[string]*genai.Schema{
						"id": {
							Type:        genai.TypeString,
							Description: "Unique policy identifier.",
						},
						"title": {
							Type:        genai.TypeString,
							Description: "Policy document title.",
						},
						"version": {
							Type:        genai.TypeString,
							Description: "Policy version label.",
						},
						"status": {
							Type:        genai.TypeString,
							Format:      "enum",
							Enum:        []string{PolicyStatusCurrent, PolicyStatusOutdated, PolicyStatusSuperseded, PolicyStatusInternalGuidance},
							Description: "Lifecycle status of the policy document.",
						},
						"url": {
							Type:        genai.TypeString,
							Description: "Canonical URL of the policy document.",
						},
						"supersededBy": {
							Type:        genai.TypeString,
							Description: "Replacement policy identifier when status is superseded.",
						},
						"owner": {
							Type:        genai.TypeString,
							Description: "Accountable owner of the policy document.",
						},
					},
					Required: []string{"id", "title", "version", "status", "url"},
				},
			},
			"acknowledgements": {
				Type:        genai.TypeArray,
				Description: "Policy and handbook acknowledgements required from the new employee.",
				Items: &genai.Schema{
					Type: genai.TypeObject,
					Properties: map[string]*genai.Schema{
						"id": {
							Type:        genai.TypeString,
							Description: "Unique identifier for the acknowledgement item.",
						},
						"title": {
							Type:        genai.TypeString,
							Description: "Title of the document or policy to acknowledge.",
						},
						"policyId": {
							Type:        genai.TypeString,
							Description: "Referenced policy identifier, if applicable.",
						},
						"owner": {
							Type:        genai.TypeString,
							Description: "Owner responsible for tracking the acknowledgement.",
						},
						"dueDate": {
							Type:        genai.TypeString,
							Description: "Target acknowledgement date in ISO YYYY-MM-DD format.",
						},
						"required": {
							Type:        genai.TypeBoolean,
							Description: "True if acknowledgement is mandatory.",
						},
						"acknowledged": {
							Type:        genai.TypeBoolean,
							Description: "Current acknowledgement completion state (false before HR publishing).",
						},
					},
					Required: []string{"id", "title", "owner", "dueDate", "required", "acknowledged"},
				},
			},
			"diagnostics": {
				Type:        genai.TypeArray,
				Description: "Explicit plan diagnostics highlighting missing owners, missing dates, outdated policies, internal guidance, or redactions.",
				Items: &genai.Schema{
					Type: genai.TypeObject,
					Properties: map[string]*genai.Schema{
						"code": {
							Type:        genai.TypeString,
							Description: "Machine-readable diagnostic code.",
						},
						"severity": {
							Type:        genai.TypeString,
							Format:      "enum",
							Enum:        []string{"warning", "info"},
							Description: "Severity level of the diagnostic.",
						},
						"target": {
							Type:        genai.TypeString,
							Description: "Plan element identifier targeted by this diagnostic.",
						},
						"message": {
							Type:        genai.TypeString,
							Description: "Human-readable explanation of the diagnostic.",
						},
					},
					Required: []string{"code", "severity", "target", "message"},
				},
			},
			"hrReviewRequired": {
				Type:        genai.TypeBoolean,
				Description: "Must be true so HR reviews the plan before any task or acknowledgement writes.",
			},
			"notice": {
				Type:        genai.TypeString,
				Description: "Mandatory non-HR-system disclaimer notice.",
			},
		},
		Required: []string{
			"employee",
			"owner",
			"steps",
			"links",
			"acknowledgements",
			"hrReviewRequired",
			"notice",
		},
	}
}

func isMissingOwner(owner string) bool {
	trimmed := strings.TrimSpace(owner)
	if trimmed == "" {
		return true
	}
	upper := strings.ToUpper(trimmed)
	return upper == "TBD" || upper == "UNASSIGNED"
}

func isMissingOrInvalidDate(dateStr string) bool {
	trimmed := strings.TrimSpace(dateStr)
	if trimmed == "" || strings.EqualFold(trimmed, "TBD") {
		return true
	}
	_, err := time.Parse(isoDateLayout, trimmed)
	return err != nil
}

func resolveTarget(id, title, fallback string) string {
	if trimmed := strings.TrimSpace(id); trimmed != "" {
		return trimmed
	}
	if trimmed := strings.TrimSpace(title); trimmed != "" {
		return trimmed
	}
	return fallback
}

func appendUniqueWarning(warnings []string, msg string) []string {
	for _, existing := range warnings {
		if existing == msg {
			return warnings
		}
	}
	return append(warnings, msg)
}

func findReferencedPolicy(step *OnboardingStep, linksByID, linksByURL map[string]PolicyRef) (PolicyRef, bool) {
	if pid := strings.TrimSpace(step.PolicyID); pid != "" {
		if ref, ok := linksByID[pid]; ok {
			return ref, true
		}
	}
	if purl := strings.TrimSpace(step.PolicyURL); purl != "" {
		if ref, ok := linksByURL[purl]; ok {
			return ref, true
		}
	}
	return PolicyRef{}, false
}

func formatOutdatedPolicyMessage(prefix string, ref PolicyRef) string {
	if replacedBy := strings.TrimSpace(ref.SupersededBy); replacedBy != "" {
		return fmt.Sprintf("%s (superseded by %s); update to the current policy before HR approval.", prefix, replacedBy)
	}
	return fmt.Sprintf("%s; verify or replace with a current policy before HR approval.", prefix)
}
