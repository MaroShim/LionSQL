package storage

// FsyncPolicy defines the disk synchronization frequency for write-ahead / AOF logs.
type FsyncPolicy int

const (
	// FsyncEverySec syncs the WAL/AOF file every second in the background (recommended default).
	FsyncEverySec FsyncPolicy = iota
	// FsyncAlways syncs the WAL/AOF file synchronously on every commit (zero data loss).
	FsyncAlways
	// FsyncNone lets the operating system handle disk flushing (maximum throughput).
	FsyncNone
)

// WALOpType represents the kind of mutation recorded in a WAL entry.
type WALOpType string

const (
	WALOpCreateTable   WALOpType = "CREATE_TABLE"
	WALOpDropTable     WALOpType = "DROP_TABLE"
	WALOpRenameTable   WALOpType = "RENAME_TABLE"
	WALOpCreateIndex   WALOpType = "CREATE_INDEX"
	WALOpDropIndex     WALOpType = "DROP_INDEX"
	WALOpInsert        WALOpType = "INSERT"
	WALOpUpdate        WALOpType = "UPDATE"
	WALOpDelete        WALOpType = "DELETE"
	WALOpTruncateTable WALOpType = "TRUNCATE_TABLE"
	WALOpDropPartition WALOpType = "DROP_PARTITION"
	WALOpAlterTable    WALOpType = "ALTER_TABLE"
)

// WALOp represents a single atomic row or DDL mutation in a WAL batch.
type WALOp struct {
	Type        WALOpType    `json:"type" msgpack:"type"`
	Table       string       `json:"table" msgpack:"table"`
	Key         string       `json:"key,omitempty" msgpack:"key,omitempty"`
	Data        []byte       `json:"data,omitempty" msgpack:"data,omitempty"`
	Record      Record       `json:"record,omitempty" msgpack:"record,omitempty"`
	BaseVer     int64        `json:"base_ver,omitempty" msgpack:"base_ver,omitempty"`
	Schema      *TableSchema `json:"schema,omitempty" msgpack:"schema,omitempty"`
	Column      *Column      `json:"column,omitempty" msgpack:"column,omitempty"`
	IndexSchema *IndexSchema `json:"index_schema,omitempty" msgpack:"index_schema,omitempty"`
	IndexName   string       `json:"index_name,omitempty" msgpack:"index_name,omitempty"`
}

// WALRecord represents a committed transaction batch in the WAL stream.
type WALRecord struct {
	LSN       int64   `json:"lsn" msgpack:"lsn"`
	TxID      int64   `json:"tx_id" msgpack:"tx_id"`
	Timestamp int64   `json:"ts" msgpack:"ts"`
	Ops       []WALOp `json:"ops" msgpack:"ops"`
}
