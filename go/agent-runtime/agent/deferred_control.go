package agent

import ()

// trustedDeferredPreparationStack checks only code that may execute while
// the Deferred Agent is being PREPARED. Host authorization preflights are
// contractually read-only; Approval/Completion policies and Model/Tool
// stages cannot run before the first admitted physical callback. The
// Kernel separately proves that no such callback has ever been dispatched.
// This does not grant custody after any physical callback starts.
func trustedDeferredPreparationStack(d Dependencies) bool {
	return d.Inputs == nil && noLiveObservers(d)
}

// Live observers do not certify physical completion. Input reads are tracked separately.
func noLiveObservers(d Dependencies) bool {
	return len(d.Observers) == 0 && len(d.Telemetry) == 0
}

// scopedDeferredRootCallbacks checks callbacks that can enter an owned Agent Root.
// Start and approval preflights run only on Kernel-parented Runs. Tool approval
// policies are checked at their actual entry inside the owned callback journal.
// Every other unscoped Host callback keeps the stack opaque.
func scopedDeferredRootCallbacks(d Dependencies) bool {
	if !noLiveObservers(d) ||
		d.PrepareModelRequest != nil || d.NormalizeModelPolicy != nil ||
		len(d.CompletionPolicies) != 0 || d.ToolDiscovery != nil {
		return false
	}
	return true
}
