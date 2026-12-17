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
		name            string
		input           string
		wantContains    []string
		wantNotContains []string
		wantCategories  []string
		wantMinFindings int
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
			name:            "redacts medical disclosure phrase",
			input:           "Submit any medical disclosure to HR.",
			wantContains:    []string{"[REDACTED:MEDICAL]"},
			wantNotContains: []string{"medical disclosure", "disclosure"},
			wantCategories:  []string{"MEDICAL"},
			wantMinFindings: 1,
		},
		{
			name:            "redacts medical disclosures plural",
			input:           "Track medical disclosures only in the HRIS.",
			wantContains:    []string{"[REDACTED:MEDICAL]"},
			wantNotContains: []string{"medical disclosures", "disclosure"},
			wantCategories:  []string{"MEDICAL"},
			wantMinFindings: 1,
		},
		{
			name:            "redacts health disclosure phrase",
			input:           "A health disclosure must go to HR.",
			wantContains:    []string{"[REDACTED:MEDICAL]"},
			wantNotContains: []string{"health disclosure", "disclosure"},
			wantCategories:  []string{"MEDICAL"},
			wantMinFindings: 1,
		},
		{
			name:            "redacts health disclosures plural",
			input:           "Employee health disclosures are restricted.",
			wantContains:    []string{"[REDACTED:MEDICAL]"},
			wantNotContains: []string{"health disclosures", "disclosure"},
			wantCategories:  []string{"MEDICAL"},
			wantMinFindings: 1,
		},
		{
			name:            "redacts medical diagnosis disclosure",
			input:           "Never store a medical diagnosis disclosure in task notes.",
			wantContains:    []string{"[REDACTED:MEDICAL]"},
			wantNotContains: []string{"medical diagnosis disclosure", "diagnosis", "disclosure"},
			wantCategories:  []string{"MEDICAL"},
			wantMinFindings: 1,
		},
		{
			name:            "redacts medical treatment disclosures",
			input:           "Route medical treatment disclosures to the HRIS.",
			wantContains:    []string{"[REDACTED:MEDICAL]"},
			wantNotContains: []string{"medical treatment disclosures", "treatment", "disclosure"},
			wantCategories:  []string{"MEDICAL"},
			wantMinFindings: 1,
		},
		{
			name:            "redacts medical accommodation disclosure",
			input:           "Any medical accommodation disclosure needs HR review.",
			wantContains:    []string{"[REDACTED:MEDICAL]"},
			wantNotContains: []string{"medical accommodation disclosure", "accommodation", "disclosure"},
			wantCategories:  []string{"MEDICAL"},
			wantMinFindings: 1,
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
		name        string
		fields      map[string]string
		wantErr     bool
		wantSubstrs []string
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
				Role:            "backend engineer",
				Location:        "remote",
				IncludeOutdated: true,
			},
			wantMatchedIDs:     []string{"POL-SEC-001", "POL-ENG-002", "POL-REM-001", "POL-ONB-004", "GUIDE-ENG-001", "POL-HR-005"},
			wantNotMatchedIDs:  []string{"POL-COM-003", "POL-ONS-001", "POL-REM-000", "POL-ENG-001"},
			wantOutdatedIDs:    []string{"POL-REM-000", "POL-ENG-001"},
			wantNotOutdatedIDs: []string{},
		},
		{
			name: "sales onsite receives commercial onsite core and only company-wide superseded policy",
			query: PolicyQuery{
				Role:            "sales",
				Location:        "onsite",
				IncludeOutdated: true,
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

func TestPolicyMetadataRedaction(t *testing.T) {
	tests := []struct {
		name             string
		markdown         string
		wantCategory     string
		wantNoRedactions bool
		checkDoc         func(t *testing.T, doc PolicyDocument)
	}{
		{
			name: "redacts sensitive policy ID and indexes by sanitized ID",
			markdown: policyMarkdown(
				"Metadata ID Policy", "POL-123-45-6789", "v1.0", "current", "",
				"all", "all", "Security & Compliance", "https://policies.example.com/meta", "Keep records sanitized.",
			),
			wantCategory: "SSN",
			checkDoc: func(t *testing.T, doc PolicyDocument) {
				if doc.ID != "POL-[REDACTED:SSN]" {
					t.Errorf("ID = %q, want %q", doc.ID, "POL-[REDACTED:SSN]")
				}
			},
		},
		{
			name: "redacts sensitive policy version",
			markdown: policyMarkdown(
				"Metadata Version Policy", "POL-META-VER", "v1.0 Salary: $185,000", "current", "",
				"all", "all", "Security & Compliance", "https://policies.example.com/meta", "Keep records sanitized.",
			),
			wantCategory: "COMPENSATION",
			checkDoc: func(t *testing.T, doc PolicyDocument) {
				if !strings.Contains(doc.Version, "[REDACTED:COMPENSATION]") {
					t.Errorf("Version = %q, want redaction token", doc.Version)
				}
				if strings.Contains(doc.Version, "185,000") {
					t.Errorf("Version = %q, leaked raw salary", doc.Version)
				}
			},
		},
		{
			name: "redacts sensitive superseded-by metadata",
			markdown: policyMarkdown(
				"Metadata SupersededBy Policy", "POL-META-SUP", "v1.0", "current", "POL-OLD-123-45-6789",
				"all", "all", "Security & Compliance", "https://policies.example.com/meta", "Keep records sanitized.",
			),
			wantCategory: "SSN",
			checkDoc: func(t *testing.T, doc PolicyDocument) {
				if doc.SupersededBy != "POL-OLD-[REDACTED:SSN]" {
					t.Errorf("SupersededBy = %q, want %q", doc.SupersededBy, "POL-OLD-[REDACTED:SSN]")
				}
			},
		},
		{
			name: "redacts sensitive URL metadata",
			markdown: policyMarkdown(
				"Metadata URL Policy", "POL-META-URL", "v1.0", "current", "",
				"all", "all", "Security & Compliance", "https://policies.example.com/123-45-6789", "Keep records sanitized.",
			),
			wantCategory: "SSN",
			checkDoc: func(t *testing.T, doc PolicyDocument) {
				if !strings.Contains(doc.URL, "[REDACTED:SSN]") {
					t.Errorf("URL = %q, want redaction token", doc.URL)
				}
				if strings.Contains(doc.URL, "123-45-6789") {
					t.Errorf("URL = %q, leaked raw SSN", doc.URL)
				}
			},
		},
		{
			name: "redacts sensitive role entries",
			markdown: policyMarkdown(
				"Metadata Roles Policy", "POL-META-ROLE", "v1.0", "current", "",
				"all, SSN 123-45-6789", "all", "Security & Compliance", "https://policies.example.com/meta", "Keep records sanitized.",
			),
			wantCategory: "SSN",
			checkDoc: func(t *testing.T, doc PolicyDocument) {
				joined := strings.Join(doc.Roles, ",")
				if !strings.Contains(joined, "[REDACTED:SSN]") {
					t.Errorf("Roles = %v, want redaction token", doc.Roles)
				}
				if strings.Contains(joined, "123-45-6789") {
					t.Errorf("Roles = %v, leaked raw SSN", doc.Roles)
				}
				if len(doc.Roles) != 2 {
					t.Errorf("len(Roles) = %d, want 2 (%v)", len(doc.Roles), doc.Roles)
				}
			},
		},
		{
			name: "redacts sensitive location entries",
			markdown: policyMarkdown(
				"Metadata Locations Policy", "POL-META-LOC", "v1.0", "current", "",
				"all", "remote, medical disclosure", "Security & Compliance", "https://policies.example.com/meta", "Keep records sanitized.",
			),
			wantCategory: "MEDICAL",
			checkDoc: func(t *testing.T, doc PolicyDocument) {
				joined := strings.Join(doc.Locations, ",")
				if !strings.Contains(joined, "[REDACTED:MEDICAL]") {
					t.Errorf("Locations = %v, want redaction token", doc.Locations)
				}
				if strings.Contains(strings.ToLower(joined), "medical disclosure") {
					t.Errorf("Locations = %v, leaked raw medical disclosure", doc.Locations)
				}
				if len(doc.Locations) != 2 {
					t.Errorf("len(Locations) = %d, want 2 (%v)", len(doc.Locations), doc.Locations)
				}
			},
		},
		{
			name: "redacts sensitive owner metadata",
			markdown: policyMarkdown(
				"Metadata Owner Policy", "POL-META-OWNER", "v1.0", "current", "",
				"all", "all", "People Ops Salary: $185,000", "https://policies.example.com/meta", "Keep records sanitized.",
			),
			wantCategory: "COMPENSATION",
			checkDoc: func(t *testing.T, doc PolicyDocument) {
				if !strings.Contains(doc.Owner, "[REDACTED:COMPENSATION]") {
					t.Errorf("Owner = %q, want redaction token", doc.Owner)
				}
				if strings.Contains(doc.Owner, "185,000") {
					t.Errorf("Owner = %q, leaked raw salary", doc.Owner)
				}
			},
		},
		{
			name: "leaves clean metadata untouched with no findings",
			markdown: policyMarkdown(
				"Clean Metadata Policy", "POL-CLEAN-001", "v2.0", "current", "",
				"backend engineer, all", "remote", "Platform Engineering", "https://policies.example.com/clean", "Complete security awareness training.",
			),
			wantNoRedactions: true,
			checkDoc: func(t *testing.T, doc PolicyDocument) {
				if doc.ID != "POL-CLEAN-001" {
					t.Errorf("ID = %q, want %q", doc.ID, "POL-CLEAN-001")
				}
				if doc.Title != "Clean Metadata Policy" {
					t.Errorf("Title = %q, want %q", doc.Title, "Clean Metadata Policy")
				}
				if doc.Version != "v2.0" {
					t.Errorf("Version = %q, want %q", doc.Version, "v2.0")
				}
				if doc.SupersededBy != "" {
					t.Errorf("SupersededBy = %q, want empty", doc.SupersededBy)
				}
				if doc.URL != "https://policies.example.com/clean" {
					t.Errorf("URL = %q, want unchanged", doc.URL)
				}
				if doc.Owner != "Platform Engineering" {
					t.Errorf("Owner = %q, want unchanged", doc.Owner)
				}
				if strings.Join(doc.Roles, ",") != "backend engineer,all" {
					t.Errorf("Roles = %v, want [backend engineer all]", doc.Roles)
				}
				if strings.Join(doc.Locations, ",") != "remote" {
					t.Errorf("Locations = %v, want [remote]", doc.Locations)
				}
			},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			store, err := NewHandbookPolicyStoreFromMarkdown(tt.markdown)
			if err != nil {
				t.Fatalf("NewHandbookPolicyStoreFromMarkdown() unexpected error: %v", err)
			}

			res, err := store.RetrievePolicies(context.Background(), PolicyQuery{Role: "all", Location: "remote", IncludeOutdated: true})
			if err != nil {
				t.Fatalf("RetrievePolicies() unexpected error: %v", err)
			}
			if len(res.Matched) != 1 {
				t.Fatalf("len(res.Matched) = %d, want 1", len(res.Matched))
			}

			doc := res.Matched[0]
			if tt.checkDoc != nil {
				tt.checkDoc(t, doc)
			}

			lookedUp, found, err := store.GetPolicyByID(context.Background(), doc.ID)
			if err != nil {
				t.Fatalf("GetPolicyByID(%q) unexpected error: %v", doc.ID, err)
			}
			if !found {
				t.Errorf("GetPolicyByID(%q) found = false, want true", doc.ID)
			} else if lookedUp.ID != doc.ID {
				t.Errorf("GetPolicyByID(%q).ID = %q, want %q", doc.ID, lookedUp.ID, doc.ID)
			}

			if tt.wantNoRedactions {
				if len(doc.RedactedFindings) != 0 {
					t.Errorf("len(doc.RedactedFindings) = %d, want 0 (%+v)", len(doc.RedactedFindings), doc.RedactedFindings)
				}
				if res.RedactedCount != 0 || len(res.Redactions) != 0 {
					t.Errorf("RedactedCount = %d, len(Redactions) = %d, want 0 and 0", res.RedactedCount, len(res.Redactions))
				}
				return
			}

			if len(doc.RedactedFindings) == 0 {
				t.Fatalf("expected metadata redaction findings, got none")
			}
			if res.RedactedCount != len(doc.RedactedFindings) {
				t.Errorf("RedactedCount = %d, want %d (len(doc.RedactedFindings))", res.RedactedCount, len(doc.RedactedFindings))
			}
			if len(res.Redactions) != len(doc.RedactedFindings) {
				t.Errorf("len(res.Redactions) = %d, want %d", len(res.Redactions), len(doc.RedactedFindings))
			}

			wantCat := tt.wantCategory
			foundDocCat := false
			for _, f := range doc.RedactedFindings {
				if f.Category == wantCat {
					foundDocCat = true
				}
			}
			if !foundDocCat {
				t.Errorf("doc.RedactedFindings %+v missing category %q", doc.RedactedFindings, wantCat)
			}
			foundResultCat := false
			for _, f := range res.Redactions {
				if f.Category == wantCat {
					foundResultCat = true
				}
			}
			if !foundResultCat {
				t.Errorf("res.Redactions %+v missing category %q", res.Redactions, wantCat)
			}
		})
	}
}

func TestRetrievePoliciesHonorsIncludeOutdated(t *testing.T) {
	markdown := policyMarkdown(
		"Current Security Policy", "POL-CUR-1", "v1.0", "current", "",
		"backend engineer", "remote", "Security & Compliance", "https://policies.example.com/current",
		"Verify SSN 123-45-6789 during onboarding.",
	) + "\n\n" + policyMarkdown(
		"Legacy Medical Guidance", "POL-OLD-1", "v0.9", "outdated", "POL-CUR-1",
		"backend engineer", "remote", "People Operations", "https://policies.example.com/legacy",
		"Legacy medical disclosure tracking guidance.",
	)

	store, err := NewHandbookPolicyStoreFromMarkdown(markdown)
	if err != nil {
		t.Fatalf("NewHandbookPolicyStoreFromMarkdown() unexpected error: %v", err)
	}

	tests := []struct {
		name              string
		includeOutdated   bool
		wantMatchedIDs    []string
		wantOutdatedIDs   []string
		wantRedactedCount int
		wantCategories    []string
		wantNoCategories  []string
	}{
		{
			name:              "include outdated true surfaces outdated policy and its redactions",
			includeOutdated:   true,
			wantMatchedIDs:    []string{"POL-CUR-1"},
			wantOutdatedIDs:   []string{"POL-OLD-1"},
			wantRedactedCount: 2,
			wantCategories:    []string{"SSN", "MEDICAL"},
		},
		{
			name:              "include outdated false omits outdated policy and its redactions",
			includeOutdated:   false,
			wantMatchedIDs:    []string{"POL-CUR-1"},
			wantOutdatedIDs:   nil,
			wantRedactedCount: 1,
			wantCategories:    []string{"SSN"},
			wantNoCategories:  []string{"MEDICAL"},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			res, err := store.RetrievePolicies(context.Background(), PolicyQuery{
				Role:            "backend engineer",
				Location:        "remote",
				IncludeOutdated: tt.includeOutdated,
			})
			if err != nil {
				t.Fatalf("RetrievePolicies() unexpected error: %v", err)
			}

			assertIDs(t, "Matched", res.Matched, tt.wantMatchedIDs)
			assertIDs(t, "Outdated", res.Outdated, tt.wantOutdatedIDs)

			if res.RedactedCount != tt.wantRedactedCount {
				t.Errorf("RedactedCount = %d, want %d", res.RedactedCount, tt.wantRedactedCount)
			}
			if len(res.Redactions) != tt.wantRedactedCount {
				t.Errorf("len(res.Redactions) = %d, want %d (%+v)", len(res.Redactions), tt.wantRedactedCount, res.Redactions)
			}

			cats := make(map[string]bool)
			for _, f := range res.Redactions {
				cats[f.Category] = true
			}
			for _, want := range tt.wantCategories {
				if !cats[want] {
					t.Errorf("res.Redactions missing category %q (got %+v)", want, res.Redactions)
				}
			}
			for _, forbidden := range tt.wantNoCategories {
				if cats[forbidden] {
					t.Errorf("res.Redactions unexpectedly contains category %q (got %+v)", forbidden, res.Redactions)
				}
			}
		})
	}
}

