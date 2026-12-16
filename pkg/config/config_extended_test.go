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

	// AutoDiscoverConfig with lionsql.json inside dataDir
	dataCfgDir := t.TempDir()
	dataCfgPath := filepath.Join(dataCfgDir, "lionsql.json")
	c2 := DefaultConfig()
	c2.Server.Disk = "compact"
	if err := WriteToFileAtomic(c2, dataCfgPath); err != nil {
		t.Fatalf("WriteToFileAtomic dataCfgPath: %v", err)
	}
	loaded2, used2, err := AutoDiscoverConfig("", dataCfgDir)
	if err != nil || used2 != dataCfgPath || loaded2.Server.GetDisk() != "compact" {
		t.Fatalf("expected AutoDiscoverConfig to find dataDir/lionsql.json, got path=%q err=%v", used2, err)
	}

	// AutoDiscoverConfig with missing explicit path must error
	if _, _, err := AutoDiscoverConfig(filepath.Join(emptyDir, "missing.json"), emptyDir); err == nil {
		t.Fatalf("expected error for missing explicit config path")
	}

	// WriteToFileAtomic failing when targetPath is an existing directory
	if err := WriteToFileAtomic(c2, emptyDir); err == nil {
		t.Fatalf("expected error when WriteToFileAtomic targets an existing directory")
	}

	// NormalizeDiskBackend & ResolveExistingEngineManifest edge cases
	if NormalizeDiskBackend("") != "" || NormalizeDiskBackend("custom_backend") != "custom_backend" {
		t.Fatalf("unexpected NormalizeDiskBackend edge results")
	}
	if mMissing, err := ResolveExistingEngineManifest(emptyDir, "compact", false); err != nil || mMissing != nil {
		t.Fatalf("expected nil, nil when manifest is missing, got m=%+v err=%v", mMissing, err)
	}

	// AutoDiscoverConfig from CWD ./lionsql.json
	cwdDir := t.TempDir()
	cwdCfgPath := filepath.Join(cwdDir, "lionsql.json")
	cCWD := DefaultConfig()
	cCWD.Server.Disk = "compact"
	if err := WriteToFileAtomic(cCWD, cwdCfgPath); err != nil {
		t.Fatalf("WriteToFileAtomic cwdCfgPath: %v", err)
	}
	t.Chdir(cwdDir)
	gotCWD, usedCWD, err := AutoDiscoverConfig("", emptyDir)
	if err != nil || usedCWD != "lionsql.json" || gotCWD.Server.GetDisk() != "compact" {
		t.Fatalf("expected CWD lionsql.json discovery, got path=%q err=%v", usedCWD, err)
	}

	// WriteEngineManifestAtomic error when dataDir is a regular file
	fileAsDir := filepath.Join(t.TempDir(), "not_a_dir")
	if err := os.WriteFile(fileAsDir, []byte("x"), 0644); err != nil {
		t.Fatalf("write fileAsDir: %v", err)
	}
	if err := WriteEngineManifestAtomic(fileAsDir, &EngineManifest{Disk: "compact"}); err == nil {
		t.Fatalf("expected error writing manifest into file path")
	}

	// ResolveOrWriteEngineManifest adopts legacy WiredTiger.wt signature
	legacyWT := t.TempDir()
	if err := os.WriteFile(filepath.Join(legacyWT, "WiredTiger.wt"), []byte("wt"), 0644); err != nil {
		t.Fatalf("write WiredTiger.wt: %v", err)
	}
	adopted, err := ResolveOrWriteEngineManifest(legacyWT, "wiredtiger", "compact", false, false)
	if err != nil || adopted.Disk != "wiredtiger" {
		t.Fatalf("expected legacy WT adoption, got %+v err=%v", adopted, err)
	}

	// ResolveOrWriteEngineManifest mismatch when explicitEngineSet=true
	if _, err := ResolveOrWriteEngineManifest(legacyWT, "compact", "compact", true, false); err == nil {
		t.Fatalf("expected mismatch error in ResolveOrWriteEngineManifest")
	}

	// ValidateSecurityGuard failure when bound to 0.0.0.0 with default admin password
	badSec := DefaultConfig()
	badSec.Network.HTTPAddr = "0.0.0.0:8090"
	if err := badSec.Validate(); err == nil {
		t.Fatalf("expected ValidateSecurityGuard error on public bind with default password")
	}

	// ReadEngineManifest when engine_manifest.json is a directory
	dirAsManifest := t.TempDir()
	if err := os.Mkdir(filepath.Join(dirAsManifest, EngineManifestFileName), 0755); err != nil {
		t.Fatalf("mkdir manifest dir: %v", err)
	}
	if _, err := ReadEngineManifest(dirAsManifest); err == nil {
		t.Fatalf("expected ReadEngineManifest error when manifest path is a directory")
	}

	// detectLocalGitCommit from CWD with .git
	gitRoot := t.TempDir()
	_ = os.MkdirAll(filepath.Join(gitRoot, ".git"), 0755)
	_ = os.WriteFile(filepath.Join(gitRoot, ".git", "HEAD"), []byte("11223344556677889900\n"), 0644)
	t.Chdir(gitRoot)
	if c := detectLocalGitCommit(); c != "112233445566" {
		t.Fatalf("expected detectLocalGitCommit '112233445566', got %q", c)
	}
}

