# Web Studio 성능 진단 & 인덱스 추천 위자드 계획 (`STUDIO_PERF_WIZARD_PLAN.ko.md`)

- **작성일**: 2026-12-18
- **대상 마일스톤**: Post-1.0 (또는 1인 개발자용 UX 확장)
- **관련 태스크**: `STUDIO-PERF-WIZARD-1`
- **목표**: 별도 APM(Datadog, New Relic)이나 사이드카 없이(`Invariant 4`), 1인 개발자가 Web Studio(`/_/`) 내 **Performance Wizard**를 통해 느린 쿼리, N+1 반복 쿼리, 누락된 인덱스를 한눈에 진단하고 **1클릭 `CREATE INDEX` 제안·적용**까지 끝낼 수 있게 한다.

---

## 1. 현황 및 재활용 기반

1. **기존 슬로우 쿼리 감지 (`pkg/engine/sqlexec.go`)**:
   - 현재 `sqlexec.go`(#L703, #L884)에서 실행 시간을 측정해 `[SLOW-QUERY]` 로그를 출력하고 있으나, 구조화된 링 버퍼나 Studio API로 노출되지는 않는다.
2. **기존 메트릭 및 실행 계획**:
   - `pkg/engine/metrics.go`: 엔진 처리량·바이패스 히트 등 메트릭 집계.
   - `pkg/planner/`: `SeqScan` vs `IndexScan` 비용 및 `EXPLAIN` 플랜 노드 정보 보유.
3. **단일 바이너리 Web Studio (`pkg/ui/dashboard.html`, `pkg/api/handlers_admin.go`)**:
   - `embed.FS`로 내장되어 있어 별도 프론트엔드 서버 없이 즉시 위자드 UI 탭 추가 가능.

---

## 2. 아키텍처 및 핵심 설계

### 2.1 유계 링 버퍼 기반 쿼리 프로파일러 (`pkg/engine/perf_profiler.go`)
- **고정 용량 링 버퍼 (`[RULE:BoundedBuffers]`)**:
  - 최근 슬로우 쿼리 원문·실행시간·반환행수·세션·타임스탬프: 최대 **256건** (`ring buffer`, 덮어쓰기)
  - 정규화 SQL 지문(Fingerprint) 통계: 최대 **512개** (LRU/상위 빈도 유지)
- **Zero-Regex SQL 정규화 (`Invariant 7`, `Invariant 12`)**:
  - `proc.NewLexer` 토크나이저를 이용해 리터럴(`123`, `'abc'`)을 `?`로 치환한 정규화 키를 생성 (정규식/`strings.Split` 금지).
  - 실행 경로 지연(< 16ms) 영향을 없애기 위해 비임계 통계 기록 또는 경량 락(`sync.Mutex` 임계 구역 최소화, `pprof` 핫패스 할당 회피) 사용.

### 2.2 N+1 반복 쿼리 감지기
- **탐지 기준**:
  - 동일 세션(또는 짧은 시간 창 예: `2s` 슬라이딩 윈도우) 내에서 **동일 정규화 지문(`SELECT ... WHERE fk = ?`)이 임계치(예: 10회 이상) 연속/반복 호출**되는 패턴 감지.
- **진단 리포트**:
  - 반복 횟수, 총 누적 소요 시간, 단일 `JOIN` 또는 `WHERE col IN (...)` 배치 쿼리로 전환 시 예상 절감 효과를 위자드 카드에 표시.

### 2.3 누락 인덱스 추천기 (Index Advisor)
- **분석 대상**:
  - 링 버퍼의 상위 슬로우 쿼리 및 빈출 쿼리를 대상으로 `planner` 플랜(`NodeSeqScan` + `FilterCond` / `SortKey`)과 `catalog` 테이블 스키마·기존 인덱스를 대조.
- **추천 규칙**:
  1. `NodeSeqScan` + `FilterCond` 내 동등(`=`) / 범위(`>`, `<`, `BETWEEN`) 조건 컬럼이 기존 선두 인덱스에 없으면 후보 추출.
  2. 이미 동일 선두 컬럼 인덱스가 존재하거나 테이블 행 수가 극소(예: `< 100`행)면 추천에서 제외(과잉 추천 방지).
  3. **즉시 실행 가능한 DDL 생성**: `CREATE INDEX idx_<tbl>_<col> ON <table>(<col>);` 및 예상 개선 근거(`SeqScan -> IndexScan`) 제공.

### 2.4 Web Studio Wizard UI & API (`pkg/api`, `pkg/ui/dashboard.html`)
- **API 엔드포인트 (`pkg/api/handlers_admin.go`)**:
  - `GET /api/admin/perf-wizard`: 슬로우 쿼리 Top N, N+1 경고 목록, 인덱스 추천 목록 반환
  - `POST /api/admin/perf-wizard/apply-index`: 추천된 `CREATE INDEX` DDL 검증 후 실행(또는 미리보기 SQL 복사)
  - `POST /api/admin/perf-wizard/reset`: 프로파일링 버퍼 초기화
- **4단계 Guided Wizard UX (`/_/`)**:
  1. **Step 1 (진단 요약)**: 현재 슬로우 쿼리 수, N+1 의심 패턴 수, 추천 인덱스 수 대시보드
  2. **Step 2 (병목 확인)**: 느린 쿼리 Top N 및 N+1 경고 상세 (`EXPLAIN` 링크 연동)
  3. **Step 3 (추천 & 미리보기)**: 생성될 `CREATE INDEX` DDL 및 기존 인덱스 중복 여부 확인
  4. **Step 4 (1클릭 적용 & 재검증)**: 인덱스 생성 실행 및 적용 결과 확인

---

## 3. 검증 계획 (TDD)

1. `pkg/engine/perf_profiler_test.go`:
   - 256건/512개 링 버퍼 상한 준수(`BoundedBuffers`) 및 `-race` 동시성 안전성 검증
   - `proc.NewLexer` 기반 SQL 지문 정규화 정확성(문자열/숫자 리터럴 치환) 검증
   - 동일 세션 연속 15회 쿼리 시 N+1 경고 발생 및 정상 배치 쿼리 미발생 확인
   - `SeqScan` 슬로우 쿼리에 대한 인덱스 추천 생성 및 이미 인덱스가 있는 경우 중복 추천 제외 확인
2. `pkg/api/` 테스트:
   - `/api/admin/perf-wizard` 조회 및 `apply-index` 실행 후 실제 인덱스 생성 및 쿼리 플랜 전환(`SeqScan -> IndexScan`) 확인
