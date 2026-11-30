package faultinjection

import (
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"sync"
	"sync/atomic"
	"syscall"
)

// Standard simulated fault errors.
var (
	ErrSimulatedENOSPC           = fmt.Errorf("simulated fault: %w", syscall.ENOSPC)
	ErrSimulatedEIO              = fmt.Errorf("simulated fault: %w", syscall.EIO)
	ErrSimulatedTornWrite        = errors.New("simulated fault: torn partial write")
	ErrSimulatedBitFlip          = errors.New("simulated fault: CRC checksum bit flip")
	ErrSimulatedNetworkRST       = fmt.Errorf("simulated fault: %w", syscall.ECONNRESET)
	ErrSimulatedOOM              = errors.New("simulated fault: out of memory (work_mem budget exceeded)")
	ErrSimulatedPanic            = errors.New("simulated fault: process panic / sudden crash")
	ErrSimulatedTimeout          = errors.New("simulated fault: I/O or network deadline timeout")
	ErrSimulatedCorruptHeader    = errors.New("simulated fault: corrupt binary frame header")
	ErrSimulatedPartialTornFrame = errors.New("simulated fault: partial torn frame at tail")
	ErrSimulatedSIGKILL          = errors.New("simulated fault: sudden SIGKILL termination")
	ErrSimulatedFDExhaust        = fmt.Errorf("simulated fault: %w", syscall.EMFILE)
)

// FaultType defines the category of failure to inject.
type FaultType int

const (
	FaultNone FaultType = iota
	FaultENOSPC
	FaultEIO
	FaultTornWrite
	FaultBitFlip
	FaultNetworkRST
	FaultOOM
	FaultPanic
	FaultTimeout
	FaultCorruptHeader
	FaultPartialTornFrame
	FaultSIGKILL
	FaultFDExhaust
)

func (f FaultType) String() string {
	switch f {
	case FaultENOSPC:
		return "ENOSPC"
	case FaultEIO:
		return "EIO"
	case FaultTornWrite:
		return "TornWrite"
	case FaultBitFlip:
		return "BitFlip"
	case FaultNetworkRST:
		return "NetworkRST"
	case FaultOOM:
		return "OOM"
	case FaultPanic:
		return "Panic"
	case FaultTimeout:
		return "Timeout"
	case FaultCorruptHeader:
		return "CorruptHeader"
	case FaultPartialTornFrame:
		return "PartialTornFrame"
	case FaultSIGKILL:
		return "SIGKILL"
	case FaultFDExhaust:
		return "FDExhaust"
	default:
		return "None"
	}
}

// InjectionPoint represents the engine lifecycle point or subsystem operation.
type InjectionPoint string

const (
	PhaseWALAppend         InjectionPoint = "WAL_APPEND"
	PhaseWALFsync          InjectionPoint = "WAL_FSYNC"
	PhaseCheckpoint        InjectionPoint = "CHECKPOINT"
	PhaseRecovery          InjectionPoint = "RECOVERY"
	PhaseWireStream        InjectionPoint = "WIRE_STREAM"
	PhaseCommit            InjectionPoint = "COMMIT"
	PhaseDDL               InjectionPoint = "DDL"
	PhaseRestore           InjectionPoint = "RESTORE"
	PhaseMidValidation     InjectionPoint = "MID_VALIDATION"
	PhaseLockAcquire       InjectionPoint = "LOCK_ACQUIRE"
	PhaseSavepointRollback InjectionPoint = "SAVEPOINT_ROLLBACK"
	PhaseSnapshotHandoff   InjectionPoint = "SNAPSHOT_HANDOFF"
)

// Subsystem represents the target component under fault injection.
type Subsystem string

const (
	SubsystemMemEngine   Subsystem = "MEM_ENGINE"
	SubsystemWiredTiger  Subsystem = "WIRED_TIGER"
	SubsystemWire        Subsystem = "WIRE_PROTOCOL"
	SubsystemBackup      Subsystem = "BACKUP_RESTORE"
	SubsystemTransaction Subsystem = "TRANSACTION"
	SubsystemCDC         Subsystem = "CDC"
	SubsystemOutbox      Subsystem = "OUTBOX"
	SubsystemTempTable   Subsystem = "TEMP_TABLE"
)

// TriggerMode determines how and when faults are triggered.
type TriggerMode int

