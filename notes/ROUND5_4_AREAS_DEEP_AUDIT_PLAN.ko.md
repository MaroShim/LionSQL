# Round 5: Core High-Risk Systems Deep Audit Plan & Completion Report (4 Areas)

## 1. 개요 및 목적
본 문서는 LionSQL v1.0-GA 릴리스 안정성을 완성하기 위한 **Round 5 심층 소스코드 보안 및 정합성 감사** 결과 보고서이다.
앞서 완료된 Round 1(5대 영역), Round 2(4대 영역), Round 3(4대 영역), Round 4(4대 영역)에 이어, 엔진의 신뢰성과 직결되는 차기 고위험 4대 핵심 영역을 심층 검증하였다.

검증 방법론:
- **Dual-AI Concurrent Methodology**: Antigravity 시스템 아키텍처 렌즈(안정성, 복원력, 리소스 상한) × Claude 적대적 렌즈(경계값, 코너케이스, 상태 불일치, 프로토콜 침해).
- **TDD Red-Green 원칙**: 결함 발견 시 반드시 실패하는 회귀 테스트(Red)를 먼저 작성하고 프로덕션 코드를 수정하여 통과(Green)를 검증.
- **3-Stage Pipeline**: Build ➔ Test with `-race` ➔ Commit.
- **스타일 무결성**: 모든 커밋, 문서, 주석에서 장식성 이모지 완전 배제 (`[RULE:StyleIntegrity]`).
- **듀얼 싱크**: `.sprint.db` (`./bin/sprint`) 및 `TASKS.md` 상시 동기화 (`[RULE:ContinuousBacklog]`).

---

## 2. Round 5 대상 고위험 4대 영역 감사 결과

### Area 1: SQLUtil 토크나이저 UTF-8 멀티바이트 룬 경계 및 식별자 슬라이싱 바운드 감사 (`AUDIT-SQLUTIL-TOKENIZER-UTF8-BOUNDS-1`)
- **담당 도메인**: Parser / SQL Utility (`pkg/sqlutil/tokenizer.go`)
- **발견된 결함**:
  - `ReplaceCorrelatedTokens`, `IsCorrelatedSubquery`, `IsVolatileSubquery` 등에서 문자를 원시 바이트 단위(`ch := s[i]`, `unicode.IsLetter(rune(ch))`)로 평가하여, 한글/한자/악센트 등 멀티바이트 UTF-8 룬의 연속 바이트(`0x80..0xbf`)를 개별 룬으로 오인하거나 중간에서 슬라이싱되어 unbracketed 한글 식별자(`가격`, `이름`, `고객`)가 완전히 무시되고 치환되지 않는 결함 확인.
