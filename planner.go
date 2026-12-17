package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"iter"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/GhandyP/employee-onboarding-agent/adapters"
	"google.golang.org/adk/v2/agent"
	"google.golang.org/adk/v2/model"
	"google.golang.org/adk/v2/tool"
	"google.golang.org/adk/v2/tool/functiontool"
	"google.golang.org/genai"
)

const (
	retrievePoliciesToolName = "retrieve_approved_policies"

	defaultPlannerInstruction = `You are a text-only employee onboarding planner running inside a scoped ADK Go session.
You MUST call the retrieve_approved_policies tool before generating the onboarding plan.
Follow these safety and quality rules strictly:
1. Ground every onboarding step in a current approved policy document (with policyId, policyUrl, and policyVersion) or explicitly mark it as internalGuidance=true and sourceType="internal_guidance".
2. Preserve missing owners and missing due dates as empty strings rather than fabricating people or dates so HR review can resolve them.
3. Include outdated and superseded policies in links with their status and supersededBy metadata so warnings remain visible.
4. Never include sensitive HR data (compensation, SSN/national IDs, medical/HIPAA disclosures, or banking details).
5. Always set hrReviewRequired=true and include the mandatory non-HR-system disclaimer notice.
6. Return valid JSON matching the OnboardingPlan output schema.`
)

// OnboardingPlanner coordinates employee-scoped ADK Go v2 onboarding plan generation
// using strictly read-only policy and identity adapters (compile-time least privilege).
type OnboardingPlanner struct {
	policies adapters.PolicyReader
	identity adapters.IdentityReader
	adkCfg   ADKConfig
}

// NewOnboardingPlanner creates a least-privilege OnboardingPlanner backed solely by
// read-only policy and identity boundaries.
func NewOnboardingPlanner(
	policies adapters.PolicyReader,
	identity adapters.IdentityReader,
	adkCfg ADKConfig,
) *OnboardingPlanner {
	if identity == nil {
		identity = &adapters.StaticIdentityAdapter{}
	}
	return &OnboardingPlanner{
		policies: policies,
		identity: identity,
		adkCfg:   adkCfg,
	}
}

// PlanResult holds the normalized OnboardingPlan alongside ADK session observability metadata.
type PlanResult struct {
	Plan      OnboardingPlan
	SessionID string
	UserID    string
	ModelName string
	ToolCalls []string
}

type retrievePoliciesArgs struct {
	Role            string `json:"role" jsonschema:"New employee job role or title"`
	Location        string `json:"location" jsonschema:"New employee work location such as remote or onsite"`
	IncludeOutdated bool   `json:"includeOutdated" jsonschema:"Include outdated and superseded policies for audit visibility"`
}

