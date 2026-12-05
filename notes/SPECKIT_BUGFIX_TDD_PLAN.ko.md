# SpecKit 외부 오라클 차분 퍼징 발견 버그 TDD 수정 계획 (`SPECKIT_BUGFIX_TDD_PLAN`)

- **작성일**: 2026-12-05
- **배경**: `pkg/speckit/grammar` 랜덤 중첩 SQL 생성기를 PG16(`:5432`, 567만 ops) 및 SQL Server(`:11434`, 196만 ops)에 연결해 각 10분간 실행한 결과, 원인이 명확한 **5건의 실제 버그**가 식별됨.
- **진행 원칙**: **항목당 1사이클씩 TDD Red ➔ Green** 순서로 진행
  1. 실패하는 회귀 테스트 작성 및 실패(`RED`) 확인
  2. 최소·명확한 수정 구현 및 테스트 통과(`GREEN`) 확인
  3. 관련 패키지 `-race` 전체 검증 후 다음 항목으로 이동

---

## 대상 버그 목록 및 TDD 수정 계획

### Step 1. [TDS/Window] `LEAD(varchar)`가 타임스탬프를 반환하는 버그
- **증상**: `SELECT id, c1, LEAD(c1) OVER (ORDER BY id ASC) AS offset_val FROM sp_ms_2_p ORDER BY id ASC;` (`c1`은 `VARCHAR`) 실행 시 SQL Server는 `'O''Reilly'`, `'foo'`를 반환하나 LionSQL은 `2026-12-05 09:08:16` 타임스탬프를 반환.
- **점검 대상**:
  - [`pkg/execution/window.go#L543-L600`](file:///Users/maro/Projects/SQLion/pkg/execution/window.go#L543) (`case "LEAD":` / `case "LAG":` 평가 및 결과 타입)
  - `pkg/wire/tds/` (`COLMETADATA` 윈도우 함수 결과 타입 추론 및 row 인코딩)
- **TDD 사이클**:
  1. **RED**: `pkg/engine/` 및 `pkg/wire/tds/`에 `VARCHAR` 컬럼 `LEAD`/`LAG` 회귀 테스트 작성 후 실패 확인.
  2. **GREEN**: 원인 수정(윈도우 결과 값/TDS 메타데이터 타입 추론 보정) 및 `RED` 테스트 통과 확인.

---

### Step 2. [TDS] `driver: bad connection` 커넥션 강제 단절 원인 규명 및 수정
- **증상**: `speckit_mssql_fuzz.go` 장기 실행 중 `database/sql` 워커 커넥션이 `"driver: bad connection"`으로 끊기며 이후 `"sql: connection is already closed"` 연쇄 실패 유발.
- **점검 대상**:
  - `pkg/wire/tds/` 패킷 프레이밍 / 대용량 `VARCHAR(MAX)`(`8,200B`) 인코딩 / 쿼리 오류·타임아웃 후 커넥션 종료 경로
- **TDD 사이클**:
  1. **RED**: 대용량 `VARCHAR(MAX)` 행 조회, 오류 쿼리 직후 동일 커넥션 재사용, 타임아웃 직후 연결 유지 여부를 검증하는 TDS 테스트 작성 및 실패 재현.
  2. **GREEN**: 비정상 EOF/패킷 프레이밍/세션 정리 오류 수정 후 동일 커넥션에서 후속 쿼리 정상 수행 확인.

---

### Step 3. [PG] `ORDER BY` 기본 `NULL` 정렬 순서 (`NULLS LAST` vs `NULLS FIRST`)
- **증상**: `SELECT t1_id, COUNT(*) ... GROUP BY t1_id ORDER BY t1_id`에서 `NULL` 그룹이 PG는 마지막(`NULLS LAST`), LionSQL은 처음(`NULLS FIRST`)에 위치.
- **점검 대상**:
  - [`pkg/execution/sort.go#L38`](file:///Users/maro/Projects/SQLion/pkg/execution/sort.go#L38), `L397`, `L541` (`nullsFirst *bool`이 `nil`일 때 기본값)
  - [`pkg/execution/window.go#L237`](file:///Users/maro/Projects/SQLion/pkg/execution/window.go#L237)
  - [`pkg/planner/planner.go#L46`](file:///Users/maro/Projects/SQLion/pkg/planner/planner.go#L46), `L2125`, `L2512`
- **설계 원칙**:
  - `NullsFirst == nil`일 때 방언 기본값을 적용:
    - **PostgreSQL 모드**: `ASC` ➔ `NULLS LAST`, `DESC` ➔ `NULLS FIRST`
    - **T-SQL 모드**: `ASC` ➔ `NULLS FIRST`, `DESC` ➔ `NULLS LAST` (기존 동작 유지)
- **TDD 사이클**:
  1. **RED**: PG 모드에서 `ORDER BY col ASC` (`NULLS LAST`) / `ORDER BY col DESC` (`NULLS FIRST`) 및 `GROUP BY ... ORDER BY col` 회귀 테스트 작성 후 실패 확인.
  2. **GREEN**: `NullsFirst == nil` 기본값에 방언 분기 반영 및 통과 확인.

---

### Step 4. [PG] `LIKE` / 문자열 비교 대소문자 구분 누락
- **증상**: PG 모드에서 `WHERE NOT ((c2 LIKE 'a%'))` 등 `LIKE`가 대소문자를 무시하고 매칭됨 (`ILIKE`처럼 동작).
- **점검 대상**:
  - [`pkg/proc/eval.go#L684-L690`](file:///Users/maro/Projects/SQLion/pkg/proc/eval.go#L684)
  - [`pkg/proc/runtime/vm_dispatcher.go#L980`](file:///Users/maro/Projects/SQLion/pkg/proc/runtime/vm_dispatcher.go#L980)
  - [`pkg/proc/runtime/vm.go#L4637`](file:///Users/maro/Projects/SQLion/pkg/proc/runtime/vm.go#L4637)
- **설계 원칙**:
  - `LikeExpr.CaseInsensitive == true`(`ILIKE`)는 항상 대소문자 무시.
  - 일반 `LIKE`는 **PG 모드(`isPG`)에서는 대소문자 구분(`caseInsensitive = false`)**, **T-SQL 모드에서는 기존대로 대소문자 무시(`caseInsensitive = true`, `CS` 콜레이션 제외)**로 분기.
- **TDD 사이클**:
  1. **RED**: PG 모드 `LIKE 'a%'` vs `'Alpha'`(불일치) 및 `ILIKE 'a%'` vs `'Alpha'`(일치), T-SQL 모드 `LIKE 'a%'` vs `'Alpha'`(일치) 회귀 테스트 작성 후 실패 확인.
  2. **GREEN**: `eval.go` / `vm_dispatcher.go` / `vm.go`에 방언 기준 `caseInsensitive` 전달 후 통과 확인.

---

### Step 5. [MSSQL/PG] `SELECT id, id ... ORDER BY id` 모호한 컬럼 검증
- **증상**: `SELECT id, id FROM sp_ms_4_p ... ORDER BY id;`에서 SQL Server는 `Msg 209 (Ambiguous column name 'id')` 에러를 내지만 LionSQL은 통과함.
- **점검 대상**:
  - [`pkg/engine/sqlexec_eval.go#L555-L630`](file:///Users/maro/Projects/SQLion/pkg/engine/sqlexec_eval.go#L555) (`ValidateSelectScope` 내 `ORDER BY` 검증)
  - [`pkg/planner/validator.go`](file:///Users/maro/Projects/SQLion/pkg/planner/validator.go) (`ValidateOrderByExpr`)
- **TDD 사이클**:
  1. **RED**: 동일 비별칭 컬럼이 `SELECT` 목록에 중복 등장할 때 `ORDER BY id`가 모호성 에러를 반환하는지 회귀 테스트 작성 후 실패 확인.
  2. **GREEN**: `ORDER BY` 바인딩/검증 시 중복 비별칭 projection 충돌 검출 추가 후 통과 확인.

---

## 최종 검증 (`[RULE:PipelineVerification]`)
1. 각 Step 완료마다 해당 패키지 `-race` 테스트 통과
2. 5건 전체 완료 후 `./pkg/proc/... ./pkg/planner ./pkg/execution ./pkg/engine ./pkg/wire/...` 전체 `-race` 통과 및 `./bin/lionsql` 빌드
3. `speckit_pg16_fuzz.go` 및 `speckit_mssql_fuzz.go`(단기 검증 실행)로 해당 버켓 해소 확인 후 커밋
