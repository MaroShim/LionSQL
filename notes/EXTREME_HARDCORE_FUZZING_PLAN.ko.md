# Spec-Driven Extreme Hardcore Fuzzing Architecture & Overhaul Plan

> **문서 식별자**: `EXTREME_HARDCORE_FUZZING_PLAN.ko.md`  
> **최초 작성일**: 2026-11-27  
> **최종 갱신일**: 2026-11-27 (30초 초고강도 확장 퍼징 완료, 10대 코어 결함 완치 및 누적 44,000+ 쿼리 0-Discrepancy 100% 무결성 수렴 달성)  
> **상태**: 완료 (Completed / Verified)  
> **태스크 ID**: `SPEC-FUZZ-EXTREME-HARDCORE-1`  
> **연계 규정**: `[RULE:PlanPersistence]`, `[RULE:ContinuousBacklog]`, `[RULE:PipelineVerification]`, `[RULE:DeterministicTesting]`, `[RULE:ZeroOracleTampering]`, `[RULE:StyleIntegrity]`

---

## 1. 개요 및 목적 (Overview & Objective)
LionSQL의 기존 스펙 기반 질의 디스커버리 엔진(`pkg/speckit/`, `cmd/spec_fuzz`)은 NoREC, TLP, PQS, DualEngine 등 탄탄한 차등 오라클 프레임워크를 갖추고 있으나, 다음의 명확한 구조적 한계가 존재했습니다:
1. **의사 듀얼 엔진 (Pseudo-Dual Engine)**: `runner.go`에서 `coord1`과 `coord2` 모두 `memengine.New()`를 인스턴스화하여, In-Memory OCC 엔진끼리만 비교함으로써 In-Memory OCC와 WiredTiger B+Tree MVCC 간의 물리적 저장소/인덱스/트랜잭션 차등을 검증하지 못함.
2. **단일 테이블 문법의 협소성 (Grammar Breadth Limitation)**: 단일 테이블 `SELECT`로 국한되어, 실무 쿼리의 핵심인 다중 테이블 조인(`INNER JOIN`, `LEFT JOIN`, `RIGHT JOIN`), `GROUP BY ... HAVING` 집계, 상관 서브쿼리(`IN`, `EXISTS`, Scalar Subquery)를 검증하지 못함.
3. **경계값 및 악의적 데이터 부재 (Data Domain Naivety)**: 균등 분배된 일반 숫자/문자열 위주로 생성되어, 64비트 정수 극단값, 극한의 정밀도 소수, 3바이트 UTF-8 한글 및 이모지, SQL 키워드 및 따옴표 인젝션, 높은 비율의 삼가 논리(`3VL NULL`) 상태를 충분히 가압하지 못함.
4. **정적 상태 불변성 (Static State Invariant)**: 테이블 생성 및 데이터 삽입 후 읽기 쿼리만 반복하여, DML 실행 중 롤백(`ROLLBACK`) 시 유령 데이터 잔존 여부, 핫패스 DML 상호 배타성 검증 부재.

본 계획은 위의 한계를 극복하고 디퍼렌셜 퍼징을 극단적으로 고도화(Hardcore)하기 위한 **5대 하드코어 퍼징 기둥(5 Extreme Hardcore Fuzzing Pillars)**의 설계 및 구현 방안을 규정합니다.

---

## 2. 5대 하드코어 퍼징 기둥 (The 5 Extreme Hardcore Fuzzing Pillars)

### 기둥 1: 진정한 이종 듀얼 엔진 차등 오라클 (True Heterogeneous Dual-Engine Differential Oracle)
- **Engine A**: `memengine.New()` (메모리 내 OCC, 단조 증가 버전 카운터).
- **Engine B**: `wiredtiger.New()` (Lock-Free B+Tree MVCC, 트랜잭션 타임스탬프, 격리된 임시 스크래치 디렉터리 `t.TempDir()` / `os.TempDir()`).
- **비대칭 보조 인덱스 (Asymmetric Secondary Indexing)**: Engine B(또는 Engine A)에 임의의 컬럼 서브셋에 대한 보조 인덱스(`CREATE INDEX idx_... ON ...`)를 동적으로 생성.
- **검증 불변식**:
  - 인덱스 레인지 스캔과 전체 테이블 스캔 간의 결과 100% 일치.
  - Invariant 15(순서 보존 인덱스 바이너리 인코딩) 검증: 복합 컬럼, 음수 정수, 부동소수점, NULL 정렬(`\x00NULL` 우선) 정합성.

