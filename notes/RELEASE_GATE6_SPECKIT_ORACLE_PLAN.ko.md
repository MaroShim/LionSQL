# 릴리즈 Gate 6: 외부 오라클 SpecKit 차분 검증 게이트 구현 계획

> - **작성일**: 2026-12-05
> - **관련 태스크**: `GA-SPECKIT-ORACLE-GATE-1`
> - **핵심 원칙**: `[RULE:RadicalKISS]`, `[RULE:PipelineVerification]`, `[RULE:ExplicitError]`, `[RULE:CleanTeardown]`, `[RULE:ZeroOrphan]`

---

## 1. 목적 및 배경

LionSQL은 PostgreSQL 16(`:5432`) 및 SQL Server(`:11434`) 대비 SpecKit 랜덤 SQL 차분 검증에서 각각 **98.47%**(PG16), **99.19%**(MSSQL) 호환성을 달성했습니다. 이를 1회성 검증에 그치지 않고 매 릴리즈 직전(`scripts/release.sh`) 자동 검증 관문(**Gate 6**)으로 편입해, 방언 라우팅·표현식 평가·와이어 프로토콜 회귀를 배포 전 차단합니다.

---

## 2. 아키텍처 및 설계 포인트

### 2.1 하네스 정식 이관 (`cmd/speckit_oracle/`)
임시 스크래치 디렉터리에 있던 PG16/MSSQL SpecKit 퍼저를 리포지토리 정식 패키지 `cmd/speckit_oracle/`로 이관하고 공통 결과/리포팅 로직(`queryRes`, `firstDiff`, `truncRows`, 임계치 검증)을 단일화합니다.

- `cmd/speckit_oracle/main.go`: CLI 플래그 파싱(`-target pg16|mssql`, `-duration`, `-workers`, `-seed`, `-min-pass`, `-max-err-pct`, `-pg-dsn`, `-lion-pg-dsn`, `-ms-dsn`, `-lion-ms-dsn`) 및 Pass/Fail 판정(`os.Exit(1)`)
- `cmd/speckit_oracle/pg16.go`: PG16 vs LionSQL PGWire 차분 러너
- `cmd/speckit_oracle/mssql.go`: MSSQL(`NVARCHAR` + `N'...'` 유니코드 리터럴) vs LionSQL TDS 차분 러너

### 2.2 플레이크 방지 및 Fail-Closed 임계치
- **고정 시드 기본값 + 랜덤 탐색 선택**:
  - 릴리즈 게이트에서는 재현 가능한 **고정 시드**를 기본으로 사용하여 로케일(`en_US.UTF-8`) 편향으로 인한 간헐적 플레이크를 방지합니다.
  - `-seed=0` 전달 시 `time.Now().UnixNano()` 랜덤 시드로 동작합니다.
- **이중 합격 기준 (Gate Criteria)**:
  - `Total Pass Rate >= 98.0%` (`-min-pass=98.0`)
  - `Error Mismatch Rate <= 0.5%` (`-max-err-pct=0.5`)
  - 기준 미달 또는 오라클 연결 실패 시 즉시 `exit 1` (Fail-Closed).

### 2.3 `scripts/release.sh` Gate 6 통합
- **플래그 추가**: `--skip-oracle-gate` (외부 Docker 오라클이 없는 오프라인/긴급 환경 전용 명시적 우회; 미지정 시 Fail-Closed).
- **병렬 1분 실행 & 자동 정리**:
  1. `Gate 0` 빌드 단계 또는 `Gate 6` 직전에 `go build -tags wiredtiger -buildvcs=false -o bin/speckit-oracle ./cmd/speckit_oracle` 빌드.
  2. 외부 오라클(`127.0.0.1:5432`, `127.0.0.1:11434`) TCP/쿼리 준비 상태 사전 점검 (미기동 시 즉시 에러 종료).
  3. 임시 데이터 디렉터리(`/tmp/lionsql_release_gate6_$$`)로 `./bin/lionsql -auth=false -pg 127.0.0.1:15433 -tds 127.0.0.1:11433 -http 127.0.0.1:18090` 기동 (`trap`으로 종료 시 반드시 `kill` + `rm -rf`).
  4. `pg16`과 `mssql` 타겟을 각각 `-duration 1m -min-pass 98.0 -max-err-pct 0.5`로 **병렬 실행** 후 양쪽 종료 코드 검증 (총 소요 시간 약 1분).

---

## 3. 검증 계획
1. `go test -tags wiredtiger -race ./cmd/speckit_oracle` (단위 테스트: `prefixMSSQLUnicodeLiterals`, 임계치 판정 로직, `firstDiff` 검증)
2. `go build -tags wiredtiger -buildvcs=false -o bin/speckit-oracle ./cmd/speckit_oracle`
3. `./bin/speckit-oracle -target pg16 -duration 1m -min-pass 98.0` 및 `-target mssql -duration 1m -min-pass 98.0` 실서버 검증
4. `bash -n scripts/release.sh` 문법 검증 및 `--dry-run` 점검
