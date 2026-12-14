package main

import (
	"context"
	"errors"
	"fmt"
	"iter"
	"os"
	"strings"

	"google.golang.org/adk/v2/agent"
	"google.golang.org/adk/v2/agent/llmagent"
	"google.golang.org/adk/v2/model"
	"google.golang.org/adk/v2/model/gemini"
	"google.golang.org/adk/v2/runner"
	"google.golang.org/adk/v2/session"
	"google.golang.org/adk/v2/tool"
	"google.golang.org/genai"
)

const (
	// DefaultModelName is the default Gemini model used in live mode.
	DefaultModelName = "gemini-flash-latest"
	// ModeOffline selects the deterministic offline ADK model provider.
	ModeOffline = "offline"
	// ModeLive selects the Gemini API ADK model provider.
	ModeLive = "live"
)

// ADKConfig configures a single ADK Go v2 agent execution.
type ADKConfig struct {
	AppName      string
	AgentName    string
	Description  string
	Instruction  string
	Mode         string
	ModelName    string
	APIKey       string
	Tools        []tool.Tool
	OutputSchema *genai.Schema
	OutputKey    string
	OfflineModel model.LLM
}

// RunResult captures the observed output of a scoped ADK session run.
type RunResult struct {
	SessionID string
	UserID    string
	ModelName string
	Text      string
	ToolCalls []string
}

// ResolveModelName returns cfgModel if set, else ADK_MODEL env var, else DefaultModelName.
func ResolveModelName(cfgModel string) string {
	if trimmed := strings.TrimSpace(cfgModel); trimmed != "" {
		return trimmed
	}
	if envModel := strings.TrimSpace(os.Getenv("ADK_MODEL")); envModel != "" {
		return envModel
	}
	return DefaultModelName
}

// ResolveModel builds either the live Gemini model.LLM or a deterministic offline model.LLM.
func ResolveModel(ctx context.Context, cfg ADKConfig) (model.LLM, error) {
	mode := strings.ToLower(strings.TrimSpace(cfg.Mode))
	if mode == "" {
		mode = ModeOffline
	}

	modelName := ResolveModelName(cfg.ModelName)

	switch mode {
	case ModeOffline:
		if cfg.OfflineModel != nil {
			return cfg.OfflineModel, nil
		}
		return &StaticOfflineModel{
			modelName: "offline-deterministic",
		}, nil
	case ModeLive:
		apiKey := strings.TrimSpace(cfg.APIKey)
		if apiKey == "" {
			apiKey = strings.TrimSpace(os.Getenv("GOOGLE_API_KEY"))
		}
		if apiKey == "" {
			return nil, errors.New("live mode requires GOOGLE_API_KEY to be set")
		}
		return gemini.NewModel(ctx, modelName, &genai.ClientConfig{
			APIKey:  apiKey,
			Backend: genai.BackendGeminiAPI,
		})
	default:
		return nil, fmt.Errorf("unsupported mode %q: expected %q or %q", cfg.Mode, ModeOffline, ModeLive)
	}
}

// RunADKSession executes one employee-scoped ADK Go v2 session and collects the final model text.
func RunADKSession(
	ctx context.Context,
	cfg ADKConfig,
	userID string,
	sessionID string,
	initialState map[string]any,
	prompt string,
) (RunResult, error) {
	if strings.TrimSpace(prompt) == "" {
		return RunResult{}, errors.New("prompt must not be empty")
	}
	if strings.TrimSpace(cfg.AppName) == "" {
		cfg.AppName = "employee_onboarding_agent"
	}
	if strings.TrimSpace(cfg.AgentName) == "" {
		cfg.AgentName = "case_55_employee_onboarding"
	}
	if strings.TrimSpace(userID) == "" {
		userID = "new-employee"
	}

	llm, err := ResolveModel(ctx, cfg)
	if err != nil {
		return RunResult{}, err
	}

	ag, err := llmagent.New(llmagent.Config{
		Name:         cfg.AgentName,
		Description:  cfg.Description,
		Model:        llm,
		Instruction:  cfg.Instruction,
		Tools:        cfg.Tools,
		OutputSchema: cfg.OutputSchema,
		OutputKey:    cfg.OutputKey,
	})
	if err != nil {
		return RunResult{}, fmt.Errorf("create ADK llmagent: %w", err)
	}

	sessSvc := session.InMemoryService()
	created, err := sessSvc.Create(ctx, &session.CreateRequest{
		AppName:   cfg.AppName,
		UserID:    userID,
		SessionID: sessionID,
		State:     initialState,
	})
	if err != nil {
		return RunResult{}, fmt.Errorf("create scoped ADK session: %w", err)
	}

	r, err := runner.New(runner.Config{
		AppName:        cfg.AppName,
		Agent:          ag,
		SessionService: sessSvc,
	})
	if err != nil {
		return RunResult{}, fmt.Errorf("create ADK runner: %w", err)
	}

	msg := genai.NewContentFromText(prompt, genai.RoleUser)
	res := RunResult{
		SessionID: created.Session.ID(),
		UserID:    userID,
		ModelName: llm.Name(),
	}

	var finalParts []string
	for ev, err := range r.Run(ctx, userID, created.Session.ID(), msg, agent.RunConfig{}) {
		if err != nil {
			return RunResult{}, fmt.Errorf("run ADK session: %w", err)
		}
		if ev == nil || ev.Content == nil {
			continue
		}
		for _, p := range ev.Content.Parts {
			if p.FunctionCall != nil {
				res.ToolCalls = append(res.ToolCalls, p.FunctionCall.Name)
			}
			if ev.Author == cfg.AgentName && p.Text != "" {
				finalParts = append(finalParts, p.Text)
			}
		}
	}

	if len(finalParts) > 0 {
		res.Text = finalParts[len(finalParts)-1]
	}

	return res, nil
}

// StaticOfflineModel is a minimal deterministic model.LLM used for smoke tests and offline bootstrap.
type StaticOfflineModel struct {
	modelName string
	responder func(req *model.LLMRequest) string
}

// Name returns the model identifier.
func (m *StaticOfflineModel) Name() string {
	if m.modelName == "" {
		return "offline-deterministic"
	}
	return m.modelName
}

// Capabilities reports native support for schema + tools in deterministic offline mode.
func (m *StaticOfflineModel) Capabilities() model.Capabilities {
	return model.Capabilities{AcceptsOutputSchemaAndTools: true}
}

// GenerateContent yields a single deterministic LLMResponse without external API calls.
func (m *StaticOfflineModel) GenerateContent(_ context.Context, req *model.LLMRequest, _ bool) iter.Seq2[*model.LLMResponse, error] {
	return func(yield func(*model.LLMResponse, error) bool) {
		text := "Offline onboarding agent ready (deterministic mode)."
		if m.responder != nil {
			text = m.responder(req)
		}
		yield(&model.LLMResponse{
			Content:      genai.NewContentFromText(text, genai.RoleModel),
			TurnComplete: true,
		}, nil)
	}
}
