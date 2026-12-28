package main

import (
	"context"
	"crypto/tls"
	"flag"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"time"

	"lionsql/pkg/api"
	"lionsql/pkg/auth"
	"lionsql/pkg/backup"
	"lionsql/pkg/catalog"
	"lionsql/pkg/cdc"
	"lionsql/pkg/config"
	"lionsql/pkg/execution"
	"lionsql/pkg/pathutil"
	_ "lionsql/pkg/proc/parser/antlr"
	"lionsql/pkg/replication"
	"lionsql/pkg/seed"
	"lionsql/pkg/storage"
	"lionsql/pkg/storage/dirlock"
	"lionsql/pkg/storage/memengine"
	"lionsql/pkg/storage/wiredtiger"
	"lionsql/pkg/wire"
	"lionsql/pkg/wire/tds"
)

// resolveDefaultDataDir locates the default data directory.
func resolveDefaultDataDir() string {
	exePath, err := os.Executable()
	if err != nil {
		return "data"
	}
	return resolveDefaultDataDirFromExe(exePath)
}

func resolveDefaultDataDirFromExe(exePath string) string {
	resolvedPath, err := filepath.EvalSymlinks(exePath)
	if err != nil {
		resolvedPath = exePath
	}
	exeDir := filepath.Dir(resolvedPath) // e.g. /path/to/bin
	parentDir := filepath.Dir(exeDir)    // e.g. /path/to

	if filepath.Base(exeDir) == "bin" {
		return filepath.Join(parentDir, "data")
	}
	return "data"
}

