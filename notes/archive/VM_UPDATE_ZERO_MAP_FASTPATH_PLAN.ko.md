# VDBE `execUpdateWhere` Zero-Map Fast-Path 플랜 (`VM_UPDATE_ZERO_MAP_FASTPATH_PLAN`)

> - **Status**: DONE (Archived)
> **상태**: 구현(`ee32b976`) 후 Part 1(트리거 없을 때 `newRowMap` 복사 스킵 / `evalFastLeafValue`)만 유지하고, Part 2(`UpdateFastPlan` / `execUpdateWhereFast`)는 `OpUpdate` 경로와의 중복 및 복잡도 검토에 따라 롤백 및 정리됨 (`85ae0977`).

## 1. 배경 및 문제점
- 현재 [`pkg/proc/runtime/vm.go`](../../pkg/proc/runtime/vm.go)의 `execUpdateWhere`는 PK 단건 `UPDATE` 1회마다:
  1. PK 값 1개를 구하려고 `buildRowEvalMap(nil)`(SP 변수 전체 맵 복사)을 호출하고,
  2. `f.tx.Get` → `recordToMap` → `buildRowEvalMap(oldRowMap)` → `newRowMap` 전체 복사(트리거가 없어도 무조건 복사) → `recUpdates` 맵 생성 → `f.tx.Update`를 거쳐 **매번 4~5개의 `map`을 할당**한다.

## 2. 구현 범위 (1, 2번 항목 한정)
- **범위 외**: `storage.Transaction` SPI 변경(Get+Update Double Seek 단일 커서 병합)은 이번 단계에서 제외한다.

### Part 1: 불필요한 맵 할당·복사 스킵 (일반 PK UPDATE 경로)
1. **직접 PK 값 조회**: `pkValExpr`가 `*proc.VariableExpr` 또는 `*proc.LiteralExpr`이면 `buildRowEvalMap(nil)` 대신 `f.getVar` / `lit.Val`로 직접 `storage.Value`를 추출한다.
2. **트리거 없을 때 `newRowMap` 복사 및 `fireTriggers` 스킵**:
   - `hasTriggers := !isTransientTable(targetTable) && len(f.executor.GetTriggers(targetTable, "UPDATE")) > 0`를 확인해 트리거가 없으면 `newRowMap` 할당/전체 키 복사/`fireTriggers` 호출을 생략한다.

### Part 2: `GetRow` + `UpdateRow` 기반 Zero-Map 슬라이스 직통 Fast-Path
1. **`DMLData.FastUpdate` 캐시 (`pkg/proc/bytecode.go`)**:
   - `DMLData`에 `FastUpdate atomic.Pointer[UpdateFastPlan]`를 추가해 멀티 워커 `PlanCache` 공유 시 100% Lock-Free / Race-Free로 스키마 버전(`SchemaGen`)과 컬럼 인덱스(`PKColIdx`, `ColIdx`, `ColType`, `Op`, `RHS`)를 캐시한다.
2. **적용 조건 (안전 경계)**:
   - `len(data.OutputCols) == 0`, `!hasTriggers`, `len(data.Assignments) > 0`
   - `schema != nil && !schema.IsCompositePK() && !schema.HasCheckConstraints()`
   - `data.WhereExpr`가 단일 PK `=` 조건 (`extractSimpleEq` + `VariableExpr`/`LiteralExpr`)
   - 모든 assignment가 `col = @var/lit`, 또는 `col = col +/- @var/lit` (`TypeInt` / `TypeFloat` 산술, PK 컬럼 자체 변경 제외)
   - 스키마 세대(`schema.Generation`)가 바뀐 경우 재빌드하거나 지원 불가 시 기존 일반 경로로 폴백한다.
3. **실행**:
   - `f.tx.GetRow(targetTable, pkVal)` → `row.Values[colIdx]` in-place 갱신(SQL `NULL` 전파 준수, `TypeBinary` 변환 및 정수 오버플로우 시 일반 경로 폴백) → `f.recordWriteTarget` → `f.tx.UpdateRow(targetTable, pkVal, row)` 호출로 맵 할당을 0개로 제거한다.

## 3. 검증 계획
1. 단위 테스트 (`pkg/proc/runtime/update_fastpath_test.go`):
   - `SET bal = bal + @delta` / `SET bal = bal - @delta` / `SET name = @v` 정상 갱신
   - `NULL + @delta = NULL` / `val + NULL = NULL` SQL NULL 전파 검증
   - `ALTER TABLE` 등으로 스키마 세대 변경 시 캐시 무효화 및 재정합성 검증
   - 트리거/CHECK/OUTPUT 있을 때 일반 경로 정상 동작 검증
2. `-race` 테스트 (`go test -tags wiredtiger -race -count=1 ./pkg/proc ./pkg/proc/runtime`) 및 `bin/lionsql` 빌드 (`[RULE:PipelineVerification]`)
3. `./bin/tpcc_runtime` (`memory` / `wiredtiger`) 재측정 및 커밋·푸시
