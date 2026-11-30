package browser

import (
	"sync"
	"sync/atomic"
	"time"
)

// TelemetryStore is an optional durable telemetry backend (for example a WAL
// SQLite store wired by an embedding host CLI). When nil, SnapRef uses its
// built-in locked JSONL sinks under SessionRoot().
type TelemetryStore interface {
	AppendEvent(ev ObserverEvent) error
	ReadEvents(cutoff time.Time, session string) ([]ObserverEvent, error)
	LastSessionClose(session string) (SessionClose, bool, error)
	AppendSnapshotEvent(ev SnapshotEvent) error
	ReadSnapshotEvents(cutoff time.Time, session string) ([]SnapshotEvent, error)
	AppendFinding(rec FindingRecord) error
	ReadFindings(filter FindingsFilter) ([]FindingRecord, error)
}

var (
	telemetryStoreMu sync.RWMutex
	telemetryStore   TelemetryStore

	telemetryWritesAttempted atomic.Int64
	telemetryWritesFailed    atomic.Int64
)

// SetTelemetryStore installs (or clears when nil) a durable TelemetryStore.
func SetTelemetryStore(store TelemetryStore) {
	telemetryStoreMu.Lock()
	telemetryStore = store
	telemetryStoreMu.Unlock()
}

func activeTelemetryStore() TelemetryStore {
	telemetryStoreMu.RLock()
	s := telemetryStore
	telemetryStoreMu.RUnlock()
	return s
}

// TelemetryWriterHealth reports in-process telemetry write counts so host
// callers can surface silent write failures instead of discarding them.
type TelemetryWriterHealth struct {
	Attempted int64 `json:"attempted"`
	Failed    int64 `json:"failed"`
}

func RecordTelemetryWriteOutcome(err error) {
	telemetryWritesAttempted.Add(1)
	if err != nil {
		telemetryWritesFailed.Add(1)
	}
}

func CurrentTelemetryWriterHealth() TelemetryWriterHealth {
	return TelemetryWriterHealth{
		Attempted: telemetryWritesAttempted.Load(),
		Failed:    telemetryWritesFailed.Load(),
	}
}