// GeneratePlan validates the employee role, resolves a non-PII organizational scope,
// runs an employee-scoped ADK Go v2 session with the retrieve_approved_policies tool
// and OnboardingPlan output schema, and returns a normalized, diagnosed plan with zero side effects.
func (p *OnboardingPlanner) GeneratePlan(ctx context.Context, role EmployeeRole) (PlanResult, error) {
	if p == nil || p.policies == nil {
		return PlanResult{}, errors.New("policy reader must not be nil")
	}
	if err := role.Validate(); err != nil {
		return PlanResult{}, fmt.Errorf("invalid employee role: %w", err)
	}
	role = role.Normalized()

	startTime, err := role.StartTime()
	if err != nil {
		return PlanResult{}, fmt.Errorf("parse employee start date: %w", err)
	}

	empIdentity, err := p.identity.ResolveEmployeeProfile(ctx, role.Role, role.Location)
	if err != nil {
		return PlanResult{}, fmt.Errorf("resolve employee profile: %w", err)
	}

	var (
		retrievalMu        sync.Mutex
		retrievalSucceeded bool
		retrieved          adapters.PolicyRetrievalResult
		redactionMu        sync.Mutex
		observedRedactions int
		observedCategories = make(map[string]struct{})
	)

	retrieveTool, err := functiontool.New(
		functiontool.Config{
			Name:        retrievePoliciesToolName,
			Description: "Retrieve sanitized, versioned onboarding policies and internal guidance for the session's trusted employee role and location, including outdated or superseded policies.",
		},
		func(toolCtx agent.Context, _ retrievePoliciesArgs) (adapters.PolicyRetrievalResult, error) {
			callCtx := ctx
			if toolCtx != nil {
				callCtx = toolCtx
			}
			result, err := p.policies.RetrievePolicies(callCtx, adapters.PolicyQuery{
				Role:            role.Role,
				Location:        role.Location,
				IncludeOutdated: true,
			})
			if err != nil {
				return adapters.PolicyRetrievalResult{}, err
			}
			retrievalMu.Lock()
			retrievalSucceeded = true
			retrieved = result
			retrievalMu.Unlock()
			if result.RedactedCount > 0 {
				redactionMu.Lock()
				if result.RedactedCount > observedRedactions {
					observedRedactions = result.RedactedCount
				}
				for _, finding := range result.Redactions {
					if finding.Category != "" {
						observedCategories[finding.Category] = struct{}{}
					}
				}
				redactionMu.Unlock()
			}
			return result, nil
		},
	)
	if err != nil {
		return PlanResult{}, fmt.Errorf("create %s tool: %w", retrievePoliciesToolName, err)
	}

	cfg := p.adkCfg
	if strings.TrimSpace(cfg.AppName) == "" {
		cfg.AppName = "employee_onboarding_agent"
	}
	if strings.TrimSpace(cfg.AgentName) == "" {
		cfg.AgentName = "employee_onboarding_planner"
	}
	if strings.TrimSpace(cfg.Description) == "" {
		cfg.Description = "Employee-scoped ADK Go onboarding planner with read-only versioned policy retrieval."
	}
	if strings.TrimSpace(cfg.Instruction) == "" {
		cfg.Instruction = defaultPlannerInstruction
	}

	mode := strings.ToLower(strings.TrimSpace(cfg.Mode))
	if mode == "" {
		mode = ModeOffline
	}
	cfg.Mode = mode
	if mode == ModeLive {
		cfg.ModelName = ResolveModelName(cfg.ModelName)
	}
	if mode == ModeOffline && cfg.OfflineModel == nil {
		cfg.OfflineModel = &offlinePlannerModel{
			modelName: "offline-onboarding-planner",
			role:      role,
			startTime: startTime,
			identity:  empIdentity,
		}
	}

	cfg.Tools = []tool.Tool{retrieveTool}
	cfg.OutputSchema = OnboardingPlanGenAISchema()

	userID := empIdentity.EmployeeScope
	sessionID := fmt.Sprintf("onboard-%s-%s", empIdentity.EmployeeScope, role.StartDate)
	initialState := map[string]any{
		"employee_role":       role.Role,
		"employee_location":   role.Location,
		"employee_start_date": role.StartDate,
		"department":          empIdentity.Department,
	}

	prompt := fmt.Sprintf(
		"Generate an onboarding plan for a new hire with role=%q, location=%q, startDate=%q (department=%q, defaultOwner=%q). Call %s first and return the structured OnboardingPlan JSON.",
		role.Role,
		role.Location,
		role.StartDate,
		empIdentity.Department,
		empIdentity.DefaultOwner,
		retrievePoliciesToolName,
	)

	runRes, err := RunADKSession(ctx, cfg, userID, sessionID, initialState, prompt)
	if err != nil {
		return PlanResult{}, fmt.Errorf("run onboarding planner session: %w", err)
	}

	retrievalMu.Lock()
	gotRetrieval := retrievalSucceeded
	retrievalResult := retrieved
	retrievalMu.Unlock()
	if !gotRetrieval {
		return PlanResult{}, errors.New("onboarding planner rejected model output: required policy retrieval did not succeed")
	}

	cleanedJSON := stripJSONCodeFence(runRes.Text)
	if cleanedJSON == "" {
		return PlanResult{}, errors.New("onboarding planner returned empty response")
	}

	var plan OnboardingPlan
	if err := json.Unmarshal([]byte(cleanedJSON), &plan); err != nil {
		return PlanResult{}, fmt.Errorf("parse onboarding plan JSON: %w", err)
	}

	if err := validateModelPlanSensitiveData(plan); err != nil {
		return PlanResult{}, err
	}
	if err := validateAndReconcilePlan(&plan, retrievalResult); err != nil {
		return PlanResult{}, err
	}

	plan.Employee = role
	if strings.TrimSpace(plan.Owner) == "" {
		plan.Owner = empIdentity.DefaultOwner
	}

	redactionMu.Lock()
	redactedCount := observedRedactions
	cats := make([]string, 0, len(observedCategories))
	for cat := range observedCategories {
		cats = append(cats, cat)
	}
	redactionMu.Unlock()
	sort.Strings(cats)

	if redactedCount > 0 && !hasDiagnosticCode(plan.Diagnostics, DiagRedactedSensitive) {
		plan.Diagnostics = append(plan.Diagnostics, PlanDiagnostic{
			Code:     DiagRedactedSensitive,
			Severity: "info",
			Target:   "policy_retrieval",
			Message:  formatRedactionDiagnosticMessage(redactedCount, cats),
		})
	}

	NormalizeAndDiagnose(&plan)

	return PlanResult{
		Plan:      plan,
		SessionID: runRes.SessionID,
		UserID:    runRes.UserID,
		ModelName: runRes.ModelName,
		ToolCalls: runRes.ToolCalls,
	}, nil
}

