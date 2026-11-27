# Spec-Driven Extreme Hardcore Fuzzing Architecture & Overhaul Plan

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
