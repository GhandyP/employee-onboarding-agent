package adapters

import (
	"context"
	"fmt"
	"os"
	"strconv"
	"strings"
)

// PolicyDocument represents a single parsed and sanitized policy or guidance
// section from the onboarding handbook.
type PolicyDocument struct {
	ID                      string
	Title                   string
	Version                 string
	Status                  string
	SupersededBy            string
	Roles                   []string
	Locations               []string
	Owner                   string
	DueOffsetDays           *int
	URL                     string
	AcknowledgementRequired bool
	Summary                 string
	Content                 string
	RedactedFindings        []SensitiveFinding
}

// PolicyQuery filters policies by role and work location.
type PolicyQuery struct {
	Role            string
	Location        string
	IncludeOutdated bool
}

// PolicyRetrievalResult contains matched active/guidance policies alongside
// matching outdated or superseded policies surfaced for warning visibility.
type PolicyRetrievalResult struct {
	Matched       []PolicyDocument
	Outdated      []PolicyDocument
	RedactedCount int
	Redactions    []SensitiveFinding
}

// PolicyReader defines a strictly read-only boundary for versioned policy retrieval.
type PolicyReader interface {
	RetrievePolicies(ctx context.Context, query PolicyQuery) (PolicyRetrievalResult, error)
	GetPolicyByID(ctx context.Context, id string) (PolicyDocument, bool, error)
}

var _ PolicyReader = (*HandbookPolicyStore)(nil)

// HandbookPolicyStore is an immutable, read-only in-memory policy store loaded
// from a markdown onboarding handbook.
type HandbookPolicyStore struct {
	docs    []PolicyDocument
	byIDIdx map[string]int
}

// NewHandbookPolicyStoreFromFile loads and parses a markdown handbook from disk.
func NewHandbookPolicyStoreFromFile(path string) (*HandbookPolicyStore, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("read handbook file %q: %w", path, err)
	}
	return NewHandbookPolicyStoreFromMarkdown(string(data))
}

// NewHandbookPolicyStoreFromMarkdown parses markdown handbook sections and
// sanitizes all text fields during ingestion so sensitive HR data never leaks.
func NewHandbookPolicyStoreFromMarkdown(raw string) (*HandbookPolicyStore, error) {
	sections := splitMarkdownSections(raw)
	if len(sections) == 0 {
		return nil, fmt.Errorf("no policy sections found in handbook")
	}

	docs := make([]PolicyDocument, 0, len(sections))
	byIDIdx := make(map[string]int, len(sections))

	for i, sec := range sections {
		doc, err := parsePolicySection(sec.title, sec.bodyLines)
		if err != nil {
			return nil, fmt.Errorf("parse handbook section %d (%q): %w", i+1, sec.title, err)
		}

		key := strings.ToLower(doc.ID)
		if _, exists := byIDIdx[key]; exists {
			return nil, fmt.Errorf("duplicate policy ID %q in handbook", doc.ID)
		}
		byIDIdx[key] = len(docs)
		docs = append(docs, doc)
	}

	return &HandbookPolicyStore{
		docs:    docs,
		byIDIdx: byIDIdx,
	}, nil
}

// RetrievePolicies returns role- and location-matched current/internal_guidance
// policies in Matched and matching outdated/superseded policies in Outdated.
func (s *HandbookPolicyStore) RetrievePolicies(ctx context.Context, query PolicyQuery) (PolicyRetrievalResult, error) {
	if ctx != nil && ctx.Err() != nil {
		return PolicyRetrievalResult{}, ctx.Err()
	}

	role := normalizeToken(query.Role)
	location := normalizeToken(query.Location)

	var result PolicyRetrievalResult
	for _, doc := range s.docs {
		if !matchesScope(doc.Roles, role) || !matchesScope(doc.Locations, location) {
			continue
		}

		cloned := clonePolicyDocument(doc)
		switch doc.Status {
		case "current", "internal_guidance":
			result.Matched = append(result.Matched, cloned)
		case "outdated", "superseded":
			if !query.IncludeOutdated {
				continue
			}
			result.Outdated = append(result.Outdated, cloned)
		default:
			continue
		}

		if len(cloned.RedactedFindings) > 0 {
			result.Redactions = append(result.Redactions, cloned.RedactedFindings...)
		}
	}

	result.RedactedCount = len(result.Redactions)
	return result, nil
}

// GetPolicyByID returns a single sanitized policy document by ID (case-insensitive).
func (s *HandbookPolicyStore) GetPolicyByID(ctx context.Context, id string) (PolicyDocument, bool, error) {
	if ctx != nil && ctx.Err() != nil {
		return PolicyDocument{}, false, ctx.Err()
	}

	idx, ok := s.byIDIdx[strings.ToLower(strings.TrimSpace(id))]
	if !ok {
		return PolicyDocument{}, false, nil
	}
	return clonePolicyDocument(s.docs[idx]), true, nil
}

type rawSection struct {
	title     string
	bodyLines []string
}

func splitMarkdownSections(raw string) []rawSection {
	normalized := strings.ReplaceAll(raw, "\r\n", "\n")
	lines := strings.Split(normalized, "\n")

	var sections []rawSection
	var current *rawSection

	for _, line := range lines {
		if strings.HasPrefix(line, "## ") {
			if current != nil {
				sections = append(sections, *current)
			}
			current = &rawSection{
				title: strings.TrimSpace(strings.TrimPrefix(line, "## ")),
			}
			continue
		}
		if current != nil {
			current.bodyLines = append(current.bodyLines, line)
		}
	}

	if current != nil {
		sections = append(sections, *current)
	}
	return sections
}

