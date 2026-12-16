# LionSQL ➔ DuckDB 초고속 실시간 Arrow CDC 스트리밍 연동 계획서 (Arrow Stream HTAP)

> **문서 식별자**: `notes/LION_DUCKDB_ARROW_CDC_STREAMING_PLAN.ko.md`  
> **관련 ADR**: [`doc/ADR.md`](../doc/ADR.md) (ADR-024), [`doc/SPEC_OUT_DECISIONS.ko.md`](../doc/SPEC_OUT_DECISIONS.ko.md) (#4)  
> **관련 가이드**: [`doc/CDC_DUCKDB_INTEGRATION.ko.md`](../doc/CDC_DUCKDB_INTEGRATION.ko.md)  
> **관련 계획**: [`notes/UNIFIED_HTAP_ALL_IN_ONE_SOLUTION_PLAN.ko.md`](UNIFIED_HTAP_ALL_IN_ONE_SOLUTION_PLAN.ko.md) (Phase 2~5 올인원 HTAP 래퍼 — 본 계획과 독립 분리)  
> **작성일**: 2026-11-25 | **상태**: In Progress (Phase 1 독립 착수 — Phase 2~5와 분리)

---

## 1. 개요 (Overview)

본 계획서는 LionSQL의 인메모리 OCC 코어 트랜잭션(OLTP) 처리량과 안정성을 100% 보존하면서, 외부 분석 엔진(DuckDB, Pandas, Polars)에서 서브밀리초 단위로 컬럼형 벡터 분석(OLAP)을 수행할 수 있도록 지원하는 **실시간 Apache Arrow IPC CDC 스트리밍 아키텍처(Phase 1 독립 스코프)**를 규정합니다.

> [!IMPORTANT] 스코프 분리 원칙 (`[RULE:RadicalKISS]`)
> 본 문서는 **Phase 1 (Arrow CDC 스트리밍 파이프)**만을 독립 목표로 합니다. DuckDB를 LionSQL 내부로 숨겨 자동 실행·단일 포트 라우팅·LSN 배리어·웹 대시보드까지 통합하는 작업(Phase 2~5)은 [`notes/UNIFIED_HTAP_ALL_IN_ONE_SOLUTION_PLAN.ko.md`](UNIFIED_HTAP_ALL_IN_ONE_SOLUTION_PLAN.ko.md)로 분리되어 있으며, 본 계획 완료 후 DuckDB는 외부 독립 프로세스/스크립트로 즉시 연동 가능합니다.

> [!NOTE] 아키텍처 경계
> 본 연동은 POSIX 공유 메모리(`/dev/shm`)를 배제하고, LionSQL의 표준 비결합 CDC 스트리밍 채널(`GET /api/cdc/stream`) 위에서 **페이로드 인코딩을 JSON에서 Apache Arrow RecordBatch IPC 바이너리로 최적화**하여 플랫폼 독립성(`[RULE:HermeticParity]`)과 무의존 단일 정적 바이너리(`[RULE:StaticBinary]`)를 완벽히 준수합니다.

```mermaid
flowchart LR
    LionSQL[LionSQL OCC 커널] -->|트랜잭션 커밋 WAL| CDC["pkg/cdc (Arrow RecordBatch)"]
    CDC -->|HTTP / UDS Stream| Worker["duckdb_arrow_worker.py"]
    Worker -->|duckdb.from_arrow Zero-Copy| DuckDB[(DuckDB In-Memory)]
```

---

## 2. 핵심 목표 및 성능 KPI

1. **전송 지연 시간 (Replication Lag)**: 기존 JSON CDC의 `10ms ~ 30ms` ➔ **`0.5ms ~ 1ms`** (서브밀리초 대폭 단축).
2. **최대 처리량 (Throughput)**: 기존 `50,000 ~ 100,000 rows/sec` ➔ **`2,000,000 ~ 3,000,000 rows/sec`** (30배 폭증).
3. **DuckDB 섭취 부하 제로-카피화**: DuckDB 측의 JSON 문자열 파싱, 딕셔너리 객체 생성, SQL 파싱 비용을 100% 제거하고 DuckDB 내부 C++ 벡터 레지스터에 즉시 매핑.
4. **완벽한 하위 호환성 유지**:
   - `GET /api/cdc/stream?table=orders` ➔ 기존 JSON NDJSON 유지 (호환성 100%).
   - `GET /api/cdc/stream?table=orders&format=arrow` ➔ 고성능 Apache Arrow IPC Stream 활성화.
5. **무의존성 단일 정적 바이너리 불변성 (`[RULE:StaticBinary]`)**: CGo 및 외부 C++ 컴파일러 의존성 없이 순수 Go 구현(`apache/arrow/go`)으로 빌드.

---

## 3. 세부 아키텍처 설계

### 3.1 LionSQL 측 Arrow RecordBatch 생성기 (`pkg/cdc/arrow_codec.go`)
- LionSQL은 커밋된 WAL 레코드를 1,024건(`DefaultArrowBatchSize`) 또는 5ms 타임아웃 단위의 `RecordBatch`로 마이크로 배치화합니다.
- **CDC 메타 컬럼 (앞단 4개 고정 필드)** + **테이블 가시 컬럼(`Hidden == false`, `Nullable: true`)**:
  - `_lsn`: `Int64` (non-null)
  - `_ts`: `Timestamp_us` (non-null)
  - `_op`: `Uint8` (non-null, `INSERT=1`, `UPDATE=2`, `DELETE=3`, `SNAPSHOT=4`, `DDL=5`)
  - `_key`: `String` (nullable, PK 문자열)
- `storage.DataType`을 Arrow Type으로 1:1 직접 매핑 (`StorageTypeToArrowType`):
  - `storage.TypeInt` ➔ `arrow.PrimitiveTypes.Int64`
  - `storage.TypeFloat` ➔ `arrow.PrimitiveTypes.Float64`
  - `storage.TypeReal` ➔ `arrow.PrimitiveTypes.Float32`
  - `storage.TypeBool` ➔ `arrow.FixedWidthTypes.Boolean`
  - `storage.TypeDateTime` ➔ `arrow.FixedWidthTypes.Timestamp_us`
  - `storage.TypeDate` ➔ `arrow.FixedWidthTypes.Date32`
  - `storage.TypeTime` ➔ `arrow.FixedWidthTypes.Time64us`
  - `storage.TypeBinary` ➔ `arrow.BinaryTypes.Binary`
  - `storage.TypeVarChar` / `TypeUUID` / `TypeJSON` / `TypeDecimal` ➔ `arrow.BinaryTypes.String`
- 순수 Go 구현(`github.com/apache/arrow-go/v18`) 및 `array.RecordBuilder` + `Reserve` 재사용으로 CGo 제로(`CGO_ENABLED=0`) 및 저할당 인코딩을 달성합니다.

### 3.2 HTTP/UDS 스트리밍 인터페이스 확장 (`pkg/cdc/streamer.go`)
- **Content-Type**: `application/vnd.apache.arrow.stream`
- **협상 및 스키마 확정**:
  - 클라이언트가 `Accept: application/vnd.apache.arrow.stream` 헤더 또는 `format=arrow` 파라미터를 요청하면 Arrow IPC 바이너리 스트림을 활성화합니다.
  - Arrow IPC 스트림은 시작 시 단일 테이블의 `arrow.Schema`가 확정되어야 하므로 `table=<name>` 파라미터가 필수입니다(누락 시 `400 Bad Request`, 미존재 테이블 시 `404 Not Found`). `Streamer`는 `SnapshotGenerator`의 스토리지 엔진에서 `GetTable(tableName)`으로 스키마를 조회합니다.
- **배치 플러시 및 Keep-Alive**:
  - 초기 스냅샷(`SNAPSHOT`)과 실시간 변경분(`INSERT`, `UPDATE`, `DELETE`)을 단일 `ArrowStreamWriter` (`ipc.NewWriter`)로 체이닝하며, `1,024건` 또는 `5ms` 타임아웃 중 먼저 도달하는 조건으로 마이크로 배치를 플러시합니다.
  - 바이너리 IPC 스트림 손상을 방지하기 위해 Arrow 모드에서는 기존 NDJSON/SSE의 15초 텍스트/JSON `ping`을 전송하지 않습니다.

### 3.3 DuckDB 연동 파이썬/Go 워커 (`scripts/duckdb_arrow_worker.py`)
파이썬의 `pyarrow` 및 `duckdb` 네이티브 C 바인딩을 사용하면 코드가 10줄 내외로 극단적으로 단순해집니다:

```python
import duckdb
import pyarrow.ipc as ipc
import urllib.request

# 1. DuckDB 인메모리 연결
con = duckdb.connect("analytics.duckdb")

# 2. LionSQL의 Arrow CDC 스트림 열기
url = "http://127.0.0.1:8090/api/cdc/stream?table=orders&format=arrow"
stream_response = urllib.request.urlopen(url)

# 3. Apache Arrow IPC 리더 연결 (Zero-Copy)
reader = ipc.open_stream(stream_response)

# 4. DuckDB가 Arrow 스트림을 직접 스캔하여 실시간 뷰 생성
con.register("orders_stream", reader)

# 5. 초당 수억 행의 벡터화 집계 쿼리 실행
con.execute("""
    CREATE OR REPLACE TABLE orders_live AS 
    SELECT * FROM orders_stream;
""")
```

---

## 4. 단계별 실행 계획 (Phase Roadmap)

### Phase 1: Arrow Schema 매핑 및 RecordBuilder 엔진 구축 (`pkg/cdc`)
- [x] `github.com/apache/arrow-go/v18` (순수 Go Arrow 라이브러리) 임포트 및 CGo 제로 검증.
- [x] LionSQL `storage.TableSchema` ➔ `arrow.Schema` 자동 변환 매퍼 구현 (`pkg/cdc/arrow_codec.go`).
- [x] `ArrowBatchEncoder` (`array.RecordBuilder` + `Reserve`) 및 `ArrowStreamWriter` (`ipc.Writer`) 작성 및 라운드트립 단위 테스트 통과 (`pkg/cdc/arrow_codec_test.go`).

### Phase 2: CDC 스트리밍 HTTP 엔드포인트 Arrow 바이너리 프로토콜 연동
- [x] `pkg/cdc/streamer.go`: `format=arrow` 및 `Accept: application/vnd.apache.arrow.stream` 협상 로직 구현.
- [x] 초기 베이스라인 스냅샷(`op="SNAPSHOT"`) 및 실시간 변경분(`INSERT`, `UPDATE`, `DELETE`)을 단일 Arrow IPC 스트림으로 방출하는 IPC Writer 체이닝 (`1,024건` / `5ms` 마이크로 배치 플러시).
- [x] 네트워크 단절 및 클라이언트 종료 시 리소스 누수 없는 `Close()` 보장 (`[RULE:HandleHygiene]`, `pkg/cdc/arrow_streamer_test.go` 검증).

### Phase 3: DuckDB 레퍼런스 워커 및 E2E 실시간 정합성 테스트
- [x] `scripts/duckdb_arrow_worker.py`: Arrow 스키마 기반 동적 테이블 생성, 멱등적 Upsert/Delete, LSN 체크포인트, 지수 백오프 자동 재연결 및 `--http-port` 조회 서버 구현.
- [x] `test/e2e/duckdb_arrow_htap_test.go`:
  1. LionSQL OCC에 100,000건의 트랜잭션 동시 커밋 (`267.7ms`).
  2. DuckDB에서 `SELECT COUNT(*), SUM(amount)` 집계 결과 100% 일치 계측 (`INGESTED=100000, DUCKDB_COUNT=100000, DUCKDB_SUM=1000000.00`, 전체 E2E `686.1ms`, `dropped=0`).

### Phase 4: 성능 벤치마크 및 지연 시간 프로파일링
- [x] 기존 JSON CDC 스트림 vs 신규 Arrow IPC 스트림 처리량 및 메모리 할당 비교 측정 (`pkg/cdc/arrow_bench_test.go`: 속도 7.6배 향상 `1.30ms -> 0.17ms`, 할당 13.1배 감소 `15,372 -> 1,170 allocs/op`).
- [x] `doc/CDC_DUCKDB_INTEGRATION.ko.md` 공식 가이드 문서 갱신 완료.

---

## 5. 리스크 및 완화 전략

| 리스크 요인 | 완화 전략 |
| :--- | :--- |
| **외부 의존성으로 인한 바이너리 비대화** | Go Arrow 모듈 중 `arrow/ipc` 및 기본 `array` 패키지만 선별 링크하여 단일 정적 바이너리 크기 증가를 3~5MB 이내로 억제 (`[RULE:RadicalKISS]`). |
| **UPDATE / DELETE 반영 복잡도** | DuckDB 측에서 `_op` (`INSERT=1`, `UPDATE=2`, `DELETE=3`, `SNAPSHOT=4`, `DDL=5`) 메타 컬럼을 포함한 Arrow 배치로 수신한 후, DuckDB의 `MERGE INTO` 또는 메모리 뷰 필터링으로 정합성 유지. |
| **메모리 버퍼링 오버헤드** | 이벤트 1건마다 Arrow 배치를 만들면 헤더 오버헤드가 커지므로, 1,024건 또는 5ms 타임아웃 중 먼저 도달하는 조건으로 마이크로 배치 플러시. |
