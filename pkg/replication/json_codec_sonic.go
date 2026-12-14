//go:build ((linux && (amd64 || arm64)) || (darwin && (amd64 || arm64)) || (windows && amd64)) && !stdjson

package replication

import "github.com/bytedance/sonic"

var replJSON = sonic.ConfigFastest

func marshalWALRecordJSON(v any) ([]byte, error) {
	return replJSON.Marshal(v)
}

func unmarshalWALRecordJSON(data []byte, v any) error {
	return replJSON.Unmarshal(data, v)
}
