# LionSQL `to_regclass` 함수 및 PostgreSQL `regclass` 타입 완전 지원 아키텍처 계획서 (`TO_REGCLASS_SUPPORT_PLAN.ko.md`)

> **작성 일자**: 2026-12-01  
> **상태**: 구현 완료 (Verified & Merged)  
> **관련 규칙**: `[RULE:PlanPersistence]`, `[RULE:ModularAbstraction]`, `[Invariant 7: Zero-Regex]`, `[Invariant 12: Context-Blind strings.*]`

## 1. 개요 및 배경

`pgbench`를 비롯한 PostgreSQL 클라이언트 도구(DBeaver, Metabase, Liquibase, ORM 등)는 릴레이션(테이블, 뷰, 시퀀스, 인덱스)의 존재 여부를 확인하거나 OID를 조회할 때 PostgreSQL 내장 함수 `to_regclass(relname text) -> regclass`를 빈번하게 호출합니다.

### 1.1 `to_regclass`와 `::regclass` 캐스팅의 결정적 차이
1. **명시적 캐스트 (`'tbl'::regclass`)**:
   - 대상 릴레이션이 존재하면 해당 OID 또는 릴레이션 이름을 반환.
   - 대상 릴레이션이 **존재하지 않으면** PostgreSQL은 쿼리 실패 에러(`ERROR 42P01: relation "tbl" does not exist`)를 발생시킴.
2. **함수 호출 (`to_regclass('tbl')` 또는 `pg_catalog.to_regclass('tbl')`)**:
   - 대상 릴레이션이 존재하면 해당 `regclass` 값(Wire 프로토콜 상 문자열/OID)을 반환.
   - 대상 릴레이션이 **존재하지 않으면 에러를 발생시키지 않고 안전하게 `NULL`을 반환**.
   - 사용 예: `SELECT to_regclass('pgbench_accounts') IS NOT NULL;`

현재 LionSQL에는 `'tbl'::regclass`에 대한 일부 WHERE 필터 구문 파싱(`sqlutil.ExtractRegclassCall`)만 부분적으로 구현되어 있고, 일반 표현식 및 SELECT 스칼라 함수로서의 `to_regclass(text)` 함수 및 VDBE/AST 평가기 지원이 부재한 상태입니다.

---

## 2. PostgreSQL `regclass` 및 `to_regclass` 스펙 분석

### 2.1 인자 형식 및 식별자 처리 규칙
`to_regclass(relname text)`는 다음과 같은 입력 형태를 안전하게 처리해야 합니다:
1. 단순 테이블명: `'pgbench_accounts'`, `'users'` (소문자 정규화)
2. 스키마 수식 이름: `'public.pgbench_accounts'`, `'dbo.users'`, `'pg_catalog.pg_class'`
3. 따옴표가 포함된 식별자: `'"Public"."MyTable"'`, `'"pgbench_accounts"'`
4. `NULL` 인자: `to_regclass(NULL)`은 `NULL` 반환
5. 네임스페이스 수식 함수 호출: `to_regclass(...)` 및 `pg_catalog.to_regclass(...)`

### 2.2 검색 대상 카탈로그 범위
PostgreSQL에서 `regclass`는 다음 객체들을 모두 포함합니다:
1. 일반 테이블 (`TableSchema` in `Engine` / `Catalog`)
2. 시퀀스 (`Sequence` in `Catalog.GetSequence`)
3. 가상 시스템 뷰 (`pg_catalog.*`, `sys.*`, `information_schema.*`)
4. 세션 트랜잭션 내 임시 테이블 및 DDL 변경 상태

### 2.3 반환 형식 및 Wire 프로토콜 OID
- 반환 타입: `regclass`
- PostgreSQL OID: `2205` (`REGCLASSOID`)
- Wire Format: 텍스트 모드 전송 시 대상 테이블/릴레이션의 정규화된 이름(문자열), 바이너리 모드 전송 시 4바이트 OID(uint32).
  - LionSQL의 텍스트 기반 PGWire 프로토콜에서는 릴레이션 이름 문자열(존재 시) 또는 `NULL`(미존재 시)로 반환.

---

## 3. 핵심 아키텍처 및 구현 설계

### 3.1 계층 1: `pkg/sqlutil` 모듈형 식별자 정규화 ([RULE:ModularAbstraction], [Invariant 7: Zero-Regex])
기존 `sqlutil.NormalizeSequenceName`과 유사하게, `sqlutil.NormalizeRelationName(raw string) (schema, relname string)` 함수를 구현:
- zero-regex, zero-context-blind `strings.*` ([Invariant 12: Context-Blind strings.*])
- 양 끝 따옴표 및 대괄호 제거 (`'...'`, `"..."`, `[...]`)
- 스키마 분리 (`public.accounts` ➔ `schema: "public"`, `relname: "accounts"`)