func parsePolicySection(rawTitle string, lines []string) (PolicyDocument, error) {
	var doc PolicyDocument
	var rawRoles, rawLocations string

	bodyStart := len(lines)
	for i, line := range lines {
		trimmed := strings.TrimSpace(line)
		if trimmed == "" {
			bodyStart = i + 1
			break
		}

		colonIdx := strings.IndexByte(line, ':')
		if colonIdx <= 0 {
			bodyStart = i
			break
		}

		key := strings.ToLower(strings.TrimSpace(line[:colonIdx]))
		val := strings.TrimSpace(line[colonIdx+1:])

		switch key {
		case "id":
			doc.ID = val
		case "version":
			doc.Version = val
		case "status":
			doc.Status = strings.ToLower(val)
		case "supersededby":
			doc.SupersededBy = val
		case "roles":
			rawRoles = val
		case "locations":
			rawLocations = val
		case "owner":
			doc.Owner = val
		case "dueoffsetdays":
			if val != "" {
				days, err := strconv.Atoi(val)
				if err != nil {
					return PolicyDocument{}, fmt.Errorf("invalid DueOffsetDays %q: %w", val, err)
				}
				doc.DueOffsetDays = &days
			}
		case "url":
			doc.URL = val
		case "acknowledgement":
			if val != "" {
				ack, err := strconv.ParseBool(strings.ToLower(val))
				if err != nil {
					return PolicyDocument{}, fmt.Errorf("invalid Acknowledgement %q: %w", val, err)
				}
				doc.AcknowledgementRequired = ack
			}
		default:
			bodyStart = i
			goto parseBody
		}
	}

parseBody:
	if doc.ID == "" {
		return PolicyDocument{}, fmt.Errorf("missing required ID metadata")
	}

	switch doc.Status {
	case "current", "outdated", "superseded", "internal_guidance":
	default:
		return PolicyDocument{}, fmt.Errorf("invalid Status %q (expected current, outdated, superseded, or internal_guidance)", doc.Status)
	}

	rawBody := ""
	if bodyStart < len(lines) {
		rawBody = strings.TrimSpace(strings.Join(lines[bodyStart:], "\n"))
	}

	var allFindings []SensitiveFinding
	sanitizeMetadata := func(value string) string {
		clean, findings := SanitizeText(value)
		allFindings = append(allFindings, findings...)
		return clean
	}

	doc.ID = sanitizeMetadata(doc.ID)
	doc.Version = sanitizeMetadata(doc.Version)
	doc.SupersededBy = sanitizeMetadata(doc.SupersededBy)
	doc.URL = sanitizeMetadata(doc.URL)
	doc.Owner = sanitizeMetadata(doc.Owner)

	var roleFindings, locationFindings []SensitiveFinding
	doc.Roles, roleFindings = sanitizeCSVList(rawRoles)
	allFindings = append(allFindings, roleFindings...)
	doc.Locations, locationFindings = sanitizeCSVList(rawLocations)
	allFindings = append(allFindings, locationFindings...)

	cleanTitle, titleFindings := SanitizeText(rawTitle)
	allFindings = append(allFindings, titleFindings...)

	cleanContent, contentFindings := SanitizeText(rawBody)
	allFindings = append(allFindings, contentFindings...)

	doc.Title = cleanTitle
	doc.Content = cleanContent
	doc.Summary = extractSummary(cleanContent)
	doc.RedactedFindings = allFindings

	return doc, nil
}

func parseCSVList(raw string) []string {
	if strings.TrimSpace(raw) == "" {
		return nil
	}
	parts := strings.Split(raw, ",")
	out := make([]string, 0, len(parts))
	for _, p := range parts {
		norm := normalizeToken(p)
		if norm != "" {
			out = append(out, norm)
		}
	}
	return out
}

func sanitizeCSVList(raw string) ([]string, []SensitiveFinding) {
	if strings.TrimSpace(raw) == "" {
		return nil, nil
	}
	parts := strings.Split(raw, ",")
	out := make([]string, 0, len(parts))
	var findings []SensitiveFinding
	for _, p := range parts {
		clean, partFindings := SanitizeText(p)
		findings = append(findings, partFindings...)
		if len(partFindings) > 0 {
			if trimmed := strings.TrimSpace(clean); trimmed != "" {
				out = append(out, trimmed)
			}
			continue
		}
		out = append(out, parseCSVList(p)...)
	}
	return out, findings
}

func normalizeToken(raw string) string {
	s := strings.ToLower(strings.TrimSpace(raw))
	s = strings.ReplaceAll(s, "_", " ")
	s = strings.ReplaceAll(s, "-", " ")
	return strings.Join(strings.Fields(s), " ")
}

func matchesScope(allowed []string, target string) bool {
	for _, entry := range allowed {
		norm := normalizeToken(entry)
		if norm == "all" {
			return true
		}
		if target != "" && norm == target {
			return true
		}
	}
	return false
}

func extractSummary(content string) string {
	if content == "" {
		return ""
	}
	paragraphs := strings.Split(content, "\n\n")
	for _, p := range paragraphs {
		joined := strings.Join(strings.Fields(p), " ")
		if joined != "" {
			return joined
		}
	}
	return strings.Join(strings.Fields(content), " ")
}

func clonePolicyDocument(doc PolicyDocument) PolicyDocument {
	cloned := doc
	if doc.Roles != nil {
		cloned.Roles = append([]string(nil), doc.Roles...)
	}
	if doc.Locations != nil {
		cloned.Locations = append([]string(nil), doc.Locations...)
	}
	if doc.DueOffsetDays != nil {
		days := *doc.DueOffsetDays
		cloned.DueOffsetDays = &days
	}
	if doc.RedactedFindings != nil {
		cloned.RedactedFindings = append([]SensitiveFinding(nil), doc.RedactedFindings...)
	}
	return cloned
}
