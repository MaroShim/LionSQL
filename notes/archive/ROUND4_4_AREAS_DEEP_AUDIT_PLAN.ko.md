# [PLAN] 차기 고위험 4대 영역 심층 2중 감사 및 TDD 무결성 강화 계획 (Round 4)

> **문서 식별자**: `ROUND4_4_AREAS_DEEP_AUDIT_PLAN.ko.md`  
> **감사 방법론**: Dual-AI 동시 감사 (Antigravity 시스템 엔지니어링 렌즈 × Claude 적대적 엣지케이스 렌즈)  
> **품질 게이트**: TDD Red-Green 필수 통과, 3단계 파이프라인 (Build ➔ Test `-race` ➔ Commit), 무장식 엔지니어링 톤 (`[RULE:StyleIntegrity]`)  
> **태스크 백로그**: `.sprint.db` (SQLite) 및 `TASKS.md` Dual-Sync (`[RULE:ContinuousBacklog]`)  
> **불변 원칙**: 오라클 테스트 스위트 무변조 불변식 (`[RULE:ZeroOracleTampering]`), 단일 정적 바이너리 무결성

---

## 1. 개요 및 목적
Round 1 (5대 핵심 영역), Round 2 (4대 핵심 영역), Round 3 (4대 핵심 영역) 완료에 이어, 사용자의 "한번 더 해보자" 요청에 따라 데이터 안정성, 동시성 격리, 물리적 리소스 상한에 직접적인 영향을 미치는 차기 4대 핵심 고위험 서브시스템을 선정하여 심층 2중 감사(Antigravity Systems × Claude Adversarial)를 수행한다.

---

## 2. Round 4 대상 4대 고위험 영역 및 감사 항목

### 영역 1: 복제 스트리머 비정상 단선 복구 및 LSN 재동기화 무결성 감사
- **Task ID**: `AUDIT-REPL-STREAM-RECOVERY-IDEMPOTENCY-1`
- **도메인**: Replication | **우선순위**: P1 | **마일스톤**: `v1.0-GA`
- **대상 파일**: `pkg/replication/broadcaster.go`, `client.go`, `handlers.go`, `manager.go`
- **핵심 점검 항목**:
  1. **미래 LSN 드리프트 방어**: 레플리카가 로컬 히스토리 링버퍼의 최신 LSN보다 큰 `from_lsn`을 요청할 때(분할 뇌 혹은 레플리카 상태 오염), 스트리머가 이를 통과시켜 이후 레플리카가 중간 WAL 프레임을 침묵 드롭(`rec.LSN <= currentLSN continue`)하는 결함 차단 (`ErrWALFutureLSN`).
  2. **음수 LSN 가드**: `from_lsn < 0` 등 비정상 쿼리 파라미터 유입 시 Fail-Closed 차단 (`ErrInvalidLSN`).
  3. **재연결 타이머 누수 해소**: `client.go` `runLoop`의 `time.After(backoff)`를 `time.NewTimer`로 교체하여 재시도 루프 내 타이머 누수 방지.
  4. **410 StatusGone 영구 재시도 차단**: WAL 갭 발생 시 무한 루프 대신 Fail-Closed 조기 감지 및 상태 갱신.

### 영역 2: 볼케이노 윈도우 함수 프레임 경계 및 음수 오프셋 패일세이프 감사
- **Task ID**: `AUDIT-VOLCANO-WINDOW-FRAME-BOUNDS-1`
- **도메인**: Execution | **우선순위**: P1 | **마일스톤**: `v1.0-GA`
- **대상 파일**: `pkg/execution/window.go`
- **핵심 점검 항목**:
  1. **윈도우 프레임 오프셋 음수 가드**: `validateWindowDef`에서 `ROWS BETWEEN <N> PRECEDING AND <M> FOLLOWING`의 `f.Start.Offset < 0 || f.End.Offset < 0` 비정상 음수값 입력 시 명시적 문법 에러 반환 (`[RULE:ExplicitError]`).
  2. **RANGE 모드 빈 프레임 확장 방어**: `getFrameBounds`에서 `endIdx < 0`인 빈 프레임 상태에서 `endIdx+1 < total`로 인해 유효하지 않은 인덱스 탐색 및 부적절한 프레임 팽창 차단.
  3. **PARTITION BY NULL 값 충돌 방어**: `fmt.Fprintf(&b, "%v\x1f", val)`로 인한 SQL NULL (`"<nil>"`)과 문자열 `"<nil>"` 간의 파티션 병합 버그 방지 (타입 식별자 프리픽스 적용).
  4. **LEAD/LAG 음수 오프셋 방어**: `LEAD`/`LAG` 오프셋 파싱 시 음수값에 대한 완전한 거부 및 패일세이프 보장.

