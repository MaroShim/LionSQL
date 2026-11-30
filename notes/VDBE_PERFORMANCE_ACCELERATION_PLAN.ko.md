# LionSQL VDBE 제로-얼로케이션 및 런타임 성능 가속 계획서 (`VDBE_PERFORMANCE_ACCELERATION_PLAN.ko.md`)

> **작성 일자**: 2026-11-30  
> **상태**: 계획 수립 (Pending Execution)  
> **관련 규칙**: `[RULE:PlanPersistence]`, `[RULE:ZeroAllocation]`, `[RULE:LatencyBudget]`, `[RULE:RadicalKISS]`

## 1. 개요 및 배경

### 1.1 현황 분석 및 실측 프로파일링 데이터
LionSQL의 VDBE(가상 데이터베이스 엔진)는 T-SQL 저장 프로시저를 SQLite 스타일의 플랫 바이트코드 프로그램(`proc.Program`)으로 컴파일하여 실행합니다.
전형적인 금융 이체 트랜잭션(`BenchmarkTransferFunds`: `SELECT INTO` 잔액 조회 $\rightarrow$ `IF` 조건 검사 $\rightarrow$ 송신자 `UPDATE` $\rightarrow$ 수신자 `UPDATE` $\rightarrow$ `Commit`)을 기준으로 단일 스레드(`-cpu=1`) CPU 및 메모리 프로파일링을 채취한 결과는 다음과 같습니다:

- **단일 트랜잭션 레이턴시**: `26,876 ns/op` (26.8 µs)
- **메모리 할당량**: `29,995 B/op` (~30 KB)
- **할당 횟수**: `115 allocs/op`

VDBE 디스패처 루프 자체는 이미 단일 루프 및 PC 인덱싱(`PERF-VDBE-FLATTEN-1`)으로 평탄화되어 있으나, **VDBE와 스토리지/표현식 평가 엔진 간 경계에서 발생하는 Go 런타임 맵 할당(`runtime.makemap`, `runtime.mapassign`)과 인터페이스 박싱**이 전체 실행 시간의 35% 이상을 잠식하고 있습니다.

---

## 2. Amdahl의 법칙 기반 정밀 시간 분해

실측 단일 코어 CPU 프로파일(`cpu_single.out`)을 분석한 실행 시간 분해는 다음과 같습니다:

| 계층 / 모듈 | 점유율 (%) | 성격 | VDBE 최적화로 단축 가능한가? |
| :--- | :--- | :--- | :--- |
| **스토리지 트랜잭션 경계** (`BeginTx` 8.4% + `Commit` 8.9%) | **~17.3%** | 스토리지 고정 비용 | **단축 불가** (트랜잭션 ACID 경계) |
| **스토리지 데이터 조회/수정/OCC 검증** (`Get`, `Update`, `verifyOCC`) | **~20.3%** | 스토리지 엔진 비용 | **단축 불가** (메모리 B-Tree/OCC 검증) |
| **Go 런타임 메모리 할당 & GC** (`mallocgc`, `mapassign`, `newarray`) | **~35.6%** | VDBE 맵/슬라이스 할당 비용 | **약 50~70% 절감 가능** |
| **순수 VDBE 바이트코드 디스패치 및 제어 흐름** | **~15.0%** | 가상 머신 해석 비용 | **약 20~30% 단축 가능** |
| **기타 (함수 호출 프레임, 시스템 스택)** | **~11.8%** | 런타임 오버헤드 | 일부 단축 가능 |

스토리지 엔진과 트랜잭션 커밋(`BeginTx` + `Commit` + `OCC/Update`)이 차지하는 **37.6%는 VDBE를 아무리 0ns로 깎아내도 줄어들지 않는 하한선(Floor)**입니다.
따라서 본 최적화의 현실적인 목표는 VDBE 메모리 할당을 70% 이상 절감하고 전체 레이턴시를 **26.8 µs $\rightarrow$ 19.0 ~ 21.0 µs (약 20~28% 단축, TPS 1.3~1.4배 향상)** 범위로 진입시키는 것입니다.

---

## 3. 3단계 가속 아키텍처 설계

### 3.1 단계 1: `sync.Pool` 기반 구조체 재사용 (즉시 적용)
1. **`TxReadCache` 풀링**:
   - 위치: `pkg/storage/memengine/cache.go`
   - 문제: 트랜잭션마다 `NewTxReadCache`가 새 슬라이스와 맵을 할당(전체 메모리의 6.4%).
   - 해법: `sync.Pool`을 통해 `TxReadCache` 인스턴스를 빌려오고, 트랜잭션 종료(`Commit`/`Rollback`) 시 `Reset()`하여 풀에 반환.
