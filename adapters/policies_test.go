package adapters

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
)

func TestSanitizeText(t *testing.T) {
	tests := []struct {
		name               string
		input              string
		wantContains       []string
		wantNotContains    []string
		wantCategories     []string
		wantMinFindings    int
	}{
		{
			name:            "redacts SSN",
			input:           "Verify employee identity; never store SSN 123-45-6789 in onboarding docs.",
			wantContains:    []string{"[REDACTED:SSN]"},
			wantNotContains: []string{"123-45-6789"},
			wantCategories:  []string{"SSN"},
			wantMinFindings: 1,
		},
		{
			name:            "redacts dollar salary figure and labeled salary",
			input:           "Offer details: Salary: $185,000 annual base and sign-on bonus of $25,000.",
			wantContains:    []string{"[REDACTED:COMPENSATION]"},
			wantNotContains: []string{"$185,000", "$25,000"},
			wantCategories:  []string{"COMPENSATION"},
			wantMinFindings: 1,
		},
		{
			name:            "redacts standalone currency compensation",
			input:           "Target total package is $185,000 with equity grant of 10,000 shares.",
			wantContains:    []string{"[REDACTED:COMPENSATION]"},
			wantNotContains: []string{"$185,000"},
			wantCategories:  []string{"COMPENSATION"},
			wantMinFindings: 1,
		},
		{
			name:            "redacts medical and HIPAA disclosures",
			input:           "Submit medical accommodation and HIPAA health condition diagnosis or prescription records directly to HR.",
			wantContains:    []string{"[REDACTED:MEDICAL]"},
			wantNotContains: []string{"medical accommodation", "HIPAA", "health condition", "diagnosis", "prescription"},
			wantCategories:  []string{"MEDICAL"},
			wantMinFindings: 4,
		},
		{
			name:            "redacts banking routing account and IBAN",
			input:           "Direct deposit uses routing number: 021000021, bank account 9876543210, or IBAN DE89370400440532013000.",
			wantContains:    []string{"[REDACTED:BANKING]"},
			wantNotContains: []string{"021000021", "9876543210", "DE89370400440532013000"},
			wantCategories:  []string{"BANKING"},
			wantMinFindings: 3,
		},
		{
			name:            "redacts mixed sensitive HR categories",
			input:           "SSN 123-45-6789 | Salary: $185,000 | HIPAA medical accommodation | routing number 021000021",
			wantContains:    []string{"[REDACTED:SSN]", "[REDACTED:COMPENSATION]", "[REDACTED:MEDICAL]", "[REDACTED:BANKING]"},
			wantNotContains: []string{"123-45-6789", "$185,000", "HIPAA", "medical accommodation", "021000021"},
			wantCategories:  []string{"SSN", "COMPENSATION", "MEDICAL", "BANKING"},
			wantMinFindings: 4,
		},
		{
			name:            "leaves clean policy prose unchanged",
			input:           "Complete security awareness training within 3 business days and review the engineering code of conduct.",
			wantContains:    []string{"security awareness training", "code of conduct"},
			wantNotContains: []string{"[REDACTED:"},
			wantMinFindings: 0,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			sanitized, findings := SanitizeText(tt.input)

			for _, sub := range tt.wantContains {
				if !strings.Contains(sanitized, sub) {
					t.Errorf("SanitizeText() = %q, want substring %q", sanitized, sub)
				}
			}
			for _, forbidden := range tt.wantNotContains {
				if strings.Contains(strings.ToLower(sanitized), strings.ToLower(forbidden)) {
					t.Errorf("SanitizeText() = %q, must not contain %q", sanitized, forbidden)
				}
				for _, f := range findings {
					if strings.Contains(strings.ToLower(f.MatchPreview), strings.ToLower(forbidden)) {
						t.Errorf("finding MatchPreview %q leaked raw sensitive value %q", f.MatchPreview, forbidden)
					}
					if strings.Contains(strings.ToLower(f.Context), strings.ToLower(forbidden)) {
						t.Errorf("finding Context %q leaked raw sensitive value %q", f.Context, forbidden)
					}
				}
			}
			if len(findings) < tt.wantMinFindings {
				t.Fatalf("len(findings) = %d, want at least %d (findings=%+v)", len(findings), tt.wantMinFindings, findings)
			}
			if tt.wantMinFindings == 0 && len(findings) != 0 {
				t.Fatalf("len(findings) = %d, want 0 (findings=%+v)", len(findings), findings)
			}

			gotCats := make(map[string]bool)
			for _, f := range findings {
				gotCats[f.Category] = true
				if f.Category == "" {
					t.Error("finding has empty Category")
				}
				if f.MatchPreview == "" {
					t.Error("finding has empty MatchPreview")
				}
			}
			for _, wantCat := range tt.wantCategories {
				if !gotCats[wantCat] {
					t.Errorf("missing expected category %q in findings %+v", wantCat, findings)
				}
			}
		})
	}
}

