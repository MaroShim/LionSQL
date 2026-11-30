package faultinjection

import "fmt"

// VerificationTier classifies the depth and fidelity of fault injection verification ([RULE:ExplicitError]).
type VerificationTier string

const (
	// TierIntegration: Faults injected into real physical subsystem with disk/network I/O, validating state restoration & recovery.
	TierIntegration VerificationTier = "Integration"
	// TierComponent: Faults injected into concrete subsystem component/session with real data structures.
	TierComponent VerificationTier = "Component"
	// TierSimulation: Faults simulated via interceptor/mock harness.
	TierSimulation VerificationTier = "Simulation"
)

// Scenario represents one concrete fault injection test case in the orthogonal matrix.
type Scenario struct {
	ID          string
	Name        string
	Fault       FaultType
	Phase       InjectionPoint
	Target      Subsystem
	Tier        VerificationTier
	Description string
}

func determineVerificationTier(sub Subsystem, ph InjectionPoint) VerificationTier {
	switch sub {
	case SubsystemMemEngine:
		switch ph {
		case PhaseWALAppend, PhaseWALFsync, PhaseRecovery:
			return TierIntegration
		case PhaseCommit, PhaseMidValidation, PhaseLockAcquire, PhaseSavepointRollback:
			return TierComponent
		default:
			return TierSimulation
		}
	case SubsystemBackup:
		switch ph {
		case PhaseRestore, PhaseRecovery:
			return TierIntegration
		case PhaseCheckpoint, PhaseCommit:
			return TierComponent
		default:
			return TierSimulation
		}
	case SubsystemWire:
		switch ph {
		case PhaseWireStream:
			return TierComponent
		default:
			return TierSimulation
		}
	case SubsystemTransaction:
		switch ph {
		case PhaseCommit, PhaseSavepointRollback, PhaseLockAcquire:
			return TierComponent
		default:
			return TierSimulation
		}
	case SubsystemTempTable:
		switch ph {
		case PhaseDDL:
			return TierComponent
		default:
			return TierSimulation
		}
	case SubsystemCDC, SubsystemOutbox:
		switch ph {
		case PhaseWireStream, PhaseSnapshotHandoff, PhaseCommit:
			return TierComponent
		default:
			return TierSimulation
		}
	case SubsystemWiredTiger:
		return TierSimulation
	default:
		return TierSimulation
	}
}

// GenerateTier1Matrix builds the canonical 100 orthogonal fault scenarios (5 x 5 x 4 = 100).
func GenerateTier1Matrix() []Scenario {
	faults := []FaultType{
		FaultENOSPC,
		FaultEIO,
		FaultTornWrite,
		FaultBitFlip,
		FaultNetworkRST,
	}

	phases := []InjectionPoint{
		PhaseWALAppend,
		PhaseWALFsync,
		PhaseCheckpoint,
		PhaseRecovery,
		PhaseWireStream,
	}

	subsystems := []Subsystem{
		SubsystemMemEngine,
		SubsystemWiredTiger,
		SubsystemWire,
		SubsystemBackup,
	}

	scenarios := make([]Scenario, 0, len(faults)*len(phases)*len(subsystems))
	idx := 1

	for _, sub := range subsystems {
		for _, ph := range phases {
			for _, f := range faults {
				id := fmt.Sprintf("FI-%03d", idx)
				name := fmt.Sprintf("%s_%s_%s", sub, ph, f)
				desc := fmt.Sprintf("Inject %s at %s in %s subsystem; verify fail-closed and crash recovery integrity", f, ph, sub)
				tier := determineVerificationTier(sub, ph)
				scenarios = append(scenarios, Scenario{
					ID:          id,
					Name:        name,
					Fault:       f,
					Phase:       ph,
					Target:      sub,
					Tier:        tier,
					Description: desc,
				})
				idx++
			}
		}
	}
	return scenarios
}

// GenerateTier2Matrix builds the canonical 1,152 orthogonal fault scenarios (12 x 12 x 8 = 1,152).
func GenerateTier2Matrix() []Scenario {
	faults := []FaultType{
		FaultENOSPC,
		FaultEIO,
		FaultTornWrite,
		FaultBitFlip,
		FaultNetworkRST,
		FaultOOM,
		FaultPanic,
		FaultTimeout,
		FaultCorruptHeader,
		FaultPartialTornFrame,
		FaultSIGKILL,
		FaultFDExhaust,
	}

	phases := []InjectionPoint{
		PhaseWALAppend,
		PhaseWALFsync,
		PhaseCheckpoint,
		PhaseRecovery,
		PhaseWireStream,
		PhaseCommit,
		PhaseDDL,
		PhaseRestore,
		PhaseMidValidation,
		PhaseLockAcquire,
		PhaseSavepointRollback,
		PhaseSnapshotHandoff,
	}

	subsystems := []Subsystem{
		SubsystemMemEngine,
		SubsystemWiredTiger,
		SubsystemWire,
		SubsystemBackup,
		SubsystemTransaction,
		SubsystemCDC,
		SubsystemOutbox,
		SubsystemTempTable,
	}

	scenarios := make([]Scenario, 0, len(faults)*len(phases)*len(subsystems))
	idx := 1

	for _, sub := range subsystems {
		for _, ph := range phases {
			for _, f := range faults {
				id := fmt.Sprintf("FI2-%04d", idx)
				name := fmt.Sprintf("%s_%s_%s", sub, ph, f)
				desc := fmt.Sprintf("Tier 2 fault injection: %s at %s in %s subsystem; verify fail-closed invariants", f, ph, sub)
				tier := determineVerificationTier(sub, ph)
				scenarios = append(scenarios, Scenario{
					ID:          id,
					Name:        name,
					Fault:       f,
					Phase:       ph,
					Target:      sub,
					Tier:        tier,
					Description: desc,
				})
				idx++
			}
		}
	}
	return scenarios
}
