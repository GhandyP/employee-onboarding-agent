package adapters_test

import (
	"context"
	"reflect"
	"strings"
	"testing"

	"github.com/GhandyP/employee-onboarding-agent/adapters"
)

func t3md(title, id, version, status, superseded, roles, locations, owner, url, body string) string {
	return strings.Join([]string{"## " + title, "ID: " + id, "Version: " + version, "Status: " + status,
		"SupersededBy: " + superseded, "Roles: " + roles, "Locations: " + locations, "Owner: " + owner,
		"DueOffsetDays: 2", "URL: " + url, "Acknowledgement: false", "", body}, "\n")
}

// S3: sensitive HR redaction (medical/health disclosure) must not alter clean policy prose.
func TestT3VerifyMedicalRedactionAndCleanProse(t *testing.T) {
	medical := []string{
		"Submit any medical disclosure to HR.",
		"Track medical disclosures only in the HRIS.",
		"A health disclosure must go to HR.",
		"Employee health disclosures are restricted.",
		"Never store a medical diagnosis disclosure in task notes.",
		"Route medical treatment disclosures to the HRIS.",
		"Any medical accommodation disclosure needs HR review.",
		"Store no medical diagnosis/treatment/accommodation disclosure in notes.",
		"Medical leave details are restricted to HRIS.",
		"Protected health information must be handled only by HR.",
		"Disability accommodations are coordinated by HR.",
		"A diagnosis or prescription is never part of onboarding records.",
	}
	for _, in := range medical {
		out, findings := adapters.SanitizeText(in)
		if !strings.Contains(out, "[REDACTED:MEDICAL]") || len(findings) == 0 {
			t.Errorf("SanitizeText(%q) = %q, findings=%+v: want MEDICAL redaction", in, out, findings)
		}
		for _, f := range findings {
			if f.Category != "MEDICAL" || strings.Contains(f.MatchPreview, in) || strings.Contains(f.Context, in) {
				t.Errorf("SanitizeText(%q) finding leaked or wrong category: %+v", in, f)
			}
		}
	}
	clean := []string{
		"Complete security awareness training within 3 business days and review the engineering code of conduct.",
		"Operational diagnostics use audited break-glass roles.",
		"Health and safety training covers emergency evacuation routes.",
		"Travel and accommodation for offsite training is booked through the travel portal.",
		"Enable multi-factor authentication and encrypted Wi-Fi before accessing internal tools.",
		"Schedule an introductory pairing session with an onboarding buddy.",
	}
	for _, in := range clean {
		out, findings := adapters.SanitizeText(in)
		if out != in || len(findings) != 0 {
			t.Errorf("clean prose altered: %q -> %q findings=%+v", in, out, findings)
		}
	}
}

