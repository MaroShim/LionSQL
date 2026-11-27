# Round 5: Core High-Risk Systems Deep Audit Plan (4 Areas)

## 1. 개요 및 목적
본 계획서는 LionSQL v1.0-GA 릴리스 안정성을 완성하기 위한 **Round 5 심층 소스코드 보안 및 정합성 감사** 계획서이다.
앞서 완료된 Round 1(5대 영역), Round 2(4대 영역), Round 3(4대 영역), Round 4(4대 영역)에 이어, 엔진의 신뢰성과 직결되는 차기 고위험 4대 핵심 영역을 심층 검증한다.

검증 방법론:
- **Dual-AI Concurrent Methodology**: Antigravity 시스템 아키텍처 렌즈(안정성, 복원력, 리소스 상한) × Claude 적대적 렌즈(경계값, 코너케이스, 상태 불일치, 프로토콜 침해).
- **TDD Red-Green 원칙**: 결함 발견 시 반드시 실패하는 회귀 테스트(Red)를 먼저 작성하고 프로덕션 코드를 수정하여 통과(Green)를 검증.
- **3-Stage Pipeline**: Build ➔ Test with `-race` ➔ Commit.
- **스타일 무결성**: 모든 커밋, 문서, 주석에서 장식성 이모지 완전 배제 (`[RULE:StyleIntegrity]`).
- **듀얼 싱크**: `.sprint.db` (`./bin/sprint`) 및 `TASKS.md` 상시 동기화 (`[RULE:ContinuousBacklog]`).

---

## 2. Round 5 대상 고위험 4대 영역

