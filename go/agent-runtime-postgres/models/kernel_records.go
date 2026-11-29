package models

import "time"

// KernelRunRecord stores only the feature-neutral Kernel aggregate.
// Feature State, Checkpoint and Result remain opaque JSON.
type KernelRunRecord struct {
	Frontier           string `gorm:"size:160;not null;default:''"`
	RunID              string `gorm:"size:64;primaryKey"`
	RequestID          string `gorm:"size:128;not null;default:'';index:idx_agent_kernel_runs_request"`
	ParentRunID        string `gorm:"size:64;not null;default:'';index:idx_agent_kernel_runs_parent"`
	BudgetScopeID      string `gorm:"size:64;not null;default:''"`
	LogicalParentRunID string `gorm:"size:64;not null;default:''"`
	Kind               string `gorm:"size:32;not null;index:idx_agent_kernel_runs_kind"`
	TenantID           string `gorm:"size:64;not null;index:idx_agent_kernel_runs_actor,priority:1"`
	ActorID            string `gorm:"size:64;not null;index:idx_agent_kernel_runs_actor,priority:2"`
	ThreadKind         string `gorm:"size:64;not null;index:idx_agent_kernel_runs_thread,priority:1"`
	ThreadID           string `gorm:"size:128;not null;index:idx_agent_kernel_runs_thread,priority:2"`
	Goal               string `gorm:"type:text;not null"`
	Status             string `gorm:"size:32;not null;index:idx_agent_kernel_runs_status"`
	Revision           uint64 `gorm:"not null"`
	// Stage 2 execution authority lives in the same Run row as Revision CAS.
	// The fence bit is sticky once claimed: legacy Apply cannot bypass it.
	ExecutionEpoch     uint64     `gorm:"not null;default:0"`
	ExecutionOwner     string     `gorm:"size:128;not null;default:''"`
	ExecutionLeaseID   string     `gorm:"size:128;not null;default:''"`
	ExecutionExpiresAt *time.Time `gorm:"index:idx_agent_kernel_runs_exec_expiry"`
	// The current work revision/generation is blocked without duplicating
	// Feature state. A later authenticated control revision retires this guard.
	ExecutionQuarantineRevision   uint64     `gorm:"not null;default:0"`
	ExecutionQuarantineGeneration uint64     `gorm:"not null;default:0"`
	ExecutionQuarantineCode       string     `gorm:"size:64;not null;default:''"`
	ErrorCode                     string     `gorm:"size:128;not null;default:''"`
	ErrorDetail                   string     `gorm:"type:text;not null;default:''"`
	DeadlineAt                    *time.Time `gorm:"index:idx_agent_kernel_runs_deadline"`
	EndedAt                       *time.Time `gorm:"index:idx_agent_kernel_runs_ended"`
	StateJSON                     string     `gorm:"type:text;not null"`

	CheckpointJSON string    `gorm:"type:text;not null;default:''"`
	ResultJSON     string    `gorm:"type:text;not null;default:''"`
	LastEventSeq   int64     `gorm:"not null;default:0"`
	CreatedAt      time.Time `gorm:"not null"`
	UpdatedAt      time.Time `gorm:"not null"`
}

func (KernelRunRecord) TableName() string { return "agent_kernel_runs" }

// KernelStateHistoryRecord is an immutable piece of the selected Agent
// history. Run history metadata determines the exact prefix to read.
type KernelStateHistoryRecord struct {
	RunID       string `gorm:"size:64;primaryKey"`
	Stream      int    `gorm:"primaryKey;autoIncrement:false"`
	Generation  uint64 `gorm:"primaryKey;autoIncrement:false"`
	Ordinal     int    `gorm:"primaryKey;autoIncrement:false"`
	PayloadJSON string `gorm:"type:text;not null"`
}

func (KernelStateHistoryRecord) TableName() string { return "agent_kernel_state_history" }

