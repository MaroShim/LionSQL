# WiredTiger `FsyncAlways` 이중 Sync 제거 및 Group Commit 정상화 플랜 (`WT_GROUP_COMMIT_DOUBLE_SYNC_PLAN`)

## 1. 배경 및 원인
- [`pkg/storage/wiredtiger/wt_engine.go`](../pkg/storage/wiredtiger/wt_engine.go)의 `WTTx.Commit()`에서 `FsyncAlways` 정책일 때:
  1. `C.go_wt_session_commit(tx.sess.sess, cSyncOn)` 호출 시 WiredTiger 내부에서 트랜잭션 1건마다 개별 블로킹 `fsync`를 먼저 실행한다.
  2. 이어서 바로 아래 `eng.syncUpTo(tx.sess.sess, seq)`가 `WT_SESSION::log_flush("sync=on")`으로 Group Commit `fsync`를 한 번 더 실행한다.
- 이로 인해 동시 커밋들이 `syncUpTo`에서 묶이기 전에 이미 건당 `fsync`를 모두 수행하게 되어 Group Commit의 배칭/스케일링 효과가 상실된다.

## 2. 수정 계획 및 내구성 보장
1. **이중 Sync 제거 (`pkg/storage/wiredtiger/wt_engine.go`)**:
   - `FsyncAlways`일 때도 `go_wt_session_commit`에는 `cSyncOff`를 전달해 WiredTiger 인메모리 WAL 버퍼에만 커밋한다.
   - 실제 디스크 `fsync`는 커밋 완료 및 `eng.writeSeq.Add(1)` 증가 이후 `eng.syncUpTo(tx.sess.sess, seq)` 한 곳에서만 Leader/Follower Group Commit(`log_flush("sync=on")`)으로 일괄 수행한다.
   - 미사용 `cSyncOn` C 문자열 상수를 정리한다.
2. **내구성 불변식 검증**:
   - `go_wt_session_commit(..., cSyncOff)`가 완료된 뒤에 `writeSeq.Add(1)`이 증가하고, `syncUpTo`가 `target := e.writeSeq.Load()` 이하의 모든 커밋 레코드를 `log_flush("sync=on")`으로 디스크에 플러시한 뒤에야 `Commit()`이 반환되므로 내구성은 100% 동일하다.

## 3. 검증 및 커밋 (`[RULE:PipelineVerification]`)
1. `go test -tags wiredtiger -race -count=1 ./pkg/storage/wiredtiger` 100% 통과 확인
2. `go build -tags wiredtiger -buildvcs=false -o bin/lionsql ./cmd/lionsql` 빌드 확인
3. 커밋 및 `origin/main` 푸시
