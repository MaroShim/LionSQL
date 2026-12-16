# Transactional Binary Column Update API Architecture & Comparison Plan

- **작성일**: 2026-12-16
- **상태**: PENDING (Post-1.0 Milestone, Option A 우선 / Option B·C 후속)
- **태스크 ID**: `API-BINARY-COLUMN-UPDATE-1` (Priority: P2)
- **연계 백로그**: `WIRE-FLATBUFFERS-BINARY-RPC-1` (Post-1.0, P3)

> **Rule & Invariant Alignment**:
> - `[RULE:PlanPersistence]`: `notes/*_PLAN.ko.md` 물리 파일 영속화
> - `[RULE:StyleIntegrity]`: 이모지 미사용, 엔지니어링 톤 유지
> - `[RULE:ModularAbstraction]`: 공통 부분 컬럼 갱신 코어를 단일 모듈로 추출 후 전송 계층(Go / Binary RPC / HTTP) 분리
> - `[RULE:RadicalKISS]`: 불필요한 사이드카 없이 기존 LionSQL 단일 바이너리 아키텍처(`GEMINI.md` Invariant 4) 내에서 구현
> - `[RULE:CooperativeAbort]` & `[RULE:CleanTeardown]`: 원격 트랜잭션(`txID`)에 유휴 타임아웃/컨텍스트 취소 및 확정적 롤백 리퍼(Reaper) 적용

---

## 1. 배경 및 목적

특정 테이블의 레코드에서 **지정한 일부 컬럼만 트랜잭션(ACID) 단위로 원자적 업데이트**하고자 할 때, 매번 SQL 문자열을 조립해 파서(Pratt/ANTLR4)와 플래너(Binder/CBO)를 거치는 대신 **바이너리/네이티브 API**로 직접 갱신하는 경로를 검토한다.

