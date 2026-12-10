# Post-1.0 고가용성(Always On) 고도화 로드맵 (`POST_1.0_ALWAYS_ON_HA_PLAN`)

> **상태**: Planned (Post-1.0)
> **기준 버전**: v0.96.0 (1W + 2R 자동 페일오버 라이브 검증 완료)
> **관련 문서**: [`doc/OPERATIONS.ko.md`](../doc/OPERATIONS.ko.md#L294), [`GEMINI.md`](../GEMINI.md)

---

## 1. 배경 및 현재 수준 (v1.0 기준선)

LionSQL은 외부 클러스터 매니저(WSFC, Pacemaker, ZooKeeper, etcd) 없이 단일 바이너리 내에 **1-Writer Multi-Reader** 복제 및 자동 장애조치(`-auto-failover`)를 내장하고 있다.

### 1.1 현재 구현 및 검증 완료 항목
- **1W + Multi-Reader WAL 스트리밍**: Primary의 커밋 WAL 레코드를 다수 Read-Only Replica로 실시간 스트리밍 및 리플레이 (`pkg/replication/broadcaster.go`, `client.go`).
- **WiredTiger LSN 영속화**: Replica 재기동 시 데이터 디렉터리의 `lionsql.lsn`에서 마지막 적용 LSN을 복원해 누락 구간부터 자동 추격 (`SetAppliedLSN`).
- **과반수 정족수(`N/2 + 1`) 기반 자동 선출**: `filterRemotePeers`로 자기 자신(`SelfURL`) 및 중복을 제외한 클러스터 크기 기준 정족수 계산, 랜덤 프리-지터 및 백오프를 통한 Split-Vote 방지 (`pkg/replication/failover.go`).
- **LSN 우선 선출 및 펜싱(Fencing)**: 로컬 LSN보다 뒤처진 후보의 투표 거부(`HandleVote`), 상위 Term 수신 시 구 Primary 즉시 Read-Only Replica 강등.
- **라이브 검증 결과**: 1W + 2R WiredTiger 클러스터에서 동시 쓰기 부하(15,007건) 중 Primary 강제 종료 시 무손실 자동 승격 및 구 Primary 재합류(`-replica-of`) 후 추가 쓰기 추격까지 확인 완료.

---

## 2. SQL Server Always On AG 대비 현황 및 1.0 이후 과제

아키텍처의 핵심 골격(1W + Multi-Reader, LSN 우선 자동 승격, 펜싱, 단일 바이너리 운영 단순성)은 경량 Always On 스타일 HA로서 실용 수준에 도달했으나, 엔터프라이즈 SQL Server Always On Availability Groups(AG)와 동등한 수준을 갖추기 위해 아래 4가지 과제를 Post-1.0 로드맵으로 분리한다.

> **Spec-Out 유지**: [`GEMINI.md`](../GEMINI.md) Invariant 5에 따라 Multi-Master Active-Active 쓰기 및 분산 2PC 샤딩은 Post-1.0에서도 영구 제외한다.

---

## 3. Post-1.0 구현 과제

### Track 1: 동기 / 반동기 커밋 모드 (`SYNCHRONOUS_COMMIT`, RPO=0)
- **현재 한계**: 현재 `WALBroadcaster.Broadcast`는 비동기 전송 모델이므로, Primary가 클라이언트 커밋 ACK를 반환한 직후 Replica로 WAL이 전송되기 전 `kill -9`가 발생하면 극단적 타이밍에 마지막 트랜잭션이 유실될 수 있다.
- **구현 목표**:
  - `-sync-commit=off|local|remote_apply` (또는 `semi_sync`) 옵션 추가.
  - Primary 트랜잭션 커밋 시 최소 1대(또는 정족수)의 연결된 Replica로부터 해당 LSN 이상 `ack_lsn`을 수신할 때까지 커밋 ACK 대기.
  - Replica 전원 단절 시 무한 대기를 방지하기 위한 `-sync-commit-timeout-ms` 및 폴백 정책(`SYNC_STRICT` vs `SEMI_SYNC`) 제공.
- **검증 기준**: 동기 모드 활성화 상태에서 부하 중 Primary `kill -9` 시 클라이언트 ACK 완료 트랜잭션 100% 보존(RPO=0).

### Track 2: 자동 풀 시딩 및 스냅샷 재동기화 (`Automatic Seeding`)
- **현재 한계**: Replica가 장기간 중단되어 Primary의 인메모리/디스크 WAL 히스토리(`HistoryCap = 10000`)를 벗어나거나 WAL이 분기된 경우, 수동 백업/복원(`lionsql backup` / `restore`)으로 재구축해야 한다.
- **구현 목표**:
  - `/api/replication/stream` 핸드셰이크 시 Replica의 `from_lsn`이 Primary의 보관 최소 LSN보다 이전이면 `ErrLSNTooOld` 대신 자동 스냅샷 시딩 프로토콜(`/api/replication/snapshot`)로 전환.
  - WiredTiger 온라인 핫 백업 스트림(checkpoint + `.wt` 파일 및 기준 LSN)을 HTTP 청크로 전송한 뒤, 해당 기준 LSN부터 증분 WAL 스트리밍을 무중단 이어받기.
- **검증 기준**: Primary에 100,000건 이상 누적 후 신규 빈 Replica를 `-replica-of`로만 띄워도 수동 백업 없이 자동 시딩 + 실시간 스트리밍 전환.

### Track 3: Read-Only 라우팅 및 헬스 체크 엔드포인트 고도화
- **현재 한계**: SQL Server Always On의 AG Listener (`ApplicationIntent=ReadOnly`)와 달리, 현재는 외부 L4 로드밸런서(HAProxy/NLB)나 애플리케이션에서 Primary/Replica 주소를 구분해야 한다.
- **구현 목표**:
  - 로드밸런서 연동을 위한 역할별 전용 헬스 체크 엔드포인트 추가:
    - `GET /api/replication/health/primary` (Primary일 때만 `200 OK`, Replica면 `503`)
    - `GET /api/replication/health/replica` (정상 스트리밍 중인 Replica일 때만 `200 OK`)
  - 선택적 내장 프록시/라우팅: TDS Login7 `ApplicationIntent=ReadOnly` 및 PostgreSQL `target_session_attrs=read-write|prefer-standby` 핸드셰이크 인식 및 리디렉션/프록시 지원 검토.
- **검증 기준**: HAProxy/NLB 헬스 체크만으로 페일오버 후 쓰기/읽기 트래픽 자동 재분배 확인.

### Track 4: 경량 Witness 모드 및 자동 페이지 복구 (`Witness` & `Page Repair`)
- **현재 한계**: 2대의 데이터 노드(`1W + 1R`)만 운영하는 환경에서는 정족수(`2`) 때문에 1대 장애 시 자동 승격이 불가능하며, 블록 손상 시 Replica로부터 자동 복구하는 경로가 없다.
- **구현 목표**:
  - `-witness` 역할 모드: 테이블 데이터 저장 및 WAL 리플레이 없이 투표(`/api/replication/vote`)와 리더 공고(`/api/replication/leader`)에만 참여하는 초경량 중재자 노드 지원 (`1W + 1R + 1 Witness` 구성 가능).
  - (선택) WiredTiger 체크섬 오류 감지 시 정상 Replica에서 최신 레코드/스냅샷을 조회해 복구하는 방어 경로 검토.
- **검증 기준**: `1W + 1R + 1 Witness` 구성에서 Primary 강제 종료 시 남은 1대의 Replica가 Witness 투표를 받아 자동 승격.

---

## 4. 우선순위

| 순위 | Track | 기대 효과 | 난이도 |
| :--- | :--- | :--- | :--- |
| 1 | Track 3 (LB용 Primary/Replica 헬스 엔드포인트) | 기존 L4 LB와 즉시 연동해 무중단 앱 라우팅 완성 | 낮음 |
| 2 | Track 1 (동기/반동기 커밋 `RPO=0`) | 금융/주문 등 무손실 트랜잭션 보장 | 중간 |
| 3 | Track 2 (자동 풀 시딩 `Automatic Seeding`) | 신규 증설 및 장기 단절 Replica 무인 복구 | 높음 |
| 4 | Track 4 (경량 Witness 모드) | 2데이터 노드 환경의 비용 절감형 HA | 중간 |