const (
	// TriggerCountdown fires on the Nth matching operation (SQLite VFS model).
	TriggerCountdown TriggerMode = iota
	// TriggerPhase fires whenever the operation matches TargetPhase.
	TriggerPhase
	// TriggerAlways fires unconditionally on every intercepted call.
	TriggerAlways
)

// FaultConfig defines the fault injection rules.
type FaultConfig struct {
	FaultType   FaultType
	TriggerMode TriggerMode
	NthOp       int64          // Used when TriggerMode == TriggerCountdown
	TargetPhase InjectionPoint // Used when TriggerMode == TriggerPhase
	TornBytes   int            // Number of bytes written before failing during TornWrite
	CustomErr   error
}

// FaultInterceptor manages fault injection decisions across I/O, network, and storage hooks.
type FaultInterceptor struct {
	mu          sync.RWMutex
	cfg         FaultConfig
	opCount     atomic.Int64
	triggered   atomic.Bool
	triggerHook func(op string)
}

// NewFaultInterceptor creates a new fault interceptor with the specified configuration.
func NewFaultInterceptor(cfg FaultConfig) *FaultInterceptor {
	if cfg.TornBytes <= 0 {
		cfg.TornBytes = 8 // Default to 8-byte header torn write
	}
	return &FaultInterceptor{
		cfg: cfg,
	}
}

// SetTriggerHook registers an optional callback fired when a fault triggers.
func (fi *FaultInterceptor) SetTriggerHook(fn func(op string)) {
	fi.mu.Lock()
	defer fi.mu.Unlock()
	fi.triggerHook = fn
}

// Check evaluates whether the current operation should fail.
func (fi *FaultInterceptor) Check(op string, phase ...InjectionPoint) (FaultType, error) {
	fi.mu.RLock()
	cfg := fi.cfg
	fi.mu.RUnlock()

	if cfg.FaultType == FaultNone {
		return FaultNone, nil
	}

	currOp := fi.opCount.Add(1)

	shouldTrigger := false
	switch cfg.TriggerMode {
	case TriggerCountdown:
		if currOp == cfg.NthOp {
			shouldTrigger = true
		}
	case TriggerPhase:
		if len(phase) > 0 && phase[0] == cfg.TargetPhase {
			shouldTrigger = true
		}
	case TriggerAlways:
		shouldTrigger = true
	}

	if !shouldTrigger {
		return FaultNone, nil
	}

	fi.triggered.Store(true)
	fi.mu.RLock()
	hook := fi.triggerHook
	fi.mu.RUnlock()
	if hook != nil {
		hook(op)
	}

	if cfg.CustomErr != nil {
		return cfg.FaultType, cfg.CustomErr
	}

	switch cfg.FaultType {
	case FaultENOSPC:
		return FaultENOSPC, ErrSimulatedENOSPC
	case FaultEIO:
		return FaultEIO, ErrSimulatedEIO
	case FaultTornWrite:
		return FaultTornWrite, ErrSimulatedTornWrite
	case FaultBitFlip:
		return FaultBitFlip, ErrSimulatedBitFlip
	case FaultNetworkRST:
		return FaultNetworkRST, ErrSimulatedNetworkRST
	case FaultOOM:
		return FaultOOM, ErrSimulatedOOM
	case FaultPanic:
		return FaultPanic, ErrSimulatedPanic
	case FaultTimeout:
		return FaultTimeout, ErrSimulatedTimeout
	case FaultCorruptHeader:
		return FaultCorruptHeader, ErrSimulatedCorruptHeader
	case FaultPartialTornFrame:
		return FaultPartialTornFrame, ErrSimulatedPartialTornFrame
	case FaultSIGKILL:
		return FaultSIGKILL, ErrSimulatedSIGKILL
	case FaultFDExhaust:
		return FaultFDExhaust, ErrSimulatedFDExhaust
	default:
		return FaultNone, nil
	}
}

// Triggered reports whether a fault was successfully injected.
func (fi *FaultInterceptor) Triggered() bool {
	return fi.triggered.Load()
}

// OpCount returns the total number of intercepted operations.
func (fi *FaultInterceptor) OpCount() int64 {
	return fi.opCount.Load()
}

// Reset clears the operation count and triggered state.
func (fi *FaultInterceptor) Reset() {
	fi.opCount.Store(0)
	fi.triggered.Store(false)
}