// S3: structural metadata ID/Version/SupersededBy/URL/Owner/Roles/Locations/Title/Content redaction and sanitized-ID indexing.
func TestT3VerifyStructuralMetadataRedaction(t *testing.T) {
	cases := []struct {
		name, id, title, version, superseded, owner, roles, locations, url, body, category string
		bad                                                                                []string
	}{
		{"ID", "POL-123-45-6789", "T", "v1", "", "People Ops", "all", "all", "https://x.example/a", "Clean body.", "SSN", []string{"123-45-6789"}},
		{"Version", "POL-V", "T", "v1 Salary: $185,000", "", "People Ops", "all", "all", "https://x.example/a", "Clean body.", "COMPENSATION", []string{"$185,000"}},
		{"SupersededBy", "POL-S", "T", "v1", "POL-OLD-123-45-6789", "People Ops", "all", "all", "https://x.example/a", "Clean body.", "SSN", []string{"123-45-6789"}},
		{"URL", "POL-U", "T", "v1", "", "People Ops", "all", "all", "https://x.example/123-45-6789", "Clean body.", "SSN", []string{"123-45-6789"}},
		{"Owner", "POL-O", "T", "v1", "", "People Ops Salary: $185,000", "all", "all", "https://x.example/a", "Clean body.", "COMPENSATION", []string{"$185,000"}},
		{"Roles", "POL-R", "T", "v1", "", "People Ops", "all, medical disclosure", "all", "https://x.example/a", "Clean body.", "MEDICAL", []string{"medical disclosure"}},
		{"Locations", "POL-L", "T", "v1", "", "People Ops", "all", "all, SSN 123-45-6789", "https://x.example/a", "Clean body.", "SSN", []string{"123-45-6789"}},
		{"Title", "POL-T", "Title 123-45-6789", "v1", "", "People Ops", "all", "all", "https://x.example/a", "Clean body.", "SSN", []string{"123-45-6789"}},
		{"Content", "POL-C", "T", "v1", "", "People Ops", "all", "all", "https://x.example/a", "Route medical treatment disclosures to HRIS.", "MEDICAL", []string{"medical treatment disclosure"}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			raw := t3md(c.title, c.id, c.version, "current", c.superseded, c.roles, c.locations, c.owner, c.url, c.body)
			store, err := adapters.NewHandbookPolicyStoreFromMarkdown(raw)
			if err != nil {
				t.Fatalf("parse: %v", err)
			}
			res, err := store.RetrievePolicies(context.Background(), adapters.PolicyQuery{Role: "all", Location: "all", IncludeOutdated: true})
			if err != nil || len(res.Matched) != 1 {
				t.Fatalf("retrieve matched=%d err=%v", len(res.Matched), err)
			}
			doc := res.Matched[0]
			fields := map[string]string{"ID": doc.ID, "Title": doc.Title, "Version": doc.Version, "SupersededBy": doc.SupersededBy,
				"URL": doc.URL, "Owner": doc.Owner, "Summary": doc.Summary, "Content": doc.Content,
				"Roles": strings.Join(doc.Roles, ","), "Locations": strings.Join(doc.Locations, ",")}
			for name, v := range fields {
				for _, rawval := range c.bad {
					if strings.Contains(strings.ToLower(v), strings.ToLower(rawval)) {
						t.Errorf("field %s leaked %q: %q", name, rawval, v)
					}
				}
			}
			if len(doc.RedactedFindings) == 0 || res.RedactedCount != len(doc.RedactedFindings) || len(res.Redactions) != len(doc.RedactedFindings) {
				t.Errorf("findings not recorded: doc=%+v res=%+v", doc.RedactedFindings, res)
			}
			found := false
			for _, f := range doc.RedactedFindings {
				if f.Category == c.category {
					found = true
				}
			}
			if !found {
				t.Errorf("findings %+v missing category %s", doc.RedactedFindings, c.category)
			}
			got, ok, err := store.GetPolicyByID(context.Background(), doc.ID)
			if err != nil || !ok || got.ID != doc.ID {
				t.Errorf("sanitized ID lookup %q => ok=%v err=%v ID=%q", doc.ID, ok, err, got.ID)
			}
			if _, ok, _ := store.GetPolicyByID(context.Background(), c.id); ok && strings.Contains(strings.ToLower(c.id), strings.ToLower(c.bad[0])) {
				t.Errorf("raw restricted ID %q unexpectedly resolved", c.id)
			}
		})
	}
	raw := t3md("Clean Policy", "POL-CLEAN-001", "v2.4", "current", "", "backend engineer, all", "remote", "Platform Engineering", "https://policies.example.com/clean-v2.4", "Complete security awareness training.")
	store, err := adapters.NewHandbookPolicyStoreFromMarkdown(raw)
	if err != nil {
		t.Fatalf("parse clean: %v", err)
	}
	res, err := store.RetrievePolicies(context.Background(), adapters.PolicyQuery{Role: "backend engineer", Location: "remote"})
	if err != nil || len(res.Matched) != 1 {
		t.Fatalf("clean retrieve matched=%d err=%v", len(res.Matched), err)
	}
	d := res.Matched[0]
	if d.ID != "POL-CLEAN-001" || d.Title != "Clean Policy" || d.Version != "v2.4" || d.SupersededBy != "" ||
		d.URL != "https://policies.example.com/clean-v2.4" || d.Owner != "Platform Engineering" ||
		!reflect.DeepEqual(d.Roles, []string{"backend engineer", "all"}) || !reflect.DeepEqual(d.Locations, []string{"remote"}) ||
		d.Content != "Complete security awareness training." || d.Summary != d.Content ||
		len(d.RedactedFindings) != 0 || res.RedactedCount != 0 || len(res.Redactions) != 0 || d.DueOffsetDays == nil || *d.DueOffsetDays != 2 {
		t.Errorf("clean metadata/content altered or findings recorded: %+v res=%+v", d, res)
	}
}