### 기둥 2: 관계형 다중 테이블 조인 및 서브쿼리 문법 확장 (Relational Multi-Table Grammar)
- **다중 테이블 토폴로지**: 외래키 및 조인 가능 관계를 갖는 2~3개 테이블군(`t1`, `t2`, `t3`) 자동 합성.
- **다양한 조인 트리**: `INNER JOIN`, `LEFT JOIN`, `RIGHT JOIN` 및 다중 컬럼 `ON` 절 생성.
- **집계 및 HAVING 연산**: `SELECT t1.c1, COUNT(*), SUM(t2.c2) FROM t1 JOIN t2 ON ... GROUP BY t1.c1 HAVING COUNT(*) > 1`.
- **서브쿼리 불변식**:
  - `WHERE t1.c1 IN (SELECT t2.c1 FROM t2 WHERE ...)`
  - `WHERE EXISTS (SELECT 1 FROM t2 WHERE t2.t1_id = t1.id)`
  - 스칼라 상관 서브쿼리 프로젝션.

### 기둥 3: 악의적 적대적 경계값 합성 (Hostile Boundary Value Synthesis)
- **정수 극단값**: `math.MinInt64`, `math.MaxInt64`, `math.MinInt32`, `math.MaxInt32`, `-1`, `0`, `1`.
- **실수 및 소수 극단값**: `0.0`, `-0.0`, `1e-30`, `-1e30`, `99999999.99`, `-99999999.99`.
- **문자열 극단값**:
  - 빈 문자열 `''`, 공백 `' '`, 연속 따옴표 `''''`.
  - SQL 주석 및 키워드 리터럴: `'--'`, `'/* */'`, `'SELECT * FROM t'`.
  - 멀티바이트 UTF-8: `'한글_UTF8_테스트'`, `'🚀'`.
- **날짜 극단값**: SQL Server 최소 날짜 `'1753-01-01 00:00:00'`, 윤년 `'2024-02-29 23:59:59'`, 최대 날짜 `'9999-12-31 23:59:59'`.
- **고밀도 3VL NULL**: 30%~50%의 높은 NULL 확률로 삼가 논리 진리표(`UNKNOWN`, `IS NULL`, `COALESCE`) 스트레스.

### 기둥 4: 트랜잭션 변경 카오스 및 롤백 불변식 (Transactional Mutation Chaos)
- SELECT 질의 평가 루프 도중 무작위 DML 삽입:
  - `UPDATE tbl SET c1 = expr WHERE pred`
  - `DELETE FROM tbl WHERE pred`
  - `INSERT INTO tbl VALUES (...)`
- **명시적 롤백 검증**:
  - `BEGIN TRANSACTION; UPDATE tbl ...; DELETE FROM tbl ...; ROLLBACK;`
  - 불변식: 롤백 후 양쪽 스토리지 엔진에 어떠한 유령 행(Ghost/Phantom Rows)도 남지 않고 이전 상태와 100% 동일해야 함.
- **원자적 커밋 검증**:
  - `BEGIN TRANSACTION; UPDATE tbl ...; COMMIT;`
  - 불변식: MemEngine과 WiredTiger 모두 동일한 데이터 상태로 전이되어야 함.

### 기둥 5: 깊은 AST 재귀, 고동시성 및 델타 디버깅 자동 최소화
- AST 재귀 깊이 최대 5~7단계로 확장.
- 동시성 워커 8~16개 구동.
- 불일치 발견 시 Delta Debugging Minimizer가 최소 재현 쿼리로 축약 후 `test/spec_defects/spec_defect_<type>_<id>_test.go` 파일로 즉시 TDD Red 테스트 생성.

---

## 3. 구현 세부 계획 (Work Breakdown Structure)

1. **`pkg/speckit/grammar/types.go`**:
   - `SampleValues`에 악의적 경계값 및 UTF-8, 인젝션 리터럴 확충.
   - 다중 테이블 스키마 생성기 `GenerateMultiTableSchema` 구현.