func TestVersion_ReadGitCommitFromDir(t *testing.T) {
	// 1. Detached HEAD SHA
	dirDetached := t.TempDir()
	gitDir1 := filepath.Join(dirDetached, ".git")
	if err := os.MkdirAll(gitDir1, 0755); err != nil {
		t.Fatalf("mkdir .git: %v", err)
	}
	sha := "abcdef0123456789abcdef0123456789abcdef01"
	if err := os.WriteFile(filepath.Join(gitDir1, "HEAD"), []byte(sha+"\n"), 0644); err != nil {
		t.Fatalf("write HEAD: %v", err)
	}
	if got := readGitCommitFromDir(gitDir1); got != sha[:12] {
		t.Fatalf("expected detached SHA prefix %q, got %q", sha[:12], got)
	}

	// 2. Symbolic ref HEAD -> refs/heads/main
	dirRef := t.TempDir()
	refDir := filepath.Join(dirRef, ".git", "refs", "heads")
	if err := os.MkdirAll(refDir, 0755); err != nil {
		t.Fatalf("mkdir refs/heads: %v", err)
	}
	if err := os.WriteFile(filepath.Join(dirRef, ".git", "HEAD"), []byte("ref: refs/heads/main\n"), 0644); err != nil {
		t.Fatalf("write ref HEAD: %v", err)
	}
	refSHA := "1234567890abcdef1234567890abcdef12345678"
	if err := os.WriteFile(filepath.Join(refDir, "main"), []byte(refSHA+"\n"), 0644); err != nil {
		t.Fatalf("write main ref: %v", err)
	}
	if got := readGitCommitFromDir(filepath.Join(dirRef, ".git")); got != refSHA[:12] {
		t.Fatalf("expected ref SHA prefix %q, got %q", refSHA[:12], got)
	}

	// 3. packed-refs resolution
	dirPacked := t.TempDir()
	packedGit := filepath.Join(dirPacked, ".git")
	if err := os.MkdirAll(packedGit, 0755); err != nil {
		t.Fatalf("mkdir packedGit: %v", err)
	}
	if err := os.WriteFile(filepath.Join(packedGit, "HEAD"), []byte("ref: refs/heads/release\n"), 0644); err != nil {
		t.Fatalf("write packed HEAD: %v", err)
	}
	packedSHA := "fedcba9876543210fedcba9876543210fedcba98"
	if err := os.WriteFile(filepath.Join(packedGit, "packed-refs"), []byte("# comment\n"+packedSHA+" refs/heads/release\n"), 0644); err != nil {
		t.Fatalf("write packed-refs: %v", err)
	}
	if got := readGitCommitFromDir(packedGit); got != packedSHA[:12] {
		t.Fatalf("expected packed-refs SHA prefix %q, got %q", packedSHA[:12], got)
	}

	// 4. Missing .git returns empty string
	if got := readGitCommitFromDir(t.TempDir()); got != "" {
		t.Fatalf("expected empty commit for dir without .git, got %q", got)
	}
}