// S3: IncludeOutdated filters Outdated docs and their RedactedFindings.
func TestT3VerifyIncludeOutdated(t *testing.T) {
	raw := strings.Join([]string{
		t3md("Cur", "POL-CUR", "v1", "current", "", "all", "all", "Sec", "https://x.example/cur", "Verify SSN 123-45-6789."),
		t3md("Old", "POL-OLD", "v1", "outdated", "POL-CUR", "all", "all", "Sec", "https://x.example/old", "Medical disclosure guidance."),
		t3md("Sup", "POL-SUP", "v1", "superseded", "POL-CUR", "all", "all", "Sec", "https://x.example/sup", "Bank routing number 021000021."),
		t3md("OtherRoleOld", "POL-OTHER", "v1", "outdated", "POL-CUR", "sales", "all", "Sec", "https://x.example/other", "Salary: $185,000."),
	}, "\n\n")
	store, err := adapters.NewHandbookPolicyStoreFromMarkdown(raw)
	if err != nil {
		t.Fatalf("parse: %v", err)
	}
	ids := func(ds []adapters.PolicyDocument) []string {
		var out []string
		for _, d := range ds {
			out = append(out, d.ID)
		}
		return out
	}
	resFalse, err := store.RetrievePolicies(context.Background(), adapters.PolicyQuery{Role: "all", Location: "all"})
	if err != nil {
		t.Fatalf("retrieve false: %v", err)
	}
	if !reflect.DeepEqual(ids(resFalse.Matched), []string{"POL-CUR"}) || len(resFalse.Outdated) != 0 ||
		resFalse.RedactedCount != 1 || len(resFalse.Redactions) != 1 || resFalse.Redactions[0].Category != "SSN" {
		t.Errorf("IncludeOutdated=false: matched=%v outdated=%v redactions=%+v count=%d", ids(resFalse.Matched), ids(resFalse.Outdated), resFalse.Redactions, resFalse.RedactedCount)
	}
	resTrue, err := store.RetrievePolicies(context.Background(), adapters.PolicyQuery{Role: "all", Location: "all", IncludeOutdated: true})
	if err != nil {
		t.Fatalf("retrieve true: %v", err)
	}
	cats := map[string]int{}
	for _, f := range resTrue.Redactions {
		cats[f.Category]++
	}
	if !reflect.DeepEqual(ids(resTrue.Matched), []string{"POL-CUR"}) || len(resTrue.Outdated) != 2 ||
		cats["SSN"] != 1 || cats["MEDICAL"] != 1 || cats["BANKING"] != 1 || cats["COMPENSATION"] != 0 ||
		resTrue.RedactedCount != len(resTrue.Redactions) {
		t.Errorf("IncludeOutdated=true: matched=%v outdated=%v cats=%v count=%d", ids(resTrue.Matched), ids(resTrue.Outdated), cats, resTrue.RedactedCount)
	}
}

