package models

// KernelRunIdentityRecord is immutable; an empty decision payload is the
// positive Create identity, never a second mutable execution status.
type KernelRunIdentityRecord struct {
	RunID        string `gorm:"size:64;primaryKey;index:idx_kernel_identity_scope,priority:4"`
	OwnerState   string `gorm:"size:24;not null;default:'unknown';check:ck_kernel_identity_state,owner_state = 'positive' OR owner_state = 'scoped' OR owner_state = 'unknown';index:idx_kernel_identity_scope,priority:1"`
	TenantID     string `gorm:"size:128;not null;default:'';index:idx_kernel_identity_scope,priority:2"`
	ActorID      string `gorm:"size:128;not null;default:'';index:idx_kernel_identity_scope,priority:3"`
	DecisionJSON string `gorm:"type:text;not null"`
}

func (KernelRunIdentityRecord) TableName() string { return "agent_kernel_run_identities" }