2. **`evalCtx` 맵 재사용**:
   - 위치: `pkg/proc/runtime/vm_eval.go:syncEvalCtx`
   - 문제: 슬롯이나 변수 변경 시 매번 `make(map[string]any)`로 신규 맵 할당.
   - 해법: 기존 맵을 `clear(f.evalCtx)`로 비운 후 재사용하여 맵 헤더/버킷 할당 완전 제거.

### 3.2 단계 2: DML `OpUpdate` 슬라이스 인플레이스 갱신 (핵심 병목 해소)
1. **`RowToRecord` 맵 변환 제거**:
   - 위치: `pkg/proc/runtime/vm_dispatcher.go:OpUpdate`
   - 문제: `OpUpdate` 실행 시 스토리지 튜플(`[]storage.Value`)을 `RowToRecord()`를 통해 `map[string]any`로 변환한 뒤 수정하고 다시 `RecordToRow()`로 재인코딩(메모리의 17.3%).
   - 해법: 대상 컬럼 인덱스(`colIdx`)를 바이트코드 컴파일 타임에 사전 해석. 런타임에는 맵 변환 없이 `[]storage.Value` 슬라이스 상에서 직접 값을 교체하는 인플레이스 갱신(`OpUpdateInPlace`) 적용.
2. **`buildRowEvalMap` 제거**:
   - 위치: `pkg/proc/runtime/vm_eval.go`
   - 문제: `SET balance = balance - @amount` 평가를 위해 행 단위로 `map[string]any` 생성.
   - 해법: 로우 슬라이스(`[]storage.Value`)를 직접 인덱싱하여 표현식 평가기로 전달.

### 3.3 단계 3: 슬롯 직접 참조 표현식 평가 및 정수 연산 Zero-Boxing
1. **슬롯 직접 참조 표현식 (`EvalRowExprWithSlots`)**:
   - 바이트코드 컴파일 시 변수명(`@amount`)을 슬롯 인덱스(`SlotID: 2`)로 바인딩.
   - 런타임에 `map[string]any`(`evalCtx`)를 거치지 않고 `f.slots[slotIdx]`를 슬라이스 인덱스로 직접 읽도록 변경.
2. **원시 정수형(Int64) 연산 인라인화**:
   - 금융/계좌이체 등 대다수 OLTP 핫패스는 64비트 정수(`TypeInt`) 연산.
   - `storage.Value -> any -> int64 -> any -> storage.Value` 박싱/언박싱 체인을 우회하고, 두 피연산자가 모두 `TypeInt`인 경우 즉시 CPU 정수 뺄셈/덧셈을 수행하는 바이트코드 인라인 패스트패스 제공.

---

## 4. 정량적 목표 지표

| 지표 | 현재 (Baseline) | 최적화 목표치 | 기대 효과 |
| :--- | :--- | :--- | :--- |
| **단일 실행 시간 (`ns/op`)** | `26,876 ns/op` (26.8 µs) | **`19,000 ~ 21,000 ns/op` (19 ~ 21 µs)** | **지연시간 22 ~ 29% 단축** |
| **단일 코어 TPS** | ~37,000 TPS | **~48,000 ~ 52,000 TPS** | **처리량 1.3 ~ 1.4배 향상** |
| **메모리 할당량 (`B/op`)** | `29,995 B/op` (~30 KB) | **`6,000 ~ 8,000 B/op` (6 ~ 8 KB)** | **할당량 ~75% 절감** |
| **할당 횟수 (`allocs/op`)** | `115 allocs/op` | **`25 ~ 35 allocs/op`** | **할당 횟수 ~70% 절감** |

---

## 5. 단계별 구현 및 검증 파이프라인

### 5.1 구현 대상 파일
- `pkg/storage/memengine/cache.go`: `sync.Pool` 기반 `TxReadCache` 풀링
- `pkg/proc/runtime/vm_eval.go`: `syncEvalCtx` 맵 재사용 및 슬롯 직참조
- `pkg/proc/runtime/vm_dispatcher.go`: `OpUpdate` 슬라이스 인플레이스 갱신
- `pkg/proc/compiler.go`: DML 표현식 슬롯 인덱스 컴파일 바인딩

### 5.2 검증 절차 (`[RULE:PipelineVerification]`)
1. **Build**: `go build -buildvcs=false -o bin/lionsql ./cmd/lionsql`
2. **Test & Race**: `go test -v -race ./pkg/proc/...`
3. **Benchmark**: `go test -bench=BenchmarkTransferFunds -benchmem -cpu=1 ./pkg/proc/runtime`
   - 할당량 10,000 B/op 미만 및 40 allocs/op 이하 달성 여부 정밀 검증.