func TestContainsSensitiveHRData(t *testing.T) {
	tests := []struct {
		name  string
		input string
		want  bool
	}{
		{name: "clean text", input: "Request laptop and VPN setup from IT.", want: false},
		{name: "ssn", input: "Tax form with 123-45-6789", want: true},
		{name: "compensation", input: "Base pay $185,000", want: true},
		{name: "medical", input: "Needs HIPAA review", want: true},
		{name: "banking", input: "Routing number 021000021", want: true},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := ContainsSensitiveHRData(tt.input); got != tt.want {
				t.Errorf("ContainsSensitiveHRData(%q) = %v, want %v", tt.input, got, tt.want)
			}
		})
	}
}

func TestValidateNoSensitiveHRData(t *testing.T) {
	tests := []struct {
		name         string
		fields       map[string]string
		wantErr      bool
		wantSubstrs  []string
	}{
		{
			name: "all clean fields",
			fields: map[string]string{
				"title": "Complete security training",
				"owner": "Security & Compliance",
			},
			wantErr: false,
		},
		{
			name: "single tainted field with SSN",
			fields: map[string]string{
				"title": "Verify 123-45-6789",
				"owner": "People Operations",
			},
			wantErr:     true,
			wantSubstrs: []string{"title", "SSN"},
		},
		{
			name: "multiple tainted fields",
			fields: map[string]string{
				"notes": "Salary: $185,000",
				"owner": "HIPAA coordinator",
			},
			wantErr:     true,
			wantSubstrs: []string{"notes", "COMPENSATION", "owner", "MEDICAL"},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			err := ValidateNoSensitiveHRData(tt.fields)
			if (err != nil) != tt.wantErr {
				t.Fatalf("ValidateNoSensitiveHRData() error = %v, wantErr %v", err, tt.wantErr)
			}
			if err != nil {
				for _, sub := range tt.wantSubstrs {
					if !strings.Contains(err.Error(), sub) {
						t.Errorf("error %q missing expected substring %q", err.Error(), sub)
					}
				}
			}
		})
	}
}