### 현재 코드베이스 기반선
- **스토리지 트랜잭션 계층 ([`pkg/storage/engine.go`](file:///Users/maro/Projects/SQLion/pkg/storage/engine.go#L1685))**:
  - `Transaction.Get` / `Transaction.Update(tableName, pk, record)` 인터페이스를 이미 제공한다.
  - 단, `Update`는 전체 `Record` 교체 시맨틱이므로, 일부 컬럼만 안전하게 패치하려면 **트랜잭션 내 Read-Modify-Write + 스키마/타입/제약조건/세컨더리 인덱스 동기화**를 보장하는 공통 코어 레이어가 필요하다.
- **HTTP 레코드 API ([`pkg/api/handlers_records.go`](file:///Users/maro/Projects/SQLion/pkg/api/handlers_records.go#L590))**:
  - `handleUpdateRecord`가 `:8090` 포트에서 JSON 기반 부분 업데이트를 지원하지만, 단일 요청 단위이며 여러 작업을 하나의 트랜잭션으로 묶지 못한다.
- **와이어 프로토콜 ([`pkg/wire`](file:///Users/maro/Projects/SQLion/pkg/wire))**:
  - PGWire v3(`:5433`)의 Extended Query(`Parse`/`Bind`/`Execute`)가 바이너리 파라미터/결과 직렬화와 트랜잭션(`BEGIN`/`COMMIT`)을 이미 지원한다.

---

## 2. 구현 형태별 상세 분석

### Option A. Go 임베디드 네이티브 API (`UpdateColumns`)
- **개요**: SQL 파서/플래너를 우회해 Go 코드에서 `UpdateColumns(tx, table, pk, cols)` 형태로 특정 컬럼만 원자적으로 갱신하는 라이브러리 API.
- **동작 흐름**:
  1. 호출자가 `BeginTx`로 획득한 트랜잭션 핸들(`tx`)과 `(table, pk, map[col]storage.Value)` 전달.
  2. 코어 헬퍼가 테이블 스키마·컬럼 타입·`NOT NULL`/`CHECK`/FK 및 세컨더리 인덱스 키 변경 여부를 검증·반영.
  3. OCC(`memengine`) 또는 MVCC(`wiredtiger`) 트랜잭션 경계 내에서 `Update` 실행 후 호출자가 `Commit`/`Rollback`.
- **장점**:
  - 네트워크 직렬화/프레이밍/SQL 파싱 비용이 전혀 없어 지연시간이 가장 낮음(마이크로초 미만~수 us).
  - 기존 트랜잭션 핸들 생명주기를 그대로 사용하므로 고아 트랜잭션(`txID` 누수) 상태 관리가 불필요.
  - 구현 규모가 가장 작고(약 150~250줄), 이후 Option B/C의 **공통 코어 엔진**으로 그대로 재사용 가능.
- **단점**:
  - 동일 Go 프로세스 내부 임베딩 전용이며, 외부 프로세스(Node/Python/Rust/게임 서버 등)에서 직접 호출 불가.
  - `Coordinator`의 세션/RBAC/트리거/감사 로깅 경로를 우회할 경우 권한·트리거 정책 누락 위험이 있어 코어 계층에서 명시적 정책 결정 필요.

---

### Option B. 네트워크 바이너리 RPC (`BeginTx -> PatchColumns -> CommitTx / RollbackTx`)
- **개요**: 전용 TCP 바이너리 프레이밍(Length-Prefixed Binary Frame, FlatBuffers 또는 gRPC/Protobuf)으로 SQL 없이 `BeginTx`, `PatchColumns(txID, table, pk, colValues)`, `CommitTx`, `RollbackTx`를 호출하는 서버 API. 백로그의 `WIRE-FLATBUFFERS-BINARY-RPC-1`과 동일한 방향.
- **동작 흐름**:
  1. 클라이언트가 바이너리 프레임으로 `BeginTx` 요청 -> 서버가 세션/트랜잭션 레지스트리에 `txID` 발급.
  2. `PatchColumns(txID, tableID/Name, pkBytes, []ColumnPatch)` 프레임 전송 -> 코어 `UpdateColumns` 실행.
  3. `CommitTx(txID)` 또는 `RollbackTx(txID)`로 완료. 유휴 타임아웃 초과 시 서버 리퍼가 자동 롤백.
- **장점**:
  - SQL 파싱/플래너 우회 + Zero-Copy/경량 바이너리 직렬화로 원격 호출 중 최고 처리량 및 최소 지연시간 달성.
  - 다국어(Go, C++, Rust, TypeScript 등) 원격 클라이언트 지원.
  - 다건 패치 파이프라이닝/배칭(`BatchPatchColumns`)으로 확장 용이.
- **단점**:
  - 구현 복잡도와 규모가 가장 큼(프레임 파서/스키마 IDL, `txID` 세션 상태 머신, 인증 핸드셰이크, 클라이언트 SDK).
  - 새 포트(또는 기존 리스너 멀티플렉싱) 운영 및 방화벽/로드밸런서 설정 추가 필요.
  - 연결 단절·클라이언트 크래시 시 열려 있는 `txID`의 락/스냅샷 점유를 회수하는 엄격한 리퍼(`tx_idle_timeout`) 필수.

---

### Option C. 기존 HTTP 포트(`:8090`) 트랜잭션 바이너리 엔드포인트
- **개요**: 기존 HTTP API 서버(`:8090`, [`pkg/api`](file:///Users/maro/Projects/SQLion/pkg/api)) 위에 `POST /api/tx/begin`, `PATCH /api/tx/{tx_id}/tables/{table}/records/{pk}`, `POST /api/tx/{tx_id}/commit|rollback` 엔드포인트를 두고 `application/x-protobuf` 또는 `application/msgpack`(또는 커스텀 바이너리) 페이로드를 수용하는 방식.
- **동작 흐름**:
  1. 기존 JWT/RBAC 미들웨어 인증을 통과한 클라이언트가 `tx_id` 발급.
  2. `Content-Type: application/x-protobuf`(또는 `application/octet-stream`)로 `(컬럼명/오디널, 타입, 값)` 목록 전송.
  3. 코어 `UpdateColumns` 실행 후 Commit/Rollback 요청으로 확정.
- **장점**:
  - 기존 `:8090` 포트, TLS, JWT 인증, RBAC, CORS/프록시/방화벽 인프라를 100% 그대로 재사용 (`GEMINI.md` Invariant 4 부합).
  - HTTP/2 환경에서는 멀티플렉싱으로 연결 재사용 가능하며, 테스트/디버깅 및 배포 마찰이 적음.
  - Option B 대비 프로토콜/네트워크 보일러플레이트가 훨씬 적어 중규모로 빠르게 제공 가능.
- **단점**:
  - HTTP 요청/응답 헤더 및 프레임 오버헤드로 인해 순수 TCP 바이너리 RPC(Option B)보다 지연시간과 CPU 오버헤드가 높음.
  - Option B와 마찬가지로 `tx_id` 기반 장수명 트랜잭션 누수/유휴 타임아웃 리퍼 구현이 필수.

---

## 3. 종합 비교 매트릭스

| 비교 항목 | Option A: Go 임베디드 API | Option B: 네트워크 바이너리 RPC | Option C: HTTP 바이너리 엔드포인트 (`:8090`) |
| :--- | :--- | :--- | :--- |
| **호출 범위** | 동일 Go 프로세스 내부 | 원격 / 다국어 클라이언트 | 원격 / 다국어 / 웹·프록시 친화 |
| **지연시간 / 처리량** | **최상** (수 us 이하, 네트워크 0) | **상** (최소 바이너리 프레임) | **중** (HTTP 헤더/라우팅 오버헤드) |
| **구현 규모** | **소** (~200줄) | **대** (~1,000~2,000줄 + SDK) | **중** (~400~700줄) |
| **인증 / RBAC 재사용** | 호출자 책임 (또는 Coordinator 래핑) | 신규 인증 핸드셰이크 필요 | **기존 `:8090` JWT/RBAC 재사용** |
| **고아 트랜잭션 리스크** | 없음 (Go 스코프 `defer Rollback`) | 높음 (`txID` 리퍼/단절 감지 필수) | 높음 (`tx_id` TTL 리퍼 필수) |
| **인프라 / 포트 추가** | 없음 | 신규 TCP/gRPC 포트 또는 분기 | **없음 (기존 `:8090` 재사용)** |
| **기존 백로그 연계** | 코어 엔진 프리미티브 | `WIRE-FLATBUFFERS-BINARY-RPC-1` | `pkg/api/handlers_records.go` 확장 |

---

## 4. 권장 구현 로드맵 (2단계 전략)

세 가지 형태는 상호 배타적이지 않으며, **Option A를 공통 코어로 먼저 구축한 뒤 요구사항에 따라 Option C 또는 Option B를 얹는 구조**가 중복을 없애고 가장 안전하다 (`[RULE:ModularAbstraction]`, `[RULE:RadicalKISS]`).

### Phase 1: 공통 코어 `UpdateColumns` 구축 (Option A 완성)
1. **위치**: `pkg/engine` (`Coordinator.UpdateColumnsInTx`) 및 필요 시 `pkg/storage` 보조 헬퍼.
2. **필수 불변식**:
   - 논리 DB 네임스페이스(`__db_<db>_<schema>_<table>`) 해석 지원 (`GEMINI.md` Invariant 2).
   - 테이블 스키마 존재 여부, 컬럼 타입 검증/변환, `NOT NULL` / `CHECK` / `UNIQUE` / FK 무결성 검증 우회 금지.
   - `tx.Get` -> 변경 컬럼만 덮어쓰기 -> `tx.Update` 수행 (V2 튜플 포맷 + 세컨더리 인덱스 B-Tree 단일 트랜잭션 동기화, `GEMINI.md` Invariant 13·15).
   - OCC/MVCC 쓰기 충돌 시 `ErrWriteConflict` / `WT_ROLLBACK` 즉시 반환.
3. **단위 검증**: `go test -tags wiredtiger -race`로 동시 부분 컬럼 업데이트 충돌·롤백·인덱스 정합성 검증.

### Phase 2: 외부 노출 계층 선택 및 연결
- **빠른 원격/다국어 지원 + 기존 인프라 재사용이 목표라면 -> Option C (`:8090` HTTP 바이너리)**:
  - `tx_id` 레지스트리(상한 개수 제한 `[RULE:BoundedBuffers]` + 유휴 타임아웃 자동 롤백 `[RULE:CooperativeAbort]`) 추가 후 Phase 1 `UpdateColumnsInTx` 호출.
- **게임 서버/초저지연 대량 패치가 목표라면 -> Option B (`WIRE-FLATBUFFERS-BINARY-RPC-1`)**:
  - Length-Prefixed Binary Frame 또는 FlatBuffers RPC 서버를 추가해 동일한 `txID` 레지스트리 + Phase 1 `UpdateColumnsInTx` 호출.

---

## 5. 핵심 리스크 및 방어 체크리스트
1. **제약조건/인덱스/트리거 우회 방지**: `storage.Transaction.Update`만 저수준으로 호출하면 세컨더리 인덱스·FK·V2 길이 제한(`MaxInlineRowSize`/`MaxRowSize`)·RBAC 검사가 빠질 수 있으므로 반드시 `engine` 레이어 경유.
2. **원격 `txID` 고갈/락 점유 방지**: 서버 내 동시 활성 바이너리 트랜잭션 수 상한 및 `tx_idle_timeout` 기반 백그라운드 자동 롤백 필수.
3. **클라이언트-서버 스키마 불일치 방어**: 컬럼 오디널 기반 바이너리 인코딩 시 `TableSchema.Generation`을 함께 검증해 DDL(`ALTER TABLE`) 직후 잘못된 오프셋 덮어쓰기를 Fail-Closed로 차단.