// FaultFile wraps an *os.File with fault injection capabilities.
type FaultFile struct {
	file        *os.File
	interceptor *FaultInterceptor
}

// NewFaultFile wraps f with interceptor.
func NewFaultFile(f *os.File, interceptor *FaultInterceptor) *FaultFile {
	return &FaultFile{file: f, interceptor: interceptor}
}

// File returns the underlying *os.File.
func (ff *FaultFile) File() *os.File {
	return ff.file
}

// Write intercepts writes and applies simulated faults.
func (ff *FaultFile) Write(p []byte) (int, error) {
	if ff.interceptor != nil {
		ft, err := ff.interceptor.Check("File.Write", PhaseWALAppend)
		if err != nil {
			if ft == FaultTornWrite {
				torn := ff.interceptor.cfg.TornBytes
				if torn > len(p) {
					torn = len(p) / 2
				}
				if torn > 0 {
					actual, _ := ff.file.Write(p[:torn])
					return actual, err
				}
			}
			return 0, err
		}
	}
	return ff.file.Write(p)
}

// Sync intercepts fsync calls.
func (ff *FaultFile) Sync() error {
	if ff.interceptor != nil {
		_, err := ff.interceptor.Check("File.Sync", PhaseWALFsync)
		if err != nil {
			return err
		}
	}
	return ff.file.Sync()
}

// Close closes the underlying file.
func (ff *FaultFile) Close() error {
	return ff.file.Close()
}

// FaultWriter wraps an io.Writer with fault injection capabilities.
type FaultWriter struct {
	target      io.Writer
	interceptor *FaultInterceptor
	phase       InjectionPoint
}

// NewFaultWriter wraps w with interceptor.
func NewFaultWriter(w io.Writer, interceptor *FaultInterceptor, phase InjectionPoint) *FaultWriter {
	return &FaultWriter{
		target:      w,
		interceptor: interceptor,
		phase:       phase,
	}
}

// Write intercepts writes and applies simulated faults.
func (fw *FaultWriter) Write(p []byte) (n int, err error) {
	if fw.interceptor != nil {
		ft, err := fw.interceptor.Check("Write", fw.phase)
		if err != nil {
			if ft == FaultTornWrite {
				torn := fw.interceptor.cfg.TornBytes
				if torn > len(p) {
					torn = len(p) / 2
				}
				if torn > 0 {
					actual, _ := fw.target.Write(p[:torn])
					return actual, err
				}
			}
			if ft == FaultBitFlip {
				// Corrupt the first payload byte
				corrupted := make([]byte, len(p))
				copy(corrupted, p)
				if len(corrupted) > 0 {
					corrupted[len(corrupted)-1] ^= 0xFF
				}
				return fw.target.Write(corrupted)
			}
			return 0, err
		}
	}
	return fw.target.Write(p)
}

// FaultConn wraps a net.Conn with network fault injection (e.g. sudden RST or half-close).
type FaultConn struct {
	net.Conn
	interceptor *FaultInterceptor
	closed      atomic.Bool
}

// NewFaultConn wraps c with interceptor.
func NewFaultConn(c net.Conn, interceptor *FaultInterceptor) *FaultConn {
	return &FaultConn{
		Conn:        c,
		interceptor: interceptor,
	}
}

func (fc *FaultConn) Read(b []byte) (n int, err error) {
	if fc.closed.Load() {
		return 0, io.EOF
	}
	if fc.interceptor != nil {
		_, err := fc.interceptor.Check("Conn.Read", PhaseWireStream)
		if err != nil {
			fc.closed.Store(true)
			_ = fc.Conn.Close()
			return 0, err
		}
	}
	return fc.Conn.Read(b)
}

func (fc *FaultConn) Write(b []byte) (n int, err error) {
	if fc.closed.Load() {
		return 0, syscall.EPIPE
	}
	if fc.interceptor != nil {
		ft, err := fc.interceptor.Check("Conn.Write", PhaseWireStream)
		if err != nil {
			fc.closed.Store(true)
			_ = fc.Conn.Close()
			if ft == FaultTornWrite {
				half := len(b) / 2
				if half > 0 {
					_, _ = fc.Conn.Write(b[:half])
				}
			}
			return 0, err
		}
	}
	return fc.Conn.Write(b)
}

func (fc *FaultConn) Close() error {
	fc.closed.Store(true)
	return fc.Conn.Close()
}
