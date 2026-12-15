# LionSQL 전체 코드베이스 심각 버그 TDD 수정 계획 (`notes/CODEBASE_CRITICAL_BUGFIX_TDD_PLAN.ko.md`)

> - **작성일**: 2026-12-15
> - **목표**: 전체 코드베이스 감사에서 확인된 P0/P1 심각 버그(데이터 손실, WAL 부팅 불가, 확정 데드락, CGo 메모리 안전성, 보안/권한 우회, 조용한 데이터 오염, 운영 장애)를 6개 Phase로 나누어 TDD(재현 테스트 -> 수정 -> `-race` 검증 -> 커밋)로 순차 해결한다.
> - **검증 원칙**: `[RULE:PipelineVerification]` (`go build` -> `go test -race` -> Conventional Commit, 이모지 금지 `[RULE:StyleIntegrity]`), `[RULE:ZeroOracleTampering]` 준수.

---

## Phase 1: P0 확정 데드락 · `tx.Manager` · WiredTiger CGo/Pool 안전성
1. **`memengine.Transaction.ScanPartitions` 자가 데드락** (`pkg/storage/memengine/tx.go:2029-2050`): `tx.mu.Lock()` 보유 중 비파티션 테이블에서 `tx.Scan()` 재호출로 인한 영구 데드락 제거 (`scanLocked` 분리).
2. **`#temp` DDL 롤백 시 `cs.Mu` 자가 데드락** (`pkg/engine/coordinator_impl.go:880-896`, `session.go:155-160`, `1475-1485`, `sqlexec_ddl.go:38-49`): `cs.Mu` 보유 상태에서 `cs.TxMgr.Rollback()` 호출하지 않도록 락 해제 후 롤백 실행(또는 lock-order 통일).
3. **WiredTiger CGo 댕글링 포인터 안전성** (`pkg/storage/wiredtiger/wt_engine.go`): `set_key_raw` / `set_val_raw` 이후 별도 CGo 호출(`insert`, `search`, `search_near`, `remove`)을 단일 CGo 헬퍼 호출로 통합하고 `runtime.KeepAlive` 보장.
4. **WiredTiger `WTTx.RollbackTo` 풀 Use-After-Free & `pendingPartitions` 롤백 오염** (`pkg/storage/wiredtiger/wt_engine.go:3682-3733`, `6726-6800`): `RollbackTo` 에러 경로에서도 `tx.undoLog` 정리/슬라이스 절단 보장, `tryAcquireWriteLockLocked`/`releaseAcquiredLocksLocked`에서 미커밋 `pendingPartitions` 전역 반영 제거(커밋 시에만 반영, 롤백 시 폐기).
5. **`tx.Manager` 읽기 전용 플래그 스토리지 전달** (`pkg/tx/manager.go:233-270`): `acquireStorageTx(opts)` 호출 전에 `if !opts.ReadOnly && m.readOnly { opts.ReadOnly = true }` 적용.

## Phase 2: P0 `memengine` 데이터 안전성 · WAL-메모리 정합성 · `RewriteAOF` / `Commit` / `DDL`
1. **`RewriteAOF` / `SaveSnapshot` 동시 DDL 정합성** (`pkg/storage/memengine/persistence.go:533-641`): 스냅샷 대상 테이블 목록과 `snapLSN`/WAL 로테이션을 `e.mu.RLock()` 하에서 일관되게 캡처하고 `td.dropped` 테이블 제외.
2. **`Transaction.Commit` WAL 선fsync 후 실패 방지 및 `ALTER TABLE` WAL 인코딩 순서** (`pkg/storage/memengine/tx.go:2835-3230`):
   - `remapRowToSchema`를 WAL 인코딩(`EncodeRow`) 전에 수행해 메모리-WAL 스키마 일치 보장.
   - `EncodeRowToFlat`, `ComputePartitionKeyFromRow`, 파티션 1024개 상한 검사, 유니크 인덱스 충돌 검증을 WAL fsync 이전에 완료(동시 유니크 인덱스 삽입 직렬화 포함).