func TestHandbookPolicyStoreRetrieval(t *testing.T) {
	handbookPath := filepath.Join("..", "testdata", "handbook.md")
	store, err := NewHandbookPolicyStoreFromFile(handbookPath)
	if err != nil {
		t.Fatalf("NewHandbookPolicyStoreFromFile(%q) unexpected error: %v", handbookPath, err)
	}

	tests := []struct {
		name               string
		query              PolicyQuery
		wantMatchedIDs     []string
		wantNotMatchedIDs  []string
		wantOutdatedIDs    []string
		wantNotOutdatedIDs []string
	}{
		{
			name: "backend engineer remote receives engineering remote core internal guidance and outdated warnings",
			query: PolicyQuery{
				Role:     "backend engineer",
				Location: "remote",
			},
			wantMatchedIDs:     []string{"POL-SEC-001", "POL-ENG-002", "POL-REM-001", "POL-ONB-004", "GUIDE-ENG-001", "POL-HR-005"},
			wantNotMatchedIDs:  []string{"POL-COM-003", "POL-ONS-001", "POL-REM-000", "POL-ENG-001"},
			wantOutdatedIDs:    []string{"POL-REM-000", "POL-ENG-001"},
			wantNotOutdatedIDs: []string{},
		},
		{
			name: "sales onsite receives commercial onsite core and only company-wide superseded policy",
			query: PolicyQuery{
				Role:     "sales",
				Location: "onsite",
			},
			wantMatchedIDs:     []string{"POL-SEC-001", "POL-COM-003", "POL-ONS-001", "POL-ONB-004", "POL-HR-005"},
			wantNotMatchedIDs:  []string{"POL-ENG-002", "POL-REM-001", "GUIDE-ENG-001"},
			wantOutdatedIDs:    []string{"POL-REM-000"},
			wantNotOutdatedIDs: []string{"POL-ENG-001"},
		},
		{
			name: "product manager remote case-insensitive query",
			query: PolicyQuery{
				Role:            "  Product Manager ",
				Location:        "REMOTE",
				IncludeOutdated: true,
			},
			wantMatchedIDs:     []string{"POL-SEC-001", "POL-COM-003", "POL-REM-001", "POL-ONB-004", "POL-HR-005"},
			wantNotMatchedIDs:  []string{"POL-ENG-002", "POL-ONS-001", "GUIDE-ENG-001"},
			wantOutdatedIDs:    []string{"POL-REM-000"},
			wantNotOutdatedIDs: []string{"POL-ENG-001"},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			res, err := store.RetrievePolicies(context.Background(), tt.query)
			if err != nil {
				t.Fatalf("RetrievePolicies() unexpected error: %v", err)
			}

			matchedByID := make(map[string]PolicyDocument, len(res.Matched))
			for _, doc := range res.Matched {
				matchedByID[doc.ID] = doc
				if ContainsSensitiveHRData(doc.Title) || ContainsSensitiveHRData(doc.Summary) || ContainsSensitiveHRData(doc.Content) {
					t.Errorf("matched policy %s leaked sensitive HR data", doc.ID)
				}
			}

			outdatedByID := make(map[string]PolicyDocument, len(res.Outdated))
			for _, doc := range res.Outdated {
				outdatedByID[doc.ID] = doc
				if ContainsSensitiveHRData(doc.Title) || ContainsSensitiveHRData(doc.Summary) || ContainsSensitiveHRData(doc.Content) {
					t.Errorf("outdated policy %s leaked sensitive HR data", doc.ID)
				}
			}

			for _, id := range tt.wantMatchedIDs {
				if _, ok := matchedByID[id]; !ok {
					t.Errorf("expected matched policy %s not found; got matched=%v", id, mapKeys(matchedByID))
				}
			}
			for _, id := range tt.wantNotMatchedIDs {
				if _, ok := matchedByID[id]; ok {
					t.Errorf("unexpected policy %s found in matched", id)
				}
			}
			for _, id := range tt.wantOutdatedIDs {
				doc, ok := outdatedByID[id]
				if !ok {
					t.Errorf("expected outdated policy %s not found; got outdated=%v", id, mapKeys(outdatedByID))
					continue
				}
				if doc.SupersededBy == "" {
					t.Errorf("outdated policy %s missing SupersededBy reference", id)
				}
			}
			for _, id := range tt.wantNotOutdatedIDs {
				if _, ok := outdatedByID[id]; ok {
					t.Errorf("unexpected policy %s found in outdated", id)
				}
			}

			// Verify missing owner and missing due date surfacing on POL-ONB-004.
			if doc, ok := matchedByID["POL-ONB-004"]; ok {
				if doc.Owner != "" {
					t.Errorf("POL-ONB-004 Owner = %q, want blank to surface missing owner", doc.Owner)
				}
				if doc.DueOffsetDays != nil {
					t.Errorf("POL-ONB-004 DueOffsetDays = %d, want nil to surface missing due date", *doc.DueOffsetDays)
				}
			}

			// Verify internal guidance fallback on GUIDE-ENG-001 when present.
			if doc, ok := matchedByID["GUIDE-ENG-001"]; ok {
				if doc.Status != "internal_guidance" {
					t.Errorf("GUIDE-ENG-001 Status = %q, want internal_guidance", doc.Status)
				}
				if doc.URL != "" {
					t.Errorf("GUIDE-ENG-001 URL = %q, want blank for internal guidance", doc.URL)
				}
			}

			// Verify sensitive HR redactions were tracked and stripped.
			if res.RedactedCount == 0 || len(res.Redactions) == 0 {
				t.Errorf("expected non-zero sensitive HR redactions from handbook fixture, got count=%d", res.RedactedCount)
			}
			if hrDoc, ok := matchedByID["POL-HR-005"]; ok {
				for _, secret := range []string{"$185,000", "123-45-6789", "HIPAA", "medical accommodation"} {
					if strings.Contains(strings.ToLower(hrDoc.Content), strings.ToLower(secret)) {
						t.Errorf("POL-HR-005 Content still contains secret %q: %s", secret, hrDoc.Content)
					}
					if strings.Contains(strings.ToLower(hrDoc.Summary), strings.ToLower(secret)) {
						t.Errorf("POL-HR-005 Summary still contains secret %q: %s", secret, hrDoc.Summary)
					}
				}
				if len(hrDoc.RedactedFindings) == 0 {
					t.Error("POL-HR-005 expected non-empty RedactedFindings")
				}
			}
		})
	}
}

