//go:build !((linux && (amd64 || arm64)) || (darwin && (amd64 || arm64)) || (windows && amd64)) || stdjson

package replication

import "encoding/json"

func marshalWALRecordJSON(v any) ([]byte, error) {
	return json.Marshal(v)
}

func unmarshalWALRecordJSON(data []byte, v any) error {
	return json.Unmarshal(data, v)
}
