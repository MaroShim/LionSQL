# LionSQL VDBE 제로-얼로케이션 및 안전한 런타임 가속 계획서 (`VDBE_PERFORMANCE_ACCELERATION_PLAN.ko.md`)

> **작성 일자**: 2026-11-30  
> **개정 일자**: 2026-12-01 (안전성 최우선 스코프 확정: 무위험 3대 풀링/재사용 선별 및 고위험 인덱스 직참조 Spec-Out)  
> **상태**: 계획 확정 및 실행 대기 (Approved for Execution)  
> **관련 규칙**: `[RULE:PlanPersistence]`, `[RULE:ZeroAllocation]`, `[RULE:LatencyBudget]`, `[RULE:RadicalKISS]`, `[RULE:DefensiveIndexing]`

---

## 1. 개요 및 배경

### 1.1 현황 분석 및 실측 프로파일링 데이터
LionSQL의 VDBE(가상 데이터베이스 엔진)는 T-SQL 저장 프로시저를 SQLite 스타일의 플랫 바이트코드 프로그램(`proc.Program`)으로 컴파일하여 실행합니다.
전형적인 금융 이체 트랜잭션(`BenchmarkTransferFunds`: `SELECT INTO` 잔액 조회 $\rightarrow$ `IF` 조건 검사 $\rightarrow$ 송신자 `UPDATE` $\rightarrow$ 수신자 `UPDATE` $\rightarrow$ `Commit`)을 기준으로 단일 스레드(`-cpu=1`) CPU 및 메모리 프로파일링을 채취한 결과는 다음과 같습니다:

- **단일 트랜잭션 레이턴시**: `26,876 ns/op` (26.8 µs)
- **메모리 할당량**: `29,995 B/op` (~30 KB)
- **할당 횟수**: `115 allocs/op`

실측 CPU 프로파일(`cpu_single.out`) 분석 결과, 스토리지 트랜잭션 경계(`BeginTx` + `Commit` 17.3%)와 스토리지 데이터 조회/OCC 검증(20.3%)을 합친 **37.6%는 VDBE와 무관한 스토리지 고유 비용(Floor)**이며, VDBE 내부에서 발생하는 **Go 런타임 맵 할당(`runtime.makemap`, `runtime.mapassign`)과 버퍼 생성(35.6%)**이 주된 튜닝 타깃입니다.

---

## 2. 고위험 최적화 Spec-Out 결정 (안전 제일 원칙)

### 2.1 제외 항목: 정적 컬럼 오프셋 인플레이스 직참조 (`colIdx` 기반 바이트코드 패치)
- **제외 사유**:
  - 컬럼 이름 문자열 기반 접근 대신 배열 인덱스(`row[3] = newVal`)로 직접 치환할 경우, 동적 스키마 변경(`ALTER TABLE` 등으로 컬럼 추가/삭제/순서 변경) 시 컴파일된 바이트코드 캐시와의 오프셋 불일치가 발생할 위험이 있음.
  - 최악의 경우 엉뚱한 컬럼에 데이터가 덮어써지는 **무음 데이터 오염(Silent Data Corruption)** 또는 슬라이스 범위 초과 패닉(Panic)을 초래함 (`[RULE:DefensiveIndexing]`).
  - 복잡한 스키마 버전 검증 메커니즘을 추가하는 것은 **`[RULE:RadicalKISS]`** 원칙에 위배되므로 **영구 Spec-Out(보류)**으로 결정함.

---

## 3. 채택된 안전한 3대 무위험 가속 과제

기존의 맵/컬럼 이름 기반 인터페이스(`record["balance"]`)와 안전한 타입 검증 계층을 100% 온전히 유지하면서, Go 런타임의 힙 할당만 제거하는 **무위험 3대 과제**만 선별 적용합니다.

### 3.1 과제 1: `sync.Pool` 기반 `TxReadCache` 풀링
- **위치**: `pkg/storage/memengine/cache.go`
- **문제점**: 트랜잭션이 시작될 때마다 `NewTxReadCache`가 새 슬라이스와 맵을 힙에 할당 (전체 할당 메모리의 6.4%).
- **개선안**: `sync.Pool`을 통해 `TxReadCache` 인스턴스를 대여하고, 트랜잭션 종료(`Commit`/`Rollback`) 시 `Reset()`(슬라이스 길이 0 초기화, 맵 `clear()`) 후 풀에 안전하게 반납.

### 3.2 과제 2: `evalCtx` 맵 `clear()` 재사용
- **위치**: `pkg/proc/runtime/vm_eval.go:syncEvalCtx`
- **문제점**: VDBE 프레임(`Frame`)에서 변수나 슬롯 값이 변경될 때마다 `f.evalCtx = make(map[string]any)`로 신규 맵을 계속 할당.
- **개선안**: 맵 자체를 새로 할당하지 않고, 기존에 생성된 맵을 Go 표준 내장 함수 `clear(f.evalCtx)`로 내용물만 비운 뒤 재사용하여 맵 헤더/버킷 할당을 즉시 제거(0회로 단축).

### 3.3 과제 3: `RowToRecord` 스크래치 맵 버퍼 풀링
- **위치**: `pkg/proc/runtime/vm_dispatcher.go` (`OpUpdate`, `OpInsert`)
- **문제점**: 행(Row)을 갱신하거나 평가할 때마다 `map[string]any`를 신규 생성하여 힙 가비지 배출.
- **개선안**: VDBE 실행 프레임(`Frame`)에 스크래치 맵(`scratchRecord map[string]any`)을 두고, 행 변환 시 `clear()` 후 재사용하여 임시 레코드 맵 할당을 제거.

---

## 4. 정량적 목표 지표 (보수적 실측 기준)

| 지표 | 현재 (Baseline) | 안전한 3대 과제 적용 목표치 | 기대 효과 |
| :--- | :--- | :--- | :--- |
| **단일 트랜잭션 메모리 할당량 (`B/op`)** | `29,995 B/op` (~30 KB) | **`18,000 ~ 22,000 B/op` (~20 KB)** | **메모리 할당 30 ~ 40% 절감** |
| **할당 횟수 (`allocs/op`)** | `115 allocs/op` | **`60 ~ 75 allocs/op`** | **할당 횟수 35 ~ 45% 절감** |
| **단일 트랜잭션 레이턴시 (`ns/op`)** | `26,876 ns/op` (26.8 µs) | **`23,000 ~ 24,500 ns/op` (23 ~ 24 µs)** | **레이턴시 10 ~ 15% 단축** |
| **버그 발생 위험도** | - | **0% (완전 무위험)** | 스키마 정합성 100% 보장 |

---

## 5. 실행 및 검증 절차 (`[RULE:PipelineVerification]`)

1. **구현 대상 파일**:
   - `pkg/storage/memengine/cache.go` (`sync.Pool` 도입)
   - `pkg/proc/runtime/vm_eval.go` (`clear(f.evalCtx)` 적용)
   - `pkg/proc/runtime/vm_dispatcher.go` (`scratchRecord` 재사용)
2. **검증 단계**:
   - `go build -buildvcs=false -o bin/lionsql ./cmd/lionsql`
   - `go test -v -race ./pkg/proc/... ./pkg/storage/memengine/...`
   - `go test -bench=BenchmarkTransferFunds -benchmem -cpu=1 ./pkg/proc/runtime` 실행 후 할당량 감소 수치 정밀 비교.