func TestHandbookPolicyStoreGetPolicyByID(t *testing.T) {
	handbookPath := filepath.Join("..", "testdata", "handbook.md")
	store, err := NewHandbookPolicyStoreFromFile(handbookPath)
	if err != nil {
		t.Fatalf("NewHandbookPolicyStoreFromFile() unexpected error: %v", err)
	}

	tests := []struct {
		name      string
		id        string
		wantFound bool
		wantAck   bool
	}{
		{name: "exact match", id: "POL-SEC-001", wantFound: true, wantAck: true},
		{name: "case-insensitive match", id: "pol-eng-002", wantFound: true, wantAck: true},
		{name: "unknown policy id", id: "POL-UNKNOWN-999", wantFound: false},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			doc, found, err := store.GetPolicyByID(context.Background(), tt.id)
			if err != nil {
				t.Fatalf("GetPolicyByID() unexpected error: %v", err)
			}
			if found != tt.wantFound {
				t.Fatalf("GetPolicyByID(%q) found = %v, want %v", tt.id, found, tt.wantFound)
			}
			if found && doc.AcknowledgementRequired != tt.wantAck {
				t.Errorf("AcknowledgementRequired = %v, want %v", doc.AcknowledgementRequired, tt.wantAck)
			}
		})
	}

	// Verify defensive cloning prevents callers from mutating internal store state.
	doc, found, err := store.GetPolicyByID(context.Background(), "POL-SEC-001")
	if err != nil || !found {
		t.Fatalf("expected POL-SEC-001 to exist, err=%v found=%v", err, found)
	}
	origDays := *doc.DueOffsetDays
	*doc.DueOffsetDays = 999
	doc.Roles[0] = "mutated"

	docAgain, _, _ := store.GetPolicyByID(context.Background(), "POL-SEC-001")
	if *docAgain.DueOffsetDays != origDays {
		t.Errorf("store state was mutated via DueOffsetDays pointer: got %d, want %d", *docAgain.DueOffsetDays, origDays)
	}
	if docAgain.Roles[0] == "mutated" {
		t.Error("store state was mutated via Roles slice")
	}
}