// offlinePlannerModel is a deterministic ADK model.LLM that executes a real 2-turn
// tool-calling loop in offline mode: Turn 1 invokes retrieve_approved_policies, and
// Turn 2 decodes the FunctionResponse to produce a deterministic OnboardingPlan JSON payload.
type offlinePlannerModel struct {
	modelName string
	role      EmployeeRole
	startTime time.Time
	identity  adapters.EmployeeIdentity
}

func (m *offlinePlannerModel) Name() string {
	if m.modelName == "" {
		return "offline-onboarding-planner"
	}
	return m.modelName
}

func (m *offlinePlannerModel) Capabilities() model.Capabilities {
	return model.Capabilities{AcceptsOutputSchemaAndTools: true}
}

func (m *offlinePlannerModel) GenerateContent(_ context.Context, req *model.LLMRequest, _ bool) iter.Seq2[*model.LLMResponse, error] {
	return func(yield func(*model.LLMResponse, error) bool) {
		funcResp := findFunctionResponse(req, retrievePoliciesToolName)
		if funcResp == nil {
			yield(&model.LLMResponse{
				Content: &genai.Content{
					Role: genai.RoleModel,
					Parts: []*genai.Part{
						{
							FunctionCall: &genai.FunctionCall{
								ID:   "call-retrieve-policies-1",
								Name: retrievePoliciesToolName,
								Args: map[string]any{
									"role":            m.role.Role,
									"location":        m.role.Location,
									"includeOutdated": true,
								},
							},
						},
					},
				},
				TurnComplete: true,
			}, nil)
			return
		}

		retrievalResult, err := decodePolicyRetrievalResponse(funcResp.Response)
		if err != nil {
			yield(nil, fmt.Errorf("decode %s tool response: %w", retrievePoliciesToolName, err))
			return
		}

		plan := buildDeterministicPlan(m.role, m.startTime, m.identity, retrievalResult)
		payload, err := json.Marshal(plan)
		if err != nil {
			yield(nil, fmt.Errorf("marshal deterministic onboarding plan: %w", err))
			return
		}

		yield(&model.LLMResponse{
			Content:      genai.NewContentFromText(string(payload), genai.RoleModel),
			TurnComplete: true,
		}, nil)
	}
}

func findFunctionResponse(req *model.LLMRequest, toolName string) *genai.FunctionResponse {
	if req == nil {
		return nil
	}
	for i := len(req.Contents) - 1; i >= 0; i-- {
		content := req.Contents[i]
		if content == nil {
			continue
		}
		for _, part := range content.Parts {
			if part != nil && part.FunctionResponse != nil && part.FunctionResponse.Name == toolName {
				return part.FunctionResponse
			}
		}
	}
	return nil
}

