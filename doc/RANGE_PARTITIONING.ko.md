# ClickHouse 스타일 자동 롤링 범위 파티셔닝 및 O(1) 고속 파티션 삭제

> - **작성일**: 2026-10-24
> - **최종 수정일**: 2026-12-10
> - [English Version](RANGE_PARTITIONING.md)

이 문서는 LionSQL의 **ClickHouse 스타일 자동 롤링 범위 파티셔닝(Auto Rolling Range Partitioning)** 아키텍처, DDL 문법, 생명주기 관리, 비용 기반 옵티마이저(CBO) 파티션 프루닝(Pruning), 스토리지 엔진 동작 원리 및 PostgreSQL 호환 구문 매핑을 설명합니다.

---

## 1. 설계 배경 및 아키텍처 철학

전통적인 관계형 데이터베이스의 파티셔닝(예: PostgreSQL 선언적 파티션 또는 Oracle 파티션 테이블)은 운영상 상당한 관리 부담을 동반합니다.
- 관리자가 사전에 자식 테이블이나 파티션 스킴을 일일이 생성해야 합니다(예: `CREATE TABLE logs_2026_10 PARTITION OF logs FOR VALUES FROM ('2026-10-01') TO ('2026-11-01')`).
- 미리 만들어 둔 파티션 범위를 벗어나는 타임스탬프가 들어오면, 별도의 트리거나 외부 크론 작업이 미래 파티션을 미리 만들어 두지 않는 한 런타임 오류로 실패합니다.
- 과거 데이터를 `DELETE FROM table WHERE date < ...`로 정리하면 대량의 트랜잭션 로그, 언두(Undo) 유지 비용, 락 경합, Vacuum 부하가 발생합니다.

### LionSQL / ClickHouse 모델
LionSQL은 **ClickHouse 스타일 동적 파티션 모델**을 채택해 이러한 운영 부담을 제거합니다.
1. **무관리 자동 롤링(Zero-Management Auto Rolling)**: `CREATE TABLE ... PARTITION BY <expr>` 한 번으로 파티셔닝 전략을 선언하면, 입력되는 날짜나 범주 값에 따라 파티션(`202608`, `202609`, `202610` 등)이 **실시간으로 자동 생성**됩니다.
2. **$O(1)$ 고속 파티션 삭제**: `ALTER TABLE <table_name> DROP PARTITION '<partition_id>'`로 만료된 월별/일별 파티션을 상수 시간($O(1)$)에 가깝게 즉시 폐기해 전체 테이블 락이나 대량 `DELETE` 오버헤드 없이 저장 공간을 회수합니다.
3. **투명한 CBO 파티션 프루닝**: 쿼리 플래너가 `WHERE` 절의 파티션 키 조건(`=`, `<`, `>`, `<=`, `>=`, `BETWEEN`, `IN`)을 분석해 일치하지 않는 파티션을 스캔 파이프라인에서 제외합니다.
4. **이중 스토리지 엔진 및 WAL 내구성**: 인메모리 OCC 엔진(`memengine`)과 디스크 B+Tree MVCC 엔진(`wiredtiger`) 양쪽에서 동일하게 동작하며, `OpDropPartition` / `OpAlterTable` WAL 기록으로 재시작 및 시점 복구(PITR) 시에도 정합성을 유지합니다.

---

## 2. DDL 문법 명세

### 2.1. 파티션 테이블 생성 (`PARTITION BY`)

```sql
CREATE TABLE [schema_name.]table_name (
    column_name data_type [column_constraints],
    ...
    [PRIMARY KEY (pk_col1, ...)]
) PARTITION BY partition_expression;
```

#### 지원 파티션 함수 및 표현식

| 함수 / 표현식 | 대상 컬럼 타입 | 파티션 ID 형식 | 출력 예시 | 권장 용도 |
| :--- | :--- | :--- | :--- | :--- |
| **`toYYYYMM(col)`** 또는 **`MONTH(col)`** | `DATETIME`, `DATE`, `VARCHAR` | `YYYYMM` (6자리) | `202610` | 월별 감사 로그, 원장, 주문 이력 |
| **`toYYYYMMDD(col)`** 또는 **`DAY(col)`** | `DATETIME`, `DATE`, `VARCHAR` | `YYYYMMDD` (8자리) | `20261024` | 대용량 일별 웹 트래픽, API 텔레메트리, IoT |
| **`toYYYY(col)`** 또는 **`YEAR(col)`** | `DATETIME`, `DATE`, `VARCHAR` | `YYYY` (4자리) | `2026` | 연간 법적 보관 데이터, 세무 이력 |
| **`<column_name>`** | `VARCHAR`, `INT`, `BIGINT` | 컬럼 문자열 원문 | `KR`, `US`, `1001` | 멀티테넌트 ID, 리전별 분리 |