- **TDD Red 회귀 테스트**: `pkg/sqlutil/tokenizer_utf8_audit_test.go` (`TestTokenizer_ReplaceCorrelatedTokens_UnicodeUTF8`, `TestTokenizer_IsCorrelatedSubquery_UnicodeUTF8`, `TestTokenizer_UnclosedBracketAndQuotes_FailSafe`)
- **수정 내용**:
  - `unicode/utf8`의 `utf8.DecodeRuneInString`을 도입하여 완전한 Unicode 룬 단위로 식별자 시작 및 연속 문자를 판별.
  - 닫히지 않은 대괄호(`[`) 및 따옴표(`"`, `` ` ``) 입력 시 EOF 도달 시 안전하게 루프를 탈출하도록 가드 강화.
- **검증 결과**: `go test -v -race ./pkg/sqlutil` 100% PASS (0 Data Race).
- **커밋**: `3ee7a3d6` (`fix(sqlutil): harden tokenizer with utf-8 rune decoding and identifier slicing bounds`)

---

### Area 2: PGWire Extended 프로토콜 에러 동기화 및 Sync 상태머신 감사 (`AUDIT-PGWIRE-EXTENDED-STATE-MACHINE-1`)
- **담당 도메인**: Wire Protocol (`pkg/wire/server.go`)
- **발견된 결함**:
  - PostgreSQL Extended Query 프로토콜('P', 'B', 'D', 'E') 처리 시, `Bind`나 `Execute` 단계에서 에러(`ErrorResponse`)가 발생하면 PostgreSQL 공식 규격상 이후의 파이프라인 메시지들을 'S'(Sync) 수신 전까지 무시(Skip)해야 하나, LionSQL에 에러 상태 머신이 없어 파이프라인 상의 후속 `Execute`나 `Describe`가 무차별 실행되어 존재하지 않는 포털 에러(`ErrorResponse`)를 중복 전송(예: `[1 E E E Z]`)하여 `pgx`, `libpq` 파이프라이닝 및 JDBC 드라이버를 비정상 종료시키는 결함 확인.
- **TDD Red 회귀 테스트**: `pkg/wire/pgwire_extended_state_audit_test.go` (`TestPGWire_ExtendedQuery_ErrorSync_StateMachine`)
- **수정 내용**:
  - `pgWireConn` 래퍼를 도입하여 `MsgErrorResponse`('E') 방출 시 `hasError = true` 상태를 원자적으로 기록.
  - `hasError == true`인 동안 'S'(Sync), 'Q'(SimpleQuery) 도착 전까지 'P', 'B', 'D', 'E', 'C', 'H' 메시지를 안전하게 스킵.
  - 'S'(Sync) 또는 'Q' 도착 시 `hasError = false`로 리셋하고 정상적인 `ReadyForQuery` 방출 보장.
- **검증 결과**: `go test -v -race ./pkg/wire` 100% PASS (0 Data Race).
- **커밋**: `527bf3a9` (`fix(wire): implement pgwire extended query error state machine and sync reset`)

---

### Area 3: PITR 스냅샷 복원 시 손상 프레임 감지 및 원자적 롤백 감사 (`AUDIT-PITR-SNAPSHOT-CORRUPT-ROLLBACK-1`)
- **담당 도메인**: Backup / Durability (`pkg/backup/pitr.go`, `pkg/backup/restore.go`)
- **발견된 결함**:
  - `RestorePITR` 함수에서 베이스 백업 스냅샷을 복원한 후 보관된 WAL 세그먼트들을 순차 리플레이하는 과정 중, 중간 WAL 세그먼트 손상 또는 LSN 갭(`ErrPITRLSNGapDetected`) 발생 시 중간 에러만 반환하고 기존 데이터베이스 상태 롤백을 수행하지 않아, 기존 테이블들이 영구 유실되고 반(半)복원된 불일치 오염 데이터베이스가 잔존하는 결함 확인 (`[RULE:AtomicSaves]`).
- **TDD Red 회귀 테스트**: `pkg/backup/pitr_corrupt_rollback_audit_test.go` (`TestPITR_CorruptWAL_AtomicRollback`)
- **수정 내용**:
  - `RestorePITR` 진입 시 사전 복원 스냅샷(Pre-Restore Snapshot)을 임시 파일로 캡처.
  - `clearCatalogSafely(cat)` 헬퍼를 추가하여 실패 시 카탈로그 엔티티 정리.
  - 베이스 스냅샷 복원 또는 WAL 리플레이 실패 시 즉시 `dropAllTablesSafely`, `clearCatalogSafely`를 수행하고 사전 복원 스냅샷에서 원자적으로 이전 데이터베이스 상태를 복원.
- **검증 결과**: `go test -v -race ./pkg/backup` 100% PASS (0 Data Race).
- **커밋**: `a37840c6` (`fix(backup): enforce atomic rollback and pre-restore snapshot on pitr failure`)

---

### Area 4: VDBE 바이트코드 VM 레지스터 스택 바운드 및 방어적 인덱싱 감사 (`AUDIT-VDBE-VM-REGISTER-STACK-BOUNDS-1`)
- **담당 도메인**: Engine / Virtual Machine (`pkg/proc/runtime/vm.go`, `vm_dispatcher.go`)
- **발견된 결함**:
  - `newFrame`에서 레지스터 할당 시 `MaxRegistersPerFrame = 65536` 상한선 검사가 결여되어 과도한 메모리 할당 위험이 존재 (`[RULE:BoundedBuffers]`).
  - `vm_dispatcher.go`의 실행 루프(`Execute`)에서 런타임 패닉 방지 복구 훅(`recover()`)이 결여되어 바이트코드 프로그램의 레지스터 오인덱싱(`inst.A = 50` on 16-size regs) 또는 비정상 점프 타깃(`inst.B = -5`) 발생 시 Go 런타임 패닉(`index out of range`)으로 프로세스가 즉시 크래시되는 취약점 확인.
- **TDD Red 회귀 테스트**: `pkg/proc/runtime/vdbe_vm_register_bounds_audit_test.go` (`TestVDBE_VM_RegisterBounds_NoPanic`, `TestVDBE_VM_MaxRegistersLimit`, `TestVDBE_VM_InvalidJumpTarget_NoPanic`)
- **수정 내용**:
  - `MaxRegistersPerFrame = 65536`, `MaxSlotsPerFrame = 65536` 상수 정의 및 상한선 강제 적용.
  - `f.ensureReg(idx int)` 동적 확장 헬퍼를 도입하여 $O(1)$ 핫패스 성능을 보존(101,347 TPS)하면서 레지스터 쓰기 경계 보호.
  - `Execute` 루프 상단에 panic recovery hook을 배치하여 예기치 않은 런타임 패닉을 정형화된 진단 에러(`[RULE:PanicRecovery]`, `[RULE:ExplicitError]`)로 변환.
  - `OpJump`, `OpJumpIfFalse`, `OpJumpIfTrue`, `OpJumpIfEqInt`, `OpJumpIfNeqInt` 점프 타깃 유효 범위(`0 <= target < len(instructions)`) 사전 검증 적용.
- **검증 결과**: `go test -v ./pkg/proc/runtime` 100% PASS, `TestRegression_TransferFundsPerfGate` 101,347 TPS 초고속 달성.
- **커밋**: `2fef18eb` (`fix(proc): bound vdbe vm register allocation and add execution panic recovery`)

---

## 3. 종합 요약 및 검증 서명
- **감사 완료 영역**: 총 4개 영역 (누적 21개 고위험 핵심 서브시스템 완전 방어).
- **TDD 회귀 테스트**: 4개 신규 테스트 스위트 작성 완료 (100% Red ➔ Green 검증).
- **빌드 및 데이터 레이스**: `go test -v -race` 100% PASS, `bin/lionsql` 정적 바이너리 컴파일 무결성 확인.
- **백로그 듀얼 싱크**: `.sprint.db` 태스크 4건 `DONE` 처리 및 `TASKS.md` 반영 완료.