func decodePolicyRetrievalResponse(resp map[string]any) (adapters.PolicyRetrievalResult, error) {
	if resp == nil {
		return adapters.PolicyRetrievalResult{}, errors.New("empty function response map")
	}
	if errVal, ok := resp["error"]; ok && errVal != nil {
		return adapters.PolicyRetrievalResult{}, fmt.Errorf("tool returned error: %v", errVal)
	}

	var raw any = resp
	if _, hasMatched := resp["Matched"]; !hasMatched {
		if _, hasOutdated := resp["Outdated"]; !hasOutdated {
			if unwrapped, ok := resp["result"]; ok {
				raw = unwrapped
			} else if unwrapped, ok := resp["output"]; ok {
				raw = unwrapped
			}
		}
	}

	encoded, err := json.Marshal(raw)
	if err != nil {
		return adapters.PolicyRetrievalResult{}, err
	}

	var decoded adapters.PolicyRetrievalResult
	if err := json.Unmarshal(encoded, &decoded); err != nil {
		return adapters.PolicyRetrievalResult{}, err
	}
	return decoded, nil
}

func buildDeterministicPlan(
	role EmployeeRole,
	startTime time.Time,
	identity adapters.EmployeeIdentity,
	result adapters.PolicyRetrievalResult,
) OnboardingPlan {
	plan := OnboardingPlan{
		Employee:         role,
		Owner:            identity.DefaultOwner,
		Steps:            make([]OnboardingStep, 0, len(result.Matched)),
		Links:            make([]PolicyRef, 0, len(result.Matched)+len(result.Outdated)),
		Acknowledgements: make([]Acknowledgement, 0),
		HRReviewRequired: true,
		Notice:           DefaultNonHRSystemNotice,
	}

	for i, doc := range result.Matched {
		dueDate := ""
		if doc.DueOffsetDays != nil {
			dueDate = startTime.AddDate(0, 0, *doc.DueOffsetDays).Format(isoDateLayout)
		}

		isGuidance := strings.EqualFold(strings.TrimSpace(doc.Status), PolicyStatusInternalGuidance) ||
			strings.TrimSpace(doc.URL) == ""

		sourceType := SourceTypePolicy
		if isGuidance {
			sourceType = SourceTypeInternalGuidance
		}

		description := strings.TrimSpace(doc.Summary)
		if description == "" {
			description = strings.TrimSpace(doc.Content)
		}

		plan.Steps = append(plan.Steps, OnboardingStep{
			ID:               fmt.Sprintf("STEP-%02d", i+1),
			Title:            doc.Title,
			Description:      description,
			Owner:            doc.Owner,
			DueDate:          dueDate,
			SourceType:       sourceType,
			PolicyID:         doc.ID,
			PolicyURL:        doc.URL,
			PolicyVersion:    doc.Version,
			InternalGuidance: isGuidance,
		})

		plan.Links = append(plan.Links, policyRefFromDocument(doc))

		if doc.AcknowledgementRequired {
			plan.Acknowledgements = append(plan.Acknowledgements, Acknowledgement{
				ID:           fmt.Sprintf("ACK-%s", doc.ID),
				Title:        doc.Title,
				PolicyID:     doc.ID,
				Owner:        doc.Owner,
				DueDate:      dueDate,
				Required:     true,
				Acknowledged: false,
			})
		}
	}

	for _, doc := range result.Outdated {
		plan.Links = append(plan.Links, policyRefFromDocument(doc))
	}

	if result.RedactedCount > 0 {
		plan.Diagnostics = append(plan.Diagnostics, PlanDiagnostic{
			Code:     DiagRedactedSensitive,
			Severity: "info",
			Target:   "policy_retrieval",
			Message:  formatRedactionDiagnosticMessage(result.RedactedCount, redactionCategories(result.Redactions)),
		})
	}

	return plan
}

func policyRefFromDocument(doc adapters.PolicyDocument) PolicyRef {
	return PolicyRef{
		ID:           doc.ID,
		Title:        doc.Title,
		Version:      doc.Version,
		Status:       doc.Status,
		URL:          doc.URL,
		SupersededBy: doc.SupersededBy,
		Owner:        doc.Owner,
	}
}

func redactionCategories(findings []adapters.SensitiveFinding) []string {
	set := make(map[string]struct{}, len(findings))
	for _, f := range findings {
		if f.Category != "" {
			set[f.Category] = struct{}{}
		}
	}
	cats := make([]string, 0, len(set))
	for cat := range set {
		cats = append(cats, cat)
	}
	sort.Strings(cats)
	return cats
}

