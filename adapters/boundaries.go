package adapters

import (
	"context"
	"fmt"
	"strings"
	"sync"
)

// EmployeeIdentity provides non-PII organizational context for scoping an
// onboarding plan under least-privilege defaults.
type EmployeeIdentity struct {
	EmployeeScope string
	Department    string
	DefaultOwner  string
	AccessTier    string
}

// IdentityReader defines a strictly read-only boundary for resolving employee
// organizational scope without exposing sensitive PII.
type IdentityReader interface {
	ResolveEmployeeProfile(ctx context.Context, role, location string) (EmployeeIdentity, error)
}

// StaticIdentityAdapter resolves non-PII department, default owner, and
// least-privilege access tiers from role and location metadata.
type StaticIdentityAdapter struct{}

var _ IdentityReader = (*StaticIdentityAdapter)(nil)

// ResolveEmployeeProfile maps a role and location to a least-privilege,
// non-PII employee identity profile.
func (a *StaticIdentityAdapter) ResolveEmployeeProfile(ctx context.Context, role, location string) (EmployeeIdentity, error) {
	if ctx != nil && ctx.Err() != nil {
		return EmployeeIdentity{}, ctx.Err()
	}

	normRole := normalizeToken(role)
	normLocation := normalizeToken(location)
	if normRole == "" {
		return EmployeeIdentity{}, fmt.Errorf("role must not be empty")
	}
	if normLocation == "" {
		return EmployeeIdentity{}, fmt.Errorf("location must not be empty")
	}

	if err := ValidateNoSensitiveHRData(map[string]string{
		"role":     role,
		"location": location,
	}); err != nil {
		return EmployeeIdentity{}, fmt.Errorf("resolve employee profile rejected: %w", err)
	}

	department := "General Operations"
	defaultOwner := "People Operations"
	accessTier := "employee-base-readonly"

	switch normRole {
	case "backend engineer", "software engineer", "engineer":
		department = "Engineering"
		defaultOwner = "Platform Engineering"
		accessTier = "engineering-standard-readonly"
	case "product manager", "product":
		department = "Product"
		defaultOwner = "Product Operations"
		accessTier = "product-standard-readonly"
	case "sales", "account executive":
		department = "Revenue"
		defaultOwner = "Revenue Operations"
		accessTier = "crm-standard-readonly"
	}

	scope := fmt.Sprintf("onboarding:%s:%s", slugify(normRole), slugify(normLocation))
	return EmployeeIdentity{
		EmployeeScope: scope,
		Department:    department,
		DefaultOwner:  defaultOwner,
		AccessTier:    accessTier,
	}, nil
}

// TaskRecord represents a least-privilege onboarding task payload created only
// after explicit HR approval.
type TaskRecord struct {
	ID            string
	EmployeeScope string
	Title         string
	Owner         string
	DueDate       string
	PolicyID      string
	PolicyURL     string
	SourceType    string
}

// TaskWriter defines a dedicated write-capable boundary for onboarding tasks.
type TaskWriter interface {
	CreateTasks(ctx context.Context, tasks []TaskRecord) error
}

// AcknowledgementRecord represents a least-privilege policy acknowledgement
// payload created only after explicit HR approval.
type AcknowledgementRecord struct {
	ID            string
	EmployeeScope string
	Title         string
	PolicyID      string
	Owner         string
	DueDate       string
	Required      bool
}

// AcknowledgementWriter defines a dedicated write-capable boundary for policy
// acknowledgements.
type AcknowledgementWriter interface {
	CreateAcknowledgements(ctx context.Context, acks []AcknowledgementRecord) error
}

// MemoryTaskStore is a thread-safe in-memory TaskWriter that enforces atomic
// sensitive HR data rejection on every write batch.
type MemoryTaskStore struct {
	mu    sync.RWMutex
	tasks []TaskRecord
}

var _ TaskWriter = (*MemoryTaskStore)(nil)

// NewMemoryTaskStore creates an empty MemoryTaskStore.
func NewMemoryTaskStore() *MemoryTaskStore {
	return &MemoryTaskStore{}
}

// CreateTasks validates every TaskRecord against the sensitive HR data guard
// before persisting any record. If any record fails, zero records are written.
func (s *MemoryTaskStore) CreateTasks(ctx context.Context, tasks []TaskRecord) error {
	if ctx != nil && ctx.Err() != nil {
		return ctx.Err()
	}

	for i, task := range tasks {
		if err := ValidateNoSensitiveHRData(map[string]string{
			"id":             task.ID,
			"employee_scope": task.EmployeeScope,
			"title":          task.Title,
			"owner":          task.Owner,
			"due_date":       task.DueDate,
			"policy_id":      task.PolicyID,
			"policy_url":     task.PolicyURL,
			"source_type":    task.SourceType,
		}); err != nil {
			sanitizedID, _ := SanitizeText(task.ID)
			return fmt.Errorf("task batch rejected at index %d (id=%q): %w", i, sanitizedID, err)
		}
	}

	s.mu.Lock()
	defer s.mu.Unlock()
	s.tasks = append(s.tasks, tasks...)
	return nil
}

// ListTasks returns a defensive copy of all persisted task records.
func (s *MemoryTaskStore) ListTasks() []TaskRecord {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return append([]TaskRecord(nil), s.tasks...)
}

// MemoryAcknowledgementStore is a thread-safe in-memory AcknowledgementWriter
// that enforces atomic sensitive HR data rejection on every write batch.
type MemoryAcknowledgementStore struct {
	mu   sync.RWMutex
	acks []AcknowledgementRecord
}

var _ AcknowledgementWriter = (*MemoryAcknowledgementStore)(nil)

// NewMemoryAcknowledgementStore creates an empty MemoryAcknowledgementStore.
func NewMemoryAcknowledgementStore() *MemoryAcknowledgementStore {
	return &MemoryAcknowledgementStore{}
}

// CreateAcknowledgements validates every AcknowledgementRecord against the
// sensitive HR data guard before persisting any record. If any record fails,
// zero records are written.
func (s *MemoryAcknowledgementStore) CreateAcknowledgements(ctx context.Context, acks []AcknowledgementRecord) error {
	if ctx != nil && ctx.Err() != nil {
		return ctx.Err()
	}

	for i, ack := range acks {
		if err := ValidateNoSensitiveHRData(map[string]string{
			"id":             ack.ID,
			"employee_scope": ack.EmployeeScope,
			"title":          ack.Title,
			"policy_id":      ack.PolicyID,
			"owner":          ack.Owner,
			"due_date":       ack.DueDate,
		}); err != nil {
			sanitizedID, _ := SanitizeText(ack.ID)
			return fmt.Errorf("acknowledgement batch rejected at index %d (id=%q): %w", i, sanitizedID, err)
		}
	}

	s.mu.Lock()
	defer s.mu.Unlock()
	s.acks = append(s.acks, acks...)
	return nil
}

// ListAcknowledgements returns a defensive copy of all persisted acknowledgement records.
func (s *MemoryAcknowledgementStore) ListAcknowledgements() []AcknowledgementRecord {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return append([]AcknowledgementRecord(nil), s.acks...)
}

func slugify(s string) string {
	return strings.Join(strings.Fields(s), "-")
}