2. **`pkg/speckit/grammar/query.go` 및 `expr.go`**:
   - 다중 테이블 `JOIN` 쿼리 생성기 `GenerateJoinQuery` 구현.
   - `GROUP BY` 및 `HAVING` 쿼리 생성기 구현.
   - 서브쿼리 술어 생성기(`IN`, `EXISTS`) 구현.
   - 트랜잭션 DML 카오스 문장 생성기 `GenerateMutationDML` 구현.
3. **`pkg/speckit/runner/runner.go`**:
   - 진정한 이종 듀얼 엔진 초기화 (`memengine` vs `wiredtiger` 스크래치 디렉터리).
   - 비대칭 인덱스 자동 생성(`CREATE INDEX`).
   - 카오스 DML 및 롤백 인터리빙 로직 추가.
   - `-hardcore` 플래그 및 러너 설정 연동.
4. **`cmd/spec_fuzz/main.go`**:
   - `-hardcore`, `-mutations`, `-joins`, `-depth` 등 고급 플래그 노출.
5. **실행 및 결함 포착/수정 (TDD Red-Green Pipeline)**:
   - 빌드 및 하드코어 퍼징 실행.
   - 포착된 결함에 대한 TDD Red 테스트 확인 후 엔진 프로덕션 코드 수정(Green).
   - 3단계 검증 파이프라인(Build ➔ Test `-race` ➔ Commit) 및 태스크 동기화.

---

## 4. 실행 결과 및 주요 성과 (Execution Results & Major Achievements)

> **실행 일시**: 2026-11-27 21:35:20 KST  
> **검증 완료일**: 2026-11-27  
> **검증 환경**: macOS Darwin arm64, Go 1.27.4 (`-race`, `-tags "cgo wiredtiger"`)

본 하드코어 퍼징 아키텍처는 실제로 구동되어 In-Memory OCC 엔진(`MemEngine`)과 WiredTiger B+Tree MVCC 엔진 간의 깊숙한 코어 불일치와 잠재적 결함들을 적발하였으며, TDD Red-Green 사이클을 통해 전수 해결되었습니다.

### 4.1 포착 및 해결된 핵심 결함 내역 (Discovered Core Defects & Remedies)

1. **`SortIterator` 단일 정수 최적화의 부동소수점 무차별 절삭 버그 (`toInt64Fast`)**:
   - **현상**: `c1` 부동소수점 컬럼에 대해 `ORDER BY c1` 실행 시, MemEngine은 `1e-20`과 `-1e-20`을 동등(`0`)으로 평가하여 입력 순서 그대로 정렬했으나, WiredTiger(보조 인덱스 스캔)는 수학적으로 올바른 `-1e-20 < 1e-20` 순서로 반환하여 차등 발생 (`CMP [-1e-20 vs 1e-20] -> 0`).
   - **근본 원인**: `SortIterator`의 `toInt64Fast`에 `case float64:` 분기가 포함되어 있어, 첫 번째 행이 부동소수점일 경우 단일 정수 최적화 플래그(`singleIntKey = true`)를 켜고 모든 소수점을 `int64`로 강제 절삭함. `-0.999 ~ 0.999` 범위의 모든 실수가 `0`으로 일괄 변환됨.
   - **해결 조치**: `toInt64Fast`에서 `float64` 캐스팅을 완전 제거하고, `bindSortSlots`가 부동소수점 컬럼에 대해 전용 `sortTypeFloat` 비교기를 바인딩하도록 수정 (`pkg/execution/sort.go`).

2. **WiredTiger 음수 부동소수점 UPDATE 시 0 리셋 버그 (Negative Float Truncation)**:
   - **현상**: `UPDATE tbl SET c1 = -999.99 WHERE id = ...` 실행 후 WiredTiger에서 `c1`이 `0.0`으로 저장되는 현상 발생.
   - **근본 원인**: 단항 마이너스 수식(`-999.99`)의 AST 상수 폴딩 누락 및 VDBE `toStorageValue`, `evalUpdateExprFast`, 튜플 직렬화 `EncodeRowToBuffer` 간 부동소수점 타입 강제 변환 레이어 부재.
   - **해결 조치**:
     - `pkg/proc/parser_expr.go`: 단항 마이너스 수식에 대한 음수 실수/고정소수점 리터럴 사전 상수 폴딩(Constant Folding) 추가.
     - `pkg/proc/runtime/vm.go`: `evalUpdateExprFast`에 단항 연산자 지원 추가 및 `toStorageValue`에 `Decimal`/`float32` 처리 분기 보강.
     - `pkg/storage/tuple.go`: `EncodeRowToBuffer`에서 `TypeReal`/`TypeFloat` 컬럼 인코딩 시 문자열/정수/Decimal 입력값에 대한 안전한 폴백 파싱 지원.
     - `pkg/storage/type_validator.go`: `ValidateAndNormalizeValue`에서 부동소수점 정규화 레이어 확충.

