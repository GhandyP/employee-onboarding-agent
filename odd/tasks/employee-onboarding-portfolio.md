# ODD Feature: Employee Onboarding Agent (GitHub Portfolio)

- **Objective:** Turn the Case #55 text-only onboarding prototype into a standalone, portfolio-ready Go CLI + ADK Go agent (`github.com/GhandyP/employee-onboarding-agent`) with typed contracts, versioned policy retrieval, an HR approval gate, deterministic offline tests, and GitHub portfolio polish.
- **Branch & Delivery:** `feat/employee-onboarding-portfolio` (after `git init` on `main`) | Delivery strategy: `ask-on-risk` | Forecast: ~950 authored changed lines across 6 work-unit commits (~150–220 lines each).
- **Test Runner:** `go test -race ./...` and `go vet ./...` (Go 1.27.4).

## Specs

- **S1 — Standalone Repository & Go Module Bootstrap**
  - Initialize Git (`main` default branch, work on `feat/employee-onboarding-portfolio`) and add `.gitignore` excluding local harness artifacts (`.atl/`, `skills/`), build binaries, and `.env` files.
  - Initialize `go.mod` with module path `github.com/GhandyP/employee-onboarding-agent`.
  - Replace the broken external import `github.com/GhandyP/adk-go-enterprise-cookbook/internal/adkhelper` with a local ADK Go runner supporting live Gemini (`ADK_MODEL`, default `gemini-flash-latest`, `GOOGLE_API_KEY`, ADK Go v2.2.0+) and a deterministic offline provider for zero-key demos and CI tests.
  - *Assumption:* Verify the latest compatible `google.golang.org/adk` package import path and version during `T1`.
  - *Check:* `go build . && go vet ./... && go test -race ./...` passes without `GOOGLE_API_KEY`.

- **S2 — Typed Domain Contracts (`schema.go`)**
  - Verbatim contract from `README.md`: `Define EmployeeRole{role, location, startDate} -> OnboardingPlan{steps[], links[], owner, acknowledgements[]}.`
  - Model versioned policy references (`PolicyRef`), onboarding steps (`OnboardingStep` with owner, due date, source citation or explicit `internal_guidance` classification, and warnings), and acknowledgement items (`Acknowledgement`).
  - Verbatim acceptance criterion: `Missing owners and dates are visible.`
  - Validate `EmployeeRole` inputs and surface missing owners/dates explicitly in structured plan diagnostics rather than silently dropping them.
  - *Check:* Table-driven unit tests covering valid/invalid `EmployeeRole`, JSON serialization/deserialization, and explicit missing-owner/missing-date visibility.

- **S3 — Versioned Policy Retrieval, Fixtures & Least-Privilege Adapters (`adapters/policies.go`, `testdata/handbook.md`)**
  - Verbatim from `README.md`: `Add a retrieval tool for approved policy documents, an output schema, and a session scoped to the new employee.`
  - Verbatim from `README.md`: `Add policy/version, identity, task, and acknowledgement adapters with least-privilege access.`
  - Verbatim acceptance criteria: `Every step links to a current policy source or is marked as internal guidance.` and `Fixtures cover outdated and role-specific policy.`
  - Provide `testdata/handbook.md` covering role variants (e.g., backend engineer, product/sales, remote vs onsite), current vs outdated/superseded policy versions, missing owner metadata, and sensitive HR data markers.
  - Enforce least-privilege boundaries: separate read-only policy/identity adapters from write-capable task/acknowledgement adapters, and strip/block sensitive HR data (e.g., compensation, SSN/national ID, medical info) from agent prompts and plan outputs.
  - *Check:* Table-driven unit tests covering role-specific retrieval, outdated policy flagging, missing owner surfacing, and sensitive HR data redaction/blocking.

- **S4 — Scoped Planner & CLI Execution (`planner.go`, `main.go`, `main_test.go`)**
  - Verbatim from `README.md`: `Generate a checklist with owners and due dates but no side effects.`
  - Verbatim from `README.md`: `This is intentionally text-only and must not be treated as an HR system.`
  - Scope each ADK session to the new employee (`EmployeeRole` context); bind the approved policy retrieval tool and typed `OnboardingPlan` output schema.
  - Provide a clean CLI interface (`--role`, `--location`, `--start-date`, `--handbook`, `--mode offline|live`, `--format markdown|json`, `--help`) that generates a plan with zero external writes by default, clear stdout/stderr separation, and non-zero exit codes on invalid inputs.
  - *Check:* End-to-end CLI and planner tests (`main_test.go`) verifying role-specific differences, outdated links, missing owners, internal-guidance fallback, deterministic offline output, and zero side effects on generation.

- **S5 — HR Review & Approval Gate Before Side-Effect Writes**
  - Verbatim from `README.md`: `require HR review before publishing.` / `Add task/acknowledgement writes only after HR approval.` / `HR reviews the plan before tasks or acknowledgements are created.`
  - Implement a two-phase flow: (1) generate and display the plan with highlighted warnings (missing owners, missing dates, outdated policies, internal guidance items), and (2) require explicit HR approval (interactive CLI confirmation or explicit non-interactive approval gate) before invoking task and acknowledgement write adapters.
  - Unapproved or rejected reviews must execute zero writes and leave task/acknowledgement stores unchanged.
  - *Check:* Table-driven tests proving rejected/unapproved runs perform 0 writes and leave stores unchanged, while approved runs persist expected tasks and acknowledgements with least-privilege payloads.

