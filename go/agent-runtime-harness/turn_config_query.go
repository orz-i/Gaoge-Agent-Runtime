package harness

// TurnConfigQuery selects explicit Turn IDs under a required tenant and actor.
// The host must authorize this scope before reading frozen configuration.
type TurnConfigQuery struct {
	TenantID, ActorID, HostThreadKind string
	TurnIDs                           []string
}

// TurnConfigProjection links a Turn to its own immutable configuration.
type TurnConfigProjection struct {
	TurnID string
	Config ConfigSnapshot
}
