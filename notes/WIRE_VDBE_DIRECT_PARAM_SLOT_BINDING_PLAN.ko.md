# Wire-to-VDBE 파라미터 슬롯 직접 바인딩 설계 계획서 (`WIRE_VDBE_DIRECT_PARAM_SLOT_BINDING_PLAN.ko.md`)

> - **태스크 ID**: `PERF-WIRE-VDBE-SLOT-1`
> - **작성일**: 2026-12-18
> - **상태**: `PENDING` (`v0.99.0` 적용 예정)
> - **목표**: PGWire 및 TDS의 `PlanTierVDBE` 프리페어드 실행 경로에서 매 요청마다 발생하는 `map[string]any` 파라미터 조립·박싱 및 `VMFrame.bindParams` 문자열 맵 조회를 제거하여 네트워크 경유 TPC-C(`tpcc-client`) 처리량을 개선한다.

---

## 1. 배경 및 병목 분석

현재 `tpcc-client` 기준 WiredTiger `16 Wh / 32 Workers` 성능은 TDS `261,869.76 tpmC` (`9,712.04 TPS`), PGWire `283,839.92 tpmC` (`10,494.42 TPS`)까지 올라왔으나, 인프로세스 `tpcc-runtime` (`~34,000 TPS`) 대비 약 3배 차이가 난다.
TCP 루프백 왕복 비용 외에 서버 측 와이어 디스패치 경로에서 확인된 불필요한 할당·조회 비용은 다음과 같다:

1. **PGWire (`pkg/wire/server.go` `handleExecute`)**
   - `PreparedPlan.Tier == PlanTierVDBE`일 때 파라미터 `i`마다 `p1`, `@p1`, `$1`, `ProcParamNames[i]`, `clean`, `"@" + clean` 최대 6개 키를 `map[string]any`에 삽입하고 `storage.Value`를 `any`로 박싱한 뒤 `cs.ExecuteProgram(..., paramMap, ...)`를 호출한다.
2. **TDS (`pkg/wire/tds/server.go` `executeVDBEPreparedFastPath`)**
   - `rpcParamsToStorageArgs` 및 `ExecuteProgram` 경로에서 동일하게 문자열 기반 파라미터 맵/이름 매칭을 거친다.
3. **VDBE 런타임 (`pkg/proc/runtime/vm.go` `VMFrame.bindParams`)**
   - 매 실행마다 문자열 맵을 순회하며 `Program`의 변수 슬롯 인덱스를 다시 찾는다.

---

## 2. 설계 방안

### 2.1. `PreparedPlan` 및 `proc.Program` 슬롯 인덱스 사전 매핑
- `pkg/engine/prepared_plan.go`의 `PreparedPlan`에 `ProcParamSlots []int` (또는 `proc.Program`에 `ResolveParamSlots(paramNames []string) []int`)를 추가한다.
- `PlanTierVDBE` 컴파일/캐시 시점에 `ProcParamNames[i]`와 포지셔널 이름(`@p1`, `p1`, `$1` 등)에 대응하는 VDBE 변수 슬롯 번호를 1회만 계산한다. 매핑되지 않는 슬롯은 `-1`로 표시하고, 특수 플래그(`identity_insert_all` 등)는 별도 boolean 옵션으로 분리한다.

### 2.2. 슬라이스 직결 실행 API 추가 (`ExecuteProgramValues`)
- `pkg/proc/runtime` (`Executor`) 및 `pkg/engine/session.go` (`ClientSession`)에 `map[string]any` 대신 `[]storage.Value`와 `[]int` 슬롯 매핑을 받는 고속 경로(`ExecuteProgramWithSlots` / `ExecuteWithSlots`)를 추가한다.
- `VMFrame.bindParams` 대신 `if slot >= 0 && slot < len(f.slots) { f.slots[slot] = paramVals[i] }` 형태로 O(1) 직접 대입한다.
- 매핑이 불완전하거나 동적 파라미터/미지원 타입(`TypeUnknown` 문자열 폴백 필요)이 섞인 경우에는 기존 `paramMap` 경로로 안전하게 폴백한다(`[RULE:SafeDefaults]`).

### 2.3. PGWire / TDS 호출부 전환
- **PGWire (`pkg/wire/server.go`)**: `portal.Statement.ProcParamSlots`가 유효하면 `portal.ParamValues` (`[]storage.Value`)를 직접 넘겨 `getParamMap()`/`putParamMap()` 및 `"@" + clean` 문자열 할당을 생략한다.
- **TDS (`pkg/wire/tds/server.go`)**: `executeVDBEPreparedFastPath`에서 `rpcParamsToStorageArgs` 결과를 바로 슬롯 바인딩 경로로 전달한다.

---

## 3. 검증 및 완료 기준

1. **기능/동등성 검증**: 기존 `pkg/wire`, `pkg/wire/tds`, `pkg/proc/runtime`, `pkg/engine` 전체 `-race` 테스트 100% 통과.
2. **단위 회귀 테스트 추가**:
   - 포지셔널 파라미터(`$1`, `@p1`), 명명 파라미터(`@w_id`), `NULL` 값, `DEFAULT`/미매핑 슬롯(`-1`) 폴백 동작 검증.
   - `identity_insert_all` 등 기존 `paramMap` 부가 플래그 동작 보존 검증.
3. **성능 벤치마크 비교**: `tpcc-client` (`-protocol tds` / `-protocol postgres`, `16 Wh / 32 Workers / 15s`) 실행 시 `P50` 지연시간 및 `tpmC`/`TPS` 개선 수치 측정.
4. **린트 검증**: `golangci-lint run --new-from-rev=HEAD ./...` 0 issues.