func TestHandbookPolicyStoreErrors(t *testing.T) {
	t.Run("missing file returns error", func(t *testing.T) {
		missing := filepath.Join(t.TempDir(), "does-not-exist.md")
		if _, err := NewHandbookPolicyStoreFromFile(missing); err == nil {
			t.Fatal("expected error for missing handbook file, got nil")
		}
	})

	t.Run("temp file valid handbook loads cleanly", func(t *testing.T) {
		tmpPath := filepath.Join(t.TempDir(), "custom-handbook.md")
		content := "# Custom Handbook\n\n## Core Policy\nID: POL-TMP-001\nVersion: v1.0\nStatus: current\nRoles: all\nLocations: all\nOwner: Security\nDueOffsetDays: 2\nURL: https://policies.example.com/tmp\nAcknowledgement: true\n\nFollow security controls.\n"
		if err := os.WriteFile(tmpPath, []byte(content), 0o600); err != nil {
			t.Fatalf("WriteFile failed: %v", err)
		}
		store, err := NewHandbookPolicyStoreFromFile(tmpPath)
		if err != nil {
			t.Fatalf("NewHandbookPolicyStoreFromFile() unexpected error: %v", err)
		}
		doc, ok, err := store.GetPolicyByID(context.Background(), "POL-TMP-001")
		if err != nil || !ok || doc.Version != "v1.0" {
			t.Fatalf("unexpected lookup result: doc=%+v ok=%v err=%v", doc, ok, err)
		}
	})

	parseTests := []struct {
		name string
		raw  string
	}{
		{
			name: "empty markdown",
			raw:  "# Handbook without sections\n",
		},
		{
			name: "missing policy ID",
			raw:  "## No ID\nVersion: v1.0\nStatus: current\nRoles: all\nLocations: all\n\nBody text.\n",
		},
		{
			name: "invalid status",
			raw:  "## Bad Status\nID: POL-1\nVersion: v1.0\nStatus: archived\nRoles: all\nLocations: all\n\nBody text.\n",
		},
		{
			name: "invalid DueOffsetDays",
			raw:  "## Bad Days\nID: POL-1\nVersion: v1.0\nStatus: current\nRoles: all\nLocations: all\nDueOffsetDays: soon\n\nBody text.\n",
		},
		{
			name: "invalid Acknowledgement boolean",
			raw:  "## Bad Ack\nID: POL-1\nVersion: v1.0\nStatus: current\nRoles: all\nLocations: all\nAcknowledgement: maybe\n\nBody text.\n",
		},
		{
			name: "duplicate policy ID",
			raw:  "## First\nID: POL-1\nVersion: v1.0\nStatus: current\nRoles: all\nLocations: all\n\nFirst body.\n\n## Second\nID: pol-1\nVersion: v2.0\nStatus: current\nRoles: all\nLocations: all\n\nSecond body.\n",
		},
	}

	for _, tt := range parseTests {
		t.Run(tt.name, func(t *testing.T) {
			if _, err := NewHandbookPolicyStoreFromMarkdown(tt.raw); err == nil {
				t.Fatalf("NewHandbookPolicyStoreFromMarkdown() expected error for %s, got nil", tt.name)
			}
		})
	}

	t.Run("cancelled context returns error", func(t *testing.T) {
		store, err := NewHandbookPolicyStoreFromMarkdown("## Core\nID: POL-1\nVersion: v1.0\nStatus: current\nRoles: all\nLocations: all\n\nBody.\n")
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		ctx, cancel := context.WithCancel(context.Background())
		cancel()
		if _, err := store.RetrievePolicies(ctx, PolicyQuery{Role: "backend engineer", Location: "remote"}); err == nil {
			t.Error("RetrievePolicies() with cancelled context expected error, got nil")
		}
		if _, _, err := store.GetPolicyByID(ctx, "POL-1"); err == nil {
			t.Error("GetPolicyByID() with cancelled context expected error, got nil")
		}
	})
}

func TestStaticIdentityAdapter(t *testing.T) {
	adapter := &StaticIdentityAdapter{}

	tests := []struct {
		name           string
		role           string
		location       string
		wantDept       string
		wantOwner      string
		wantTierPrefix string
		wantErr        bool
	}{
		{
			name:           "backend engineer remote",
			role:           "Backend Engineer",
			location:       "Remote",
			wantDept:       "Engineering",
			wantOwner:      "Platform Engineering",
			wantTierPrefix: "engineering-",
		},
		{
			name:           "sales onsite",
			role:           "sales",
			location:       "onsite",
			wantDept:       "Revenue",
			wantOwner:      "Revenue Operations",
			wantTierPrefix: "crm-",
		},
		{
			name:           "product manager remote",
			role:           "Product Manager",
			location:       "remote",
			wantDept:       "Product",
			wantOwner:      "Product Operations",
			wantTierPrefix: "product-",
		},
		{
			name:           "general role fallback",
			role:           "Data Analyst",
			location:       "onsite",
			wantDept:       "General Operations",
			wantOwner:      "People Operations",
			wantTierPrefix: "employee-",
		},
		{
			name:     "empty role rejected",
			role:     "   ",
			location: "remote",
			wantErr:  true,
		},
		{
			name:     "empty location rejected",
			role:     "backend engineer",
			location: "",
			wantErr:  true,
		},
		{
			name:     "sensitive HR data in role rejected",
			role:     "backend engineer 123-45-6789",
			location: "remote",
			wantErr:  true,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			id, err := adapter.ResolveEmployeeProfile(context.Background(), tt.role, tt.location)
			if (err != nil) != tt.wantErr {
				t.Fatalf("ResolveEmployeeProfile() error = %v, wantErr %v", err, tt.wantErr)
			}
			if tt.wantErr {
				return
			}
			if id.Department != tt.wantDept {
				t.Errorf("Department = %q, want %q", id.Department, tt.wantDept)
			}
			if id.DefaultOwner != tt.wantOwner {
				t.Errorf("DefaultOwner = %q, want %q", id.DefaultOwner, tt.wantOwner)
			}
			if !strings.HasPrefix(id.AccessTier, tt.wantTierPrefix) {
				t.Errorf("AccessTier = %q, want prefix %q", id.AccessTier, tt.wantTierPrefix)
			}
			if id.EmployeeScope == "" {
				t.Error("EmployeeScope must not be empty")
			}
		})
	}
}