func TestMemoryTaskStoreErrorRedactsSensitiveID(t *testing.T) {
	tests := []struct {
		name          string
		batch         []TaskRecord
		wantContainID string
		wantForbidden []string
	}{
		{
			name: "ssn in task ID is masked and no tasks are written",
			batch: []TaskRecord{
				{ID: "TASK-OK", EmployeeScope: "onboarding:backend-engineer:remote", Title: "Clean task", Owner: "IT"},
				{ID: "TASK-123-45-6789", EmployeeScope: "onboarding:backend-engineer:remote", Title: "Clean task", Owner: "IT"},
			},
			wantContainID: "TASK-[REDACTED:SSN]",
			wantForbidden: []string{"TASK-123-45-6789", "123-45-6789"},
		},
		{
			name: "compensation in task ID is masked and no tasks are written",
			batch: []TaskRecord{
				{ID: "TASK Salary: $185,000", EmployeeScope: "onboarding:backend-engineer:remote", Title: "Clean task", Owner: "IT"},
			},
			wantContainID: "[REDACTED:COMPENSATION]",
			wantForbidden: []string{"$185,000", "185,000"},
		},
		{
			name: "medical disclosure in task ID is masked and no tasks are written",
			batch: []TaskRecord{
				{ID: "TASK medical disclosure", EmployeeScope: "onboarding:backend-engineer:remote", Title: "Clean task", Owner: "IT"},
			},
			wantContainID: "[REDACTED:MEDICAL]",
			wantForbidden: []string{"medical disclosure"},
		},
		{
			name: "banking in task ID is masked and no tasks are written",
			batch: []TaskRecord{
				{ID: "TASK routing number 021000021", EmployeeScope: "onboarding:backend-engineer:remote", Title: "Clean task", Owner: "IT"},
			},
			wantContainID: "[REDACTED:BANKING]",
			wantForbidden: []string{"021000021"},
		},
		{
			name: "clean task ID remains readable in rejection error",
			batch: []TaskRecord{
				{ID: "TASK-NORMAL-1", EmployeeScope: "onboarding:backend-engineer:remote", Title: "Confirm Salary: $185,000", Owner: "IT"},
			},
			wantContainID: "TASK-NORMAL-1",
			wantForbidden: []string{"$185,000"},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			store := NewMemoryTaskStore()
			err := store.CreateTasks(context.Background(), tt.batch)
			if err == nil {
				t.Fatal("CreateTasks() expected error, got nil")
			}
			errMsg := err.Error()
			if tt.wantContainID != "" && !strings.Contains(errMsg, tt.wantContainID) {
				t.Errorf("error %q missing expected sanitized ID %q", errMsg, tt.wantContainID)
			}
			for _, forbidden := range tt.wantForbidden {
				if strings.Contains(strings.ToLower(errMsg), strings.ToLower(forbidden)) {
					t.Errorf("error %q leaked forbidden raw value %q", errMsg, forbidden)
				}
			}
			if got := len(store.ListTasks()); got != 0 {
				t.Errorf("len(ListTasks()) = %d, want 0 for rejected batch", got)
			}
		})
	}
}

