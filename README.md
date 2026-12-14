# 55 — New-employee onboarding

## Goal

Generate a role-specific onboarding checklist from supplied policy text and role facts.

## Run the current prototype

From this case directory:

```bash
export GOOGLE_API_KEY="your-key"
go run .
```

The shared `internal/adkhelper.Run` uses ADK Go v2.2.0, Gemini, and `gemini-flash-latest`; set `ADK_MODEL` to override the model.

Sample prompt:

```text
Create a first-week onboarding checklist for a backend engineer using only this handbook excerpt.
```

## What exists now

- `main.go (exists)` sends role and policy text to one focused Gemini ADK agent. It does not retrieve current policy pages, track acknowledgements, or create tasks. This is intentionally text-only and must not be treated as an HR system.

## Missing elements

- **Contract:** Define `EmployeeRole{role, location, startDate}` -> `OnboardingPlan{steps[], links[], owner, acknowledgements[]}`.
- **ADK layer:** Add a retrieval tool for approved policy documents, an output schema, and a session scoped to the new employee.
- **Domain boundary:** Add policy/version, identity, task, and acknowledgement adapters with least-privilege access.
- **Fixtures and safety:** Cover role variants, outdated policies, missing owners, and sensitive HR data; require HR review before publishing.

## Target structure

```text
55-employee-onboarding/
├── main.go (exists)
├── README.md (exists)
├── schema.go (next)
├── planner.go (next)
├── adapters/policies.go (next)
├── testdata/handbook.md (next)
└── main_test.go (next)
```

## Implementation order

1. Define role, policy reference, onboarding step, and acknowledgement schemas.
2. Add versioned policy retrieval and citations.
3. Generate a checklist with owners and due dates but no side effects.
4. Test outdated links, missing owners, and role-specific differences.
5. Add task/acknowledgement writes only after HR approval.

## Done when

- [ ] Every step links to a current policy source or is marked as internal guidance.
- [ ] Missing owners and dates are visible.
- [ ] Fixtures cover outdated and role-specific policy.
- [ ] HR reviews the plan before tasks or acknowledgements are created.

## Next improvement

Add a typed `OnboardingPlan` output schema and one handbook fixture.
