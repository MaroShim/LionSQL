# WiredTiger 보조 인덱스 키 Raw 8바이트 바이너리 인코딩 전환 계획 (`v1.10.0`)

> 작성일: 2026-12-23
> 목표 마일스톤: `v1.10.0` (`ARCH-WT-INT-PK-BINARY-KEY-1`와 동시 진행)
> 관련 파일: `pkg/storage/engine.go`, `pkg/storage/index_row.go`, `pkg/storage/record.go`, `pkg/storage/wiredtiger/wt_engine.go`

---

## 1. 배경 및 목표
현재 `storage.EncodeIndexKeyPart()`는 WiredTiger 보조 인덱스(`_idx_<Table>.wt`, `key_format=u,value_format=u`)의 키를 생성할 때 다음 ASCII hex 인코딩을 사용한다:
- `NULL`: `"\x00NULL"` (5 bytes)
- `TypeInt` (64-bit): `uint64(v.IVal) ^ 0x8000000000000000` ➔ 16-byte ASCII hex (`'0'..'f'`)
- `TypeFloat` (64-bit): sign-flipped IEEE-754 ➔ 16-byte ASCII hex
- `TypeReal` (32-bit): sign-flipped IEEE-754 ➔ 8-byte ASCII hex

ASCII hex 인코딩은 바이트당 4비트만 활용하므로 키 크기가 2배로 부풀고(16B vs 8B), B+Tree 내부/리프 페이지 팬아웃과 L1/WT 캐시 효율을 떨어뜨린다. 이를 **raw big-endian 바이너리 인코딩**으로 전환해 인덱스 키 크기와 메모리 사용량을 절반 수준으로 축소한다.

---

## 2. 인코딩 규격 (Order-Preserving Binary Key Codec v2)

raw big-endian 바이트열 내부에는 `0x00` 바이트가 포함될 수 있으므로, 기존 `"\x00"` 구분자 의존 및 `"\x00NULL"` 표현을 대체하는 **자기 기술적(Self-Delimiting) 1바이트 태그 프리픽스**를 적용한다:

1. **NULL 값**:
   - `0x00` (1 byte)
   - 모든 non-NULL 태그(`0x01`)보다 사전순으로 앞선다 (`NULLS FIRST` 불변량 유지).
2. **고정폭 숫자형 (non-NULL)**:
   - `TypeInt` (9 bytes): `0x01` + 8-byte big-endian (`uint64(v.IVal) ^ 0x8000000000000000`)
   - `TypeFloat` (9 bytes): `0x01` + 8-byte big-endian (sign-flipped IEEE-754 `float64`)
   - `TypeReal` (5 bytes): `0x01` + 4-byte big-endian (sign-flipped IEEE-754 `float32`)
   - 고정 길이이므로 복합 인덱스 컬럼 간 구분자(`\x00`)가 불필요하며 바이트 단위 `memcmp`로 완벽히 단조 정렬된다.
3. **가변 길이 문자열/바이너리 (`TypeVarChar`, `TypeBlob` 등)**:
   - `0x01` + 0x00-escaped 바이트(예: `0x00` -> `0x00 0x01`, 종단 `0x00 0x00`) 또는 `0x01` + 원문 + `\x00` 구분자 정책으로 복합 키 경계 충돌 방지.
4. **엔트리 전체 레이아웃**:
   - Unique: `Key = <lower(IndexName)>\x00 + encodedIndexCols`, `Value = pk`
   - Non-Unique: `Key = <lower(IndexName)>\x00 + encodedIndexCols + pkSuffix`, `Value = ""`

---

## 3. 디스크 호환성 및 오픈 시 마이그레이션 (`v1.10.0`)
1. `TableSchema` / `IndexSchema` 또는 `catalog.json`에 `IndexCodecVersion` (기본 0=legacy hex, 2=raw binary) 기록.
2. `Engine.Open()` 시(`ARCH-WT-INT-PK-BINARY-KEY-1` 마이그레이션 파이프라인과 통합):
   - `IndexCodecVersion < 2`인 테이블의 `_idx_<Table>.wt`에 대해 기존 인덱스 엔트리를 Range-Delete 후 `Table` 스캔을 통해 v2 바이너리 키로 일괄 재구축(`REINDEX`)하고 메타 버전을 `2`로 원자적 갱신한다.
   - `memengine`과 `wiredtiger` 모두 동일한 `EncodeIndexKeyPart`를 공유하므로 양 엔진의 키 순서/비교 일관성을 유지한다.

---

## 4. 검증 계획
1. **단위 테스트 (`pkg/storage`)**: `MinInt64`, `-1`, `0`, `1`, `MaxInt64`, `-Inf`, `-0.0`, `+0.0`, `NaN`, `NULL`, `0x00` 포함 바이트열의 단조 순서 불변량 검증.
2. **복합 인덱스 & 경계 테스트**: `INT + INT`, `INT + VARCHAR`, `NULL` 혼합 시 `0x00` 바이트 충돌 없음 검증.
3. **마이그레이션 테스트 (`pkg/storage/wiredtiger`)**: v1(hex) `_idx_*.wt` 픽스처를 `Open()`으로 열어 자동 v2 변환 후 `IndexScan` / `IndexScanDesc` / `Unique` 제약 정상 동작 확인.
4. **벤치마크**: `BenchmarkEncodeIndexKeyPart` 할당/속도 및 대량 인덱스 페이지 크기 비교.