func TestMemoryAcknowledgementStoreErrorRedactsSensitiveID(t *testing.T) {
	tests := []struct {
		name          string
		batch         []AcknowledgementRecord
		wantContainID string
		wantForbidden []string
	}{
		{
			name: "ssn in acknowledgement ID is masked and no acks are written",
			batch: []AcknowledgementRecord{
				{ID: "ACK-OK", EmployeeScope: "onboarding:backend-engineer:remote", Title: "Acknowledge Security Policy", PolicyID: "POL-SEC-001", Required: true},
				{ID: "ACK-123-45-6789", EmployeeScope: "onboarding:backend-engineer:remote", Title: "Acknowledge Security Policy", PolicyID: "POL-SEC-001", Required: true},
			},
			wantContainID: "ACK-[REDACTED:SSN]",
			wantForbidden: []string{"ACK-123-45-6789", "123-45-6789"},
		},
		{
			name: "compensation in acknowledgement ID is masked and no acks are written",
			batch: []AcknowledgementRecord{
				{ID: "ACK Salary: $185,000", EmployeeScope: "onboarding:backend-engineer:remote", Title: "Acknowledge Security Policy", PolicyID: "POL-SEC-001", Required: true},
			},
			wantContainID: "[REDACTED:COMPENSATION]",
			wantForbidden: []string{"$185,000", "185,000"},
		},
		{
			name: "medical disclosure in acknowledgement ID is masked and no acks are written",
			batch: []AcknowledgementRecord{
				{ID: "ACK medical disclosure", EmployeeScope: "onboarding:backend-engineer:remote", Title: "Acknowledge Security Policy", PolicyID: "POL-SEC-001", Required: true},
			},
			wantContainID: "[REDACTED:MEDICAL]",
			wantForbidden: []string{"medical disclosure"},
		},
		{
			name: "banking in acknowledgement ID is masked and no acks are written",
			batch: []AcknowledgementRecord{
				{ID: "ACK routing number 021000021", EmployeeScope: "onboarding:backend-engineer:remote", Title: "Acknowledge Security Policy", PolicyID: "POL-SEC-001", Required: true},
			},
			wantContainID: "[REDACTED:BANKING]",
			wantForbidden: []string{"021000021"},
		},
		{
			name: "clean acknowledgement ID remains readable in rejection error",
			batch: []AcknowledgementRecord{
				{ID: "ACK-NORMAL-1", EmployeeScope: "onboarding:backend-engineer:remote", Title: "Sign Salary: $185,000 offer letter", PolicyID: "POL-HR-005", Required: true},
			},
			wantContainID: "ACK-NORMAL-1",
			wantForbidden: []string{"$185,000"},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			store := NewMemoryAcknowledgementStore()
			err := store.CreateAcknowledgements(context.Background(), tt.batch)
			if err == nil {
				t.Fatal("CreateAcknowledgements() expected error, got nil")
			}
			errMsg := err.Error()
			if tt.wantContainID != "" && !strings.Contains(errMsg, tt.wantContainID) {
				t.Errorf("error %q missing expected sanitized ID %q", errMsg, tt.wantContainID)
			}
			for _, forbidden := range tt.wantForbidden {
				if strings.Contains(strings.ToLower(errMsg), strings.ToLower(forbidden)) {
					t.Errorf("error %q leaked forbidden raw value %q", errMsg, forbidden)
				}
			}
			if got := len(store.ListAcknowledgements()); got != 0 {
				t.Errorf("len(ListAcknowledgements()) = %d, want 0 for rejected batch", got)
			}
		})
	}
}

func assertIDs(t *testing.T, label string, docs []PolicyDocument, wantIDs []string) {
	t.Helper()
	got := make(map[string]bool, len(docs))
	for _, doc := range docs {
		got[doc.ID] = true
	}
	if len(docs) != len(wantIDs) {
		t.Errorf("%s count = %d, want %d (got %v, want %v)", label, len(docs), len(wantIDs), got, wantIDs)
	}
	for _, id := range wantIDs {
		if !got[id] {
			t.Errorf("%s missing policy ID %q (got %v)", label, id, got)
		}
	}
}

func policyMarkdown(title, id, version, status, supersededBy, roles, locations, owner, url, body string) string {
	lines := []string{
		"## " + title,
		"ID: " + id,
		"Version: " + version,
		"Status: " + status,
		"SupersededBy: " + supersededBy,
		"Roles: " + roles,
		"Locations: " + locations,
		"Owner: " + owner,
		"DueOffsetDays: 2",
		"URL: " + url,
		"Acknowledgement: false",
		"",
		body,
	}
	return strings.Join(lines, "\n")
}

func mapKeys(m map[string]PolicyDocument) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	return keys
}