#### 문법 예시

```sql
-- 1. DATETIME 컬럼 기준 월별 파티셔닝
CREATE TABLE audit_logs (
    id INT PRIMARY KEY,
    created_at DATETIME,
    user_id VARCHAR(50),
    action VARCHAR(100)
) PARTITION BY toYYYYMM(created_at);

-- 2. DATE 컬럼 기준 일별 파티셔닝
CREATE TABLE web_metrics (
    id INT PRIMARY KEY,
    event_date DATE,
    endpoint VARCHAR(100),
    latency_ms INT
) PARTITION BY DAY(event_date);

-- 3. 문자열 컬럼 기준 범주형 파티셔닝
CREATE TABLE regional_inventory (
    item_id INT PRIMARY KEY,
    region VARCHAR(10),
    stock INT
) PARTITION BY region;
```

> [!NOTE]
> `PARTITION BY`에 지정한 컬럼은 반드시 테이블 정의에 존재해야 하며, 존재하지 않으면 `partition column "<col>" not found in table schema` 오류로 거부됩니다.

### 2.2. 기존 테이블 파티션 전환 (`ALTER TABLE ... PARTITION BY`)

기존 비파티션 테이블을 새 테이블 생성이나 데이터 복사 없이 파티션 테이블로 전환할 수 있습니다.

```sql
ALTER TABLE table_name PARTITION BY partition_expression;
```

**예시:**
```sql
ALTER TABLE audit_logs PARTITION BY toYYYYMM(created_at);
```

- **허용 전환 범위**: **비파티션 테이블 → 파티션 테이블** 전환만 허용합니다. 이미 파티셔닝된 테이블에 `ALTER TABLE ... PARTITION BY`를 실행하면 모호한 재파티셔닝 상태를 막기 위해 오류로 거부됩니다.
- **검증**: 대상 컬럼이 스키마에 존재해야 하며 지원 표현식(`toYYYYMM`, `MONTH`, `toYYYYMMDD`, `DAY`, `toYYYY`, `YEAR`, `<column_name>`, 또는 호환 `RANGE`/`LIST`)이어야 합니다.
- **엔진별 동작**:
  - **WiredTiger**: 기존 B+Tree 레코드를 이동하지 않고 카탈로그 메타데이터(`catalog.json` + WAL `OpAlterTable`)를 즉시 갱신합니다(단, 기존 데이터의 고유 파티션 수가 1,024개를 넘으면 `ErrTooManyPartitions`로 차단).
  - **MemEngine**: 테이블 락 하에 기존 행을 1회 스캔해 `TableData.Partitions`를 채우고 크래시 복구용 `OpAlterTable`을 WAL에 기록합니다(1,024개 초과 시 롤백).

---

## 3. 동적 파티션 생성 및 데이터 적재

일반 `INSERT` 또는 `COPY` 실행 시 LionSQL은 각 행의 파티션 키를 동적으로 계산합니다.

```sql
INSERT INTO audit_logs (id, created_at, user_id, action) VALUES 
    (1, '2026-08-15 10:00:00', 'alice', 'login'),
    (2, '2026-09-01 12:30:00', 'bob',   'create_order'),
    (3, '2026-09-28 23:59:59', 'carol', 'payment'),
    (4, '2026-10-01 00:00:00', 'dave',  'view_item'),
    (5, '2026-10-15 14:30:00', 'erin',  'refund');
```

- 1번 행은 **`202608`** 파티션으로 자동 라우팅됩니다.
- 2·3번 행은 **`202609`** 파티션으로 라우팅됩니다.
- 4·5번 행은 **`202610`** 파티션으로 라우팅됩니다.

사전 파티션 생성이나 별도 관리 스크립트가 필요하지 않습니다.

---

## 4. 파티션 조회 및 시스템 뷰

### 4.1. `SHOW PARTITIONS` 명령
테이블의 활성 파티션과 각 파티션의 행 수를 조회합니다.

```sql
SHOW PARTITIONS audit_logs;
-- 또는
SHOW PARTITIONS FROM audit_logs;
```

