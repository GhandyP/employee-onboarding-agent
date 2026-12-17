package main

import (
	"context"
	"encoding/json"
	"iter"
	"reflect"
	"strings"
	"testing"

	"github.com/GhandyP/employee-onboarding-agent/adapters"
	"google.golang.org/adk/v2/model"
	"google.golang.org/genai"
)

type severityProbeModel struct{ payload string }

func (m *severityProbeModel) Name() string { return "severity-probe" }
func (m *severityProbeModel) Capabilities() model.Capabilities {
	return model.Capabilities{AcceptsOutputSchemaAndTools: true}
}
func (m *severityProbeModel) GenerateContent(_ context.Context, req *model.LLMRequest, _ bool) iter.Seq2[*model.LLMResponse, error] {
	return func(yield func(*model.LLMResponse, error) bool) {
		if findFunctionResponse(req, retrievePoliciesToolName) == nil {
			yield(&model.LLMResponse{Content: &genai.Content{Role: genai.RoleModel, Parts: []*genai.Part{{FunctionCall: &genai.FunctionCall{
				ID: "severity", Name: retrievePoliciesToolName,
				Args: map[string]any{"role": "backend engineer", "location": "remote", "includeOutdated": true},
			}}}}, TurnComplete: true}, nil)
			return
		}
		yield(&model.LLMResponse{Content: genai.NewContentFromText(m.payload, genai.RoleModel), TurnComplete: true}, nil)
	}
}

func TestPlannerRejectsSensitiveDiagnosticSeverity(t *testing.T) {
	for _, tc := range []struct{ name, value string }{
		{"ssn", "123-45-6789"},
		{"compensation", "Salary: $185,000"},
		{"medical", "medical accommodation"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			body, err := json.Marshal(OnboardingPlan{
				Steps:       []OnboardingStep{{Title: "Welcome", SourceType: SourceTypeInternalGuidance, InternalGuidance: true}},
				Diagnostics: []PlanDiagnostic{{Code: "NOTE", Severity: tc.value, Target: "plan", Message: "benign"}},
			})
			if err != nil {
				t.Fatal(err)
			}
			p := NewOnboardingPlanner(mustLoadHandbookStore(t), &adapters.StaticIdentityAdapter{}, ADKConfig{OfflineModel: &severityProbeModel{payload: string(body)}})
			result, err := p.GeneratePlan(t.Context(), EmployeeRole{Role: "backend engineer", Location: "remote", StartDate: "2026-03-02"})
			if err == nil {
				t.Fatal("expected sensitive diagnostic severity rejection")
			}
			if strings.Contains(err.Error(), tc.value) {
				t.Fatal("rejection echoed sensitive value")
			}
			if !reflect.DeepEqual(result, PlanResult{}) {
				t.Fatal("rejected output returned a plan")
			}
		})
	}
}
