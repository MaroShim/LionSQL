package config

import (
	"os"
	"path/filepath"
	"testing"
)

func TestServerConfig_GettersAndNormalization(t *testing.T) {
	var nilCfg *ServerConfig
	if nilCfg.GetDisk() != DefaultDisk() || nilCfg.GetMemory() != DefaultMemory() || nilCfg.GetDialectPreference() != DefaultDialectPreference {
		t.Fatalf("unexpected nil ServerConfig defaults")
	}

	cfg := DefaultConfig()
	if !cfg.IsDefaultAdminPassword() {
		t.Fatalf("expected DefaultConfig to report IsDefaultAdminPassword=true")
	}
	cfg.Auth.AdminPass = "custom-strong-password"
	if cfg.IsDefaultAdminPassword() {
		t.Fatalf("expected IsDefaultAdminPassword=false after changing password")
	}

	// Disk / GetEngine aliases
	for _, tc := range []struct {
		disk, engine, want string
	}{
		{"wt", "", "wiredtiger"},
		{"wiredtiger", "", "wiredtiger"},
		{"mem", "", "compact"},
		{"off", "", "compact"},
		{"", "memory", "compact"},
		{"", "wt", "wiredtiger"},
		{"custom", "", "custom"},
		{"", "custom_eng", "custom_eng"},
		{"", "", DefaultDisk()},
	} {
		s := &ServerConfig{Disk: tc.disk, Engine: tc.engine}
		if got := s.GetEngine(); got != tc.want {
			t.Errorf("GetEngine(disk=%q, engine=%q) = %q, want %q", tc.disk, tc.engine, got, tc.want)
		}
	}

	// Memory layout aliases
	for _, tc := range []struct{ mem, want string }{
		{"flat", "compact"},
		{"compact", "compact"},
		{"performance", "performance"},
		{"fast", "performance"},
		{"", DefaultMemory()},
		{"other", "other"},
	} {
		s := &ServerConfig{Memory: tc.mem}
		if got := s.GetMemory(); got != tc.want {
			t.Errorf("GetMemory(%q) = %q, want %q", tc.mem, got, tc.want)
		}
	}

	// DialectPreference aliases
	for _, tc := range []struct{ in, want string }{
		{"tsql", "sqlserver"},
		{"mssql", "sqlserver"},
		{"pg", "postgres"},
		{"postgresql", "postgres"},
		{"custom", "custom"},
		{"", DefaultDialectPreference},
	} {
		s := &ServerConfig{DialectPreference: tc.in}
		if got := s.GetDialectPreference(); got != tc.want {
			t.Errorf("GetDialectPreference(%q) = %q, want %q", tc.in, got, tc.want)
		}
	}
}