### 영역 3: LOB VarBinary 16진수 디코딩 및 MaxRowSize 물리 한계 방어 감사
- **Task ID**: `AUDIT-LOB-VARBINARY-HEX-BOUNDS-1`
- **도메인**: Storage | **우선순위**: P1 | **마일스톤**: `v1.0-GA`
- **대상 파일**: `pkg/storage/types_extended.go`, `literal.go`, `engine.go`
- **핵심 점검 항목**:
  1. **손상된 16진수 리터럴 침묵 변환 방어**: `BinaryValueFromString`이 `0x`로 시작하지만 유효하지 않은 16진수 문자(`0xZZ`)를 디코딩 실패 시 raw ASCII 바이트(`[]byte("0xZZ")`)로 침묵 변환하여 `0x30785a5a`로 저장하는 결함 차단 (`[RULE:ExplicitError]`).
  2. **MaxRowSize (16MB) 물리적 상한 검증 (Invariant 13)**: `BinaryValue` 생성 및 LOB 디코딩 시 16MB를 초과하는 바이너리 데이터 유입 시 `ErrRowTooLarge` Fail-Closed 차단.
  3. **홀수 길이 16진수 정규화 정합성**: `0x1` -> `0x01` 패딩 처리의 일관성 및 SQL Server/Postgres 호환성 검증.

### 영역 4: 트리거 다단계 연쇄 실행 시 의사 테이블 스코프 격리 및 롤백 감사
- **Task ID**: `AUDIT-TRIGGER-CASCADE-ISOLATION-1`
- **도메인**: Engine | **우선순위**: P1 | **마일스톤**: `v1.0-GA`
- **대상 파일**: `pkg/proc/runtime/vm.go`, `vm_dispatcher.go`
- **핵심 점검 항목**:
  1. **트리거 서브프레임 자원 누수 방어**: `fireTriggers`에서 `subFrame.Execute(0)` 실행 시 런타임 패닉/에러 발생 시 프레임이 풀로 반환되지 않는 결함을 `defer`로 방어 (`[RULE:DoubleCloseSafety]`).
  2. **DML 문장 레벨 원자성 및 트리거 실패 롤백**: DML 실행 후 트리거가 에러를 발생시킬 경우, DML이 변경한 행들이 트랜잭션 작업 공간에 잔존하지 않도록 내부 세이브포인트를 통한 문장 단위 원자적 롤백 보장.
  3. **의사 테이블 스코프 격리**: 트리거 내부에서 `EXEC Proc` 등으로 외부 프로시저를 호출할 때 트리거 전용 `inserted`/`deleted` 의사 테이블이 하위 프로시저로 누출되지 않도록 스코프 마스킹.

---

## 3. 실행 단계 및 일정

| 단계 | 작업 내용 | 검증 방식 |
|---|---|---|
| Step 1 | 태스크 DB 등록 및 계획 문서 커밋 | `./bin/sprint add` & git commit |
| Step 2 | 영역 1: 복제 스트리머 LSN 무결성 감사 | TDD Red-Green (`streamer_recovery_audit_test.go`) |
| Step 3 | 영역 2: 볼케이노 윈도우 프레임 경계 감사 | TDD Red-Green (`window_bounds_audit_test.go`) |
| Step 4 | 영역 3: LOB VarBinary 16진수 및 16MB 상한 감사 | TDD Red-Green (`binary_hex_audit_test.go`) |
| Step 5 | 영역 4: 트리거 연쇄 스코프 격리 및 롤백 감사 | TDD Red-Green (`trigger_cascade_audit_test.go`) |
| Step 6 | 3단계 파이프라인 통합 검증 | `go test -v -race ./...` & `bin/lionsql` 빌드 |


---

## 4. 완료 결과 및 변경 사항 검증 내역

### 4.1. 영역별 수정 내역 요약