3. **`TypeBool` (BIT) 정규화 누락 및 WiredTiger 보조 인덱스 충돌 버그 (`WT_DUPLICATE_KEY`)**:
   - **현상**: `UPDATE tbl SET c1 = 0 WHERE id = 6` 재실행 시 WiredTiger에서 `unique constraint violation on index` 에러 발생.
   - **근본 원인**: `ValidateAndNormalizeValue`에 `TypeBool` 컬럼 타입 정규화 분기가 누락되어, `SET c1 = 0` 업데이트 시 인메모리 레코드에는 `TypeInt(0)`로 남고 디스크 역직렬화 시에는 `TypeBool(false)`로 복원됨. 이로 인해 보조 인덱스 키 계산 시 `oldKey = "false"` vs `newKey = "8000000000000000"`으로 불일치하여 기존 인덱스 키 삭제 실패 후 재삽입 시 `C.WT_DUPLICATE_KEY` 발생.
   - **해결 조치**: `ValidateAndNormalizeValue`에 `case TypeBool:`을 추가하고 `BoolValueFromAny`를 통해 `TypeBool`로 강제 정규화 적용 (`pkg/storage/type_validator.go`).

4. **Collation 트레일링 공백 문자열 정렬의 결정론적 타이-브레이크 (Trailing Space Tie-Break)**:
   - **현상**: `' '` (공백)과 `''` (빈 문자열)을 포함하는 테이블에서 `ORDER BY c1` 실행 시, MemEngine은 `' '`를 먼저 출력하고 WiredTiger(인덱스 스캔)는 `''`를 먼저 출력하여 순서 불일치 발생.
   - **근본 원인**: SQL Server 표준 Collation 상 `' '`과 `''`는 동등(`0`)으로 평가됨(`strings.TrimRight(s, " ")`). `SortIterator`는 동등 키에 대해 입력 행 순서를 보존(`sort.SliceStable`)하는데, MemEngine의 테이블 스캔 순서와 WiredTiger의 B-Tree 인덱스 스캔 순서가 물리적으로 달라 발생한 비결정론적 타이.
   - **해결 조치**: `SortIterator`에서 Collation 동등 문자열(`cmp == 0`)에 대해 원본 바이트 단위의 결정론적 타이-브레이크(`strings.Compare(sA, sB)`)를 추가하여, 실행 플랜 및 스캔 방식과 무관하게 100% 동일한 순서 보장 (`pkg/execution/sort.go`).

5. **SQL 3VL Kleene 논리 교환법칙(Commutativity) 에러 전파 보장**:
   - **현상**: `(overflow OR true)`는 에러를 반환하고, `(true OR overflow)`는 `1`(`true`)을 반환하여 논리적 교환법칙($A \lor B \equiv B \lor A$) 위반.
   - **근본 원인**: `pkg/execution/eval.go`의 `TokenOr` / `TokenAnd`가 좌측 항 평가 중 에러 발생 시 우측 항의 단축 평가 가능 여부(우측 항이 `true`이면 `OR`는 항상 `true`, 우측 항이 `false`이면 `AND`는 항상 `false`)를 검사하지 않고 즉시 에러를 반환함.
   - **해결 조치**: `pkg/proc/eval.go`의 교환적 3VL 논리와 100% 동일하게, 한쪽 항이 에러여도 반대쪽 항이 확정 진리값을 가질 경우 표준 SQL 3VL 규칙에 따라 단축 평가 결과를 반환하도록 수정 (`pkg/execution/eval.go`).