// runServer parses flags from args and executes the LionSQL server.
func runServer(args []string) error {
	fs := flag.NewFlagSet("lionsql", flag.ContinueOnError)
	fs.Usage = printUsage

	httpAddr := fs.String("http", "127.0.0.1:8090", "HTTP service address (set to empty to disable)")
	pgAddr := fs.String("pg", "127.0.0.1:5433", "PostgreSQL wire protocol listen address (set to empty to disable)")
	tdsAddr := fs.String("tds", "127.0.0.1:1433", "TDS (MSSQL) wire protocol listen address (set to empty to disable)")
	defaultDataDir := resolveDefaultDataDir()
	dataDir := fs.String("dir", defaultDataDir, "Data directory for database files (default: adjacent to bin/ or 'data')")
	fs.StringVar(dataDir, "data", defaultDataDir, "Alias for -dir")
	fs.StringVar(dataDir, "data-dir", defaultDataDir, "Alias for -dir")

	engineType := fs.String("engine", "", "Storage engine backend: wiredtiger or compact (default: wiredtiger)")
	diskType := fs.String("disk", "", "Legacy alias for -engine")
	memoryType := fs.String("memory", "", "Legacy alias for in-memory layout")
	autoSeed := fs.Bool("seed", false, "Automatically seed demo sample database (embedded demo_seed.sql) on startup")
	adminEmail := fs.String("admin-email", "admin@lionsql.local", "Default superuser email")
	adminPass := fs.String("admin-pass", "1234567890", "Default superuser password")
	enableAuth := fs.Bool("auth", true, "Enforce JWT authentication on protected REST endpoints (default: true)")
	maxConnections := fs.Int("max-connections", 200, "Maximum concurrent client connections limit (default: 200)")
	maxWorkers := fs.Int("max-workers", 0, "Max concurrent query execution workers (default: NumCPU * 4)")
	maxIdleSessions := fs.Int("max-idle-sessions", 64, "Max idle storage sessions to retain in pool")
	txIdleTimeout := fs.Duration("tx-idle-timeout", 5*time.Minute, "Idle transaction/session timeout before automatic rollback (default: 5m, 0 to disable)")
	workMemStr := fs.String("work-mem", "64MB", "Default memory budget per query operator (e.g. 64MB, 128MB)")
	maxMemoryStr := fs.String("max-memory", "", "Maximum global heap memory budget (default: 65% of physical RAM, e.g. 2GB, 4GB)")
	enableTLS := fs.Bool("tls", false, "Enable SSL/TLS encrypted connections for PostgreSQL and TDS wire protocols")
	tlsCert := fs.String("tls-cert", "", "Path to TLS certificate file")
	tlsKey := fs.String("tls-key", "", "Path to TLS private key file")
	requireSSL := fs.Bool("require-ssl", false, "Require SSL/TLS for PostgreSQL and TDS wire connections")
	backupTarget := fs.String("backup", "", "Perform live point-in-time snapshot backup to target archive and exit")
	restoreSource := fs.String("restore", "", "Restore database from backup archive and exit")
	schemaFlag := fs.Bool("schema", false, "Dump full database schema DDL and exit")
	schemaOut := fs.String("o", "", "Output file path for -schema (default: stdout)")
	walArchiveDir := fs.String("wal-archive", "", "Path to WAL archive directory for continuous archiving and PITR")
	restoreTimeStr := fs.String("restore-time", "", "Target timestamp for Point-In-Time Recovery (RFC3339 or 'YYYY-MM-DD HH:MM:SS')")
	restoreLSN := fs.Int64("restore-lsn", 0, "Target Log Sequence Number (LSN) for Point-In-Time Recovery")
	archiveWalFile := fs.String("archive-wal", "", "Archive a specific WAL file into the WAL archive directory and exit")
	slowLog := fs.String("slow-log", "", "Path to slow query log file (e.g. data/slow_query.log, pass 'true' for default)")
	slowThreshold := fs.Float64("slow-threshold-ms", 100.0, "Threshold in milliseconds to record slow queries (default: 100ms)")
	generalLog := fs.String("general-log", "", "Enable general query logging (e.g. data/general.log, pass 'true' for default)")
	replicaOf := fs.String("replica-of", "", "Primary server HTTP URL to replicate from (e.g. http://127.0.0.1:8090)")
	nodeID := fs.String("node-id", "", "Unique replication node identifier")
	autoFailover := fs.Bool("auto-failover", false, "Enable Always On automatic failover upon primary heartbeat timeout")
	peersFlag := fs.String("peers", "", "Comma-separated list of peer HTTP URLs for availability group quorum")
	selfURLFlag := fs.String("self-url", "", "HTTP URL of this node used for peer routing and failover election")
	heartbeatTimeout := fs.Float64("heartbeat-timeout-ms", 0, "Heartbeat failure detection timeout in milliseconds (default: 3000ms)")
	electionTimeout := fs.Float64("election-timeout-ms", 0, "Leader election vote timeout in milliseconds (default: 1500ms)")
	clusterTokenFlag := fs.String("cluster-token", "", "Cluster pre-shared secret token for HA replication inter-node authentication")
	configPath := fs.String("config", "", "Path to JSON configuration file (default: auto-detect ./lionsql.json or <dir>/lionsql.json)")
	initConfig := fs.String("init-config", "", "Generate a default lionsql.json configuration file at specified path (or ./lionsql.json) and exit")
	doctorFlag := fs.Bool("doctor", false, "Run self-diagnostic health checks on host environment, resources, ports, and storage engines and exit")
	appPath := fs.String("app", "", "Path to single-page HTML file or flat static assets directory to host")
	noStudioFlag := fs.Bool("no-studio", false, "Disable embedded Web Studio UI (/ and /_/)")
	devFlag := fs.Bool("dev", false, "Enable developer mode (verbose wire query and parameter logging on stdout/stderr)")
	outboxFlag := fs.Bool("outbox", false, "Enable Transactional Outbox broker dispatcher")
	outboxTable := fs.String("outbox-table", "", "Filter outbox dispatcher to specific table (default: all)")
	outboxTopicPrefix := fs.String("outbox-topic-prefix", "", "Prefix for outbox broker topics (default: 'lionsql.')")
	outboxWebhook := fs.String("outbox-webhook", "", "Webhook URL for outbox message forwarding")
	outboxKafka := fs.String("outbox-kafka", "", "Kafka REST Proxy endpoint (e.g. http://localhost:8082)")
	outboxRabbitMQ := fs.String("outbox-rabbitmq", "", "RabbitMQ Management API endpoint (e.g. http://localhost:15672)")
	dialectPreference := fs.String("dialect-preference", "", "SQL dialect preference: sqlserver or postgres (default: sqlserver)")
	fs.StringVar(dialectPreference, "dialect", "", "Alias for -dialect-preference")

	// Daemon control flags
	var daemon bool
	fs.BoolVar(&daemon, "d", false, "Run LionSQL server as background daemon")
	fs.BoolVar(&daemon, "daemon", false, "Run LionSQL server as background daemon")
	stopFlag := fs.Bool("stop", false, "Stop running LionSQL daemon")
	statusFlag := fs.Bool("status", false, "Check status of running LionSQL daemon")
	restartFlag := fs.Bool("restart", false, "Restart LionSQL daemon")
	pidFile := fs.String("pidfile", "", "Path to PID file (default: <dir>/lionsql.pid)")
	logFile := fs.String("logfile", "", "Path to log file (default: <dir>/lionsql.log)")
	logMaxSizeMB := fs.Int("log-max-size-mb", 100, "Maximum size in MB of lionsql.log before rotation")
	logMaxBackups := fs.Int("log-max-backups", 10, "Maximum number of rotated lionsql.log backup files to retain")
	isChildWorker := fs.Bool("is-child-worker", false, "Internal flag for daemon worker child")
	var versionFlag bool
	fs.BoolVar(&versionFlag, "v", false, "Display version and build information")
	fs.BoolVar(&versionFlag, "version", false, "Display version and build information")

	if err := fs.Parse(args); err != nil {
		return err
	}

	if versionFlag {
		printVersion()
		return nil
	}

	// 1. Standalone Config Generator (--init-config)
	if *initConfig != "" {
		targetPath := *initConfig
		if targetPath == "true" || targetPath == "1" {
			targetPath = "lionsql.json"
		}
		if err := config.WriteToFileAtomic(config.DefaultConfig(), targetPath); err != nil {
			log.Fatalf("[LionSQL] Failed to initialize config file: %v", err)
		}
		fmt.Printf("\n[LionSQL] Default configuration generated successfully: %s\n\n", targetPath)
		return nil
	}

	// 2. Load Configuration (Auto-Discovery: explicit > ./lionsql.json > <dir>/lionsql.json > Built-in Defaults)
	cfg, loadedConfigPath, err := config.AutoDiscoverConfig(*configPath, *dataDir)
	if err != nil {
		log.Fatalf("[LionSQL] Configuration error: %v", err)
	}

	// 3. Apply CLI Argument Overrides (Deterministic Hierarchy: CLI Flags > JSON Config > Built-in Defaults)
	visited := make(map[string]bool)
	fs.Visit(func(f *flag.Flag) {
		visited[f.Name] = true
	})

	if visited["http"] {
		cfg.Network.HTTPAddr = *httpAddr
	}
	if visited["pg"] {
		cfg.Network.PGAddr = *pgAddr
	}
	if visited["tds"] {
		cfg.Network.TDSAddr = *tdsAddr
	}
	if visited["dir"] || visited["data"] || visited["data-dir"] {
		cfg.Server.DataDir = *dataDir
	}
	if visited["disk"] && !visited["engine"] {
		cfg.Server.Engine = *diskType
	}
	if visited["memory"] {
		cfg.Server.Memory = *memoryType
	}
	if visited["engine"] {
		cfg.Server.Engine = *engineType
	}
	if visited["seed"] {
		cfg.Server.AutoSeed = *autoSeed
	}
	if visited["app"] {
		cfg.Server.AppPath = *appPath
	}
	if visited["no-studio"] {
		cfg.Server.NoStudio = *noStudioFlag
	}
	if visited["admin-email"] {
		cfg.Auth.AdminEmail = *adminEmail
	}
	if visited["admin-pass"] {
		cfg.Auth.AdminPass = *adminPass
	}
	if visited["auth"] {
		cfg.Auth.Enabled = *enableAuth
	}
	if visited["max-connections"] {
		cfg.Resources.MaxConnections = *maxConnections
	}
	if visited["max-workers"] {
		cfg.Resources.MaxWorkers = *maxWorkers
	}
	if visited["max-idle-sessions"] {
		cfg.Resources.MaxIdleSessions = *maxIdleSessions
	}
	if visited["work-mem"] {
		cfg.Resources.WorkMem = *workMemStr
	}
	if visited["max-memory"] {
		cfg.Resources.MaxMemory = *maxMemoryStr
	}
	if visited["tls"] {
		cfg.Network.TLS.Enabled = *enableTLS
	}
	if visited["tls-cert"] {
		cfg.Network.TLS.CertFile = *tlsCert
	}
	if visited["tls-key"] {
		cfg.Network.TLS.KeyFile = *tlsKey
	}
	if visited["require-ssl"] {
		cfg.Network.TLS.RequireSSL = *requireSSL
	}
	if visited["slow-log"] {
		cfg.Logging.SlowQuery.File = *slowLog
	}
	if visited["slow-threshold-ms"] {
		cfg.Logging.SlowQuery.ThresholdMS = *slowThreshold
	}
	if visited["general-log"] {
		cfg.Logging.GeneralQuery.File = *generalLog
	}
	if visited["replica-of"] {
		cfg.Replication.PrimaryURL = *replicaOf
		cfg.Replication.Enabled = true
		cfg.Replication.Role = "REPLICA"
	}
	if visited["node-id"] {
		cfg.Replication.NodeID = *nodeID
	}
	if visited["auto-failover"] {
		cfg.Replication.AutoFailover = *autoFailover
	}
	if visited["peers"] {
		trimmed := strings.TrimSpace(*peersFlag)
		if trimmed == "" || strings.EqualFold(trimmed, "none") || strings.EqualFold(trimmed, "null") || strings.EqualFold(trimmed, "nil") || trimmed == "[]" || trimmed == "-" {
			cfg.Replication.Peers = []string{}
		} else {
			cfg.Replication.Peers = config.NormalizePeers(strings.Split(trimmed, ","))
		}
	} else {
		cfg.Replication.Peers = config.NormalizePeers(cfg.Replication.Peers)
	}
	if visited["self-url"] {
		cfg.Replication.SelfURL = *selfURLFlag
	}
	if visited["heartbeat-timeout-ms"] {
		cfg.Replication.HeartbeatTimeoutMS = *heartbeatTimeout
	}
	if visited["election-timeout-ms"] {
		cfg.Replication.ElectionTimeoutMS = *electionTimeout
	}
	if visited["cluster-token"] {
		cfg.Replication.ClusterToken = *clusterTokenFlag
	}
	if visited["pidfile"] {
		cfg.Server.PIDFile = *pidFile
	}
	if visited["logfile"] {
		cfg.Server.LogFile = *logFile
	}
	if visited["log-max-size-mb"] {
		cfg.Logging.MaxSizeMB = *logMaxSizeMB
	}
	if visited["log-max-backups"] {
		cfg.Logging.MaxBackups = *logMaxBackups
	}
	if visited["dev"] {
		cfg.Logging.DevMode = *devFlag
	}
	if visited["outbox"] {
		cfg.Outbox.Enabled = *outboxFlag
	}
	if visited["outbox-table"] {
		cfg.Outbox.TableFilter = *outboxTable
	}
	if visited["outbox-topic-prefix"] {
		cfg.Outbox.TopicPrefix = *outboxTopicPrefix
	}
	if visited["outbox-webhook"] && *outboxWebhook != "" {
		cfg.Outbox.Enabled = true
		cfg.Outbox.WebhookURLs = append(cfg.Outbox.WebhookURLs, *outboxWebhook)
	}
	if visited["outbox-kafka"] && *outboxKafka != "" {
		cfg.Outbox.Enabled = true
		cfg.Outbox.KafkaEndpoint = *outboxKafka
	}
	if visited["outbox-rabbitmq"] && *outboxRabbitMQ != "" {
		cfg.Outbox.Enabled = true
		cfg.Outbox.RabbitMQURL = *outboxRabbitMQ
	}

	if visited["dialect-preference"] || visited["dialect"] {
		cfg.Server.DialectPreference = *dialectPreference
	} else if envDialect := os.Getenv("LIONSQL_DIALECT_PREFERENCE"); envDialect != "" {
		cfg.Server.DialectPreference = envDialect
	}
	normDialect, err := config.ValidateDialectPreference(cfg.Server.GetDialectPreference())
	if err != nil {
		log.Fatalf("[LionSQL] %v", err)
	}
	cfg.Server.DialectPreference = normDialect

	if strings.TrimSpace(cfg.Server.DataDir) == "" {
		cfg.Server.DataDir = defaultDataDir
	}

	explicitEngineSet := visited["engine"] || visited["disk"] || loadedConfigPath != ""
	explicitMemorySet := visited["memory"] || (loadedConfigPath != "" && cfg.Server.Memory != "")
	if cfg.Server.DataDir != "" {
		if existingManifest, err := config.ResolveExistingEngineManifest(cfg.Server.DataDir, cfg.Server.GetDisk(), explicitEngineSet); err != nil {
			log.Fatalf("[LionSQL] %v", err)
		} else if existingManifest != nil {
			cfg.Server.Disk = existingManifest.Disk
			cfg.Server.Engine = existingManifest.Engine
			if !explicitMemorySet && existingManifest.Memory != "" {
				cfg.Server.Memory = existingManifest.Memory
			}
		}
	}

	resolvedPidFile := cfg.Server.PIDFile
	if resolvedPidFile == "" {
		resolvedPidFile = filepath.Join(cfg.Server.DataDir, "lionsql.pid")
	}
	resolvedLogFile := cfg.Server.LogFile
	if resolvedLogFile == "" {
		resolvedLogFile = filepath.Join(cfg.Server.DataDir, "lionsql.log")
	}

	// Validate TLS and cluster security invariants
	if err := cfg.Network.TLS.Validate(); err != nil {
		log.Fatalf("[LionSQL] %v", err)
	}
	isClustered := cfg.Replication.PrimaryURL != "" || len(cfg.Replication.Peers) > 0 || cfg.Replication.AutoFailover
	if isClustered && strings.TrimSpace(cfg.Replication.ClusterToken) == "" {
		log.Fatalf("[LionSQL] Configuration error: cluster token cannot be empty when replication or peer quorum is configured (specify non-empty -cluster-token or LIONSQL_CLUSTER_TOKEN)")
	}

	// 4. Standalone Self-Diagnostic Health Verification (--doctor)
	if *doctorFlag {
		if err := RunDoctor(cfg); err != nil {
			os.Exit(1)
		}
		return nil
	}

	// Inquiries and shutdown commands (-status, -stop)
	if !*isChildWorker {
		if *statusFlag || *stopFlag {
			if handleDaemonCommands(
				false,
				*stopFlag,
				*statusFlag,
				false,
				cfg.Server.DataDir,
				resolvedPidFile,
				resolvedLogFile,
				cfg.Network.HTTPAddr,
				cfg.Network.PGAddr,
				cfg.Network.TDSAddr,
				cfg.Server.GetDisk(),
				cfg.Auth.AdminPass,
			) {
				return nil
			}
		}
	}

	// 5. Production Security Guard (PROD-SEC-1):
	// Default superuser password ("1234567890") is strictly permitted ONLY on loopback (127.0.0.1, localhost).
	// If bound to 0.0.0.0 or any external interface with the default password, abort startup immediately.
	if *backupTarget == "" && *restoreSource == "" && *archiveWalFile == "" && !*schemaFlag {
		if err := cfg.ValidateSecurityGuard(); err != nil {
			fmt.Println()
			fmt.Println("================================================================================")
			fmt.Println(" [LionSQL Production Security Guard] Server Startup Aborted")
			fmt.Println("================================================================================")
			fmt.Printf(" Error: %v\n\n", err)
			fmt.Println(" LionSQL permits zero-config default credentials only on local loopback (127.0.0.1).")
			fmt.Println(" When exposing services to external/public networks, you must provide a secure password.")
			fmt.Println()
			fmt.Println(" How to fix:")
			fmt.Println("   1. Specify a custom password via CLI flag:")
			fmt.Println("      lionsql serve -admin-pass=\"<secure-password>\" ...")
			fmt.Println("   2. Or set via environment variable:")
			fmt.Println("      export LIONSQL_ADMIN_PASS=\"<secure-password>\"")
			fmt.Println("   3. Or set in lionsql.json:")
			fmt.Println("      \"auth\": { \"admin_pass\": \"<secure-password>\" }")
			fmt.Println("   4. Or bind strictly to 127.0.0.1 if external access is not required:")
			fmt.Println("      lionsql serve -http=127.0.0.1:8090 -pg=127.0.0.1:5433 -tds=127.0.0.1:1433")
			fmt.Println("================================================================================")
			fmt.Println()
			os.Exit(1)
		}
	}

	// Handle daemon commands if not running as internal worker
	if !*isChildWorker {
		if handleDaemonCommands(
			daemon,
			false,
			false,
			*restartFlag,
			cfg.Server.DataDir,
			resolvedPidFile,
			resolvedLogFile,
			cfg.Network.HTTPAddr,
			cfg.Network.PGAddr,
			cfg.Network.TDSAddr,
			cfg.Server.GetDisk(),
			cfg.Auth.AdminPass,
		) {
			return nil
		}
	}

	// Acquire OS-level exclusive directory lock for persistent server processes (both foreground and daemon child worker)
	if cfg.Server.DataDir != "" {
		dirLock, lockErr := dirlock.Acquire(cfg.Server.DataDir)
		if lockErr != nil {
			fmt.Printf("\n[LionSQL] Error: Another LionSQL server or process is already running on data directory '%s'.\n", cfg.Server.DataDir)
			fmt.Printf("         Lock error: %v\n", lockErr)
			fmt.Println("         To view status:  lionsql status")
			fmt.Println("         To stop daemon:  lionsql stop")
			fmt.Println("         To restart:      lionsql restart")
			fmt.Println()
			os.Exit(1)
		}
		defer func() { _ = dirLock.Release() }()
	}

	var fgLogWriter *api.RotatingLogWriter
	// Both foreground and daemon child workers use bounded rotating data/lionsql.log ([RULE:BoundedBuffers], [RULE:PathSecurity])
	if *backupTarget == "" && *restoreSource == "" && *archiveWalFile == "" && !*schemaFlag && cfg.Server.DataDir != "" && resolvedLogFile != "" {
		maxMB := cfg.Logging.MaxSizeMB
		if maxMB <= 0 {
			maxMB = 100
		}
		maxBackups := cfg.Logging.MaxBackups
		if maxBackups <= 0 {
			maxBackups = 10
		}
		if rw, err := api.NewRotatingLogWriterWithOptions(resolvedLogFile, int64(maxMB)*1024*1024, maxBackups, !cfg.Logging.NoCompress); err == nil {
			fgLogWriter = rw
			if *isChildWorker {
				log.SetOutput(fgLogWriter)
			} else {
				log.SetOutput(io.MultiWriter(os.Stderr, fgLogWriter))
			}
			defer func() {
				log.SetOutput(os.Stderr)
				_ = fgLogWriter.Close()
			}()
		}
	}
	if !*isChildWorker {

		if cfg.Server.DataDir != "" {
			// Prevent multiple server instances from running concurrently on the same data directory
			if existingPid, err := readPidFile(resolvedPidFile); err == nil && isProcessAlive(existingPid) && existingPid != os.Getpid() {
				fmt.Printf("\n[LionSQL] Error: Another LionSQL server instance (PID %d) is already running for data directory '%s'.\n", existingPid, cfg.Server.DataDir)
				fmt.Println("         To view status:  lionsql status")
				fmt.Println("         To stop daemon:  lionsql stop")
				fmt.Println("         To restart:      lionsql restart")
				fmt.Println()
				os.Exit(1)
			}

			// Record PID for this foreground process atomically ([RULE:AtomicSaves], Scope-130)
			_ = writePidFileAtomic(resolvedPidFile, os.Getpid())
			defer func() {
				if curPid, err := readPidFile(resolvedPidFile); err == nil && curPid == os.Getpid() {
					_ = os.Remove(resolvedPidFile)
				}
			}()
		}

		// Pre-flight port collision verification for server mode
		if *backupTarget == "" && *restoreSource == "" && !*schemaFlag {
			if cfg.Network.IsHTTPEnabled() {
				if l, err := net.Listen("tcp", cfg.Network.HTTPAddr); err != nil {
					fmt.Printf("\n[LionSQL] Error: HTTP/REST port conflict (%s): %v\n", cfg.Network.HTTPAddr, err)
					fmt.Println("         Another LionSQL server or service is already listening on this port.")
					fmt.Println("         Please specify a different port (e.g. -http=127.0.0.1:8091).")
					fmt.Println()
					os.Exit(1)
				} else {
					_ = l.Close()
				}
			}
			if cfg.Network.IsPGEnabled() {
				if l, err := net.Listen("tcp", cfg.Network.PGAddr); err != nil {
					fmt.Printf("\n[LionSQL] Error: PostgreSQL wire port conflict (%s): %v\n", cfg.Network.PGAddr, err)
					fmt.Println("         Another LionSQL server, PostgreSQL instance, or service is already listening on this port.")
					fmt.Println("         Please specify a different port (e.g. -pg=127.0.0.1:5434).")
					fmt.Println()
					os.Exit(1)
				} else {
					_ = l.Close()
				}
			}
			if cfg.Network.IsTDSEnabled() {
				if l, err := net.Listen("tcp", cfg.Network.TDSAddr); err != nil {
					fmt.Printf("\n[LionSQL] Error: TDS/MSSQL wire port conflict (%s): %v\n", cfg.Network.TDSAddr, err)
					fmt.Println("         Another LionSQL server, MS SQL instance, or service is already listening on this port.")
					fmt.Println("         Please specify a different port (e.g. -tds=127.0.0.1:1434).")
					fmt.Println()
					os.Exit(1)
				} else {
					_ = l.Close()
				}
			}
		}
	}

	// 5. Initialize Storage Engine Backend
	var eng storage.Engine
	resolvedDisk := cfg.Server.GetDisk()
	resolvedMemory := cfg.Server.GetMemory()
	memMode, err := memengine.ParseMemoryMode(resolvedMemory)
	if err != nil {
		log.Fatalf("[LionSQL] Invalid memory layout configuration: %v", err)
	}
	warnIfMemoryPerformanceDeprecated(memMode)

	if cfg.Server.DataDir != "" {
		if err := pathutil.ValidateDir(cfg.Server.DataDir, true); err != nil {
			log.Fatalf("[LionSQL] Data directory validation failed: %v", err)
		}
		manifest, err := config.ResolveOrWriteEngineManifest(cfg.Server.DataDir, resolvedDisk, resolvedMemory, explicitEngineSet, explicitMemorySet)
		if err != nil {
			log.Fatalf("[LionSQL] %v", err)
		}
		if manifest != nil {
			resolvedDisk = manifest.Disk
			resolvedMemory = manifest.Memory
			cfg.Server.Disk = manifest.Disk
			cfg.Server.Engine = manifest.Engine
			cfg.Server.Memory = manifest.Memory
			memMode, err = memengine.ParseMemoryMode(resolvedMemory)
			if err != nil {
				log.Fatalf("[LionSQL] Invalid memory layout configuration: %v", err)
			}
		}
	}

	switch resolvedDisk {
	case "wiredtiger":
		if cfg.Server.DataDir == "" {
			log.Fatalf("[LionSQL] WiredTiger requires a valid data directory (-dir). For ephemeral in-memory use, select -engine=compact with -dir \"\".")
		}
		if err := os.MkdirAll(cfg.Server.DataDir, 0755); err != nil {
			log.Fatalf("[LionSQL] Failed to create data directory: %v", err)
		}
		wtEng := wiredtiger.New()
		resolvedCache := cfg.Resources.WTCacheSize
		if resolvedCache == "" || strings.EqualFold(resolvedCache, "auto") {
			resolvedCache = wiredtiger.ResolveAutoWTCacheSize(execution.GetPhysicalMemory())
		}
		wtEng.SetCacheSize(resolvedCache)
		evMin, evMax := wiredtiger.ResolveAutoEvictionThreads(runtime.NumCPU())
		wtEng.SetEvictionThreads(evMin, evMax)
		if cfg.Resources.WTSessionMax > 0 {
			wtEng.SetSessionMax(cfg.Resources.WTSessionMax)
		} else {
			maxActive := api.DefaultPoolConfig().MaxActiveSessions
			if cfg.Resources.MaxWorkers > maxActive {
				maxActive = cfg.Resources.MaxWorkers
			}
			if cfg.Resources.MaxIdleSessions > maxActive {
				maxActive = cfg.Resources.MaxIdleSessions
			}
			wtSessionMax := maxActive + 256
			if wtSessionMax < 2000 {
				wtSessionMax = 2000
			}
			wtEng.SetSessionMax(wtSessionMax)
		}
		if err := wtEng.Open(cfg.Server.DataDir); err != nil {
			log.Fatalf("[LionSQL] Failed to open WiredTiger storage: %v", err)
		}
		eng = wtEng
	case "compact":
		memEng := memengine.New()
		opts := memengine.DefaultOptions(cfg.Server.DataDir)
		opts.Mode = memMode
		if cfg.Server.DataDir == "" {
			opts.EnableAOF = false
			opts.EnableRDB = false
			log.Printf("[LionSQL] In-Memory engine running in volatile mode (-dir \"\", zero disk persistence)")
		} else {
			log.Printf("[LionSQL] In-Memory engine running in PERSISTENT mode\n  (AOF: %v, RDB: %v, dir: %s)", opts.EnableAOF, opts.EnableRDB, cfg.Server.DataDir)
		}
		if err := memEng.OpenWithOptions(opts); err != nil {
			log.Fatalf("Failed to open storage engine: %v", err)
		}
		eng = memEng
	default:
		log.Fatalf("[LionSQL] Unknown storage engine: %s (supported: compact, wiredtiger)", resolvedDisk)
	}
	var engCloseOnce sync.Once
	closeEngine := func() {
		engCloseOnce.Do(func() {
			_ = eng.Close()
		})
	}
	defer closeEngine()

	// 6. Initialize System Catalog
	cat := catalog.New(eng)
	if cfg.Server.DataDir != "" {
		if err := cat.SetPersistenceDir(cfg.Server.DataDir); err != nil {
			log.Fatalf("[LionSQL] Fatal: Failed to initialize system catalog: %v", err)
		}
	}

	// 7. Handle Standalone Schema Dump / WAL Archiving / Backup / Restore operations
	if *schemaFlag {
		ddl, err := cat.DumpSchemaDDL()
		if err != nil {
			return fmt.Errorf("schema dump failed: %w", err)
		}
		if *schemaOut == "" {
			fmt.Print(ddl)
			return nil
		}
		if err := pathutil.ValidateRegularFile(*schemaOut, false); err != nil {
			return fmt.Errorf("schema output path validation failed: %w", err)
		}
		cleanOut := filepath.Clean(*schemaOut)
		tmpOut := fmt.Sprintf("%s.%d.tmp", cleanOut, time.Now().UnixNano())
		if err := os.WriteFile(tmpOut, []byte(ddl), 0644); err != nil {
			return fmt.Errorf("failed to write schema file: %w", err)
		}
		if err := os.Rename(tmpOut, cleanOut); err != nil {
			_ = os.Remove(tmpOut)
			return fmt.Errorf("failed to commit schema file: %w", err)
		}
		return nil
	}

	if *backupTarget != "" {
		if err := pathutil.ValidateRegularFile(*backupTarget, false); err != nil {
			log.Fatalf("[LionSQL] Backup target path validation failed: %v", err)
		}
		log.Printf("[LionSQL] Initiating online snapshot backup to %s...", *backupTarget)
		manifest, err := backup.CreateBackupFile(*backupTarget, eng, cat)
		if err != nil {
			log.Fatalf("[LionSQL] Backup failed: %v", err)
		}
		log.Printf("[LionSQL] Backup successfully completed: %d tables, %d total records, %d procedures saved to %s",
			manifest.TablesCount, manifest.TotalRecords, manifest.ProceduresCount, *backupTarget)
		return nil
	}

	if *archiveWalFile != "" {
		if err := pathutil.ValidateRegularFile(*archiveWalFile, true); err != nil {
			log.Fatalf("[LionSQL] Archive WAL file path validation failed: %v", err)
		}
		archiveDir := *walArchiveDir
		if archiveDir == "" {
			archiveDir = filepath.Join(cfg.Server.DataDir, "wal_archive")
		}
		if err := pathutil.ValidateDir(archiveDir, true); err != nil {
			log.Fatalf("[LionSQL] WAL archive directory validation failed: %v", err)
		}
		archiver, err := backup.NewWALArchiver(archiveDir)
		if err != nil {
			log.Fatalf("[LionSQL] Failed to initialize WAL archiver: %v", err)
		}
		seg, err := archiver.ArchiveSegment(*archiveWalFile)
		if err != nil {
			log.Fatalf("[LionSQL] Failed to archive WAL segment: %v", err)
		}
		log.Printf("[LionSQL] WAL segment archived successfully: %s (LSN %d-%d, %d records)",
			seg.Filename, seg.MinLSN, seg.MaxLSN, seg.RecordCount)
		return nil
	}

	if *restoreSource != "" || *restoreTimeStr != "" || *restoreLSN > 0 {
		archiveDir := *walArchiveDir
		if archiveDir == "" {
			archiveDir = filepath.Join(cfg.Server.DataDir, "wal_archive")
		}
		if err := pathutil.ValidateDir(archiveDir, true); err != nil {
			log.Fatalf("[LionSQL] WAL archive directory validation failed: %v", err)
		}
		if *restoreSource != "" {
			if err := pathutil.ValidateRegularFile(*restoreSource, true); err != nil {
				log.Fatalf("[LionSQL] Restore source path validation failed: %v", err)
			}
		}

		var targetTime time.Time
		if *restoreTimeStr != "" {
			var parseErr error
			for _, layout := range []string{time.RFC3339, "2006-01-02 15:04:05", "2006-01-02T15:04:05", "2006-01-02"} {
				if t, err := time.Parse(layout, *restoreTimeStr); err == nil {
					targetTime = t.UTC()
					parseErr = nil
					break
				} else {
					parseErr = err
				}
			}
			if parseErr != nil {
				log.Fatalf("[LionSQL] Invalid --restore-time format %q: %v", *restoreTimeStr, parseErr)
			}
		}

		if !targetTime.IsZero() || *restoreLSN > 0 {
			log.Printf("[LionSQL] Initiating Point-In-Time Recovery (PITR)... (target_time: %v, target_lsn: %d)", targetTime, *restoreLSN)
			pitrOpts := backup.PITROptions{
				RestoreOptions: backup.DefaultRestoreOptions(),
				TargetTime:     targetTime,
				TargetLSN:      *restoreLSN,
			}
			res, err := backup.RestorePITR(*restoreSource, archiveDir, eng, cat, pitrOpts)
			if err != nil {
				log.Fatalf("[LionSQL] PITR restoration failed: %v", err)
			}
			log.Printf("[LionSQL] PITR restoration successfully completed: %d WAL segments replayed, %d records applied, final LSN: %d, final time: %v (duration: %v)",
				res.ArchivedSegmentsParsed, res.WALRecordsReplayed, res.FinalLSN, res.FinalTimestamp, res.Duration)
			return nil
		}

		log.Printf("[LionSQL] Initiating database restore from %s...", *restoreSource)
		res, err := backup.RestoreBackupFile(*restoreSource, eng, cat, backup.DefaultRestoreOptions())
		if err != nil {
			log.Fatalf("[LionSQL] Restore failed: %v", err)
		}
		log.Printf("[LionSQL] Restore successfully completed: %d tables, %d records, %d procedures restored in %v",
			res.TablesRestored, res.RecordsRestored, res.ProceduresRestored, res.Duration)
		return nil
	}

	// 8. Authentication & RBAC Service (with persistent auth.json in DataDir, [ADR-026], P0-09)
	authSvc := auth.NewAuthService(auth.Config{
		DataDir: cfg.Server.DataDir,
	})
	_, _ = authSvc.EnsureDefaultSuperuser(cfg.Auth.AdminEmail, cfg.Auth.AdminPass)

	server := api.NewServerWithAuth(cat, eng, authSvc, cfg.Auth.Enabled)
	if cfg.Resources.MaxWorkers > 0 || cfg.Resources.MaxIdleSessions > 0 {
		poolCfg := api.DefaultPoolConfig()
		if cfg.Resources.MaxWorkers > 0 {
			poolCfg.MaxWorkers = cfg.Resources.MaxWorkers
		}
		if cfg.Resources.MaxIdleSessions > 0 {
			poolCfg.MaxIdleSessions = cfg.Resources.MaxIdleSessions
		}
		server.SetPoolConfig(poolCfg)
	}
	if cfg.Resources.MaxConnections > 0 {
		server.Coordinator().SetMaxConnections(cfg.Resources.MaxConnections)
	}
	server.Coordinator().SetDialectPreference(cfg.Server.DialectPreference)
	server.SetClientSessionIdleTTL(*txIdleTimeout)

	// Memory Governor: Global memory budget (GOMEMLIMIT), GOGC (default 200) & operator work_mem
	var maxMemBytes int64
	if cfg.Resources.MaxMemory != "" {
		if bytes, err := execution.ParseMemSize(cfg.Resources.MaxMemory); err == nil && bytes > 0 {
			maxMemBytes = bytes
		}
	}
	execution.InitRuntimeTuning(maxMemBytes, cfg.Resources.GCPercent)

	if cfg.Resources.WorkMem != "" {
		if bytes, err := execution.ParseMemSize(cfg.Resources.WorkMem); err == nil && bytes > 0 {
			server.SetDefaultWorkMem(bytes)
		}
	}

	// Auto-seed demo sample database if requested (Invariant 14: strictly fresh-instance only)
	if cfg.Server.AutoSeed {
		seedDemoIfEmpty(eng, server.ExecuteSQL)
	}

	if cfg.Server.AppPath != "" {
		if err := server.SetAppPath(cfg.Server.AppPath); err != nil {
			log.Fatalf("[LionSQL] Failed to bind SPA web app %q: %v", cfg.Server.AppPath, err)
		}
		log.Printf("[LionSQL] Bound SPA web app from %s (Flat Invariant Active)", cfg.Server.AppPath)
	}

	if cfg.Server.NoStudio {
		server.SetNoStudio(true)
		log.Printf("[LionSQL] Embedded Web Studio UI disabled (--no-studio active)")
	}

	if cfg.Logging.SlowQuery.ThresholdMS > 0 {
		server.SetSlowQueryThreshold(time.Duration(cfg.Logging.SlowQuery.ThresholdMS * float64(time.Millisecond)))
	}
	if cfg.Logging.SlowQuery.IsEnabled() {
		if err := server.SetSlowQueryLogFile(cfg.Logging.SlowQuery.File); err != nil {
			log.Printf("[LionSQL] Warning: Failed to enable slow query log file: %v", err)
		} else {
			log.Printf("[LionSQL] Slow query log file enabled: %s (threshold: %.1fms)", cfg.Logging.SlowQuery.File, cfg.Logging.SlowQuery.ThresholdMS)
		}
	}

	if cfg.Logging.GeneralQuery.IsEnabled() {
		server.SetGeneralLogEnabled(true)
		if err := server.SetGeneralLogFile(cfg.Logging.GeneralQuery.File); err != nil {
			log.Printf("[LionSQL] Warning: Failed to enable general query log file: %v", err)
		} else {
			log.Printf("[LionSQL] General query log file enabled: %s", cfg.Logging.GeneralQuery.File)
		}
	}

	var repMgr *replication.Manager
	if cfg.Replication.Enabled {
		role := replication.Role(strings.ToUpper(cfg.Replication.Role))
		if role == "" {
			role = replication.RolePrimary
		}

		var hbTimeout time.Duration
		if cfg.Replication.HeartbeatTimeoutMS > 0 {
			hbTimeout = time.Duration(cfg.Replication.HeartbeatTimeoutMS * float64(time.Millisecond))
		}
		var elecTimeout time.Duration
		if cfg.Replication.ElectionTimeoutMS > 0 {
			elecTimeout = time.Duration(cfg.Replication.ElectionTimeoutMS * float64(time.Millisecond))
		}

		var err error
		repMgr, err = replication.NewManager(replication.Config{
			NodeID:           cfg.Replication.NodeID,
			Role:             role,
			PrimaryURL:       cfg.Replication.PrimaryURL,
			SelfURL:          cfg.Replication.SelfURL,
			Peers:            cfg.Replication.Peers,
			AutoFailover:     cfg.Replication.AutoFailover,
			HeartbeatTimeout: hbTimeout,
			ElectionTimeout:  elecTimeout,
			Quorum:           cfg.Replication.Quorum,
			HistoryCap:       cfg.Replication.HistoryCap,
			ClusterToken:     cfg.Replication.ClusterToken,
			Engine:           eng,
		})
		if err != nil {
			log.Fatalf("[LionSQL] Failed to initialize replication manager: %v", err)
		}
		server.SetReplicationManager(repMgr)
		if err := repMgr.Start(context.Background()); err != nil {
			log.Fatalf("[LionSQL] Failed to start replication: %v", err)
		}
		if cfg.Replication.AutoFailover {
			log.Printf("[LionSQL] Availability Group: Always On Auto-Failover enabled (peers: %d, heartbeat timeout: %v)", len(cfg.Replication.Peers), hbTimeout)
		}
	}

	// Initialize CDC Streamer with SnapshotGenerator and persistent CheckpointStore
	cdcStreamer := cdc.NewStreamer(10000)
	cdcStreamer.SetSnapshotGenerator(cdc.NewSnapshotGenerator(eng))
	if cfg.Server.DataDir != "" {
		if cpStore, err := cdc.NewFileCheckpointStore(cfg.Server.DataDir, "cdc_checkpoints.json"); err == nil {
			cdcStreamer.SetCheckpointStore(cpStore)
		}
	} else {
		cdcStreamer.SetCheckpointStore(cdc.NewMemoryCheckpointStore())
	}
	type walHookAdder interface {
		AddWALHook(fn func(rec memengine.WALRecord))
	}
	if wha, ok := eng.(walHookAdder); ok {
		wha.AddWALHook(cdcStreamer.OnWALRecord)
	}
	server.SetCDCStreamer(cdcStreamer)

	// Initialize Transactional Outbox Broker Dispatcher
	var outboxDispatcher *cdc.OutboxDispatcher
	if cfg.Outbox.Enabled {
		outboxCfg := cdc.DefaultDispatcherConfig()
		outboxCfg.DataDir = cfg.Server.DataDir
		if cfg.Outbox.TableFilter != "" {
			outboxCfg.TableFilter = cfg.Outbox.TableFilter
		}
		if cfg.Outbox.TopicPrefix != "" {
			outboxCfg.TopicPrefix = cfg.Outbox.TopicPrefix
		}
		outboxCfg.DedicatedTable = cfg.Outbox.DedicatedTable

		outboxDispatcher = cdc.NewOutboxDispatcher(cdcStreamer, outboxCfg)

		for _, whURL := range cfg.Outbox.WebhookURLs {
			if whSink, err := cdc.NewWebhookSink(cdc.WebhookConfig{TargetURL: whURL}); err == nil {
				outboxDispatcher.RegisterSink(whSink)
			}
		}
		if cfg.Outbox.KafkaEndpoint != "" {
			if kSink, err := cdc.NewKafkaRESTSink(cdc.KafkaRESTConfig{Endpoint: cfg.Outbox.KafkaEndpoint}); err == nil {
				outboxDispatcher.RegisterSink(kSink)
			}
		}
		if cfg.Outbox.RabbitMQURL != "" {
			if rSink, err := cdc.NewRabbitMQHTTPSink(cdc.RabbitMQHTTPConfig{Endpoint: cfg.Outbox.RabbitMQURL}); err == nil {
				outboxDispatcher.RegisterSink(rSink)
			}
		}

		if err := outboxDispatcher.Start(context.Background()); err != nil {
			log.Printf("[LionSQL] Warning: Failed to start Outbox Dispatcher: %v", err)
		} else {
			server.SetOutboxDispatcher(outboxDispatcher)
		}
	}

	var httpServer *http.Server
	if cfg.Network.IsHTTPEnabled() {
		httpServer = &http.Server{
			Addr:              cfg.Network.HTTPAddr,
			Handler:           server.Handler(),
			ReadHeaderTimeout: 15 * time.Second,
			IdleTimeout:       60 * time.Second,
		}
	}

	sharedCache := server.BytecodePlanCache()
	if coord := server.Coordinator(); coord != nil {
		coord.SetDevMode(cfg.Logging.DevMode)
	}
	var wireServer *wire.Server
	var tdsServer *tds.Server

	pgEnabled := cfg.Network.IsPGEnabled()
	tdsEnabled := cfg.Network.IsTDSEnabled()

	if pgEnabled {
		wireServer = wire.NewServerWithCache(cfg.Network.PGAddr, cat, eng, sharedCache)
		wireServer.SetCoordinator(server.Coordinator())
		wireServer.SetDevMode(cfg.Logging.DevMode)
		if cfg.Resources.MaxConnections > 0 {
			wireServer.SetMaxConnections(cfg.Resources.MaxConnections)
		}
	}
	if tdsEnabled {
		tdsServer = tds.NewServerWithCache(cfg.Network.TDSAddr, cat, eng, sharedCache)
		tdsServer.SetCoordinator(server.Coordinator())
		tdsServer.SetDevMode(cfg.Logging.DevMode)
		if cfg.Resources.MaxConnections > 0 {
			tdsServer.SetMaxConnections(cfg.Resources.MaxConnections)
		}
	}

	if (pgEnabled || tdsEnabled) && cfg.Network.TLS.IsEnabled() {
		var tlsConfig *tls.Config
		if cfg.Network.TLS.CertFile != "" && cfg.Network.TLS.KeyFile != "" {
			if err := pathutil.ValidateRegularFile(cfg.Network.TLS.CertFile, true); err != nil {
				log.Fatalf("[LionSQL] TLS certificate path validation failed: %v", err)
			}
			if err := pathutil.ValidateRegularFile(cfg.Network.TLS.KeyFile, true); err != nil {
				log.Fatalf("[LionSQL] TLS key path validation failed: %v", err)
			}
			tlsCfg, err := wire.LoadTLSConfig(cfg.Network.TLS.CertFile, cfg.Network.TLS.KeyFile)
			if err != nil {
				log.Fatalf("[LionSQL] Failed to load TLS certificate and key: %v", err)
			}
			tlsConfig = tlsCfg
		} else {
			log.Printf("[LionSQL] Generating self-signed TLS certificate for localhost...")
			tlsCfg, err := wire.NewSelfSignedTLSConfig()
			if err != nil {
				log.Fatalf("[LionSQL] Failed to generate self-signed TLS certificate: %v", err)
			}
			tlsConfig = tlsCfg
		}
		if wireServer != nil {
			wireServer.SetTLSConfig(tlsConfig)
			wireServer.SetRequireSSL(cfg.Network.TLS.RequireSSL)
			log.Printf("[LionSQL] PostgreSQL Wire SSL/TLS enabled (Require SSL: %v)", cfg.Network.TLS.RequireSSL)
		}
		if tdsServer != nil {
			tdsServer.SetTLSConfig(tlsConfig)
			tdsServer.SetRequireSSL(cfg.Network.TLS.RequireSSL)
			log.Printf("[LionSQL] TDS (MSSQL) Wire SSL/TLS enabled (Require SSL: %v)", cfg.Network.TLS.RequireSSL)
		}
	}

	if wireServer != nil {
		if err := wireServer.Start(); err != nil {
			if strings.Contains(err.Error(), "address already in use") {
				fmt.Printf("\n[LionSQL] Error: PostgreSQL wire port conflict (%s): %v\n", cfg.Network.PGAddr, err)
				fmt.Println("         Another LionSQL server or service is already listening on this port.")
				fmt.Println()
				_ = server.Close()
				_ = eng.Close()
				os.Exit(1)
			}
			_ = server.Close()
			_ = eng.Close()
			log.Fatalf("Failed to start PostgreSQL wire protocol listener: %v", err)
		}
		defer func() { _ = wireServer.Close() }()
	}

	if tdsServer != nil {
		if err := tdsServer.Start(); err != nil {
			if strings.Contains(err.Error(), "address already in use") {
				fmt.Printf("\n[LionSQL] Error: TDS/MSSQL wire port conflict (%s): %v\n", cfg.Network.TDSAddr, err)
				fmt.Println("         Another LionSQL server or service is already listening on this port.")
				fmt.Println()
				if wireServer != nil {
					_ = wireServer.Close()
				}
				_ = server.Close()
				_ = eng.Close()
				os.Exit(1)
			}
			if wireServer != nil {
				_ = wireServer.Close()
			}
			_ = server.Close()
			_ = eng.Close()
			log.Fatalf("Failed to start TDS wire protocol listener: %v", err)
		}
		defer func() { _ = tdsServer.Close() }()
	}

	// 10. Graceful Shutdown Notification Channel
	stop := make(chan os.Signal, 1)
	signal.Notify(stop, os.Interrupt, syscall.SIGTERM)

	var serverExitCode atomic.Int32

	go func() {
		stats := server.Pool().Stats()
		bCtx := bannerContext{
			LoadedConfigPath: loadedConfigPath,
			HasHTTP:          httpServer != nil && strings.Contains(cfg.Network.HTTPAddr, ":"),
			HasPG:            wireServer != nil && strings.Contains(cfg.Network.PGAddr, ":"),
			HasTDS:           tdsServer != nil && strings.Contains(cfg.Network.TDSAddr, ":"),
			StatsWorkers:     stats.MaxWorkers,
			StatsIdle:        stats.MaxIdleSessions,
			WorkMem:          execution.FormatMemSize(server.DefaultWorkMem()),
			GlobalMemLimit:   execution.GetGlobalMemoryLimit(),
			SlowLogPath:      server.SlowQueries().LogFilePath(),
			SlowThreshold:    server.SlowQueries().Threshold(),
			GenLogEnabled:    server.GeneralLog().IsEnabled(),
			GenLogPath:       server.GeneralLog().LogFilePath(),
		}
		if repMgr != nil {
			bCtx.RepRole = string(repMgr.Role())
			bCtx.RepNodeID = cfg.Replication.NodeID
			bCtx.RepHistoryCap = cfg.Replication.HistoryCap
		}
		if outboxDispatcher != nil {
			bCtx.OutboxSinks = len(outboxDispatcher.Sinks())
			bCtx.OutboxFilter = cfg.Outbox.TableFilter
		}

		banner := renderStartupBanner(cfg, bCtx)
		fmt.Print(banner)
		if fgLogWriter != nil {
			_, _ = fgLogWriter.Write([]byte(banner))
		}

		if httpServer != nil {
			var serveErr error
			if cfg.Network.TLS.IsEnabled() {
				serveErr = httpServer.ListenAndServeTLS(cfg.Network.TLS.CertFile, cfg.Network.TLS.KeyFile)
			} else {
				serveErr = httpServer.ListenAndServe()
			}
			if serveErr != nil && serveErr != http.ErrServerClosed {
				if strings.Contains(serveErr.Error(), "address already in use") {
					fmt.Printf("\n[LionSQL] Error: HTTP service port conflict (%s): %v\n\n", cfg.Network.HTTPAddr, serveErr)
				} else {
					log.Printf("[LionSQL] HTTP server runtime error: %v", serveErr)
				}
				serverExitCode.Store(1)
				select {
				case stop <- syscall.SIGTERM:
				default:
				}
			}
		}
	}()

	<-stop
	log.Println("\n[LionSQL] Initiating graceful shutdown...")

	ctx, cancel := context.WithTimeout(context.Background(), 1500*time.Millisecond)
	defer cancel()

	shutdownDone := make(chan struct{})
	go func() {
		if outboxDispatcher != nil {
			outboxDispatcher.Stop()
		}
		if cdcStreamer != nil {
			cdcStreamer.Close()
		}
		if repMgr != nil {
			_ = repMgr.Close()
		}
		if tdsServer != nil {
			_ = tdsServer.Close()
		}
		if wireServer != nil {
			_ = wireServer.Close()
		}
		if httpServer != nil {
			_ = httpServer.Shutdown(ctx)
			_ = httpServer.Close()
		}
		if syncer, ok := eng.(storage.Syncer); ok {
			if err := syncer.Sync(); err != nil {
				log.Printf("[LionSQL] Warning: Failed to sync storage engine during shutdown: %v", err)
			}
		}
		_ = server.Close()
		closeEngine()
		cleanupPlatformTimer()
		close(shutdownDone)
	}()

	select {
	case <-shutdownDone:
		log.Println("[LionSQL] Server components stopped gracefully.")
	case <-ctx.Done():
		log.Println("[LionSQL] Shutdown deadline reached; terminating remaining tasks.")
	}

	if code := serverExitCode.Load(); code != 0 {
		os.Exit(int(code))
	}

	return nil
}