func TestMemoryTaskStoreAtomicAndConcurrency(t *testing.T) {
	tests := []struct {
		name      string
		batch     []TaskRecord
		wantErr   bool
		wantCount int
	}{
		{
			name: "persists valid least-privilege tasks",
			batch: []TaskRecord{
				{
					ID:            "TASK-1",
					EmployeeScope: "onboarding:backend-engineer:remote",
					Title:         "Complete security training",
					Owner:         "Security & Compliance",
					DueDate:       "2026-06-04",
					PolicyID:      "POL-SEC-001",
					PolicyURL:     "https://policies.example.com/security/code-of-conduct-v2.4",
					SourceType:    "current_policy",
				},
				{
					ID:            "TASK-2",
					EmployeeScope: "onboarding:backend-engineer:remote",
					Title:         "Configure VPN client",
					Owner:         "IT Infrastructure",
					DueDate:       "2026-06-03",
					PolicyID:      "POL-REM-001",
					PolicyURL:     "https://policies.example.com/it/remote-work-vpn-v2.0",
					SourceType:    "current_policy",
				},
			},
			wantErr:   false,
			wantCount: 2,
		},
		{
			name: "rejects entire batch atomically when any record has SSN",
			batch: []TaskRecord{
				{
					ID:            "TASK-OK",
					EmployeeScope: "onboarding:backend-engineer:remote",
					Title:         "Clean task",
					Owner:         "IT",
				},
				{
					ID:            "TASK-BAD",
					EmployeeScope: "onboarding:backend-engineer:remote",
					Title:         "Record SSN 123-45-6789",
					Owner:         "IT",
				},
			},
			wantErr:   true,
			wantCount: 0,
		},
		{
			name: "rejects entire batch atomically when any record has compensation",
			batch: []TaskRecord{
				{
					ID:            "TASK-OK",
					EmployeeScope: "onboarding:sales:onsite",
					Title:         "CRM setup",
					Owner:         "Revenue Operations",
				},
				{
					ID:            "TASK-BAD",
					EmployeeScope: "onboarding:sales:onsite",
					Title:         "Confirm Salary: $185,000",
					Owner:         "People Operations",
				},
			},
			wantErr:   true,
			wantCount: 0,
		},
		{
			name: "rejects entire batch atomically when any record has medical or banking data",
			batch: []TaskRecord{
				{
					ID:            "TASK-BAD",
					EmployeeScope: "onboarding:sales:onsite",
					Title:         "Collect HIPAA medical accommodation and routing number 021000021",
					Owner:         "People Operations",
				},
			},
			wantErr:   true,
			wantCount: 0,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			store := NewMemoryTaskStore()
			err := store.CreateTasks(context.Background(), tt.batch)
			if (err != nil) != tt.wantErr {
				t.Fatalf("CreateTasks() error = %v, wantErr %v", err, tt.wantErr)
			}
			got := store.ListTasks()
			if len(got) != tt.wantCount {
				t.Fatalf("len(ListTasks()) = %d, want %d", len(got), tt.wantCount)
			}
		})
	}

	t.Run("concurrent writes and reads are race-safe", func(t *testing.T) {
		store := NewMemoryTaskStore()
		var wg sync.WaitGroup
		for i := 0; i < 8; i++ {
			wg.Add(1)
			go func(idx int) {
				defer wg.Done()
				_ = store.CreateTasks(context.Background(), []TaskRecord{
					{ID: "TASK", EmployeeScope: "onboarding:eng:remote", Title: "Setup workstation"},
				})
				_ = store.ListTasks()
			}(i)
		}
		wg.Wait()
		if got := len(store.ListTasks()); got != 8 {
			t.Errorf("len(ListTasks()) = %d, want 8", got)
		}
	})
}

