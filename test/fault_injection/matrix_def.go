package faultinjection

import "fmt"

// Scenario represents one concrete fault injection test case in the orthogonal matrix.
type Scenario struct {
	ID          string
	Name        string
	Fault       FaultType
	Phase       InjectionPoint
	Target      Subsystem
	Description string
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
				scenarios = append(scenarios, Scenario{
					ID:          id,
					Name:        name,
					Fault:       f,
					Phase:       ph,
					Target:      sub,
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
				scenarios = append(scenarios, Scenario{
					ID:          id,
					Name:        name,
					Fault:       f,
					Phase:       ph,
					Target:      sub,
					Description: desc,
				})
				idx++
			}
		}
	}
	return scenarios
}