**결과:**
```
+------------+-----------+-----------+
| table_name | partition | row_count |
+------------+-----------+-----------+
| audit_logs | 202608    | 1         |
| audit_logs | 202609    | 2         |
| audit_logs | 202610    | 2         |
+------------+-----------+-----------+
```

### 4.2. 가상 시스템 뷰 (`system.partitions` / `sys.partitions`)
표준 `SELECT` 쿼리로도 파티션 목록을 조회할 수 있습니다.

```sql
SELECT table_name, partition, row_count
FROM system.partitions
WHERE table_name = 'audit_logs'
ORDER BY partition DESC;
```

---

## 5. 비용 기반 옵티마이저(CBO) 파티션 프루닝

LionSQL CBO는 전용 파티션 프루닝 분석(`pkg/planner/pruning.go`)을 포함합니다. 쿼리 플래닝 단계에서 파티션 키 조건을 분석해 조건을 만족할 수 있는 파티션 부분집합만 추려냅니다.

### 5.1. 지원 프루닝 조건

1. **동등 조건 (`=`)**:
   - `WHERE created_at = '2026-10-15 14:30:00'` → `[202610]`만 스캔
2. **범위 조건 (`<`, `<=`, `>`, `>=`)**:
   - `WHERE created_at >= '2026-09-01' AND created_at < '2026-10-01'` → `[202609]`만 스캔
3. **BETWEEN 조건**:
   - `WHERE created_at BETWEEN '2026-08-01' AND '2026-09-30'` → `[202608, 202609]`만 스캔
4. **IN 목록 조건**:
   - `WHERE created_at IN ('2026-08-15', '2026-10-01')` → `[202608, 202610]`만 스캔

조건에 맞지 않는 파티션은 스캔과 버퍼 비교를 아예 건너뛰므로 대용량 테이블에서 I/O와 지연을 크게 줄일 수 있습니다.

### 5.2. 실행 계획 확인 (`EXPLAIN`)

#### 텍스트 형식:
```sql
EXPLAIN SELECT * FROM audit_logs 
WHERE created_at >= '2026-10-01' AND created_at < '2026-11-01';
```

**출력:**
```
Seq Scan on audit_logs (Partitions: [202610]) (Filter: created_at >= '2026-10-01' AND created_at < '2026-11-01')
```

#### JSON 형식 (DBeaver, DataGrip, pgAdmin 등):
```sql
EXPLAIN (FORMAT JSON) SELECT * FROM audit_logs 
WHERE created_at >= '2026-10-01' AND created_at < '2026-11-01';
```

**JSON 출력:**
```json
[
  {
    "Plan": {
      "Node Type": "Seq Scan",
      "Relation Name": "audit_logs",
      "Partitions": [
        "202610"
      ],
      "Filter": "created_at >= '2026-10-01' AND created_at < '2026-11-01'"
    }
  }
]
```

---

## 6. O(1) 고속 파티션 삭제 (`DROP PARTITION`)

보관 기간이 지난 데이터나 규정상 파기가 필요한 구간은 단일 문장으로 즉시 삭제할 수 있습니다.

### 6.1. 문법
```sql
ALTER TABLE table_name DROP PARTITION '<partition_id>';
-- 또는 숫자 리터럴:
ALTER TABLE table_name DROP PARTITION <partition_id>;
```

### 6.2. 예시
```sql
-- 2026년 8월 파티션 전체 즉시 삭제
ALTER TABLE audit_logs DROP PARTITION '202608';
```

**응답:**
```
Partition "202608" dropped from table "audit_logs"
```

### 6.3. 내부 동작
1. **메타데이터 제거**: 활성 파티션 인덱스에서 해당 파티션 ID를 원자적으로 제거합니다.
2. **행 및 페이지 해제**: 해당 파티션 레코드를 메모리/디스크 구조에서 즉시 제거합니다.
3. **세컨더리 인덱스 동기화**: 삭제된 파티션 행을 가리키는 세컨더리 인덱스 엔트리를 동기적으로 함께 정리해 유령 인덱스 히트를 방지합니다.
4. **WAL 영속화**: `OpDropPartition` 레코드를 WAL에 기록해 크래시 복구와 레플리카에서도 동일하게 반영됩니다.

---

## 7. 스토리지 엔진 구현 상세