func TestMemoryAcknowledgementStoreAtomicAndConcurrency(t *testing.T) {
	tests := []struct {
		name      string
		batch     []AcknowledgementRecord
		wantErr   bool
		wantCount int
	}{
		{
			name: "persists valid acknowledgements",
			batch: []AcknowledgementRecord{
				{
					ID:            "ACK-1",
					EmployeeScope: "onboarding:backend-engineer:remote",
					Title:         "Acknowledge Code of Conduct",
					PolicyID:      "POL-SEC-001",
					Owner:         "Security & Compliance",
					DueDate:       "2026-06-04",
					Required:      true,
				},
			},
			wantErr:   false,
			wantCount: 1,
		},
		{
			name: "rejects entire acknowledgement batch atomically on sensitive HR data",
			batch: []AcknowledgementRecord{
				{
					ID:            "ACK-OK",
					EmployeeScope: "onboarding:backend-engineer:remote",
					Title:         "Acknowledge Security Policy",
					PolicyID:      "POL-SEC-001",
					Required:      true,
				},
				{
					ID:            "ACK-BAD",
					EmployeeScope: "onboarding:backend-engineer:remote",
					Title:         "Sign Salary: $185,000 offer letter",
					PolicyID:      "POL-HR-005",
					Required:      true,
				},
			},
			wantErr:   true,
			wantCount: 0,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			store := NewMemoryAcknowledgementStore()
			err := store.CreateAcknowledgements(context.Background(), tt.batch)
			if (err != nil) != tt.wantErr {
				t.Fatalf("CreateAcknowledgements() error = %v, wantErr %v", err, tt.wantErr)
			}
			got := store.ListAcknowledgements()
			if len(got) != tt.wantCount {
				t.Fatalf("len(ListAcknowledgements()) = %d, want %d", len(got), tt.wantCount)
			}
		})
	}

	t.Run("concurrent writes and reads are race-safe", func(t *testing.T) {
		store := NewMemoryAcknowledgementStore()
		var wg sync.WaitGroup
		for i := 0; i < 8; i++ {
			wg.Add(1)
			go func() {
				defer wg.Done()
				_ = store.CreateAcknowledgements(context.Background(), []AcknowledgementRecord{
					{ID: "ACK", EmployeeScope: "onboarding:eng:remote", Title: "Acknowledge policy", Required: true},
				})
				_ = store.ListAcknowledgements()
			}()
		}
		wg.Wait()
		if got := len(store.ListAcknowledgements()); got != 8 {
			t.Errorf("len(ListAcknowledgements()) = %d, want 8", got)
		}
	})
}

func TestLeastPrivilegeInterfaceBoundaries(t *testing.T) {
	var policyStore any = &HandbookPolicyStore{}
	var identityAdapter any = &StaticIdentityAdapter{}
	var taskStore any = NewMemoryTaskStore()
	var ackStore any = NewMemoryAcknowledgementStore()

	if _, ok := policyStore.(PolicyReader); !ok {
		t.Error("HandbookPolicyStore must implement PolicyReader")
	}
	if _, ok := policyStore.(TaskWriter); ok {
		t.Error("HandbookPolicyStore must NOT implement TaskWriter")
	}
	if _, ok := policyStore.(AcknowledgementWriter); ok {
		t.Error("HandbookPolicyStore must NOT implement AcknowledgementWriter")
	}

	if _, ok := identityAdapter.(IdentityReader); !ok {
		t.Error("StaticIdentityAdapter must implement IdentityReader")
	}
	if _, ok := identityAdapter.(TaskWriter); ok {
		t.Error("StaticIdentityAdapter must NOT implement TaskWriter")
	}
	if _, ok := identityAdapter.(AcknowledgementWriter); ok {
		t.Error("StaticIdentityAdapter must NOT implement AcknowledgementWriter")
	}

	if _, ok := taskStore.(TaskWriter); !ok {
		t.Error("MemoryTaskStore must implement TaskWriter")
	}
	if _, ok := taskStore.(PolicyReader); ok {
		t.Error("MemoryTaskStore must NOT implement PolicyReader")
	}

	if _, ok := ackStore.(AcknowledgementWriter); !ok {
		t.Error("MemoryAcknowledgementStore must implement AcknowledgementWriter")
	}
	if _, ok := ackStore.(PolicyReader); ok {
		t.Error("MemoryAcknowledgementStore must NOT implement PolicyReader")
	}
}

func mapKeys(m map[string]PolicyDocument) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	return keys
}