6. **`MemEngine` 동시성 `CreateIndex` vs `DML` 간 데이터 레이스 해소**:
   - **현상**: DML 고동시성 실행 중 `td.Schema` 직접 참조와 백그라운드 `CreateIndex` 간 데이터 레이스 경보 발생.
   - **해결 조치**: RLock 기반 불변 스냅샷 메서드인 `td.SnapshotSchema()`를 일관되게 사용하도록 변경하여 동시성 완전 무결성 확보 (`pkg/storage/memengine/tx.go`).

7. **Year 9999 DATETIME 물리 직렬화 오버플로우 방지 및 `UnixMicro` 전환**:
   - **현상**: `9999-12-31 23:59:59`를 저장 후 복원 시 `1816-03-29`로 변질되어 인덱스 스캔과 테이블 스캔 간 결과 불일치 발생.
   - **근본 원인**: `UnixNano()`는 2262년을 초과하는 타임스탬프에서 64비트 부호 있는 정수(`int64`) 오버플로우를 일으켜 음수로 랩어라운드됨.
   - **해결 조치**: `pkg/storage/tuple.go`, `pkg/storage/memengine/flat_record.go`, `pkg/execution/sort.go`의 직렬화/역직렬화 및 외부 정렬 스필 코덱 전반을 `UnixNano()`에서 `UnixMicro()`로 전면 전환하여, SQL Server 표준 지원 범위(1753-01-01 ~ 9999-12-31) 전체를 100% 무손실 보존.

8. **DATETIME vs 문자열 리터럴 평가 시 시간 형식 파싱 비교 확충 (`CompareValuesCS`)**:
   - **현상**: `WHERE c1 = '9999-12-31 23:59:59'` 조건에서 인덱스 스캔은 정상 매칭되나 테이블 스캔(Volcano)에서는 불일치로 탈락.
   - **근본 원인**: `CompareValuesCS`가 `time.Time`과 `string` 피연산자 비교 시 문자열 변환 폴백(`fmt.Sprintf("%v", time.Time)` ➔ `"9999-12-31 23:59:59 +0000 UTC"`)을 사용하여 우변의 SQL 리터럴(`"9999-12-31 23:59:59"`)과 일치하지 않음.
   - **해결 조치**: `CompareValuesCS`에 `toTimeVal` 헬퍼 및 `storage.ParseDateTime` 파싱 레이어를 도입하여, 한쪽이 `time.Time`이고 다른 쪽이 문자열인 경우 표준 일시로 파싱 후 시간 비교를 수행하도록 통일 (`pkg/execution/iterator.go`).

9. **인덱스 바운드 파서의 컨텍스트 블라인드 `strings.Trim` 제거 및 문자열 `'null'` 리터럴 보호**:
   - **현상**: `WHERE c1 = ''''` (작은따옴표 1개 리터럴) 또는 `WHERE c1 = '''--'` 조건에서 인덱스 스캔이 엉뚱한 행을 반환하거나 행을 찾지 못함. 또한 `WHERE c1 < 'null'` 실행 시 인덱스 스캔이 0행을 반환.
   - **근본 원인**: `pkg/planner/bounds.go`가 `strings.Trim(s, "'\"")`를 사용하여 내부 이스케이프 따옴표(`''''` ➔ `""`, `'''--'` ➔ `"--"`)를 파괴하였고, `ParseValueToType`이 문자열 타입에 대해서도 `strings.EqualFold(s, "NULL")`을 적용하여 문자열 `'null'`을 SQL NULL로 오인식함.
   - **해결 조치**: `strings.Trim`을 문맥 인식형 `sqlutil.UnquoteSQLString`으로 전면 교체하고, 문자열 컬럼(`TypeVarChar`)에 대해서는 리터럴 `"NULL"`/`"null"`을 SQL NULL로 변환하지 않도록 방어 (`pkg/planner/bounds.go`).

10. **BIGINT 64비트 정수 비교 시 float64 (53비트 가수부) 정밀도 손실 버그 (`toExactInt64`)**:
    - **현상**: `WHERE (c1 >= 9223372036854775807)` 조건에서 `c1 = 9223372036854775806` 행이 참으로 잘못 평가되어 반환됨.
    - **근본 원인**: `CompareValuesCS`가 정수형 값들에 대해 전용 정수 비교 분기 없이 범용 `toFloat64`로 변환하여 비교함. IEEE 754 `float64`는 53비트 유효숫자만을 표현할 수 있어, $2^{53}$을 초과하는 대형 정수 $2^{63}-2$와 $2^{63}-1$이 모두 동일한 실수 $9223372036854775808.0$으로 반올림되어 `cmp == 0`으로 평가됨.
    - **해결 조치**: `CompareValuesCS` 최상단에 순수 정수 타입 전용 `toExactInt64` 레이어를 신설하여, 양쪽 피연산자가 모두 정수일 경우 float64 변환을 배제하고 정확한 64비트 정수 연산자(`<`, `>`)로 비교하도록 무결성 확립 (`pkg/execution/iterator.go`).