- **S6 — GitHub Portfolio Polish (`README.md`, CI, `Makefile`, `LICENSE`)**
  - Upgrade `README.md` for GitHub portfolio presentation: architecture overview, ADK Go design & safety guardrails (least-privilege adapters, versioned citations, HR approval gate), zero-key offline quickstart, live Gemini quickstart, sample output, and test commands.
  - Add `.github/workflows/ci.yml` (`go vet ./...`, `go test -race ./...`), `Makefile` (`test`, `lint`, `demo`, `build`), and `LICENSE` (*Assumption:* MIT License unless user specifies otherwise).
  - *Check:* `go vet ./...`, `go test -race ./...`, and offline CLI demo run cleanly; `git status` shows no untracked harness artifacts.

## Tasks

- [ ] `T1` (`S1`) — Bootstrap standalone Git repo, `.gitignore`, `go.mod`, and local ADK Go runner abstraction (live + offline stub) with smoke test | Route: inline (sequential git/go.mod bootstrap) | Status: in_progress | Risk: item 5 (module/dependencies & git setup) | Commit: —
- [ ] `T2` (`S2`) — Implement typed domain contracts (`schema.go`) and validation with missing-owner/date visibility + unit tests | Route: delegated parallel (`gentle-ai-worker`, Wave 2 disjoint with `T3`) | Status: pending | Risk: none | Commit: —
- [ ] `T3` (`S3`) — Implement versioned policy retrieval, least-privilege adapters (`adapters/policies.go` + boundary interfaces), sensitive HR guard, and `testdata/handbook.md` fixtures + unit tests | Route: delegated parallel (`gentle-ai-worker`, Wave 2 disjoint with `T2`) | Status: pending | Risk: item 2 (sensitive HR data guard & least-privilege boundary) | Commit: —
- [ ] `T4` (`S4`) — Implement scoped ADK planner (`planner.go`) and zero-side-effect CLI (`main.go`) + role/outdated/missing-owner tests (`main_test.go`) | Route: delegated parallel (`gentle-ai-worker`, Wave 3 disjoint with `T5` & `T6`) | Status: pending | Risk: none | Commit: —
- [ ] `T5` (`S5`) — Implement explicit HR review & approval gate before task/acknowledgement adapter writes + negative/positive side-effect tests | Route: delegated parallel (`gentle-ai-worker`, Wave 3 disjoint with `T4` & `T6`) | Status: pending | Risk: item 2 (approval gate controlling side-effect writes) | Commit: —
- [ ] `T6` (`S6`) — Add GitHub portfolio polish (`README.md`, `.github/workflows/ci.yml`, `Makefile`, `LICENSE`) and verify full test suite + CLI demo | Route: delegated parallel (`gentle-ai-worker`, Wave 3 disjoint with `T4` & `T5`) | Status: pending | Risk: item 5 (CI pipeline) | Commit: —

## Log

- **L1 (2026-12-14):** User request (verbatim): `"mira dame un reconocimiento de este repo y y luego crea un odd para implementar este proyectico para mi portafolio de github"`
- **L2 (2026-12-14):** Repository reconnaissance: `/home/ghandy/Documents/55-employee-onboarding` is not yet a Git repository and has no `go.mod`. Files present: `README.md` (Case #55 spec from `adk-go-enterprise-cookbook`), `main.go` (20-line prototype importing missing external `github.com/GhandyP/adk-go-enterprise-cookbook/internal/adkhelper`), `.atl/` (harness metadata), and `skills/system/run-workflow/SKILL.md`. Local toolchain: `go1.27.4 linux/amd64`. Note: `gentle-ai-explore` timed out after 4 min on startup; fallback inspection completed via bounded `codemode` read batch.
- **L3 (2026-12-14):** User decisions via `ask_user_question`:
  - Portfolio scope: `CLI Go + ADK puro (Recomendado)`
  - Standalone Go module: `github.com/GhandyP/employee-onboarding-agent (Recomendado)`
- **L4 (2026-12-14):** Created canonical ODD feature document `odd/tasks/employee-onboarding-portfolio.md` and projected tasks to `todo`. Engram mirror (`odd/employee-onboarding-portfolio/tasks`) is **pending**: `gentle-engram` timed out at `127.0.0.1:7437` (both `mem_save` and verification `mem_search` timed out after 15s); resynchronize once Engram responds. Waiting for explicit user authorization before executing `T1`.
- **L5 (2026-12-14):** User authorization & execution strategy (verbatim): `"ahora camos a implementarlo de esta manera , primero paralelizando con los usbagentes de gentle shell , ademas con un x100 en velocidad pero sin perder calidad, elementos ni estructuras , y asi seguir el metodo de odd de la mejor manera posible"`. Verified `google.golang.org/adk/v2` latest version is `v2.9.2`. Execution plan: `T1` inline bootstrap (parent-owned git/go.mod) → Wave 2 parallel `gentle-ai-worker` (`T2` + `T3`) → Wave 3 parallel `gentle-ai-worker` (`T4` + `T5` + `T6`) → parent integration, seam check, work-unit commits, and `gentle-ai-verify` on high-risk units.