3. **`RenameTable` 동시 커밋 WAL 테이블명 & `DropTable` WAL 실패 복구** (`pkg/storage/memengine/tx.go:2918-2924`, `ddl.go:452-463`):
   - WALOp의 `Table`에 구 `ch.table` 대신 현재 `td.Schema.Name` 사용.
   - `DropTable` WAL 기록 실패 시 `td.dropped = false` 복원.
4. **`tx.localUnique` 오염 및 `InsertRow` 삭제 후 재삽입 수정** (`pkg/storage/memengine/tx.go`):
   - `savepointState`에 `localUnique` 스냅샷 포함, 실패 시 롤백, 업데이트 시 구 키 제거.
   - `InsertRow`에서 `isLocallyDeleted`인 경우 `changeUpdate` + `origBaseVer` 유지.

## Phase 3: P0 보안 · 인증/권한 우회 · 원격 OOM DoS
1. **TDS 보안/DoS/레이스** (`pkg/wire/tds/bcp.go`, `server.go`):
   - PLP `chunkLen`에 `r.Len()` 및 `MaxTDSMessageSize` 상한 검사 추가.
   - `handleLogin7` 진입 시 `s.requireSSL`이면 `*tls.Conn` 여부 검증(Prelogin 생략 우회 차단).
   - 인루프 `PacketPrelogin` 동시 읽기 레이스 차단(Prelogin은 핸드셰이크 단계 전용).
   - `SessionID`에 64-bit 단조 카운터 사용해 16-bit SPID 랩어라운드 세션 충돌 방지.
2. **PGWire `COPY` & TDS `BulkLoad` RBAC 적용 + `CancelRequest` 비밀키 강화** (`pkg/wire/copy.go`, `server.go`, `pkg/wire/tds/bcp.go`):
   - `COPY FROM`/`TO` 및 `BulkLoad` 진입 시 `HasTablePermission` (`PrivInsert`/`PrivSelect`) 검사.
   - `CancelRequest` `secretKey`를 `crypto/rand` 기반 32-bit 난수로 생성.
3. **`pkg/auth/` RBAC `DENY` 최우선 및 데이터 레이스/역할 검증** (`pkg/auth/rbac.go`, `auth.go`):
   - `DENY`(사용자/역할/`public`, 명시적 테이블 및 `*` 와일드카드)를 모든 `GRANT`·`db_datareader`/`db_datawriter`보다 우선 평가.
   - `Authenticate`에서 `s.mu.RLock()` 내부에 `passwordHash` 복사 후 검증.
   - `CreateAPIKey` / `CheckTableAccess` 역할 화이트리스트(`RoleAdmin`, `RoleReadWrite`, `RoleReadOnly`) fail-closed 적용.
4. **REST API 권한 강화 · RLS 스푸핑 차단 · 경로 격리** (`pkg/api/`):
   - `POST /api/sql`, `POST /api/procs/{name}/exec`, `POST /api/seed`를 `wrapSuperuser` 또는 쓰기/역할 검증으로 보호하고, 임의 `SessionID`로 타 와이어 세션 접근 차단.
   - `X-User-Role`/`X-User-ID` 헤더로 `admin` RLS 우회 불가하도록 인증 컨텍스트 기반 제한, `export`/`import` 핸들러에 RLS 적용.
   - `/api/backup`, `/api/restore`, 로그 파일 경로 API에 `DataDir`(또는 지정 백업 디렉터리) 기준 경로 격리 검증 추가.

## Phase 4: P1 조용한 데이터 오염 · 쿼리 정확성 · VDBE 데이터 레이스
1. **병렬 `LEFT JOIN` 행 누락 수정** (`pkg/execution/gather.go:782-835`): `cfg.ParsedJoinFilter` 통과 후에만 `found = true` 설정.
2. **와이어 파라미터/타입 오염 수정**:
   - PGWire `decodeTextParamValue` / `formatParamForSQL`에서 비-NULL 텍스트 `"null"`이 SQL `NULL`로 변환되는 버그 제거 (`pkg/wire/server.go`).
   - TDS `TypeDateTime2N` RPC 디코더 시간 바이트 복원 및 `inferColumnInfosWithQuery` 혼합 문자열 컬럼(`TypeGuid`/날짜) 전 행 검증 후 fallback (`pkg/wire/tds/server.go`).