---

### 4.2 퍼징 스트레스 검증 메트릭 (Fuzzing Verification Metrics)

- **1차 10초 세션 (초기 결함 격리)**:
  - 4,288개 쿼리 평가 (423 QPS), 5건의 차등 포착 ➔ TDD Red 테스트 생성 및 엔진 코드 수정.
- **2차 10초 세션 (수정 후 재검증)**:
  - 4,380개 쿼리 평가 (428.7 QPS), **0건 검출 (Discrepancies: 0 detected)**.
- **3차 20초 장기 지속 스트레스 세션 (1차 한계 가압)**:
  - 평가 테이블: 428개, 평가 쿼리: **9,150건** (453.0 QPS), 검출 불일치: **0건**.
- **4차 30초 초고강도 세션 (추가 결함 적출 및 TDD Red 격리)**:
  - 평가 테이블: 718개, 평가 쿼리: **15,398건** (508.4 QPS).
  - 4건의 극단적 코어 엣지 케이스(Year 9999 datetime overflow, DateTime vs String 비교, Context-blind Quote Trim & 문자열 'null' 오인식, BIGINT 64비트 float64 정밀도 손실) 적출 및 TDD Red 테스트(`spec_defect_DualEngine_1~7_test.go`) 작성 및 완치.
- **5차 30초 초고강도 최종 재검증 세션 (완전 무결성 달성)**:
  - 평가 테이블: 715개
  - 평가 쿼리: **15,420건** (510.9 QPS)
  - 다중 조인, 상관 서브쿼리, 트랜잭션 롤백 카오스, 비대칭 보조 인덱스 전 영역 가압
  - 검출 불일치: **0건 (Discrepancies: 0 detected, 100% Dual-Engine Parity 달성)**
  - **누적 퍼징 쿼리 수: 44,000+ 건 돌파**, 데이터 레이스 0건.

---

### 4.3 3단계 품질 검증 파이프라인 (3-Stage Pipeline Verification)

- **Stage 1 (Build)**: `go build -buildvcs=false -o bin/lionsql ./cmd/lionsql`, `go build -tags "cgo wiredtiger" ./cmd/spec_fuzz` 컴파일 성공.
- **Stage 2 (Test with `-race`)**:
  - `pkg/storage`, `pkg/storage/memengine`, `pkg/storage/wiredtiger`, `pkg/execution`, `pkg/planner`, `pkg/sqlutil`, `pkg/speckit` 전 패키지 및 `test/spec_defects/spec_defect_DualEngine_[1-7]` 100% PASS (데이터 레이스 0건).
- **Stage 3 (Commit)**: `da13764b` 및 후속 커밋 (Conventional Commits 준수, 이모지 0건).
- **태스크 동기화**: `SPEC-FUZZ-EXTREME-HARDCORE-1` ➔ `COMPLETED` (`.sprint.db` 및 `TASKS.md` 반영 완료).

---

## 5. 결론 및 향후 로드맵 연계 (Conclusion & Next Milestones)

스펙 기반 하드코어 Differential Fuzzing의 도입과 실행은 단순한 단위 테스트로는 도달할 수 없는 복합적인 코어 엔진 불일치(부동소수점 절삭, B-Tree 인덱스 키 인코딩, 3VL 교환법칙, 동시성 스냅샷 레이스)를 선제적으로 적출하고 완벽히 수렴시키는 결정적 계기가 되었습니다.

차기 마일스톤인 `PERF-PARALLEL-HASH-AGG-1` 및 `PERF-VDBE-HOTPATH-EXPANSION-1` 성능 최적화 진행 시에도 본 하드코어 퍼저를 상시 회귀 오라클 게이트로 운용하여 무결성을 유지합니다.