### Area 1: SQLUtil 토크나이저 UTF-8 멀티바이트 룬 경계 및 식별자 슬라이싱 바운드 감사 (`AUDIT-SQLUTIL-TOKENIZER-UTF8-BOUNDS-1`)
- **담당 도메인**: Parser / SQL Utility (`pkg/sqlutil/tokenizer.go`)
- **문제점 분석**:
  - `ReplaceCorrelatedTokens`, `ContainsOuterRef`, `ContainsVolatileFunctions` 등에서 문자를 단일 바이트 단위(`ch := s[i]`, `unicode.IsLetter(rune(ch))`)로 평가하여, 한글/한자/악센트/이모지 등 멀티바이트 UTF-8 룬의 연속 바이트(`0x80..0xbf`)를 개별 룬으로 오인하거나 중간에서 슬라이싱을 발생시킴.
  - 닫히지 않은 대괄호(`[`)나 따옴표(`"`, `` ` ``)가 입력 끝에 위치할 때 경계 오버런 또는 비정상 토큰 분할 위험 존재.
- **아키텍처 및 적대적 공격 시나리오**:
  - `s := "SELECT [가격], [이름] FROM [주문] WHERE 가격 > 100"`: 한글 식별자가 상관 서브쿼리나 상관 토큰 치환 로직에서 바이트 단위로 쪼개져 오작동하는지 검증.
  - 닫히지 않은 대괄호(`SELECT [col FROM tbl`) 입력 시 패닉 없이 안전하게 토큰화 종료 여부 검증.
- **수정 계획**:
  - `utf8.DecodeRuneInString` 기반 표준 룬 디코딩 적용 및 바운드 가드 강화.
  - 닫히지 않은 괄호/따옴표 처리 시 fail-safe 안전 종료 보장.

### Area 2: PGWire Extended 프로토콜 에러 동기화 및 Sync 상태머신 감사 (`AUDIT-PGWIRE-EXTENDED-STATE-MACHINE-1`)
- **담당 도메인**: Wire Protocol (`pkg/wire/server.go`)
- **문제점 분석**:
  - PostgreSQL Extended Query 프로토콜('P', 'B', 'D', 'E') 처리 시, `Bind`나 `Execute` 단계에서 에러(`ErrorResponse`)가 발생하면 PostgreSQL 공식 규격상 이후의 파이프라인 메시지들을 'S'(Sync) 수신 전까지 무시(Skip)해야 함.
  - 현재 LionSQL은 에러 상태 플래그가 없어, 앞선 `Bind`가 실패해도 뒤따르는 `Execute`를 무차별 실행하여 존재하지 않는 포털 에러를 중복 전송하거나 오래된 포털 상태를 오염시키는 프로토콜 결함 존재.
- **아키텍처 및 적대적 공격 시나리오**:
  - 파이프라인 배치 `[Parse -> Bind(잘못된 파라미터) -> Execute -> Sync]`:
  - `Bind`에서 ErrorResponse를 받은 후, 바로 다음 `Execute`가 실행되지 않고 조용히 스킵된 뒤 `Sync`에서 `ReadyForQuery('Z')`를 정상 반환하는지 검증 (중복 ErrorResponse 방지).
- **수정 계획**:
  - 세션 루프 내 `extendedQueryError bool` 상태 머신 도입.
  - 에러 발생 시 'S'(Sync) 또는 'Q'(SimpleQuery) 도착 전까지 'B', 'D', 'E', 'C', 'H'를 안전하게 스킵.
  - 'S' 수신 시 `extendedQueryError = false` 리셋 및 `ReadyForQuery` 방출.

### Area 3: PITR 스냅샷 복원 시 손상 프레임 감지 및 원자적 롤백 감사 (`AUDIT-PITR-SNAPSHOT-CORRUPT-ROLLBACK-1`)
- **담당 도메인**: Backup / Durability (`pkg/backup/pitr.go`, `pkg/backup/restore.go`)
- **문제점 분석**:
  - `RestorePITR` 함수는 베이스 백업 스냅샷을 복원한 후 보관된 WAL 세그먼트들을 순차 리플레이함.
  - 중간 WAL 세그먼트 손상, LSN 갭(`ErrPITRLSNGapDetected`), 또는 I/O 에러 발생 시 중간 에러를 반환하지만, 이미 엔진 및 카탈로그에 반영된 베이스 스냅샷과 일부 WAL 변경사항을 롤백하지 않고 방치하여 데이터베이스가 반(半)복원된 불일치 오염 상태로 남음 (`[RULE:AtomicSaves]`).
- **아키텍처 및 적대적 공격 시나리오**:
  - 베이스 스냅샷 복원 후 연속된 WAL 세그먼트 중 두 번째 세그먼트의 LSN을 의도적으로 손상(갭 유발).
  - 복원 실패 시 엔진에 생성되었던 테이블 및 카탈로그 메타데이터가 깨끗하게 롤백/정리되어 원자적 안전성을 유지하는지 검증.
- **수정 계획**:
  - `RestorePITR` 진입 시 사전 복원 스냅샷(Pre-Restore Snapshot)을 캡처하거나 실패 시 생성된 테이블/카탈로그를 안전하게 정리(cleanup)하는 원자적 롤백 가드 구현.

### Area 4: VDBE 바이트코드 VM 레지스터 스택 바운드 및 방어적 인덱싱 감사 (`AUDIT-VDBE-VM-REGISTER-STACK-BOUNDS-1`)
- **담당 도메인**: Engine / Virtual Machine (`pkg/proc/runtime/vm.go`, `vm_dispatcher.go`)
- **문제점 분석**:
  - `VMFrame`의 레지스터 슬라이스 `f.regs`는 `numRegs := int(prog.NumRegisters) + 8`로 할당되나 상한선이 없어 과도한 메모리 할당 위험이 존재 (`[RULE:BoundedBuffers]`).
  - `vm_dispatcher.go`의 옵코드 실행 루프(`OpBranchIfFalse`, `OpEq`, `OpAdd`, `OpMove` 등)에서 `inst.A`, `inst.B`, `inst.C` 인덱스에 대한 슬라이스 경계 검사가 결여되어 있어, 손상되거나 비정상적인 바이트코드 프로그램 실행 시 Go 런타임 패닉(`index out of range`) 유발 (`[RULE:DefensiveIndexing]`).
- **아키텍처 및 적대적 공격 시나리오**:
  - `inst.A` 또는 `inst.B`가 `len(f.regs)`를 초과하는 바이트코드 인스트럭션을 고의로 주입.
  - 런타임 패닉 없이 명시적인 진단 에러(`[RULE:ExplicitError]`)를 반환하며 안전하게 실패하는지 검증.
  - `prog.NumRegisters`가 상한(`MaxRegistersPerFrame = 65536`)을 초과할 때 즉각적인 Fail-Closed 차단 여부 검증.
- **수정 계획**:
  - `MaxRegistersPerFrame` 상수 정의 및 프레임 획득 시 사전 검증.
  - `f.ensureReg(idx int) error` 또는 인덱스 바운드 유효성 검증 함수 적용으로 런타임 패닉 원천 차단.

---

## 3. 실행 단계 (3-Stage Pipeline & TDD)
1. **Area 1**: `pkg/sqlutil/tokenizer_utf8_audit_test.go` TDD Red ➔ `pkg/sqlutil/tokenizer.go` 수정 ➔ Green ➔ Race Check ➔ Commit.
2. **Area 2**: `pkg/wire/pgwire_extended_state_audit_test.go` TDD Red ➔ `pkg/wire/server.go` 수정 ➔ Green ➔ Race Check ➔ Commit.
3. **Area 3**: `pkg/backup/pitr_corrupt_rollback_audit_test.go` TDD Red ➔ `pkg/backup/pitr.go` 수정 ➔ Green ➔ Race Check ➔ Commit.
4. **Area 4**: `pkg/proc/runtime/vdbe_vm_register_bounds_audit_test.go` TDD Red ➔ `pkg/proc/runtime/vm.go`, `vm_dispatcher.go` 수정 ➔ Green ➔ Race Check ➔ Commit.
5. **Final Integration**: 전체 바이너리 빌드 및 관련 패키지 레이스 테스트 검증 ➔ 완료 보고.