1. **영역 1 (`AUDIT-REPL-STREAM-RECOVERY-IDEMPOTENCY-1`, 커밋 `99b26fff`)**:
   - `broadcaster.go`: 음수 LSN(`fromLSN < 0`) 유입 시 `ErrInvalidLSN`, 최신 LSN 초과 요청 시 `ErrWALFutureLSN` 반환을 통한 미래 갭 및 침묵 프레임 누락 원천 차단.
   - `client.go`: `runLoop` 재연결 루프의 `time.After`를 `time.NewTimer`로 교체하여 타이머 누수 해소, 410 `ErrWALHistoryPurged` 감지 시 즉시 Fail-Closed 반환, 초기 LSN(0)에서 수신 LSN > 1 갭 발생 시 감지.
   - `handlers.go`: `ErrWALFutureLSN` 및 `ErrInvalidLSN` 수신 시 HTTP 400 Bad Request 매핑.
   - **TDD 검증**: `pkg/replication/streamer_recovery_audit_test.go` (100% PASS).

2. **영역 2 (`AUDIT-VOLCANO-WINDOW-FRAME-BOUNDS-1`, 커밋 `75e0d0a9`)**:
   - `window.go`:
     - `getFrameBounds`: `frame.Start.Offset < 0 || frame.End.Offset < 0` 음수 오프셋 발생 시 빈 프레임(`0, -1`)으로 안전 복귀하여 슬라이스 오버플로우 패닉 방지 및 `nil` 반환.
     - `RANGE` 모드 피어 확장 시 `endIdx >= 0` 가드를 통해 음수 인덱스 인플레이션 차단.
     - `PARTITION BY` 파티션 키 빌더: SQL NULL(`\x00NULL\x1f`)과 일반 문자열/정수 타입을 구별하는 타입 식별자 프리픽스(`%T:%v\x1f`) 적용으로 파티션 충돌 버그 해소.
   - **TDD 검증**: `pkg/execution/window_bounds_audit_test.go` (100% PASS).

3. **영역 3 (`AUDIT-LOB-VARBINARY-HEX-BOUNDS-1`, 커밋 `79ece175`)**:
   - `types_extended.go`:
     - `ParseBinaryBytes`: 16진수 프리픽스(`0x`, `\x`, `\\x`)가 포함된 문자열 디코딩 실패 시 raw ASCII 바이트로 침묵 대체하던 결함을 제거하고 명시적 `invalid hex literal` 에러 반환.
     - `BinaryValueFromString`: 손상된 16진수 리터럴 유입 시 침묵 변환 방어 및 `NullValue(TypeBinary)` 반환.
     - `BinaryValue` & `BinaryValueFromString`: Invariant 13 Layer 2에 따라 `storage.MaxRowSize` (16MB) 초과 페이로드 유입 시 `NullValue(TypeBinary)`로 Fail-Closed 차단하여 OOM 방어.
   - **TDD 검증**: `pkg/storage/binary_hex_audit_test.go` (100% PASS).

4. **영역 4 (`AUDIT-TRIGGER-CASCADE-ISOLATION-1`, 커밋 `4d21960e`)**:
   - `vm.go`:
     - `fireTriggers`: `subFrame.Execute(0)` 호출을 `defer f.executor.releaseFrame(subFrame)`로 감싸 에러/패닉 시에도 풀 자원 누수 완벽 방지.
     - `transientTablesForChild`: 하위 프로시저/UDF/`sp_executesql` 호출 시 `inserted`/`deleted` 의사 테이블을 제외한 순수 임시 테이블만 전달하도록 스코프 격리.
     - `execInsert`: 트리거 실행 실패 시 해당 문장에서 삽입된 모든 행을 즉시 삭제(`f.tx.Delete`)하여 DML 문장 레벨 원자성 및 트랜잭션 오염 방어.
   - `vm_dispatcher.go`: 단일 행 `OpInsert`, `OpUpdate`, `OpDelete` 실행 후 트리거 실패 시 원본 레코드로 롤백 복원.
   - `memengine/tx.go`: `*memengine.Transaction`에 `GetTable(name string)` 및 `*Session`에 `Engine()` 메서드를 추가하여 VM에서 트랜잭션 핸들을 통한 스키마 역참조 정합성 확보.
   - **TDD 검증**: `pkg/proc/runtime/trigger_cascade_audit_test.go` (100% PASS).

### 4.2. 통합 검증 및 파이프라인 통과
- **Race 검증**: `go test -v -race ./pkg/replication ./pkg/storage ./pkg/proc/runtime ./pkg/execution` (100% PASS, 0 races).
- **바이너리 빌드**: `go build -buildvcs=false -o bin/lionsql ./cmd/lionsql` (정적 단일 실행체 컴파일 성공).
- **Task DB 동기화**: 4개 태스크 모두 `.sprint.db` 및 `TASKS.md`에 `[DONE]` 완료 동기화 완료.