// S3: task/ack writers reject sensitive payloads atomically and never echo raw sensitive IDs.
func TestT3VerifyStoreRejectionAndMaskedErrors(t *testing.T) {
	ctx := context.Background()
	badVals := []struct{ val, forbidden, cat string }{
		{"123-45-6789", "123-45-6789", "SSN"},
		{"Salary: $185,000", "$185,000", "COMPENSATION"},
		{"medical disclosure", "medical disclosure", "MEDICAL"},
		{"routing number 021000021", "021000021", "BANKING"},
	}
	taskStore := adapters.NewMemoryTaskStore()
	goodTask := adapters.TaskRecord{ID: "TASK-SEED", EmployeeScope: "onboarding:eng:remote", Title: "Clean task", Owner: "IT", DueDate: "2026-06-04", PolicyID: "POL-SEC-001", PolicyURL: "https://x.example/sec", SourceType: "current_policy"}
	if err := taskStore.CreateTasks(ctx, []adapters.TaskRecord{goodTask}); err != nil {
		t.Fatalf("seed task: %v", err)
	}
	taskMutators := map[string]func(*adapters.TaskRecord, string){
		"id":             func(r *adapters.TaskRecord, s string) { r.ID = "TASK-" + s },
		"employee_scope": func(r *adapters.TaskRecord, s string) { r.ID = "TASK-C"; r.EmployeeScope = "scope:" + s },
		"title":          func(r *adapters.TaskRecord, s string) { r.ID = "TASK-C"; r.Title = "Handle " + s },
		"owner":          func(r *adapters.TaskRecord, s string) { r.ID = "TASK-C"; r.Owner = "Owner " + s },
		"due_date":       func(r *adapters.TaskRecord, s string) { r.ID = "TASK-C"; r.DueDate = "2026-06-04 " + s },
		"policy_id":      func(r *adapters.TaskRecord, s string) { r.ID = "TASK-C"; r.PolicyID = "POL-" + s },
		"policy_url":     func(r *adapters.TaskRecord, s string) { r.ID = "TASK-C"; r.PolicyURL = "https://x.example/" + s },
		"source_type":    func(r *adapters.TaskRecord, s string) { r.ID = "TASK-C"; r.SourceType = "src " + s },
	}
	for field, mutate := range taskMutators {
		for _, bv := range badVals {
			before := taskStore.ListTasks()
			r := goodTask
			mutate(&r, bv.val)
			err := taskStore.CreateTasks(ctx, []adapters.TaskRecord{goodTask, r})
			if err == nil || !strings.Contains(err.Error(), field) || !strings.Contains(err.Error(), bv.cat) ||
				strings.Contains(strings.ToLower(err.Error()), strings.ToLower(bv.forbidden)) ||
				!reflect.DeepEqual(taskStore.ListTasks(), before) {
				t.Errorf("task field %s bad=%q err=%v storeMutated=%v", field, bv.val, err, !reflect.DeepEqual(taskStore.ListTasks(), before))
			}
		}
	}
	if err := taskStore.CreateTasks(ctx, []adapters.TaskRecord{{ID: "TASK-123-45-6789", Title: "clean"}}); err == nil || strings.Contains(err.Error(), "123-45-6789") || !strings.Contains(err.Error(), "[REDACTED:SSN]") || len(taskStore.ListTasks()) != 1 {
		t.Errorf("sensitive task ID not masked atomically: err=%v count=%d", err, len(taskStore.ListTasks()))
	}
	ackStore := adapters.NewMemoryAcknowledgementStore()
	goodAck := adapters.AcknowledgementRecord{ID: "ACK-SEED", EmployeeScope: "onboarding:eng:remote", Title: "Acknowledge", PolicyID: "POL-SEC-001", Owner: "Sec", DueDate: "2026-06-04", Required: true}
	if err := ackStore.CreateAcknowledgements(ctx, []adapters.AcknowledgementRecord{goodAck}); err != nil {
		t.Fatalf("seed ack: %v", err)
	}
	ackMutators := map[string]func(*adapters.AcknowledgementRecord, string){
		"id":             func(r *adapters.AcknowledgementRecord, s string) { r.ID = "ACK-" + s },
		"employee_scope": func(r *adapters.AcknowledgementRecord, s string) { r.ID = "ACK-C"; r.EmployeeScope = "scope:" + s },
		"title":          func(r *adapters.AcknowledgementRecord, s string) { r.ID = "ACK-C"; r.Title = "Handle " + s },
		"policy_id":      func(r *adapters.AcknowledgementRecord, s string) { r.ID = "ACK-C"; r.PolicyID = "POL-" + s },
		"owner":          func(r *adapters.AcknowledgementRecord, s string) { r.ID = "ACK-C"; r.Owner = "Owner " + s },
		"due_date":       func(r *adapters.AcknowledgementRecord, s string) { r.ID = "ACK-C"; r.DueDate = "2026-06-04 " + s },
	}
	for field, mutate := range ackMutators {
		for _, bv := range badVals {
			before := ackStore.ListAcknowledgements()
			r := goodAck
			mutate(&r, bv.val)
			err := ackStore.CreateAcknowledgements(ctx, []adapters.AcknowledgementRecord{goodAck, r})
			if err == nil || !strings.Contains(err.Error(), field) || !strings.Contains(err.Error(), bv.cat) ||
				strings.Contains(strings.ToLower(err.Error()), strings.ToLower(bv.forbidden)) ||
				!reflect.DeepEqual(ackStore.ListAcknowledgements(), before) {
				t.Errorf("ack field %s bad=%q err=%v storeMutated=%v", field, bv.val, err, !reflect.DeepEqual(ackStore.ListAcknowledgements(), before))
			}
		}
	}
	if err := ackStore.CreateAcknowledgements(ctx, []adapters.AcknowledgementRecord{{ID: "ACK-123-45-6789", Title: "clean"}}); err == nil || strings.Contains(err.Error(), "123-45-6789") || !strings.Contains(err.Error(), "[REDACTED:SSN]") || len(ackStore.ListAcknowledgements()) != 1 {
		t.Errorf("sensitive ack ID not masked atomically: err=%v count=%d", err, len(ackStore.ListAcknowledgements()))
	}
}