// KernelEventRecord stores the monotonic event stream for one Kernel Run.
type KernelEventRecord struct {
	RunID     string    `gorm:"size:64;primaryKey"`
	Seq       int64     `gorm:"primaryKey;autoIncrement:false"`
	Type      string    `gorm:"size:128;not null;index:idx_agent_kernel_events_type"`
	Message   string    `gorm:"type:text;not null;default:''"`
	DataJSON  string    `gorm:"type:text;not null;default:''"`
	CreatedAt time.Time `gorm:"not null;index:idx_agent_kernel_events_created"`
}

func (KernelEventRecord) TableName() string { return "agent_kernel_events" }

// KernelTransitionOutboxRecord stores one feature-neutral committed Run
// transition until all composed projectors have durably handed it off. V1 has
// one continuation projector, so acknowledgement removes the row.
type KernelTransitionOutboxRecord struct {
	ID          string     `gorm:"size:160;primaryKey"`
	RunID       string     `gorm:"size:64;not null;index:idx_agent_kernel_transition_run;uniqueIndex:idx_agent_kernel_transition_revision,priority:1"`
	Kind        string     `gorm:"size:32;not null"`
	Status      string     `gorm:"size:32;not null"`
	Revision    uint64     `gorm:"not null;uniqueIndex:idx_agent_kernel_transition_revision,priority:2"`
	EventsJSON  string     `gorm:"type:text;not null"`
	CommittedAt time.Time  `gorm:"not null;index:idx_agent_kernel_transition_ready,priority:2"`
	AvailableAt time.Time  `gorm:"not null;index:idx_agent_kernel_transition_ready,priority:1"`
	Attempts    uint32     `gorm:"not null;default:0"`
	LeaseID     string     `gorm:"size:256;not null;default:''"`
	WorkerID    string     `gorm:"size:128;not null;default:''"`
	LeaseUntil  *time.Time `gorm:"index:idx_agent_kernel_transition_lease"`
	// Transport-only poison isolation; keep the original corrupt payload for
	// diagnosis. This is not Run-level execution quarantine.
	QuarantineCode string `gorm:"size:64;not null;default:''"`
	QuarantinedAt  *time.Time
}

func (KernelTransitionOutboxRecord) TableName() string { return "agent_kernel_transition_outbox" }

// RunRelationRecord stores immutable parent/child Run ownership.
type RunRelationRecord struct {
	ChildRunID  string    `gorm:"size:64;primaryKey"`
	ParentRunID string    `gorm:"size:64;not null;index:idx_agent_run_relations_parent;uniqueIndex:idx_agent_run_relations_owner,priority:1"`
	Kind        string    `gorm:"size:32;not null;uniqueIndex:idx_agent_run_relations_owner,priority:2"`
	OwnerNodeID string    `gorm:"size:128;not null;uniqueIndex:idx_agent_run_relations_owner,priority:3"`
	CreatedAt   time.Time `gorm:"not null;index:idx_agent_run_relations_created"`
	// These monotonic handoff watermarks are mutable recovery metadata, not
	// part of the immutable parent/child ownership identity.
	LastParentRevision uint64 `gorm:"not null;default:0"`
	LastChildRevision  uint64 `gorm:"not null;default:0"`
}

func (RunRelationRecord) TableName() string { return "agent_run_relations" }

// KernelEffectRecord stores the original operation, never Agent callback custody.
type KernelEffectRecord struct {
	ID          string `gorm:"size:160;primaryKey"`
	RunID       string `gorm:"size:64;not null;index:idx_kernel_effect_run"`
	Kind        string `gorm:"size:32;not null"`
	Phase       string `gorm:"size:32;not null;check:agent_kernel_effects_v18_phase,phase IN ('pending','recorded','consumed')"`
	InputJSON   string `gorm:"type:text;not null"`
	OutcomeJSON string `gorm:"type:text;not null;default:''"`
}

func (KernelEffectRecord) TableName() string { return "agent_kernel_effects" }
