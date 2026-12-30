package linuxupdate

// AgentStep describes one part of the ordered 22a upgrade. The collector
// unit moves first on the way forward and last during recovery. This leaves
// only one legitimate mismatch: the old kit with the new collector unit.
type AgentStep uint8

const (
	KeepAgentUnit AgentStep = iota
	SwapAgentUnit
	ReloadAgentUnit
)

// AgentPlan never accepts a changed systemd file for an ordinary upgrade.
// It is called only after both complete kits and the backups have been
// validated. No trial deadline can prevent recovery to the approved source.
func (r Record) AgentPlan(swapped bool, active, retained string) (AgentStep, error) {
	if !r.Valid() || !r.Approval.UpdatesAgentUnit() {
		return 0, ErrState
	}
	previous := active == LegacyAgentUnit && retained == CurrentAgentUnit
	current := active == CurrentAgentUnit && retained == LegacyAgentUnit
	if !previous && !current {
		return 0, ErrKit
	}
	switch r.Stage {
	case Prepared:
		if !swapped && previous {
			return KeepAgentUnit, nil
		}
	case Exchanging:
		if !swapped && previous {
			return SwapAgentUnit, nil
		}
	case Starting, Waiting, Confirming:
		if swapped && current {
			return KeepAgentUnit, nil
		}
	case Recovering:
		if r.Quiescent == "" {
			if !swapped && previous {
				return KeepAgentUnit, nil
			}
			return 0, ErrState
		}
		if swapped {
			if current {
				return KeepAgentUnit, nil
			}
			return 0, ErrState
		}
		if current {
			return SwapAgentUnit, nil
		}
		// The previous attempt may have died just after the reverse
		// rename, before reloading the manager. Repeating reload is safe.
		return ReloadAgentUnit, nil
	}
	return 0, ErrState
}
