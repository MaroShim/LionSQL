# LionSQL Full-Text Search (FTS) 단계별 고도화 계획

## 1. 배경 및 목적
LionSQL은 외부 검색 데몬(Elasticsearch, Meilisearch 등) 없이 단일 바이너리 내장 아키텍처([GEMINI.md](file:///Users/maro/Projects/SQLion/GEMINI.md) Invariant 4)를 유지하면서 PostgreSQL 호환 Full-Text Search(`tsvector`, `tsquery`, `@@`, `ts_rank`, `ts_headline`)를 지원한다.

본 문서는 현재 순수 Go 기반 FTS 구현([pkg/sqlutil/fts.go](file:///Users/maro/Projects/SQLion/pkg/sqlutil/fts.go), [pkg/proc/builtins_fts.go](file:///Users/maro/Projects/SQLion/pkg/proc/builtins_fts.go))의 CPU/메모리 할당 병목, $O(N)$ 스캔 한계, 언어 품질 한계를 3단계로 나누어 단계적으로 해결하기 위한 로드맵을 정의한다.

---

## 2. 아키텍처 현황 및 기준 성능

### 2.1 초기 구현(Baseline)의 한계
- **문자열 재파싱 및 힙 할당**: 행마다 `parseTSVector`로 `map[string][]tsPos`를 생성하고 `tokenizeTSQuery`를 반복 실행해 `TSMatch` 20단어 기준 101 allocs/op(4,312 B/op)가 발생함.
- **$O(N)$ 순차 스캔**: 전용 역인덱스 없이 필터 평가 단계에서 전체 대상 행을 순회하며 `TSMatch`를 호출함.
- **단순 토큰화 및 근접 연산 미지원**: Unicode 문자/숫자 분리 + 소문자화 + `:*` 접두사 매칭만 지원하며, 어간 추출(Stemming), 한국어 조사 분리, `<->` 구문 거리 검증이 미구현 상태임.

### 2.2 단계별 목표 요약
| 단계 | 핵심 목표 | 대상 규모 / 효과 | 상태 |
| :--- | :--- | :--- | :--- |
| **1단계 (1a)** | `tsquery` 사전 컴파일 캐시 + 제로 할당 스트리밍 스캐너 | 중소 규모(수천~수만 건), 행당 CPU/GC 비용 5~10배 절감 | **완료** |
| **1단계 (1b)** | `ToTSVector`/`TSHeadline` 할당 절감 및 `@@` + `ts_rank` 중복 평가 제거 | 대량 입력 및 랭킹 쿼리 CPU/GC 추가 절감 | **1.0 이후 검토** |
| **2단계** | 기존 B+Tree 기반 경량 역인덱스 (`USING GIN`) | 대규모(수십만~수백만 건), $O(\log N + K)$ 인덱스 조회 | **1.0 이후 검토** |
| **3단계** | 다국어 토큰화(어간 추출·한국어 2-gram) 및 `<->` 위치 근접 매칭 | 검색 재현율(Recall) 및 구문 정확도 향상 | **1.0 이후 검토** |

---

## 3. 단계별 상세 계획

### 1단계: 파싱 제거 및 제로 할당(Zero-Alloc) 평가 최적화

#### 1a. `TSMatch` / `TSRank` 스트리밍 최적화 (완료)
- **구현 내용**:
  - `compileTSQuery`: `tsqStr`을 불변 AST(`tsqNode`)와 중복 제거된 검색어 배열(`terms []tsqTermSpec`)로 1회 컴파일하고, 최대 512개 상한(`maxTSQCacheSize`, `[RULE:BoundedBuffers]`)의 `tsqCache`(`sync.RWMutex`)에 캐싱.
  - `evalTSVector`, `parsePosSpecScore`: `map` 할당 없이 `tsvStr`을 1패스 바이트 스캔하며 `cq.terms`와 직접 대조. 검색어 16개 이하 쿼리는 스택 버퍼(`[16]bool`, `[16]float64`)만 사용.
- **실측 성능 개선 (`testing.Benchmark`, `pkg/sqlutil`)**:
  - `TSMatch` (20단어): `3,792 ns/op` (4,312 B, 101 allocs) ➔ **`370 ns/op` (0 B, 0 allocs)** — **10.2배**
  - `TSMatch` (400단어): `19,835 ns/op` (37,880 B, 205 allocs) ➔ **`3,669 ns/op` (0 B, 0 allocs)** — **5.4배**
  - `TSRank` (20단어): `3,777 ns/op` (4,312 B, 101 allocs) ➔ **`369 ns/op` (0 B, 0 allocs)** — **10.2배**

#### 1b. 잔여 핫패스 할당 제거 (후속 과제)
- **`ToTSVector` 할당 최소화**: `ToTSVector`는 현재 20단어 기준 `4,571 ns/op` (`4,112 B/op`, `79 allocs/op`)가 소요됨. ASCII 패스트패스 및 버퍼 재사용으로 대량 `INSERT`/`UPDATE` 트리거 부하 경감.
- **`TSHeadline` 최적화**: `strings.Fields` 기반 전체 문서 슬라이스 할당(`1,637 ns/op`, `31 allocs/op`)을 스트리밍 윈도우 스캔으로 경량화.
- **동일 쿼리 내 `WHERE tsv @@ q` + `ORDER BY ts_rank(tsv, q)` 중복 평가 제거**: 실행기 컨텍스트에서 행 단위 매칭/랭크 결과를 1회 평가로 공유.

---

### 2단계: 기존 B+Tree 기반 경량 역인덱스 (`USING GIN` 에뮬레이션)

수십만 건 이상의 문서에서 $O(N)$ 스캔을 제거하기 위해 외부 엔진 없이 LionSQL의 기존 보조 인덱스 인프라(`_idx_<PhysicalTableName>.wt`, [GEMINI.md](file:///Users/maro/Projects/SQLion/GEMINI.md) Invariant 15) 위에 역인덱스를 구현한다.
> 참고: JSON 인덱싱에서도 동일한 쓰기 증폭 및 B+Tree 정렬 키 정합성 사유로 `USING gin (data)`를 1.0 이후 과제로 보류하고 표현식 B+Tree 인덱스를 채택했다([JSON_INDEXING_GUIDE.md](../doc/JSON_INDEXING_GUIDE.md)).

#### 2.1 DDL 및 카탈로그 확장
- `CREATE INDEX <idx> ON <table> USING GIN (<tsv_col>)` 구문 파싱 및 `IndexSchema`에 인덱스 타입(`btree` / `gin`) 메타데이터 추가.
- 물리 저장소는 기존과 동일하게 테이블당 단일 `_idx_<Table>.wt` (`key_format=u, value_format=u`) 파일에 prefix 네임스페이스로 멀티플렉싱.

#### 2.2 역인덱스 B+Tree 키/값 레이아웃 및 트랜잭션 패리티
- **키 구조**: `<lower(IndexName)>\x00 + lexeme + "\x00" + pk`
- **값 구조**: 가중치 비트마스크 또는 빈 값(위치 정보가 필요 없으면 빈 값 유지로 공간 최소화).
- **단일 트랜잭션 정합성**: `INSERT`, `UPDATE`, `DELETE` 시 기존 `tsvector`와 신규 `tsvector`의 lexeme 차분(diff)만 계산하여 동일 `WT_SESSION` 트랜잭션 내에서 역인덱스 엔트리를 삽입/삭제. 롤백 및 WAL 크래시 복구 자동 보장.

#### 2.3 실행기 및 CBO 플래너 연동
- `WHERE tsv @@ q` 조건 감지 시:
  - 단일 단어 또는 `:*` 접두사 검색: B+Tree `search_near` 범위 스캔으로 $O(\log N + K)$ 만에 후보 PK 집합 추출.
  - `&` (AND), `|` (OR): PK 집합 교집합/합집합 연산 수행.
  - `!` (NOT) 및 `ts_rank`: 최종 후보 PK 행에 대해서만 1단계 `evalTSVector`로 정밀 필터링 및 랭킹 계산.
- GIN 인덱스가 없거나 부정(`!term`) 단독 쿼리인 경우 1단계 스트리밍 스캔 경로로 자동 폴백.

#### 2.4 리스크 및 고려사항
- **쓰기 증폭 (Write Amplification)**: 문서당 고유 단어 수 $W$에 비례해 인덱스 키가 생성되므로, 대량 적재 시 배치 처리 및 `tsvector` 차분 업데이트(`UPDATE` 시 변경된 단어만 갱신) 필수.

---

### 3단계: 검색 품질(어간 추출·한국어 N-gram) 및 위치 근접 연산

#### 3.1 언어별 토크나이저 분기 (`regconfig` 활용)
- `TO_TSVECTOR(config, text)` / `TO_TSQUERY(config, query)`의 첫 번째 인자(`'english'`, `'korean'`, `'simple'`)를 버리지 않고 실제 토크나이저 전략 분기에 연결:
  - **`'simple'`**: 현재의 Unicode 문자/숫자 분리 + 소문자화 유지.
  - **`'english'`**: 순수 Go 경량 Porter/Snowball Stemmer 및 불용어(stopword) 필터 적용(`running` ➔ `run`).
  - **`'korean'`**: 공백/조사 결합어로 인한 누락을 줄이기 위해 한글 음절 대상 **2-gram (바이그램)** 토큰화 옵션 제공(예: `데이터베이스` ➔ `데이`, `이터`, `터베`, `베이`, `이스`).

#### 3.2 구문 근접 연산 (`<->`, `<N>`) 위치 검증
- 현재 `<->` 토큰(`tsqPhrase`)은 `tsqNodeAnd`로 처리되어 순서·거리 제약 없이 두 단어가 모두 존재하면 매칭됨.
- `evalTSVector` 또는 2단계 역인덱스 후처리에서 매칭된 단어의 위치 목록(`tsPos.pos`)을 비교해 `pos(B) - pos(A) == N` (`<->`는 $N=1$) 조건을 정확히 검증하도록 확장.

---

## 4. 검증 기준 (완료 조건)
모든 단계 구현 시 아래 파이프라인을 필수 통과해야 한다([RULE:PipelineVerification]):
1. **빌드**: `go build -buildvcs=false -o bin/lionsql ./cmd/lionsql`
2. **단위·동시성 테스트**: `go test -v -race ./pkg/sqlutil ./pkg/proc/... ./pkg/execution ./pkg/storage/...`
3. **성능 게이트**: `testing.Benchmark` 및 `testing.AllocsPerRun`으로 할당량·처리량 회귀 없음 검증
4. **실전 앱 회귀 테스트**: `TestDocmost_`, `TestOutline_` 및 라이브 앱 검색 E2E 통과
