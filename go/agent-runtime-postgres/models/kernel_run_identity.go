package models

// KernelRunIdentityRecord is immutable; an empty decision payload is the
// positive Create identity, never a second mutable execution status.
type KernelRunIdentityRecord struct {
	RunID        string `gorm:"size:64;primaryKey;index:idx_kernel_identity_scope,priority:4"`
	OwnerState   string `gorm:"size:24;not null;default:'unknown';check:ck_kernel_identity_state,run_id <> '' AND ((owner_state = 'positive' AND decision_json = '' AND tenant_id = '' AND actor_id = '') OR (owner_state = 'scoped' AND decision_json <> '' AND tenant_id <> '' AND actor_id <> '') OR (owner_state = 'unknown' AND decision_json <> '' AND tenant_id = '' AND actor_id = ''));index:idx_kernel_identity_scope,priority:1"`
	TenantID     string `gorm:"size:128;not null;default:'';index:idx_kernel_identity_scope,priority:2"`
	ActorID      string `gorm:"size:128;not null;default:'';index:idx_kernel_identity_scope,priority:3"`
	DecisionJSON string `gorm:"type:text;not null"`
}

func (KernelRunIdentityRecord) TableName() string { return "agent_kernel_run_identities" }