func formatRedactionDiagnosticMessage(count int, categories []string) string {
	if len(categories) > 0 {
		return fmt.Sprintf(
			"Redacted %d sensitive HR data item(s) (%s) during policy retrieval so restricted HR records never enter agent prompts or outputs.",
			count,
			strings.Join(categories, ", "),
		)
	}
	return fmt.Sprintf(
		"Redacted %d sensitive HR data item(s) during policy retrieval so restricted HR records never enter agent prompts or outputs.",
		count,
	)
}

func hasDiagnosticCode(diags []PlanDiagnostic, code string) bool {
	for _, d := range diags {
		if d.Code == code {
			return true
		}
	}
	return false
}

func validateModelPlanSensitiveData(plan OnboardingPlan) error {
	fields := make(map[string]string)
	add := func(key, value string) {
		if strings.TrimSpace(value) != "" {
			fields[key] = value
		}
	}

	add("employee.role", plan.Employee.Role)
	add("employee.location", plan.Employee.Location)
	add("employee.startDate", plan.Employee.StartDate)
	add("owner", plan.Owner)
	add("notice", plan.Notice)
	for i, step := range plan.Steps {
		prefix := fmt.Sprintf("steps[%d]", i)
		add(prefix+".id", step.ID)
		add(prefix+".title", step.Title)
		add(prefix+".description", step.Description)
		add(prefix+".owner", step.Owner)
		add(prefix+".dueDate", step.DueDate)
		add(prefix+".sourceType", step.SourceType)
		add(prefix+".policyId", step.PolicyID)
		add(prefix+".policyUrl", step.PolicyURL)
		add(prefix+".policyVersion", step.PolicyVersion)
		for j, warning := range step.Warnings {
			add(fmt.Sprintf("%s.warnings[%d]", prefix, j), warning)
		}
	}
	for i, ref := range plan.Links {
		prefix := fmt.Sprintf("links[%d]", i)
		add(prefix+".id", ref.ID)
		add(prefix+".title", ref.Title)
		add(prefix+".version", ref.Version)
		add(prefix+".status", ref.Status)
		add(prefix+".url", ref.URL)
		add(prefix+".supersededBy", ref.SupersededBy)
		add(prefix+".owner", ref.Owner)
	}
	for i, ack := range plan.Acknowledgements {
		prefix := fmt.Sprintf("acknowledgements[%d]", i)
		add(prefix+".id", ack.ID)
		add(prefix+".title", ack.Title)
		add(prefix+".policyId", ack.PolicyID)
		add(prefix+".owner", ack.Owner)
		add(prefix+".dueDate", ack.DueDate)
	}
	for i, diag := range plan.Diagnostics {
		prefix := fmt.Sprintf("diagnostics[%d]", i)
		add(prefix+".code", diag.Code)
		add(prefix+".severity", diag.Severity)
		add(prefix+".target", diag.Target)
		add(prefix+".message", diag.Message)
	}

	if err := adapters.ValidateNoSensitiveHRData(fields); err != nil {
		return fmt.Errorf("onboarding planner rejected model output: %w", err)
	}
	return nil
}

type policyLookup struct {
	currentByID  map[string]adapters.PolicyDocument
	currentByURL map[string]adapters.PolicyDocument
	retiredByID  map[string]adapters.PolicyDocument
	retiredByURL map[string]adapters.PolicyDocument
	allByID      map[string]adapters.PolicyDocument
	allByURL     map[string]adapters.PolicyDocument
}

func buildPolicyLookup(retrieved adapters.PolicyRetrievalResult) policyLookup {
	lookup := policyLookup{
		currentByID:  make(map[string]adapters.PolicyDocument),
		currentByURL: make(map[string]adapters.PolicyDocument),
		retiredByID:  make(map[string]adapters.PolicyDocument),
		retiredByURL: make(map[string]adapters.PolicyDocument),
		allByID:      make(map[string]adapters.PolicyDocument),
		allByURL:     make(map[string]adapters.PolicyDocument),
	}
	addDoc := func(doc adapters.PolicyDocument, current bool) {
		idKey := strings.ToLower(strings.TrimSpace(doc.ID))
		urlKey := strings.TrimSpace(doc.URL)
		if idKey != "" {
			if _, exists := lookup.allByID[idKey]; !exists {
				lookup.allByID[idKey] = doc
			}
			if current {
				lookup.currentByID[idKey] = doc
			} else {
				lookup.retiredByID[idKey] = doc
			}
		}
		if urlKey != "" {
			if _, exists := lookup.allByURL[urlKey]; !exists {
				lookup.allByURL[urlKey] = doc
			}
			if current {
				lookup.currentByURL[urlKey] = doc
			} else {
				lookup.retiredByURL[urlKey] = doc
			}
		}
	}
	for _, doc := range retrieved.Matched {
		addDoc(doc, true)
	}
	for _, doc := range retrieved.Outdated {
		addDoc(doc, false)
	}
	return lookup
}