3. **VDBE 정확성 & 레이스 수정** (`pkg/proc/runtime/vm.go`, `vm_dispatcher.go`):
   - `bindWhereVariables`에서 `v.IsNull`이면 `NULL` 리터럴로 바인딩.
   - `buildExecutionResult` / `RunInTx`에서 `frame.logs` 복사 반환.
   - `OpUpdate` / `OpDelete`에서 공유 `data.WhereExpr` 직접 변이 제거(로컬 사본 사용).
   - `OpRelQuery`에서 임시 테이블 치환 후에도 `IntoVar` 유지.
   - `OpInsert` identity 부트스트랩 스캔 및 `OpIndexScan`에 `targetTable`(`f.resolveTable`) 적용.

## Phase 5: P1 트랜잭션 DDL 정합성
1. **SP/블록 내부 `COMMIT` 시 역롤백 수정** (`pkg/engine/session.go:1478-1488`): VM이 정상 커밋한 경우 `TxMgr.Rollback` 대신 `TxMgr.Commit`(또는 `DeferredActions` 실행 및 상태 정리) 수행.
2. **트랜잭션 DDL 롤백 정합성** (`pkg/engine/sqlexec_ddl.go`, `session.go`):
   - `ALTER TABLE DROP COLUMN` 롤백 시 원래 컬럼 오디널 위치로 복원(또는 스키마 백업 복원).
   - `CREATE INDEX` 롤백에 `resolveStorageTableName`된 물리 테이블명 전달.
   - `#temp` 테이블 `CREATE` + `DROP` 동일 트랜잭션 롤백 시 생성 시점 물리명(`phys`) 기준으로 정확히 정리되도록 수정.

## Phase 6: P1 백업/PITR · 복제 · 데몬/로깅 운영 안정성
1. **WiredTiger PITR/복제 `OpAlterTable` 지원 및 손상 WAL 세그먼트 Fail-Closed** (`pkg/backup/pitr.go`, `wal_archive.go`).
2. **복제 하트비트/페일오버/레이스 수정** (`pkg/replication/handlers.go`, `manager.go`, `failover.go`, `client.go`): 하트비트 1s, `oldClient.Stop()` 선행 및 `WaitGroup` 추적, `clusterToken` 뮤텍스 보호, `handleStream` 마샬 에러 시 스트림 종료.
3. **데몬 모드 로그 로테이션 & 비동기 gzip 압축** (`cmd/lionsql/server.go`, `daemon.go`, `pkg/engine/rotating_logger.go`): `-is-child-worker`에서도 `RotatingLogWriter` 사용, 압축을 `w.mu` 밖 비동기 워커로 분리하고 압축 실패 시 현재 로그 레코드 유실 방지.

---