### 7.1. 인메모리 OCC 엔진 (`pkg/storage/memengine`)
- `TableData.Partitions`에서 파티션별 PK 집합을 관리합니다.
- 트랜잭션 커밋 시 `ComputePartitionKeyFromRow`로 파티션 키를 계산하며, 세컨더리 인덱스와 함께 일관되게 갱신/삭제됩니다.

### 7.2. WiredTiger B+Tree MVCC 엔진 (`pkg/storage/wiredtiger`)
- 파티션은 통합 테이블 B+Tree 위에서 논리 파티션 키(`ComputePartitionKey`)로 관리됩니다.
- 엔진별 파티션 키 캐시(`partitionKeys`)와 트랜잭션별 `pendingPartitions`를 통해 `MaxPartitionsPerTable = 1024` 상한을 $O(1)$로 검사합니다.
- 세컨더리 인덱스와 카탈로그 메타데이터(`catalog.json`)는 트랜잭션 및 체크포인트와 동기화됩니다.

---

## 8. 운영 권장 사항 및 가드레일

1. **테이블당 최대 파티션 수 가드레일 (`1,024`개)**
   - `user_id`, `amount` 같은 고카디널리티 컬럼에 실수로 파티셔닝을 걸어 파티션이 무한 증식하는 사고를 막기 위해, MemEngine과 WiredTiger 모두 `storage.MaxPartitionsPerTable = 1024` 상한을 강제합니다.
   - `INSERT`, `UPDATE`, `ALTER TABLE ... PARTITION BY` 수행 시 고유 파티션 수가 1,024개를 초과하면 `ErrTooManyPartitions` 오류로 Fail-Closed 차단됩니다.
2. **조회 패턴에 맞는 파티션 단위 선택**
   - 일/시간 단위 조회가 잦다면 `DAY(logged_at)` 또는 `toYYYYMMDD(logged_at)`을, 월별 리포팅/보관 위주라면 `toYYYYMM(created_at)`을 사용합니다.
3. **세컨더리 인덱스와의 결합**
   - `CREATE INDEX idx_user ON audit_logs(user_id)` 같은 세컨더리 인덱스는 파티션과 자연스럽게 결합됩니다. `WHERE user_id = 'alice' AND created_at >= '2026-10-01'`처럼 함께 쓰면 파티션 프루닝과 인덱스 탐색 이점을 동시에 얻습니다.
4. **주기적 파티션 정리 자동화**
   - 내장 Cron 스케줄러(`POST /api/cron`)로 매월 초 `ALTER TABLE audit_logs DROP PARTITION '...'`을 예약해 보관 주기를 자동화할 수 있습니다.
5. **고카디널리티 원시 컬럼 직접 지정 지양**
   - 밀리초 단위 타임스탬프 컬럼(`PARTITION BY created_at`)이나 고유 ID(`PARTITION BY id`)에 직접 거는 대신 `DAY(col)` 또는 `MONTH(col)`을 사용해야 합니다.

---

## 9. PostgreSQL 선언적 파티셔닝 호환 구문

PostgreSQL / `goose` / ORM 마이그레이션 SQL을 별도 어댑터 없이 실행하면서도 ClickHouse 스타일 자동 롤링과 `MaxPartitionsPerTable = 1024` 가드레일을 그대로 유지하기 위해, LionSQL은 아래 PostgreSQL 선언적 파티셔닝 문법을 지원합니다.

| PostgreSQL DDL | LionSQL 내부 매핑 | 비고 및 안전 제약 |
| :--- | :--- | :--- |
| `PARTITION BY LIST (col)` | `PARTITION BY col` (`COLUMN`) | 이산 값 파티셔닝과 1:1 일치 |
| `PARTITION BY RANGE (col)` (`DATE` / `TIMESTAMP`) | `TOYYYYMM(col)` 자동 매핑 | 원시 `col` 매핑 시 발생할 수 있는 밀리초 단위 파티션 폭발 방지 |
| `PARTITION BY RANGE (col)` (기타 타입) | `PARTITION BY col` (`COLUMN`) | 고카디널리티 컬럼 시 `MaxPartitionsPerTable = 1024` 가드레일로 차단 |
| `CREATE TABLE child PARTITION OF parent { FOR VALUES ... \| DEFAULT }` | Tolerant Virtual No-op | 부모 테이블 존재 여부 검증 후 성공 처리(데이터 정리·보관 주기는 부모 테이블에서 `ALTER TABLE parent DROP PARTITION <id>`로 관리) |