func validateAndReconcilePlan(plan *OnboardingPlan, retrieved adapters.PolicyRetrievalResult) error {
	lookup := buildPolicyLookup(retrieved)

	for i := range plan.Steps {
		if err := validateStepCitation(i, &plan.Steps[i], lookup); err != nil {
			return err
		}
	}

	seenIDs := make(map[string]struct{}, len(plan.Links))
	seenURLs := make(map[string]struct{}, len(plan.Links))
	links := make([]PolicyRef, 0, len(plan.Links)+len(retrieved.Matched)+len(retrieved.Outdated))
	appendTrustedLink := func(ref PolicyRef) {
		idKey := strings.ToLower(strings.TrimSpace(ref.ID))
		if idKey != "" {
			if _, exists := seenIDs[idKey]; exists {
				return
			}
			seenIDs[idKey] = struct{}{}
		}
		urlKey := strings.TrimSpace(ref.URL)
		if urlKey != "" {
			if _, exists := seenURLs[urlKey]; exists {
				return
			}
			seenURLs[urlKey] = struct{}{}
		}
		links = append(links, ref)
	}

	for i, ref := range plan.Links {
		canonical, err := validateLinkCitation(i, ref, lookup)
		if err != nil {
			return err
		}
		appendTrustedLink(canonical)
	}
	for _, doc := range retrieved.Matched {
		appendTrustedLink(policyRefFromDocument(doc))
	}
	for _, doc := range retrieved.Outdated {
		appendTrustedLink(policyRefFromDocument(doc))
	}
	plan.Links = links
	return nil
}

func validateStepCitation(index int, step *OnboardingStep, lookup policyLookup) error {
	id := strings.TrimSpace(step.PolicyID)
	url := strings.TrimSpace(step.PolicyURL)
	version := strings.TrimSpace(step.PolicyVersion)
	if id == "" && url == "" && version == "" {
		return nil
	}

	var (
		doc   adapters.PolicyDocument
		found bool
	)
	if id != "" {
		if _, stale := lookup.retiredByID[strings.ToLower(id)]; stale {
			return fmt.Errorf("onboarding planner rejected model output: step[%d] cites a stale or retired policy", index)
		}
		matched, ok := lookup.currentByID[strings.ToLower(id)]
		if !ok {
			return fmt.Errorf("onboarding planner rejected model output: step[%d] cites a forged policy reference", index)
		}
		doc = matched
		found = true
	}
	if url != "" {
		if _, stale := lookup.retiredByURL[url]; stale {
			return fmt.Errorf("onboarding planner rejected model output: step[%d] cites a stale or retired policy", index)
		}
		matched, ok := lookup.currentByURL[url]
		if !ok {
			return fmt.Errorf("onboarding planner rejected model output: step[%d] cites a forged policy reference", index)
		}
		if found && !strings.EqualFold(strings.TrimSpace(doc.ID), strings.TrimSpace(matched.ID)) {
			return fmt.Errorf("onboarding planner rejected model output: step[%d] cites a forged policy reference", index)
		}
		doc = matched
		found = true
	}
	if !found {
		return fmt.Errorf("onboarding planner rejected model output: step[%d] cites a forged policy reference", index)
	}
	if version != "" && !strings.EqualFold(strings.TrimSpace(doc.Version), version) {
		return fmt.Errorf("onboarding planner rejected model output: step[%d] cites a forged policy version", index)
	}

	step.PolicyID = doc.ID
	step.PolicyURL = doc.URL
	step.PolicyVersion = doc.Version
	isGuidance := strings.EqualFold(strings.TrimSpace(doc.Status), PolicyStatusInternalGuidance) || strings.TrimSpace(doc.URL) == ""
	if isGuidance {
		step.InternalGuidance = true
		step.SourceType = SourceTypeInternalGuidance
	} else {
		step.InternalGuidance = false
		step.SourceType = SourceTypePolicy
	}
	return nil
}

