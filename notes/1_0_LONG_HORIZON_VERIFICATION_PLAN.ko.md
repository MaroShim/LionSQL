# LionSQL 1.0 장시간 엄밀성·정합성 검증 계획 (`1_0_LONG_HORIZON_VERIFICATION_PLAN.ko.md`)

- **작성일**: 2026-12-17
- **목표 마일스톤**: LionSQL v1.0 GA
- **관련 태스크**:
  - `FUZZ-LONG-HORIZON-PARITY-1`: Track 2 — 장시간 Differential/Metamorphic & Wire Protocol 대칭성 퍼징 (1차 착수)
  - `CHAOS-INVARIANT-AUDIT-1`: Track 1 — `-race` 기반 DML+DDL+Index+Savepoint+Compact 혼합 카오스 및 인덱스-테이블 전수 감사 (2차 착수)

---

## 1. 배경 및 목적

기존 24시간 소크 테스트(`cmd/soaktest`, `TEST-OCC-FLAT-4`)는 **런타임 생존성(OOM, 데드락, 파일 단편화, TPS 유지)**을 검증하며, `cmd/crashtest`는 `SIGKILL` 크래시 복구 및 계좌 이체 불변식(D1~D4)을 검증한다.  
v1.0 GA 진입 전에 단순 생존성을 넘어 **소스코드의 논리적 엄밀성과 모듈 간 계약(Contract) 정합성**을 12~24시간 스케일로 검증하기 위해 아래 두 트랙을 1.0 일정에 편입한다.

---

## 2. Track 2: 장시간 Differential / Metamorphic & Wire Protocol 대칭성 퍼징 (`FUZZ-LONG-HORIZON-PARITY-1`) — 1차 작업

### 2.1 검증 대상 모듈 경계
- `pkg/proc` (Tier 1 Pratt vs Tier 2 ANTLR4) ↔ `pkg/planner` (CBO) ↔ `pkg/vdbe` ↔ `pkg/storage` (`memengine` vs `wiredtiger`) ↔ `pkg/wire` (`PGWire :5433` vs `TDS :1433`)

### 2.2 기존 `cmd/spec_fuzz` / `cmd/speckit_oracle` 대비 보강 사항
1. **결정론적 시드 제어 및 기록 (`Seed` 재현성)**:
   - `pkg/speckit/runner.Config` 및 `cmd/spec_fuzz`에 `-seed` 플래그 추가 (`0`이면 자동 생성 후 결과 요약에 출력).
   - 워커별 파생 시드(`baseSeed + int64(wid)*1000003`)를 고정해 12~24시간 중 발견된 불일치를 단일 시드로 100% 재현 가능하게 함.
2. **Wire Protocol 대칭성 오라클 (`pkg/speckit/oracle/protocol.go`)**:
   - 동일 `Coordinator` 인스턴스 위에 ephemeral `PGWire`(`pkg/wire`)와 `TDS`(`pkg/wire/tds`) 리스너(`127.0.0.1:0`)를 띄우고, `database/sql`(`github.com/lib/pq`, `github.com/microsoft/go-mssqldb`)로 동일 쿼리를 실행.
   - 인프로세스 `Coordinator.ExecuteSessionSQL` 결과 대비 `PGWire` / `TDS` 간 **행 수, NULL 구분, 값 정규화, 에러 일관성** 불일치를 `DiscrepancyProtocol`로 탐지.
3. **장시간 스위프 지원 (`cmd/spec_fuzz`)**:
   - `-protocol` 플래그(기본 `false`로 기존 빠른 게이트 호환성 유지, `-oracle=all` 또는 `-protocol=true` 시 프로토콜 대칭성 검증 활성화).
   - `-max-discrepancies` 상한(기본 `10`, `0`이면 무제한) 및 주기적 진행 리포트(`-report-interval`, 기본 `1m`)를 통해 12~24시간 백그라운드 실행 시 진행률과 중간 발견 건수를 로그로 확인 가능하게 함.

### 2.3 수용 기준 (Acceptance Gate)
- `pkg/speckit/oracle` 및 `pkg/speckit/runner` 단위 테스트(`-race`) 100% 통과.
- `cmd/spec_fuzz -duration=12h -oracle=all -protocol=true` 백그라운드 실행 시 프로토콜/엔진/NoREC/TLP/PQS 불일치 0건 (또는 발견된 모든 TDD Red 케이스 수정 완료).

---

## 3. Track 1: `-race` 기반 DML+DDL+Index+Savepoint+Compact 혼합 카오스 및 전수 감사 (`CHAOS-INVARIANT-AUDIT-1`) — 2차 작업

### 3.1 검증 대상 모듈 경계
- `pkg/tx` ↔ `pkg/storage` (`memengine`, `wiredtiger`) ↔ `pkg/catalog` ↔ `pkg/engine` (Plan Cache / RowLockQueue)

