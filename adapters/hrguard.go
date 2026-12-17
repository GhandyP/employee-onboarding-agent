package adapters

import (
	"fmt"
	"regexp"
	"sort"
	"strings"
	"unicode"
)

// SensitiveFinding records a detected and redacted sensitive HR data element.
// MatchPreview and Context are always masked so raw sensitive values never leak.
type SensitiveFinding struct {
	Category     string
	MatchPreview string
	Context      string
}

type hrRedactionRule struct {
	category string
	pattern  *regexp.Regexp
}

var hrRedactionRules = []hrRedactionRule{
	{
		category: "SSN",
		pattern:  regexp.MustCompile(`\b\d{3}-\d{2}-\d{4}\b|(?i)\b(?:ssn|social\s+security(?:\s+number)?|national\s+id)\s*[:=#-]?\s*\d{9}\b`),
	},
	{
		category: "COMPENSATION",
		pattern:  regexp.MustCompile(`(?i)\b(?:base\s+salary|salary|compensation|base\s+pay|annual\s+pay|pay\s+band|bonus|equity)\s*[:=]\s*(?:[^\n.;,|]|,\d)*[^\s\n.;,|]`),
	},
	{
		category: "COMPENSATION",
		pattern:  regexp.MustCompile(`(?:\$|USD\s*)\d{1,3}(?:,\d{3})+(?:\.\d{2})?(?:\s*[kK])?|\$\d+(?:\.\d+)?[kK]\b|\$\d{4,}(?:\.\d{2})?`),
	},
	{
		category: "COMPENSATION",
		pattern:  regexp.MustCompile(`(?i)\b(?:salary|compensation|base\s+pay|bonus|equity)\b(?:[^\n.;,|]|,\d)*\b\d[\d,]*(?:\.\d+)?(?:\s*(?:k|usd|shares|options|rsus|%))?\b`),
	},
	{
		category: "MEDICAL",
		pattern:  regexp.MustCompile(`(?i)\b(?:medical\s+(?:(?:diagnos(?:is|es)|treatments?|accommodations?)[/\s]+)*(?:disclosures?|accommodations?|records?|history|conditions?|leave|info(?:rmation)?|details?)|medical\s+(?:diagnos(?:is|es)|treatments?)|health\s+(?:conditions?|disclosures?)|protected\s+health\s+information|hipaa|disabilit(?:y|ies)|diagnos(?:is|es|ed)|prescriptions?)\b`),
	},
	{
		category: "BANKING",
		pattern:  regexp.MustCompile(`(?i)\b(?:routing\s+numbers?|bank\s+accounts?(?:\s+numbers?)?|iban)\b(?:\s*[:=#-]?\s*(?:[A-Z]{2}\d{2}[A-Z0-9]{4,}|\d[\d -]{3,}\d))?|\b[A-Z]{2}\d{2}[A-Z0-9]{11,30}\b`),
	},
}

// SanitizeText detects sensitive HR data (SSN, compensation, medical/HIPAA,
// and banking details) and replaces every match with [REDACTED:<CATEGORY>].
func SanitizeText(input string) (string, []SensitiveFinding) {
	if input == "" {
		return "", nil
	}

	sanitized := input
	var findings []SensitiveFinding

	for _, rule := range hrRedactionRules {
		matches := rule.pattern.FindAllStringIndex(sanitized, -1)
		if len(matches) == 0 {
			continue
		}

		token := "[REDACTED:" + rule.category + "]"
		var b strings.Builder
		lastEnd := 0

		for _, loc := range matches {
			start, end := loc[0], loc[1]
			rawMatch := sanitized[start:end]

			findings = append(findings, SensitiveFinding{
				Category:     rule.category,
				MatchPreview: maskPreview(rawMatch),
			})

			b.WriteString(sanitized[lastEnd:start])
			b.WriteString(token)
			lastEnd = end
		}
		b.WriteString(sanitized[lastEnd:])
		sanitized = b.String()
	}

	assignSanitizedContexts(sanitized, findings)
	return sanitized, findings
}

// ContainsSensitiveHRData reports whether input contains any sensitive HR data.
func ContainsSensitiveHRData(input string) bool {
	_, findings := SanitizeText(input)
	return len(findings) > 0
}

// ValidateNoSensitiveHRData inspects every key/value pair in fields and returns
// a descriptive error naming offending fields and sensitive categories if any
// sensitive HR data is detected.
func ValidateNoSensitiveHRData(fields map[string]string) error {
	if len(fields) == 0 {
		return nil
	}

	keys := make([]string, 0, len(fields))
	for k := range fields {
		keys = append(keys, k)
	}
	sort.Strings(keys)

	var violations []string
	for _, field := range keys {
		_, findings := SanitizeText(fields[field])
		if len(findings) == 0 {
			continue
		}

		catSet := make(map[string]struct{}, len(findings))
		for _, f := range findings {
			catSet[f.Category] = struct{}{}
		}
		cats := make([]string, 0, len(catSet))
		for c := range catSet {
			cats = append(cats, c)
		}
		sort.Strings(cats)

		violations = append(violations, fmt.Sprintf("%s (%s)", field, strings.Join(cats, ", ")))
	}

	if len(violations) > 0 {
		return fmt.Errorf("sensitive HR data detected in fields: %s", strings.Join(violations, "; "))
	}
	return nil
}

// assignSanitizedContexts extracts a brief context snippet from the final
// fully-sanitized text so no unredacted or partially-sliced secret can leak.
func assignSanitizedContexts(sanitized string, findings []SensitiveFinding) {
	const window = 24
	searchOffsets := make(map[string]int)

	for i := range findings {
		token := "[REDACTED:" + findings[i].Category + "]"
		offset := searchOffsets[token]
		idx := strings.Index(sanitized[offset:], token)
		if idx < 0 {
			findings[i].Context = token
			continue
		}

		start := offset + idx
		end := start + len(token)
		searchOffsets[token] = end

		left := start - window
		if left < 0 {
			left = 0
		}
		right := end + window
		if right > len(sanitized) {
			right = len(sanitized)
		}
		findings[i].Context = strings.TrimSpace(sanitized[left:right])
	}
}

// maskPreview replaces sensitive characters with asterisks while keeping a
// non-leaking structural hint for audit findings.
func maskPreview(raw string) string {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return "***"
	}

	var b strings.Builder
	b.Grow(len(trimmed))
	wordIdx := 0
	for _, r := range trimmed {
		switch {
		case unicode.IsDigit(r):
			b.WriteRune('*')
			wordIdx++
		case unicode.IsLetter(r):
			if wordIdx == 0 {
				b.WriteRune(r)
			} else {
				b.WriteRune('*')
			}
			wordIdx++
		case unicode.IsSpace(r):
			b.WriteRune(' ')
			wordIdx = 0
		default:
			b.WriteRune(r)
		}
	}

	out := b.String()
	if len(out) > 32 {
		return out[:29] + "..."
	}
	return out
}