func validateLinkCitation(index int, ref PolicyRef, lookup policyLookup) (PolicyRef, error) {
	id := strings.TrimSpace(ref.ID)
	url := strings.TrimSpace(ref.URL)
	version := strings.TrimSpace(ref.Version)
	if id == "" && url == "" {
		return PolicyRef{}, fmt.Errorf("onboarding planner rejected model output: links[%d] is missing a trusted policy identifier", index)
	}

	var (
		doc   adapters.PolicyDocument
		found bool
	)
	if id != "" {
		matched, ok := lookup.allByID[strings.ToLower(id)]
		if !ok {
			return PolicyRef{}, fmt.Errorf("onboarding planner rejected model output: links[%d] cites a forged policy reference", index)
		}
		doc = matched
		found = true
	}
	if url != "" {
		matched, ok := lookup.allByURL[url]
		if !ok {
			return PolicyRef{}, fmt.Errorf("onboarding planner rejected model output: links[%d] cites a forged policy reference", index)
		}
		if found && !strings.EqualFold(strings.TrimSpace(doc.ID), strings.TrimSpace(matched.ID)) {
			return PolicyRef{}, fmt.Errorf("onboarding planner rejected model output: links[%d] cites a forged policy reference", index)
		}
		doc = matched
		found = true
	}
	if !found {
		return PolicyRef{}, fmt.Errorf("onboarding planner rejected model output: links[%d] cites a forged policy reference", index)
	}
	if version != "" && !strings.EqualFold(strings.TrimSpace(doc.Version), version) {
		return PolicyRef{}, fmt.Errorf("onboarding planner rejected model output: links[%d] cites a forged policy version", index)
	}
	if status := strings.ToLower(strings.TrimSpace(ref.Status)); status != "" && status != strings.ToLower(strings.TrimSpace(doc.Status)) {
		return PolicyRef{}, fmt.Errorf("onboarding planner rejected model output: links[%d] cites a forged policy status", index)
	}

	return policyRefFromDocument(doc), nil
}

func stripJSONCodeFence(raw string) string {
	trimmed := strings.TrimSpace(raw)
	if !strings.HasPrefix(trimmed, "```") {
		return trimmed
	}

	lines := strings.Split(trimmed, "\n")
	if len(lines) >= 2 && strings.HasPrefix(strings.TrimSpace(lines[0]), "```") {
		lines = lines[1:]
		if len(lines) > 0 && strings.TrimSpace(lines[len(lines)-1]) == "```" {
			lines = lines[:len(lines)-1]
		}
		return strings.TrimSpace(strings.Join(lines, "\n"))
	}
	return trimmed
}

