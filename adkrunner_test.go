package main

import (
	"context"
	"strings"
	"testing"

	"google.golang.org/adk/v2/model"
)

func TestResolveModelName(t *testing.T) {
	tests := []struct {
		name     string
		cfgModel string
		envModel string
		want     string
	}{
		{
			name: "defaults to gemini-flash-latest when unset",
			want: DefaultModelName,
		},
		{
			name:     "uses ADK_MODEL env var when config model empty",
			envModel: "gemini-2.5-flash",
			want:     "gemini-2.5-flash",
		},
		{
			name:     "explicit config model overrides ADK_MODEL",
			cfgModel: "gemini-2.5-pro",
			envModel: "gemini-2.5-flash",
			want:     "gemini-2.5-pro",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Setenv("ADK_MODEL", tt.envModel)
			got := ResolveModelName(tt.cfgModel)
			if got != tt.want {
				t.Fatalf("ResolveModelName(%q) = %q, want %q", tt.cfgModel, got, tt.want)
			}
		})
	}
}

func TestResolveModelModes(t *testing.T) {
	tests := []struct {
		name    string
		cfg     ADKConfig
		envKey  string
		wantErr string
	}{
		{
			name: "offline mode works without GOOGLE_API_KEY",
			cfg:  ADKConfig{Mode: ModeOffline},
		},
		{
			name:    "live mode rejects missing GOOGLE_API_KEY",
			cfg:     ADKConfig{Mode: ModeLive},
			wantErr: "GOOGLE_API_KEY",
		},
		{
			name:    "unknown mode returns error",
			cfg:     ADKConfig{Mode: "invalid"},
			wantErr: "unsupported mode",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Setenv("GOOGLE_API_KEY", tt.envKey)
			llm, err := ResolveModel(context.Background(), tt.cfg)
			if tt.wantErr != "" {
				if err == nil || !strings.Contains(err.Error(), tt.wantErr) {
					t.Fatalf("ResolveModel() err = %v, want substring %q", err, tt.wantErr)
				}
				return
			}
			if err != nil {
				t.Fatalf("ResolveModel() unexpected error: %v", err)
			}
			if llm == nil {
				t.Fatal("ResolveModel() returned nil model")
			}
		})
	}
}

func TestRunADKSessionOfflineSmoke(t *testing.T) {
	t.Setenv("GOOGLE_API_KEY", "")

	res, err := RunADKSession(
		context.Background(),
		ADKConfig{
			AppName:     "employee_onboarding_test",
			AgentName:   "onboarding_agent",
			Description: "Smoke test onboarding agent.",
			Instruction: "Generate an onboarding plan.",
			Mode:        ModeOffline,
			OfflineModel: &StaticOfflineModel{
				modelName: "offline-smoke",
				responder: func(_ *model.LLMRequest) string {
					return "smoke-plan-ok"
				},
			},
		},
		"emp-backend-01",
		"sess-backend-01",
		map[string]any{"employee_role": "backend engineer"},
		"Create first-week checklist",
	)
	if err != nil {
		t.Fatalf("RunADKSession() error = %v", err)
	}
	if res.SessionID != "sess-backend-01" {
		t.Fatalf("SessionID = %q, want %q", res.SessionID, "sess-backend-01")
	}
	if res.Text != "smoke-plan-ok" {
		t.Fatalf("Text = %q, want %q", res.Text, "smoke-plan-ok")
	}
}