type bannerContext struct {
	LoadedConfigPath string
	HasHTTP          bool
	HasPG            bool
	HasTDS           bool
	StatsWorkers     int
	StatsIdle        int
	WorkMem          string
	GlobalMemLimit   int64
	SlowLogPath      string
	SlowThreshold    time.Duration
	GenLogEnabled    bool
	GenLogPath       string
	RepRole          string
	RepNodeID        string
	RepHistoryCap    int
	OutboxSinks      int
	OutboxFilter     string
}

func renderStartupBanner(cfg *config.Config, ctx bannerContext) string {
	var b strings.Builder
	b.WriteString("--------------------------------------------------------------------------------\n")
	b.WriteString(fmt.Sprintf(" LionSQL - Single binary High-Concurrency OLTP Database Server with T-SQL & Stored Procedure (v%s)\n", config.Version))
	b.WriteString(fmt.Sprintf(" %s\n", config.CompactVersion()))
	b.WriteString("--------------------------------------------------------------------------------\n")

	if ctx.LoadedConfigPath != "" {
		b.WriteString(fmt.Sprintf(" [Configuration]  %s (JSON Config File)\n", ctx.LoadedConfigPath))
	} else {
		b.WriteString(" [Configuration]  Zero-Config (Built-in Defaults)\n")
	}

	if ctx.HasHTTP && strings.Contains(cfg.Network.HTTPAddr, ":") {
		if cfg.Server.AppPath != "" {
			b.WriteString(fmt.Sprintf(" [App Hosting]    http://%s/ -> %s (SPA Mode)\n", cfg.Network.HTTPAddr, cfg.Server.AppPath))
		}
		if cfg.Server.NoStudio {
			b.WriteString(" [Web Dashboard]  Disabled (--no-studio active)\n")
		} else {
			b.WriteString(fmt.Sprintf(" [Web Dashboard]  http://%s/_/\n", cfg.Network.HTTPAddr))
		}
		b.WriteString(fmt.Sprintf(" [HTTP API]       http://%s/api/health\n", cfg.Network.HTTPAddr))
		b.WriteString(fmt.Sprintf(" [CDC Stream]     http://%s/api/cdc/stream (NDJSON / SSE)\n", cfg.Network.HTTPAddr))
	} else {
		b.WriteString(" [Web Dashboard]  Disabled (opted out)\n")
		b.WriteString(" [HTTP API]       Disabled (opted out)\n")
	}

	b.WriteString(fmt.Sprintf(" [Superuser Auth] %s (JWT Auth: %v)\n", cfg.Auth.AdminEmail, cfg.Auth.Enabled))
	b.WriteString(" [Supported GUI]  DBeaver / Beekeeper Studio / DbGate / SSMS\n")

	if ctx.HasPG && strings.Contains(cfg.Network.PGAddr, ":") {
		b.WriteString(fmt.Sprintf(" [Postgres Wire]  psql -h 127.0.0.1 -p %s (PostgreSQL v3 protocol, psql / pgx)\n", strings.Split(cfg.Network.PGAddr, ":")[1]))
	} else {
		b.WriteString(" [Postgres Wire]  Disabled (opted out)\n")
	}

	if ctx.HasTDS && strings.Contains(cfg.Network.TDSAddr, ":") {
		b.WriteString(fmt.Sprintf(" [TDS / MSSQL]    sqlcmd -S 127.0.0.1,%s (TDS 7.x/8.0 protocol, sqlcmd / SSMS)\n", strings.Split(cfg.Network.TDSAddr, ":")[1]))
	} else {
		b.WriteString(" [TDS / MSSQL]    Disabled (opted out)\n")
	}

	b.WriteString(fmt.Sprintf(" [Data Directory] %s\n", cfg.Server.DataDir))
	engineName := cfg.Server.Engine
	if engineName == "" {
		engineName = config.DefaultEngine()
	}
	b.WriteString(fmt.Sprintf(" [Storage Engine] %s (Disk: %s | Memory: %s)\n", engineName, cfg.Server.GetDisk(), formatMemoryBannerValue(cfg.Server.GetMemory())))
	if ctx.StatsWorkers > 0 || ctx.StatsIdle > 0 {
		b.WriteString(fmt.Sprintf(" [Session Pooler] Max Workers: %d, Max Idle Sessions: %d (No PgBouncer required)\n", ctx.StatsWorkers, ctx.StatsIdle))
	}
	if ctx.WorkMem != "" {
		b.WriteString(fmt.Sprintf(" [Memory Governor] max_memory: %s (Go runtime GC soft limit)\n                   work_mem:   %s (External Merge Sort & HashJoin guard)\n", execution.FormatMemMB(ctx.GlobalMemLimit), ctx.WorkMem))
	}
	if ctx.SlowLogPath != "" {
		b.WriteString(fmt.Sprintf(" [Slow Query Log] %s (Threshold: %v)\n", ctx.SlowLogPath, ctx.SlowThreshold))
	}
	if ctx.GenLogEnabled {
		genPath := ctx.GenLogPath
		if genPath == "" {
			genPath = "in-memory only"
		}
		b.WriteString(fmt.Sprintf(" [General Log]    %s (Enabled: true)\n", genPath))
	}
	if ctx.RepRole != "" {
		b.WriteString(fmt.Sprintf(" [Replication]    Role: %s, Node: %s (HistoryCap: %d)\n", ctx.RepRole, ctx.RepNodeID, ctx.RepHistoryCap))
	}
	if ctx.OutboxSinks > 0 {
		b.WriteString(fmt.Sprintf(" [Outbox Broker]  Active (Sinks: %d, Table Filter: '%s')\n", ctx.OutboxSinks, ctx.OutboxFilter))
	}
	if cfg.Logging.DevMode {
		b.WriteString(" [Developer Mode] Enabled (-dev: Real-time Wire Query & Error Tracing)\n")
	}

	b.WriteString("--------------------------------------------------------------------------------\n")
	b.WriteString(" Quick Help: lionsql -h (summary) | lionsql --help (full options)\n")
	b.WriteString(" Press Ctrl+C to stop server\n")

	// The Very Last Line Invariant:
	// If the superuser password is unchanged (default or empty), output the ALL-CAPS security notice
	// at the absolute end of the startup banner.
	if cfg.IsDefaultAdminPassword() {
		b.WriteString("--------------------------------------------------------------------------------\n")
		b.WriteString(config.DefaultAdminPassWarning)
		b.WriteString("\n")
	}

	return b.String()
}

// seedDemoIfEmpty executes the embedded demo seed script only when the storage engine has no existing tables (Invariant 14).
func seedDemoIfEmpty[T any](eng storage.Engine, execSQL func(string) (T, error)) bool {
	if eng == nil || execSQL == nil {
		return false
	}
	if tables, err := eng.ListTables(); err == nil && len(tables) > 0 {
		log.Printf("[LionSQL] Skipping -seed: database already contains %d table(s) (Invariant 14 fresh-instance protection).", len(tables))
		return false
	}
	log.Printf("[LionSQL] Seeding demo sample database (embedded demo_seed.sql)...")
	if _, err := execSQL(seed.DemoSeedSQL); err != nil {
		log.Printf("[LionSQL] Warning: demo seed script returned error: %v", err)
		return false
	}
	log.Printf("[LionSQL] Demo sample database seeded successfully (5 tables, 2 procedures, %d records).", seed.DemoRecordCount)
	return true
}