// FormatPlanMarkdown renders an OnboardingPlan as clean, human-readable Markdown
// surfacing missing owners, missing due dates, outdated policies, internal guidance,
// redactions, acknowledgements, and the mandatory HR review notice.
func FormatPlanMarkdown(plan OnboardingPlan) string {
	var b strings.Builder

	notice := strings.TrimSpace(plan.Notice)
	if notice == "" {
		notice = DefaultNonHRSystemNotice
	}
	planOwner := strings.TrimSpace(plan.Owner)
	if isMissingOwner(planOwner) {
		planOwner = "[MISSING OWNER]"
	}

	b.WriteString("# Employee Onboarding Plan\n\n")
	fmt.Fprintf(&b, "- **Employee Role:** %s\n", plan.Employee.Role)
	fmt.Fprintf(&b, "- **Location:** %s\n", plan.Employee.Location)
	fmt.Fprintf(&b, "- **Start Date:** %s\n", plan.Employee.StartDate)
	fmt.Fprintf(&b, "- **Plan Owner:** %s\n\n", planOwner)
	fmt.Fprintf(&b, "> **Notice:** %s\n\n", notice)

	b.WriteString("## Warnings & Diagnostics\n\n")
	if len(plan.Diagnostics) == 0 {
		b.WriteString("- None.\n\n")
	} else {
		for _, diag := range plan.Diagnostics {
			sev := strings.ToUpper(strings.TrimSpace(diag.Severity))
			if sev == "" {
				sev = "INFO"
			}
			fmt.Fprintf(&b, "- **[%s] %s** (`%s`): %s\n", sev, diag.Code, diag.Target, diag.Message)
		}
		b.WriteString("\n")
	}

	b.WriteString("## Onboarding Steps\n\n")
	if len(plan.Steps) == 0 {
		b.WriteString("- No onboarding steps generated.\n\n")
	} else {
		for i, step := range plan.Steps {
			owner := strings.TrimSpace(step.Owner)
			if isMissingOwner(owner) {
				owner = "[MISSING OWNER]"
			}
			dueDate := strings.TrimSpace(step.DueDate)
			if isMissingOrInvalidDate(dueDate) {
				dueDate = "[MISSING DUE DATE]"
			}

			var source string
			if step.InternalGuidance || step.SourceType == SourceTypeInternalGuidance {
				source = "[Internal Guidance]"
				if step.PolicyID != "" {
					if step.PolicyVersion != "" {
						source = fmt.Sprintf("[Internal Guidance] %s (%s)", step.PolicyID, step.PolicyVersion)
					} else {
						source = fmt.Sprintf("[Internal Guidance] %s", step.PolicyID)
					}
				}
			} else {
				label := step.PolicyID
				if step.PolicyVersion != "" {
					label = strings.TrimSpace(label + " " + step.PolicyVersion)
				}
				if label == "" {
					label = step.PolicyURL
				}
				if step.PolicyURL != "" {
					source = fmt.Sprintf("[%s](%s)", label, step.PolicyURL)
				} else {
					source = label
				}
			}

			fmt.Fprintf(&b, "%d. **%s** (`%s`)\n", i+1, step.Title, step.ID)
			fmt.Fprintf(&b, "   - **Owner:** %s\n", owner)
			fmt.Fprintf(&b, "   - **Due Date:** %s\n", dueDate)
			fmt.Fprintf(&b, "   - **Source:** %s\n", source)
			if desc := strings.TrimSpace(step.Description); desc != "" {
				fmt.Fprintf(&b, "   - **Details:** %s\n", desc)
			}
			for _, w := range step.Warnings {
				fmt.Fprintf(&b, "   - **Warning:** %s\n", w)
			}
		}
		b.WriteString("\n")
	}

	b.WriteString("## Policy References\n\n")
	if len(plan.Links) == 0 {
		b.WriteString("- None.\n\n")
	} else {
		for _, ref := range plan.Links {
			owner := strings.TrimSpace(ref.Owner)
			if isMissingOwner(owner) {
				owner = "[MISSING OWNER]"
			}
			urlText := strings.TrimSpace(ref.URL)
			if urlText == "" {
				urlText = "N/A (internal guidance)"
			}
			superseded := ""
			if strings.TrimSpace(ref.SupersededBy) != "" {
				superseded = fmt.Sprintf(" | Superseded by: `%s`", ref.SupersededBy)
			}
			fmt.Fprintf(&b, "- `%s` — **%s** (%s, status: `%s`, owner: %s) — %s%s\n",
				ref.ID, ref.Title, ref.Version, ref.Status, owner, urlText, superseded)
		}
		b.WriteString("\n")
	}

	b.WriteString("## Acknowledgements\n\n")
	if len(plan.Acknowledgements) == 0 {
		b.WriteString("- None.\n\n")
	} else {
		for _, ack := range plan.Acknowledgements {
			owner := strings.TrimSpace(ack.Owner)
			if isMissingOwner(owner) {
				owner = "[MISSING OWNER]"
			}
			dueDate := strings.TrimSpace(ack.DueDate)
			if isMissingOrInvalidDate(dueDate) {
				dueDate = "[MISSING DUE DATE]"
			}
			reqText := "optional"
			if ack.Required {
				reqText = "required"
			}
			stateText := "pending"
			if ack.Acknowledged {
				stateText = "acknowledged"
			}
			fmt.Fprintf(&b, "- `%s` — **%s** (policy: `%s`, owner: %s, due: %s, %s, status: %s)\n",
				ack.ID, ack.Title, ack.PolicyID, owner, dueDate, reqText, stateText)
		}
		b.WriteString("\n")
	}

	hrReview := "no"
	if plan.HRReviewRequired {
		hrReview = "yes"
	}
	fmt.Fprintf(&b, "HR Review Required: %s\n", hrReview)

	return b.String()
}