## Phase 7 (Pass-2 감사): 빠른 경로 RBAC/ReadOnly/ShadowCatalog 우회 · 스트리밍 권한 · HTTP Gzip · 복구 폭탄 · 파티션 레이스
1. **PK Point-Lookup 빠른 경로 RBAC 우회 차단** (`pkg/engine/sqlexec_pointlookup.go:628-649`, `sqlexec.go:725-736`): `executePointLookupResolved` 진입 시 `s.checkTableAccess(cs, schema.Name, auth.PrivSelect)` 강제 및 권한 에러 즉시 반환.
2. **Prepared DML 읽기 전용 복제본(`IsReadOnly`) 차단** (`pkg/engine/prepared_dml.go:243-265`): `ExecutePreparedDMLPlan` 진입 시 `s.IsReadOnly()` 및 `cs.TxMgr.IsReadOnly()` 검사 추가.
3. **`/api/realtime` 및 `/api/cdc/stream` 테이블 제한 API 키 차단** (`pkg/api/server.go:740-743, 926-937`): 전체 DB 변경 스트림 구독 시 테이블 제한(`len(keyObj.AllowedTables) > 0`) API 키 차단(`403 Forbidden`).
4. **`gzipMiddleware` `204`/`304` 바디 오염 방지** (`pkg/api/middleware.go:22-53, 100-114`): `204 No Content`/`304 Not Modified` 응답 시 `Content-Encoding: gzip` 헤더를 설정하지 않고 `gz.Close()` 바디 출력을 생략.
5. **백업 복구(`RestoreBackup`) 압축 폭탄(디스크 고갈 DoS) 방어** (`pkg/backup/restore.go:298`): `io.LimitReader`로 엔트리별/전체 압축 해제 바이트 상한(`MaxRestoreTotalBytes = 16 GiB`) 적용.
6. **`memengine` `applySchemaMigrationLocked` `td.Partitions` 데이터 레이스 수정** (`pkg/storage/memengine/ddl_alter.go:87-89`): `td.partMu.Lock()` 보호 하에 `td.Partitions = stagedPartitions` 교체.
7. **`tryPKLookupBypass` 트랜잭션 내 `DROP TABLE` (`ShadowCatalog`) 검사** (`pkg/engine/pk_bypass.go:418-425`): `cs.GetShadowCatalog().IsTableDropped(plan.TableName)`이면 `ErrTableNotFound` 반환.

---

## Phase 8 (Pass-3 감사): 파서 재귀 상한 · SMTP CRLF 인젝션 · 튜플 풀 메모리 상한
1. **SQL 표현식 파서 재귀 깊이 상한 (`[RULE:BoundedRecursion]`, `<= 128`) 및 슬라이스 경계 방어** (`pkg/proc/parser.go`, `parser_expr.go`): `parseExpression` 진입 시 `p.exprDepth > maxExprRecursionDepth`이면 에러 기록 후 `nil` 반환, `parseBracketArrayLiteral`에 `len(raw) < 2` 방어 추가.
2. **SMTP 메일러 CRLF 헤더 인젝션 차단** (`pkg/api/mailer.go:115-140`): `FromName`, `FromEmail`, `To`, `Subject`에 `\r`/`\n` 포함 시 즉시 에러 반환.
3. **`PutTupleBuffer` 버퍼 풀 상한 적용** (`pkg/storage/tuple.go:84-88`): `cap(*buf) > maxPooledTupleBufferCap` (64 KiB)이면 `tupleBufferPool.Put` 생략하여 16MB LOB 버퍼 메모리 고착 방지.

## Phase 9: Pass-4 감사 — SQL 내장 함수 OOM/패닉 DoS, WAL 역직렬화 OOM, 백업/복원 경로·크기 가드, 복제 응답 상한
1. **SQL 문자열 내장 함수 출력 바이트 상한 적용** (`pkg/proc/builtins_string.go`):
   - `REPLICATE`/`REPEAT`: 반복 횟수 `n`이 아니라 총 출력 바이트(`len(str)*n`, `len(raw)*n`)를 `storage.MaxRowSize` (16 MiB)로 사전 검사·제한하여 `strings.Repeat`/`bytes.Repeat` 패닉 및 OOM 차단.
   - `LPAD`/`RPAD`: `targetLen`을 `storage.MaxRowSize` 기준으로 상한 제한하여 수십억 회 루프 행(hang) 및 OOM 차단.
   - `DECOMPRESS`: `io.LimitReader(zr, storage.MaxRowSize+1)` 적용해 gzip 폭탄 OOM 차단.
2. **WAL 바이너리 역직렬화 `opCount` 경계 검증** (`pkg/storage/memengine/wal.go`):
   - `UnmarshalWALRecordBinary`에서 `make([]WALOp, 0, opCount)` 호출 전 `opCount > (len(data)-offset)/18` 검증으로 손상/조작 프레임의 즉시 OOM 패닉 차단.
