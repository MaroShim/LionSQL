# VDBE `buildRowEvalMap` / `EvalRowExpr` 폴백 제거 계획 (`VDBE-EVALROWEXPR-ELIM-1`)

> - **Task ID**: `VDBE-EVALROWEXPR-ELIM-1`
> - **Milestone**: `Post-1.0` (`v0.98.0+`)
> - **Status**: `PENDING` (Deferred from `v0.97.0`)
> - **Date**: 2026-12-17
> - **Related**: `VDBE-VAR-SLOTS-1`, [`notes/STRUCTURAL_REFACTORING_NO_SPLIT_PLAN.ko.md`](STRUCTURAL_REFACTORING_NO_SPLIT_PLAN.ko.md)

---

## 1. 배경 및 `v0.97.0` 보류 사유

VDBE 바이트코드 VM(`pkg/proc/runtime/vm.go`, `vm_dispatcher.go`)은 주요 OLTP 연산을 레지스터 기반 fast-path로 실행하지만, 일부 DML/WHERE 및 동적 SQL 경로에는 아직 `f.buildRowEvalMap(...)` + `proc.EvalRowExpr(...)` 폴백이 **44곳** 남아 있습니다.

그럼에도 `v0.97.0` 단계에서 성급히 제거하지 않고 `Post-1.0`으로 보류한 이유는 다음과 같습니다:
1. **현재 성능 목표 이미 달성**: `v0.97.0` Gate 5 TPC-C 기준 **850,858 tpmC (`memory`) / 698,255 tpmC (`wiredtiger`)** 를 달성했고, Gate 1~6 전체가 100% PASS 상태입니다.
2. **시맨틱 안전망 역할**: `buildRowEvalMap + EvalRowExpr` 경로는 단순 fast-path가 처리하지 못하는 아래 4가지 엣지 케이스의 안전망을 담당합니다:
   - 복합 `WHERE` / 중첩 서브쿼리 / 함수 호출 표현식
   - 세션·로컬 변수(`@var`)와 테이블 컬럼 이름 간 섀도잉(shadowing) 우선순위
   - `UPDATE` 문장 내 `0` 나눗셈(`EvalUpdateRowExpr`) 시 즉시 에러 및 DML 롤백 규약 (`SELECT`의 `NULL` 반환과 분리)
   - SQL 3치 논리(3VL `NULL`) 비교 및 타입 강제 변환

따라서 실제 워크로드 프로파일링에서 `buildRowEvalMap` 할당이 병목으로 확인될 때, 안전망을 깨지 않는 범위에서 단계적으로 치환합니다.

---

## 2. 현황 인벤토리 (`pkg/proc/runtime/`, 총 44곳)

| 영역 | 주요 위치 | 현재 동작 | 비고 |
| :--- | :--- | :--- | :--- |
| **PK / 범위 스캔** | `vm.go` (`OpScanRange`, `OpDeleteWhere`, `OpUpdateWhere`) | `evalCtx := f.buildRowEvalMap(nil)` 후 `EvalRowExpr`로 PK/값 계산 | 단건 PK 바인딩이 정적 슬롯/레지스터로 치환 가능 |
| **행 단위 조건/대입** | `vm.go`, `vm_dispatcher.go` (`OpUpdateWhere`, `OpDeleteWhere`, `OpInsert`) | 행 맵(`buildRowEvalMap(rowMap)`) 생성 후 `EvalRowExpr` 평가 | `UPDATE` 0나눗셈·3VL 의미론 보존 필수 |
| **`SELECT INTO` / 프로젝션** | `vm.go` (`OpSelectInto`) | `rowCtx := f.buildRowEvalMap(row)` 후 표현식 평가 | 다중 컬럼/별칭 슬롯 바인딩과 연계 |
| **동적 SQL / `sp_prepare`·`sp_execute`** | `vm.go` (`sp_executesql`, `sp_prepare`, `sp_execute`) | 인자 평가 시 `EvalRowExpr(arg, f.buildRowEvalMap(nil), nil)` | 동적 배치는 저빈도 제어 경로이므로 후순위 |

---

## 3. 단계별 구현 계획 (`Post-1.0`)

### Phase 1: 프로파일링 게이트 확보
- TPC-C 및 대표 프로시저 워크로드에서 CPU/힙 할당 프로파일(`pprof`)을 측정해 `buildRowEvalMap`이 실제 핫패스 병목(상위 3% 이상)인 오퍼레이션만 1차 타겟으로 선정합니다.

### Phase 2: DML PK 및 단일 슬롯 대입 치환 (`OpUpdateWhere`, `OpDeleteWhere`, `OpInsert`)
- `VDBE-VAR-SLOTS-1`과 연계해 `@var` 참조를 문자열 맵 조회 대신 프레임 슬롯(`f.slots`) 인덱스로 직접 읽습니다.
- 단순 컬럼/상수/파라미터 PK 조회(`buildRowEvalMap(nil)`)를 레지스터 직독(`evalFastExpr` / `resolveSlotOrLiteral`)으로 치환합니다.

### Phase 3: 행 컨텍스트 평가기 슬롯화 (`OpSelectInto`, `OpScanRange`)
- `map[string]any` 임시 맵(`buildRowEvalMap(row)`) 할당을 없애고, 컴파일 시점에 해석된 컬럼 오프셋(`TupleSlot` / `storage.Row`)으로 직접 평가합니다.
- `UPDATE` 대입 시 `EvalUpdateRowExpr`의 0나눗셈 에러·롤백 계약을 동일하게 유지합니다.

### Phase 4: 동적 SQL 폴백 경계 확정
- `sp_executesql` / `sp_prepare` 등 런타임에 임의 표현식이 들어오는 제어 경로는 복잡도 대비 실익이 낮으므로(`[RULE:RadicalKISS]`), 정적 컴파일이 불가능한 경우에만 `EvalRowExpr`를 제한적으로 유지합니다.

---

## 4. 검증 기준 (`[RULE:PipelineVerification]`)

각 Phase 적용 후 반드시 아래 4가지를 모두 통과해야 합니다:
1. `go test -tags wiredtiger -race -count=1 ./pkg/proc/runtime/... ./pkg/engine/...` (데이터 레이스 0건)
2. `go test -count=1 ./test/slt_proc/...` (`1,289+` T-SQL 프로시저 스위트 회귀 0건)
3. `go test -tags wiredtiger -race -run "TestTxRigor_" ./pkg/engine/...` (ACID/3VL/롤백 불변식 유지)
4. `bin/tpcc-runtime` (`memory` & `wiredtiger`) 처리량 및 힙 할당(`pprof` allocs/op) 개선 확인