func TestConfig_WriteAtomicAutoDiscoverAndValidate(t *testing.T) {
	dir := t.TempDir()
	cfgPath := filepath.Join(dir, "sub", "lionsql.json")

	cfg := DefaultConfig()
	cfg.Server.Disk = "compact"
	cfg.Auth.AdminPass = "strong-secret-password"
	if err := WriteToFileAtomic(cfg, cfgPath); err != nil {
		t.Fatalf("WriteToFileAtomic failed: %v", err)
	}

	// Explicit path discovery
	loaded, usedPath, err := AutoDiscoverConfig(cfgPath, dir)
	if err != nil {
		t.Fatalf("AutoDiscoverConfig explicit failed: %v", err)
	}
	if usedPath != cfgPath || loaded.Server.GetDisk() != "compact" {
		t.Fatalf("unexpected AutoDiscoverConfig result: path=%q disk=%q", usedPath, loaded.Server.GetDisk())
	}

	// Corrupt JSON must fail closed
	corruptPath := filepath.Join(dir, "corrupt.json")
	if err := os.WriteFile(corruptPath, []byte("{bad json"), 0644); err != nil {
		t.Fatalf("write corrupt: %v", err)
	}
	if _, err := LoadFromFile(corruptPath); err == nil {
		t.Fatalf("expected error loading corrupt JSON")
	}

	// Validate error branches
	badCluster := DefaultConfig()
	badCluster.Replication.AutoFailover = true
	badCluster.Replication.ClusterToken = ""
	if err := badCluster.Validate(); err == nil {
		t.Fatalf("expected Validate error when AutoFailover=true without ClusterToken")
	}

	badTLS := DefaultConfig()
	badTLS.Network.TLS.Enabled = true
	badTLS.Network.TLS.CertFile = "/tmp/only_cert.pem"
	badTLS.Network.TLS.KeyFile = ""
	if err := badTLS.Validate(); err == nil {
		t.Fatalf("expected Validate error when CertFile is provided without KeyFile")
	}

	if err := cfg.Validate(); err != nil {
		t.Fatalf("expected valid config to pass Validate: %v", err)
	}

	// Engine manifest round-trip & mismatch handling
	dataDir := filepath.Join(dir, "data_manifest")
	if err := os.MkdirAll(dataDir, 0755); err != nil {
		t.Fatalf("mkdir dataDir: %v", err)
	}
	if got := NormalizeDiskBackend("wt"); got != "wiredtiger" {
		t.Fatalf("NormalizeDiskBackend('wt') = %q", got)
	}
	if got := NormalizeDiskBackend("mem"); got != "compact" {
		t.Fatalf("NormalizeDiskBackend('mem') = %q", got)
	}
	if err := WriteEngineManifestAtomic(dataDir, &EngineManifest{Disk: "compact"}); err != nil {
		t.Fatalf("WriteEngineManifestAtomic failed: %v", err)
	}
	m, err := ReadEngineManifest(dataDir)
	if err != nil || m == nil || m.Disk != "compact" {
		t.Fatalf("ReadEngineManifest failed: err=%v m=%+v", err, m)
	}
	resolved, err := ResolveExistingEngineManifest(dataDir, "compact", true)
	if err != nil || resolved.Disk != "compact" {
		t.Fatalf("ResolveExistingEngineManifest = %+v, err=%v", resolved, err)
	}
	if _, err := ResolveExistingEngineManifest(dataDir, "wiredtiger", true); err == nil {
		t.Fatalf("expected mismatch error when explicit wiredtiger requested on compact manifest")
	}

	// ResolveOrWriteEngineManifest on fresh dir + corrupt manifest error
	freshDir := filepath.Join(dir, "fresh_manifest")
	if err := os.MkdirAll(freshDir, 0755); err != nil {
		t.Fatalf("mkdir freshDir: %v", err)
	}
	createdManifest, err := ResolveOrWriteEngineManifest(freshDir, "compact", "compact", true, false)
	if err != nil || createdManifest.Disk != "compact" {
		t.Fatalf("ResolveOrWriteEngineManifest fresh failed: err=%v m=%+v", err, createdManifest)
	}
	if err := os.WriteFile(filepath.Join(freshDir, EngineManifestFileName), []byte("{corrupt"), 0644); err != nil {
		t.Fatalf("write corrupt manifest: %v", err)
	}
	if _, err := ReadEngineManifest(freshDir); err == nil {
		t.Fatalf("expected error reading corrupt engine manifest")
	}
}

func TestConfig_ApplyEnvOverridesAndAutoDiscoverCwd(t *testing.T) {
	t.Setenv("LIONSQL_DATA_DIR", "/tmp/env_data")
	t.Setenv("LIONSQL_HTTP", "127.0.0.1:18090")
	t.Setenv("LIONSQL_PG", "127.0.0.1:15433")
	t.Setenv("LIONSQL_TDS", "127.0.0.1:11433")
	t.Setenv("LIONSQL_WORK_MEM", "128MB")
	t.Setenv("LIONSQL_MAX_MEMORY", "1024MB")
	t.Setenv("LIONSQL_ADMIN_EMAIL", "ops@lionsql.local")
	t.Setenv("LIONSQL_ADMIN_PASS", "env-pass-123")
	t.Setenv("LIONSQL_CLUSTER_TOKEN", "cluster-tok-xyz")

	cfg := DefaultConfig()
	ApplyEnvOverrides(cfg)
	if cfg.Server.DataDir != "/tmp/env_data" || cfg.Network.HTTPAddr != "127.0.0.1:18090" || cfg.Network.PGAddr != "127.0.0.1:15433" || cfg.Network.TDSAddr != "127.0.0.1:11433" {
		t.Fatalf("network/data env overrides not applied: %+v %+v", cfg.Server, cfg.Network)
	}
	if cfg.Auth.AdminEmail != "ops@lionsql.local" || cfg.Auth.AdminPass != "env-pass-123" || cfg.Replication.ClusterToken != "cluster-tok-xyz" {
		t.Fatalf("auth/cluster env overrides not applied")
	}

	// AutoDiscoverConfig with empty explicitPath and non-existent dataDir returns defaults cleanly
	emptyDir := t.TempDir()
	defCfg, usedPath, err := AutoDiscoverConfig("", emptyDir)
	if err != nil || defCfg == nil || usedPath != "" {
		t.Fatalf("expected default config with empty path, got path=%q err=%v", usedPath, err)
	}
}