### 3.2 계층 2: 표현식 평가기 (`pkg/proc/eval.go`)
1. `evalRowFunction`:
   - 함수명이 `TO_REGCLASS` 또는 `PG_CATALOG.TO_REGCLASS`인 경우 처리.
   - 단일 인자 평가: 첫 번째 인자를 `EvalRowExpr`로 평가.
   - 인자가 `nil`이거나 `NULL`인 경우 `nil` 반환.
   - 인자 문자열 정규화 후 `row`의 카탈로그 컨텍스트 또는 글로벌 카탈로그에서 릴레이션 탐색:
     - 1순위: 세션/트랜잭션 테이블 (`s.getTable(cs, name)`)
     - 2순위: 가상 뷰 카탈로그 (`virtual.IsVirtualTable(name)`)
     - 3순위: 시퀀스 카탈로그 (`s.catalog.GetSequence(name)`)
   - 존재하면 릴레이션 이름(또는 OID 포맷) 반환, 존재하지 않으면 에러 없이 `nil`(`NULL`) 반환.

### 3.3 계층 3: VDBE 가상 머신 내장 함수 (`pkg/proc/builtins_sys.go` & `vm.go`)
- VDBE 바이트코드 엔진에서 `to_regclass`를 직접 호출할 수 있도록 Builtin Function 등록.
- SQL 쿼리 내 `SELECT to_regclass('pgbench_accounts');`, `SELECT * FROM ... WHERE to_regclass(col) IS NOT NULL;` 완벽 지원.

### 3.4 계층 4: 스칼라 서브쿼리 및 SELECT 라우터 (`pkg/engine/sqlexec_select.go`)
- `evalScalarExprCore`에서 `TO_REGCLASS(...)` 및 `PG_CATALOG.TO_REGCLASS(...)` 직접 단축 평가 지원.
- `cs *ClientSession`의 활성 카탈로그 및 트랜잭션 테이블을 온전히 참조하여 즉각적인 응답 반환.

### 3.5 계층 5: Wire 프로토콜 OID 매핑 (`pkg/wire/server.go`)
- `resolveColumnOIDs` 및 `typeToPgOID`에 OID `2205` (`regclass`) 추가.
- 컬럼명이 `to_regclass`이거나 타입이 `regclass`인 경우 OID `2205`를 전달하여 pgbench 및 PostgreSQL 드라이버와의 100% 호환성 보장.

---

## 4. 단계별 실행 계획

| 단계 | 작업 내용 | 검증 기준 |
|:---|:---|:---|
| **Step 1** | `pkg/sqlutil`에 `NormalizeRelationName` 및 `ExtractToRegclassArg` 추가 | 단위 테스트 `pkg/sqlutil/predicate_test.go` PASS |
| **Step 2** | `pkg/proc/eval.go` 및 `builtins_sys.go`에 `to_regclass` 함수 등록 | AST/VDBE 함수 호출 단위 테스트 PASS |
| **Step 3** | `pkg/engine/sqlexec_select.go`에 `to_regclass` 스칼라 평가기 연결 및 OID 2205 등록 | `SELECT to_regclass('foo')` -> `NULL`, `to_regclass('existing')` -> string |
| **Step 4** | 회귀 테스트 `pkg/engine/regclass_test.go` 작성 | 단순/수식/따옴표/미존재 4가지 케이스 100% PASS |
| **Step 5** | `pgbench -i` 및 실제 CLI 연동 확인 | pgbench 초기화 쿼리 통과 확인 |
| **Step 6** | 3단계 파이프라인 (Build ➔ Test ➔ Commit) 준수 및 완료 커밋 | 0 race, 100% PASS |

---

## 5. 엔지니어링 준수 사항 (Golden Rules)
- **[RULE:PlanPersistence]**: 본 계획서를 `notes/TO_REGCLASS_SUPPORT_PLAN.ko.md`에 물리 파일로 영구 보존.
- **[RULE:RadicalKISS]**: 복잡한 별도 계층 없이 `pkg/sqlutil` 정규화와 기존 카탈로그 룩업 함수를 재사용하여 단순성 극대화.
- **[Invariant 7: Zero-Regex]**: 문자열 인자 파싱 시 정규식 사용 절대 금지.
- **[Invariant 12: Context-Blind strings.*]**: SQL 구문 분석 시 deterministic한 토크나이저 활용.
- **[RULE:PipelineVerification]**: `go test -v -race ./...` 무결성 검증 후 커밋.