### 3.2 설계 내용
1. **동시 복합 워크로드 (`cmd/chaosaudit` 또는 `pkg/engine` 장기 카오스 하네스)**:
   - 다수 워커가 동시에 아래 연산을 무작위 비율로 수행:
     - DML: `INSERT`, `UPDATE`(가변 길이 확장/축소 포함), `DELETE`
     - TX 제어: `BEGIN` / `COMMIT` / `ROLLBACK` / 중첩 `SAVEPOINT` & `ROLLBACK TO`
     - DDL: `ALTER TABLE ADD COLUMN`, `ALTER TABLE DROP COLUMN` (임계치 이내), `CREATE INDEX`, `DROP INDEX`
     - 유지보수: `VACUUM` / `Compact`
2. **주기적 전역 불변식 감사 (Invariant Audit Pass)**:
   - 매 N초(예: 30초~1분)마다 쓰기 워커를 잠시 배리어 정지(또는 스냅샷 기준)하고 아래를 전수 검증:
     - **인덱스-테이블 1:1 대칭성**: 모든 보조 인덱스(`_idx_*`) 스캔 결과와 Full Table Scan 필터 결과 일치, 고아/누락 인덱스 키 0건.
     - **카탈로그-튜플 버전 정합성**: DDL 직후 구버전/신버전 튜플 디코딩 오류 0건, 플랜 캐시 무효화 누락 0건.
     - **제약조건 및 회계 불변식**: `PRIMARY KEY` / `UNIQUE` 중복 0건, 체크섬/총합 불변식 100% 유지.
3. **Go Race Detector 통합**:
   - `go test -race` 또는 `-race` 빌드 바이너리로 12시간 실행 시 데이터 레이스 0건, 패닉/데드락 0건.

### 3.3 수용 기준 (Acceptance Gate)
- `In-Memory OCC` 및 `WiredTiger` 양쪽에서 짧은 스모크(`-duration=10s -race`) 100% 통과.
- 12시간 `-race` 장시간 실행에서 레이스 0건, 불변식 위반 0건.

---

## 4. 후속 / Post-1.0 확장 트랙 (참고 및 선별 조기 적용 후보)

1. **Track 3: 정적 아키텍처 테스트 (`ARCH-STATIC-LINT-1`, `go/ast` 기반) — v1.0 조기 편입 완료 (`test/arch_static_test.go`)**
   - **목적**: 런타임 장시간 테스트가 아닌 수 초 이내 정적 전수 검사를 통해 모듈 간 의존 방향과 아키텍처 헌법(`GEMINI.md`) 준수를 강제.
   - **검증 대상 (6종)**:
     - `TestArch_LayerDependencies`: `pkg/ast`, `pkg/sqlutil`, `pkg/storage`, `pkg/proc`, `pkg/catalog`, `pkg/planner`, `pkg/execution` 계층 간 역참조 차단
     - `TestArch_NoRegexpInCoreSQLPackages`: Invariant 7 (`regexp` 임포트 금지)
     - `TestArch_TDSWindowsParityGuard`: Invariant 11 (`runtime.GOOS` / `"macOS"` 금지)
     - `TestArch_WiredTigerNoTransactionSyncConfig`: Invariant 10 (`transaction_sync=` 설정 금지)
     - `TestArch_NoShellExec`: `[RULE:ExecveSafety]` (`sh -c` / `bash -c` 호출 금지)
     - `TestArch_ErrorCodeMappingParity`: `storage.ErrorCodeMappings` PGWire/TDS 대칭성 검증
   - **일정 정책**: v1.0 일정으로 앞당겨 구현 및 `-race` 검증 완료.

2. **Track 4: Deterministic Simulation Testing (`DST-SIMULATOR-1`) — Post-1.0 전용**
   - **목적**: 시간(`clock`), 난수(`rand`), 디스크 I/O 지연/실패, 네트워크, 고루틴 스케줄링을 결정론적 시드로 제어해 12~24시간 시뮬레이션 중 발견된 버그를 시드 하나로 100% 동일 재현.
   - **일정 정책**: 스토리지/트랜잭션/와이어 전반의 I/O 및 시간 추상화가 선행되어야 하므로 **v1.0 이후(Post-1.0)** 과제로 유지.

---

## 5. 1.0 릴리즈 일정 계획

1. **Phase 1 (즉시 착수)**: `FUZZ-LONG-HORIZON-PARITY-1` 구현, 단위 테스트(`-race`) 검증 및 커밋 후 12시간 퍼징 백그라운드 실행.
2. **Phase 2 (후속 작업)**: `CHAOS-INVARIANT-AUDIT-1` 구현, `-race` 스모크 검증 및 커밋 후 12시간 카오스 감사 실행.
3. **Phase 3 (v1.0 GA 최종 게이트)**: 현재 진행 중인 24시간 소크 테스트(`TEST-OCC-FLAT-4`, `cmd/soaktest`) + Track 1/2 결과를 종합해 결함 0건 확인 후 v1.0 릴리즈 게이트(`scripts/release.sh`) 진행.
