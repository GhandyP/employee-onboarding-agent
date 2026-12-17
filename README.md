# Employee Onboarding Agent

[![Go Version](https://img.shields.io/badge/Go-1.27.4-00ADD8?logo=go&logoColor=white)](go.mod)
[![CI](https://github.com/GhandyP/employee-onboarding-agent/actions/workflows/ci.yml/badge.svg)](https://github.com/GhandyP/employee-onboarding-agent/actions/workflows/ci.yml)
[![License: MIT](https://img.shields.io/badge/License-MIT-yellow.svg)](LICENSE)

Generate a first-week checklist from a Markdown handbook with a Go CLI and Google ADK v2. Each step cites a policy version or is labeled as internal guidance. Run the offline demo with Go 1.27.4 and `make demo`; no API key is required.

**Demo only, not an HR system.** Use synthetic data. `--publish` creates tasks and acknowledgement requests in memory only; they disappear when the process exits. `--approve-hr` records a supplied label, not an authenticated identity. Review prompts and receipts go to stderr so stdout remains usable as JSON. Pattern-based redaction cannot guarantee anonymity. Live mode sends role details and retrieved policy content to Gemini.

> **Important notice:** *This is intentionally text-only and must not be treated as an HR system.*

---

## Why This Project Exists

Enterprise AI prototypes often fail when moving beyond a single prompt because they mix unstructured text generation with unverified citations, broad data access, and unguarded writes.

This project transforms **Case #55 ("New-employee onboarding")** from a 20-line text-only prototype into a standalone, testable **Go + Google ADK Go v2 (`google.golang.org/adk/v2 v2.9.2`)** agent demonstrating engineering patterns required in real internal tooling:

- **Deterministic zero-key offline execution** for reproducible demos, local development, and race-checked CI alongside seamless live Gemini API execution (`--mode live`).
- **Typed structured outputs** enforced end-to-end via Go domain structs and ADK `OutputSchema`.
- **Versioned policy grounding** that distinguishes current policies, outdated/superseded policies, and internal guidance without external portal links.
- **Defense-in-depth HR privacy** that redacts sensitive HR data at ingestion and rejects sensitive write payloads atomically.
- **Least-privilege boundaries and a two-phase HR approval gate** so default runs perform zero external writes.

---

## Architecture & Guardrails

```mermaid
flowchart LR
    CLI["CLI (--role, --location, --start-date)"] --> Planner["OnboardingPlanner (Employee-Scoped ADK v2 Session)"]
    Planner --> Tool["retrieve_approved_policies tool"]
    Tool --> ReadAdapters["Read-Only Adapters (PolicyReader + IdentityReader + HR Guard)"]
    ReadAdapters --> Plan["Typed OnboardingPlan + Diagnostics"]
    Plan --> Gate["Phase 2: HR Review & Approval Gate (--publish)"]
    Gate --> WriteAdapters["Write Adapters (TaskWriter + AcknowledgementWriter)"]
```

### Key Guardrails

- **Typed Domain Contract (`schema.go`):** Maps `EmployeeRole{role, location, startDate}` to `OnboardingPlan{steps[], links[], owner, acknowledgements[]}` with an OpenAPI-compatible `genai.Schema` (`OnboardingPlanGenAISchema()`) wired into ADK `llmagent.Config.OutputSchema`.
- **Versioned Citations & Internal Guidance Fallback (`adapters/policies.go`, `schema.go`):** Every onboarding step either links to a versioned policy document (`sourceType: "policy"`) or is explicitly marked as `internal_guidance` (`internalGuidance: true`). Matching `outdated` and `superseded` policies (such as `POL-REM-000` and `POL-ENG-001` in `testdata/handbook.md`) are surfaced via `OUTDATED_POLICY` diagnostics and step warnings rather than silently cited.
- **Scoped Planner Trust Boundary (`planner.go`):** Planning requires a successful retrieval call bound to the session's trusted role and location rather than model-supplied query arguments. Model output is rejected with safe errors if it omits retrieval, cites a forged policy ID/version/URL, cites a stale or retired policy as an active step, or contains sensitive HR data. Trusted policy references and retired-policy warnings are merged into the plan even when the model omits them, while internal-guidance and missing-owner/date diagnostics are preserved.
- **Explicit Missing Owners & Due Dates (`NormalizeAndDiagnose`):** Missing or placeholder (`TBD`, `UNASSIGNED`) owners and missing or invalid `YYYY-MM-DD` due dates are never silently dropped; they are surfaced visibly in structured `PlanDiagnostic` entries (`MISSING_PLAN_OWNER`, `MISSING_OWNER`, `MISSING_DUE_DATE`) and step-level warnings.
- **Sensitive HR Data Guard (`adapters/hrguard.go`):** Strips SSNs, compensation/salary figures, medical/HIPAA disclosures, and banking/routing details at handbook ingestion (`[REDACTED:<CATEGORY>]`) with masked audit previews, and atomically rejects write batches (`ValidateNoSensitiveHRData`) if any sensitive pattern is detected.
- **Least-Privilege Adapter Boundary (`adapters/boundaries.go`):** Strictly separates read-only planning interfaces (`PolicyReader`, `IdentityReader`) from write-capable publishing interfaces (`TaskWriter`, `AcknowledgementWriter`), ensuring the planning phase has no write handles.
- **Two-Phase HR Approval Gate (`approval.go`):** Default runs execute **Phase 1 only (zero side effects)**. Task and acknowledgement writes happen only when `--publish` is supplied **and** explicit HR approval is granted—either interactively by typing `APPROVE` or non-interactively via `--approve-hr "<approver>"`. Rejected or unapproved runs leave write stores untouched.
- **Explicit Non-HR-System Disclaimer:** Every generated `OnboardingPlan` enforces `hrReviewRequired: true` and embeds the notice: *"This is intentionally text-only and must not be treated as an HR system."*

---

## Quickstart (Zero-Key Offline Mode)

No API key is required. The default `--mode offline` executes the full ADK Go v2 runner, employee-scoped session, policy retrieval tool, HR data guard, and plan diagnostics deterministically against `testdata/handbook.md`.

```bash
# 1. Generate a Markdown onboarding plan (zero side effects)
go run . --role "backend engineer" --location remote --start-date 2026-03-02

# 2. Generate structured JSON output for another role and location
go run . --role "sales" --location onsite --start-date 2026-03-02 --format json

# 3. Preview and interactively review before publishing (type "APPROVE" to write)
go run . --role "backend engineer" --location remote --start-date 2026-03-02 --publish

# 4. Publish with explicit non-interactive HR approver attribution
go run . --role "backend engineer" --location remote --start-date 2026-03-02 --publish --approve-hr "hr-lead@company.com"
```

### What the Output Surfaces

Using the bundled `testdata/handbook.md` fixture for `--role "backend engineer" --location remote --start-date 2026-03-02`, the plan automatically demonstrates every guardrail:

- **Role & location scoping:** Includes `POL-SEC-001` (`v2.4`), `POL-ENG-002` (`v3.1`), `POL-REM-001` (`v2.0`), `POL-ONB-004` (`v1.1`), `GUIDE-ENG-001` (`v1.0`), and `POL-HR-005` (`v1.3`), while excluding sales-only (`POL-COM-003`) and onsite-only (`POL-ONS-001`) policies.
- **Internal guidance classification:** Marks `GUIDE-ENG-001` (*First-Week Local Dev Setup Tips*) as `internal_guidance` (`DIAG: INTERNAL_GUIDANCE`) because it has no corporate policy URL.
- **Missing metadata visibility:** Flags `POL-ONB-004` (*Team Buddy & Architecture Walkthrough*) with `MISSING_OWNER` and `MISSING_DUE_DATE` warnings for HR review.
- **Outdated policy detection:** Flags superseded `POL-REM-000` (superseded by `POL-REM-001`) and outdated `POL-ENG-001` (superseded by `POL-ENG-002`) with `OUTDATED_POLICY` warnings.
- **HR redaction:** Redacts embedded salary, SSN, medical/HIPAA, and banking examples in `POL-HR-005` before prompt construction or output rendering (`REDACTED_SENSITIVE_DATA`).

---

## Live Gemini Mode

To run the same scoped ADK Go v2 agent against Google Gemini, export `GOOGLE_API_KEY` and pass `--mode live`:

```bash
export GOOGLE_API_KEY="your-key"
export ADK_MODEL="gemini-flash-latest" # optional override
go run . --mode live --role "backend engineer" --location remote --start-date 2026-03-02
```

---

## CLI Reference

| Flag | Default | Description |
| --- | --- | --- |
| `--role` | *(required)* | New hire job role (e.g., `"backend engineer"`, `"sales"`, `"product manager"`). |
| `--location` | *(required)* | Work location or modality (e.g., `remote`, `onsite`). |
| `--start-date` | *(required)* | New hire start date in strict ISO `YYYY-MM-DD` format. |
| `--handbook` | `testdata/handbook.md` | Path to the approved markdown onboarding handbook corpus. |
| `--mode` | `offline` | Execution mode: `offline` (deterministic zero-key ADK model) or `live` (Gemini API). |
| `--model` | `gemini-flash-latest` | Gemini model override for live mode (also respects `ADK_MODEL`). |
| `--format` | `markdown` | Output format for the generated plan: `markdown` or `json`. |
| `--publish` | `false` | Enable Phase 2 HR review and approval gate to write tasks and acknowledgements. |
| `--approve-hr` | `""` | Non-interactive HR approver identifier (e.g., `"hr-lead@company.com"`) used with `--publish`. |
| `--help` | `false` | Print CLI usage, flags, and examples. |

---

## Project Structure

```text
employee-onboarding-agent/
├── .github/
│   └── workflows/
│       └── ci.yml               # GitHub Actions CI: vet, race tests, build, offline CLI smoke check
├── adapters/
│   ├── boundaries.go            # Least-privilege PolicyReader/IdentityReader vs TaskWriter/AcknowledgementWriter
│   ├── hrguard.go               # Sensitive HR data detection, redaction, and atomic write validation
│   ├── policies.go              # Markdown handbook parser and read-only versioned PolicyReader store
│   ├── policies_test.go         # Table-driven unit tests for policy retrieval, boundaries, and HR guard
│   └── t3_verify_regression_test.go # Security regression tests for medical/metadata redaction, IncludeOutdated, and masked errors
├── testdata/
│   └── handbook.md              # Fixture corpus: role/location variants, outdated policies, missing metadata, HR PII
├── adkrunner.go                 # Local ADK Go v2 session runner (live Gemini + deterministic offline model)
├── adkrunner_test.go            # ADK runner smoke and mode resolution tests
├── approval.go                  # Phase 2 HR review presentation and explicit approval gate before writes
├── approval_test.go             # Negative/positive side-effect tests proving zero writes without approval
├── main.go                      # CLI entrypoint, flag parsing, zero-side-effect default, and publish wiring
├── main_test.go                 # End-to-end CLI and planner tests across roles, diagnostics, and formats
├── planner.go                   # Employee-scoped ADK planner binding retrieve_approved_policies + OutputSchema
├── planner_test.go              # Scoped planner trust-boundary and model output validation tests
├── planner_sensitive_severity_test.go # Regression tests rejecting sensitive HR data in diagnostic severity
├── publish_cli_test.go          # End-to-end CLI publish and fail-closed HR review output tests
├── schema.go                    # Typed EmployeeRole/OnboardingPlan contracts, normalization, and GenAI schema
├── schema_test.go               # Table-driven validation, serialization, and diagnostic visibility tests
├── Makefile                     # Common developer workflows (test, lint, build, demo, demo-json, clean)
├── go.mod                       # Standalone Go module (github.com/GhandyP/employee-onboarding-agent)
├── go.sum                       # Module dependency checksums
├── LICENSE                      # MIT License
└── README.md                    # Architecture, guardrails, quickstart, and CLI documentation
```

---

## Development & Testing

Run the full verification suite locally with zero API keys:

```bash
make lint        # go vet ./...
make test        # go test -race -v ./...
make build       # go build -o bin/employee-onboarding-agent .
make demo        # Run offline Markdown CLI demo (backend engineer, remote)
make demo-json   # Run offline JSON CLI demo (sales, onsite)
```

Or run Go's race detector directly across all packages:

```bash
go test -race ./...
```

---

## License

Released under the [MIT License](LICENSE).