3. **백업/복원 아카이브 누적 용량, 매니페스트 크기, 테이블명 경로 순회 가드** (`pkg/backup/backup.go`, `pkg/backup/restore.go`):
   - `RestoreBackup`: `totalWritten` 누적 합계로 16 GiB 압축 폭탄 가드 적용.
   - `ReadBackupManifest`: `io.LimitReader(tr, maxManifestBytes+1)` (1 MiB) 적용.
   - `CreateBackup` / `RestoreBackup`: 테이블명 결합 경로가 임시 디렉터리 밖으로 벗어나지 않도록 `filepath.Rel` 경계 검증 추가.
4. **복제 클라이언트 에러 응답 바디 상한 적용** (`pkg/replication/client.go`):
   - `streamOnce`의 비정상 HTTP 응답 바디 읽기에 `io.LimitReader(resp.Body, 4096)` 적용.

## Phase 10: Pass-5 감사 — REST 필터 재귀 스택 오버플로, SPA 심볼릭 링크 탈출, RLS 괄호 탈출, JSON DOM 캐시 메모리 누수
1. **REST API `?filter=` 파서 재귀 깊이 상한 적용** (`pkg/api/records_filter.go`):
   - `filterParser`에 `depth` 추적 및 `maxFilterDepth = 128` 가드를 추가해 중첩 괄호에 의한 런타임 스택 오버플로 크래시 차단 (`[RULE:BoundedRecursion]`).
2. **`SandboxSPAHandler` 심볼릭 링크 탈출 차단** (`pkg/api/spa.go`):
   - 정적 애셋 서빙 전 `os.Lstat`으로 심볼릭 링크를 거부하고, `filepath.EvalSymlinks`로 중간 디렉터리 포함 루트 외부 탈출을 차단 (`[RULE:SymlinkSafety]`).
3. **`RLSManager.ApplyListRule` 괄호 탈출 인젝션 차단** (`pkg/api/rls.go`):
   - 결합 전 `ParseFilter(clientFilter)`로 독립 구문 검증을 강제해 `1=1) || (1=1` 같은 RLS 우회 페이로드 거부.
4. **`globalDOMCache` 대형 JSON 문서 상한 및 슬라이스 참조 누수 제거** (`pkg/storage/json.go`):
   - 64 KiB 초과 문서는 DOM 캐시 생략, eviction 시 `copy` 컴팩션 및 잔여 슬롯 제로화로 GC 회수 보장 (`[RULE:BoundedBuffers]`).

## Phase 11: Pass-6 감사 — SMTP STARTTLS 다운그레이드·타임아웃, VDBE 정수 오버플로, `DIV(MinInt64, -1)`
1. **SMTP STARTTLS 다운그레이드 차단 및 TLS 1.2 / 다이얼 타임아웃 강제** (`pkg/dbmail/worker.go`, `pkg/api/mailer.go`):
   - `dbmail.Worker.defaultSendMail`: `UseTLS == true`일 때 서버가 `STARTTLS`를 지원하지 않으면 평문 폴백 대신 즉시 에러 반환(fail-closed), `MinVersion: tls.VersionTLS12` 및 15초 다이얼 타임아웃 적용.
   - `api.Mailer.sendRealSMTP`: `MinVersion: tls.VersionTLS12` 및 `tls.DialWithDialer` 15초 다이얼 타임아웃 적용.
2. **VDBE 빠른 정수 산술 경로 `int64` 오버플로 폴백** (`pkg/proc/runtime/vm.go`):
   - `evalFastExpr`의 `+`, `-`, `*`, `/`, `%`에서 `int64` 오버플로 및 `MinInt64 / -1`, `MinInt64 % -1` 감지 시 `false`를 반환해 정규 평가 경로(`eval.go`)로 안전하게 폴백.
3. **`DIV(MinInt64, -1)` 정수 오버플로 가드** (`pkg/proc/builtins_math.go`):
   - `args[0].IVal == math.MinInt64 && args[1].IVal == -1` 시 `eval.go` 규약과 동일하게 `float64` 승격(`storage.FloatValue(float64(args[0].IVal) / float64(args[1].IVal))`)으로 음수 래핑 방지.
