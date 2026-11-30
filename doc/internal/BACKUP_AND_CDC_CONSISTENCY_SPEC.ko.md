# LionSQL Backup, PITR & CDC Consistency Specification (`BACKUP_AND_CDC_CONSISTENCY_SPEC.ko.md`)

- **작성일**: 2026-11-30
- **상태**: APPROVED & CODIFIED
- **소속 도메인**: `Storage` / `Backup` / `Integrity`
- **적용 마일스톤**: `v0.96.0` (`1.0-GA`)

> **규칙 및 불변식 준수 (Rule Primacy)**:
> - `[RULE:AtomicSaves]`: 임시 스왑 파일, 원자적 Rename, 디렉터리 Sync(`syncDir`)를 통한 불완전 쓰기 방어.
> - `[RULE:ExplicitError]`: WAL 및 백업 파일 열기/동기화/닫기 시 `_ = err` 묵살 금지 및 Fail-Closed 에러 전파.
> - `[RULE:DeterministicTesting]`: 비결정적 `time.Sleep` 없는 LSN 경계 동기화 검증.
> - `[RULE:StyleIntegrity]`: 장식용 이모지 일체 배제 및 엔지니어링 기술 표준 준수.

---

## 1. 개요 (Overview)

LionSQL은 엔터프라이즈급 데이터 내구성과 장애 복구 능력을 제공하기 위해 세 가지 상호보완적 복구 서브시스템을 운영합니다:
1. **온라인 백업 (Online Backup)** (`pkg/backup/backup.go`): 서비스 중단 없는 무중단 Point-in-Time 스냅샷 아카이브(`.tar.gz`) 생성.
2. **시점 복구 (Point-In-Time Recovery / PITR)** (`pkg/backup/pitr.go`, `wal_archive.go`): 기본 백업 복구 후 연속된 WAL 아카이브 세그먼트를 목표 시점/LSN까지 무손실 재생.
3. **변경 데이터 캡처 (CDC Streamer)** (`pkg/cdc/`): 트랜잭션 커밋 이벤트의 스트리밍 및 외부 시스템 연동.

본 문서는 백업, PITR, CDC 간의 시점 정합성(Point-in-Time Consistency) 보장 계약과 장애 주입 시의 안전 불변식을 명문화합니다.

---

## 2. Point-in-Time 백업 정합성 계약 (Backup Consistency Contract)

### 2.1. 트랜잭션 스냅샷 경계 (`SnapshotLSN`)
1. **읽기 전용 세션 격리**:
   - `CreateBackup`은 스토리지 엔진에 `BeginTx(storage.TxOptions{ReadOnly: true})`를 호출하여 트랜잭션 스냅샷을 획득합니다.
   - 백업 도중 유입되는 동시 DML/DDL 쿼리는 활성 트랜잭션에 영향을 주지 않으며, 백업 프로세스는 트랜잭션 시작 시점의 스키마 및 튜플 뷰를 읽습니다.
2. **SnapshotLSN 영구 기록**:
   - 백업 생성 시점의 최신 커밋 LSN을 `manifest.json`의 `SnapshotLSN` 필드에 영구 기록합니다.
   - 이 LSN은 향후 PITR 복구 시 "어디서부터 WAL 재생을 시작해야 하는가"를 결정하는 유일한 단일 진실 공급원(SSOT) 역할을 수행합니다.

### 2.2. 다중 테이블 스냅샷 일관성 프로토콜
- MemEngine 및 WiredTiger의 백업 스캔 시점 사이의 데이터 불일치를 방지하기 위해, 백업 세션은 전체 대상 테이블의 메타데이터와 스키마 Generation을 백업 시작 시점에 고정합니다.
- 백업 도중 변경된 레코드는 `SnapshotLSN` 이후의 WAL 세그먼트에 기록되므로, PITR 복구 시 원자적으로 보정 재생됩니다.

---

## 3. WAL Archive 내구성 및 디렉터리 Sync 강화 (Finding ㊲ 완치)

### 3.1. 4단계 파일 수명주기 및 원자성 불변식
`WALArchiver.ArchiveSegment` 및 `updateManifestLocked`는 운영체제 충돌이나 전원 차단 시 파일 시스템 손상을 방지하기 위해 다음 4단계를 엄격히 준수합니다:
1. **임시 파일 생성 (`.tmp_*`)**: 대상 디렉터리 내에 숨김 임시 파일을 `0600` 권한으로 생성합니다.
2. **데이터 복사 및 명시적 Fsync (`dst.Sync()`)**:
   - `io.Copy(dst, src)` 완료 후 즉시 `dst.Sync()`를 호출하여 디스크 플래시를 강제합니다.
   - `dst.Close()` 에러를 반드시 검사하여 데이터 잘림이나 버퍼 플러시 실패를 Fail-Closed로 차단합니다 (`[RULE:ExplicitError]`).
3. **원자적 이름 변경 (`os.Rename`)**:
   - 동일 파일 시스템 내에서 원자적 `Rename`을 수행하여 중간 상태의 파일이 아카이브 디렉터리에 노출되지 않도록 보장합니다 (`[RULE:AtomicSaves]`).
4. **부모 디렉터리 메타데이터 동기화 (`syncDir`)**:
   - `Rename` 완료 후 부모 아카이브 디렉터리에 대해 `d.Sync()`를 호출하여 디렉터리 엔트리(dentry) 변경 사항을 디스크에 영구 플러시합니다 (Windows 제외).

---

## 4. PITR 무손실 복구 및 연속성 계약 (PITR Invariants)

### 4.1. LSN 갭 검출 및 Fail-Closed 차단 (`ErrPITRLSNGapDetected`)
- WAL 세그먼트 재생 도중 LSN이 불연속적으로 건너뛰는 경우(`rec.LSN > expectedLSN`), 엔진은 데이터 무음 유실(Silent Loss)을 방지하기 위해 즉시 `ErrPITRLSNGapDetected`를 반환하고 복구를 중단합니다.
- 백업 시점 이전의 시점이나 LSN을 목표로 지정한 경우 `ErrPITRTargetBeforeBase`로 선제 차단합니다.

### 4.2. 원자적 롤백 안전망 (Atomic Rollback on Failure)
- PITR 또는 백업 복구 도중 손상된 레코드, 스키마 불일치, 입출력 에러가 발생하면, 엔진은 사전에 백업해 둔 스냅샷으로 전체 데이터베이스 상태를 원자적으로 되돌립니다.
- 부분 복구로 인한 반쪽짜리 불완전 데이터 상태(Torn State)의 잔존을 원천 차단합니다.

---

## 5. CDC 스냅샷-스트림 핸드오프 계약 (CDC Handoff Contract)

1. **원자적 스냅샷 기준점 확립**:
   - CDC 가입자가 최초 연결 시, 스트리머는 현재 카탈로그와 활성 LSN을 스냅샷으로 캡처합니다.
2. **중복 없는 정확한 핸드오프**:
   - 스트리머는 스냅샷 확정 시점 이후에 커밋된 WAL 레코드부터 실시간 채널로 발행하며, 가입자 측의 버퍼 포화 시 백프레셔를 적용하여 이벤트 유실을 방지합니다 (`[RULE:NonBlockingSink]`, `[RULE:BoundedBuffers]`).
