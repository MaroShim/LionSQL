# 결과셋 스키마 타입 보존 및 변환 일원화 계획 (`RESULT_SCHEMA_TYPE_PRESERVATION_PLAN.ko.md`)

- **작성일**: 2026-12-17
- **배경**: `spec_fuzz` 10분 퍼징 중 파생 테이블(`FROM (SELECT ...) AS sub`) 구체화(`resolveDerivedTables`)에서 `time.Time` 추론 분기가 빠져 `DATETIME`이 `VARCHAR`(`1753-01-01 00:00:00 +0000 UTC`)로 강등되는 결함 발견.
- **근본 원인 3가지**:
  1. 중간 결과(`QueryResult.Rows`)가 `map[string]any`로 전달되면서 스키마 타입(`storage.DataType`) 정보가 소실됨.
  2. `resolveDerivedTables`가 `default: hasStr = true`로 알 수 없는 타입을 조용히 문자열로 강등함.
  3. `storage.Value` ↔ `any` 변환/추론 스위치가 `sqlexec_eval.go`, `iterator.go`, `sqlexec_derived.go`, `storage/engine.go` 등에 분산됨.

---

## 1. v1.0 일정 (즉시 구현): 경량 1번 (`RES-COLTYPES-PARITY-1`)

기존 `QueryResult.Rows ([]map[string]any)` 인터페이스를 깨지 않고, 이미 존재하는 `QueryResult.ColumnTypes []storage.DataType`을 활용해 타입 정보 소실을 차단한다.

1. **SELECT 실행 경로 `ColumnTypes` 채우기**:
   - `runVolcanoPlan` (`pkg/engine/sqlexec_select.go`): `plan *planner.PlanNode` 및 `qInfo.Projections`의 참조 테이블 스키마를 조회해 `QueryResult.ColumnTypes`를 채움.
   - `pk_bypass` (`pkg/engine/pk_bypass.go`): `resolveTableProjectionTypes(plan.Schema, plan.ResultColumns)`로 `ColumnTypes`를 채움.
2. **파생 테이블 구체화 시 스키마 타입 우선 사용**:
   - `resolveDerivedTables` (`pkg/engine/sqlexec_derived.go`): `i < len(innerRes.ColumnTypes) && innerRes.ColumnTypes[i] != storage.TypeUnknown`이면 값 기반 역추론을 건너뛰고 `innerRes.ColumnTypes[i]`를 그대로 사용.
   - `SELECT ... INTO` (`pkg/engine/sqlexec_select.go`): `selRes.ColumnTypes`를 우선 사용하고, `TypeUnknown` 폴백 추론은 `sqlexec_derived.go`와 공통 헬퍼(`inferFallbackColumnType`)로 통합해 `time.Time`/`Decimal` 누락 제거.
   - 계산식(`COUNT(*)`, `a + b`)이나 `VALUES` 등 `TypeUnknown`인 경우에만 공통 헬퍼로 폴백.
3. **TDD 검증 목표**:
   - 전 행이 `NULL`인 `DATETIME` 컬럼을 포함한 파생 테이블에서도 `TypeDateTime` 유지.
   - `'1.23'` 문자열이 담긴 `VARCHAR` 컬럼을 포함한 파생 테이블에서도 `TypeDecimal` 오추론 없이 `TypeVarChar` 유지.

---

## 2. Post-1.0 일정 (1.0 이후 수행): 1·2·3번 전면 완성

1. **완전 1번 (`ARCH-UNIFIED-TUPLE-PROTOCOL-1`)**:
   - `QueryResult.Rows ([]map[string]any)` 의존을 제거하고 `storage.Row` 기반 Positional Tuple을 엔진 ↔ 와이어 전 계층에 직결.
2. **2번: 조용한 `default:` 폴백 제거 + Exhaustive 정적 검사 (`TYPE-SWITCH-EXHAUSTIVE-1`)**:
   - `storage.DataType`을 다루는 변환/직렬화 `switch`에서 알 수 없는 타입을 문자열로 강등하는 `default:` 폴백을 제거하고 Fail-Closed 에러 처리(`ErrUnsupportedDataType`) 적용.
   - `exhaustive` 정적 분석(또는 아키텍처 테스트)으로 신규 `DataType` 추가 시 누락 분기를 CI에서 즉시 차단.
3. **3번: 타입 변환 단일화 + 전 타입 라운드트립 테스트 (`TYPE-CODEC-CONSOLIDATE-1`)**:
   - `formatStorageValue`(`sqlexec_eval.go`), `formatStorageVal`(`iterator.go`), `Value.Interface()`(`storage/engine.go`)를 단일 canonical 변환기로 통합.
   - 모든 `storage.DataType` × (직접 SELECT / 파생 테이블 / CTE / JOIN / PGWire / TDS) 전수 라운드트립 테스트 추가.
4. **레거시 `GROUP BY` `SUM`/`AVG` 문자열 추론 제거 (`LEGACY-AGG-TYPE-CLEANUP-1`)**:
   - `sqlexec_select.go` 레거시 `GROUP BY` 폴백의 `fmt.Sprintf("%v")` + `strings.Contains(".")` 기반 `Decimal`/`int` 추론을 제거하고 스키마/타입 기반 집계로 정리.
5. **Planner 식(`VALUES`/계산식) 결과 타입 전파 (`PLANNER-EXPR-COLTYPES-1`)**:
   - `a + b`, `COALESCE(...)`, `VALUES (...)` 등 파생 식의 정적 반환 타입을 `QueryResult.ColumnTypes`로 전파해 `inferFallbackColumnType` 폴백 자체를 완전 제거.
