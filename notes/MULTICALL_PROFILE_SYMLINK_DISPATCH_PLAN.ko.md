# Post-1.0 Plan: `argv[0]` 심볼릭 링크 멀티콜 프로파일 분리 및 패키징 (`PACK-MULTICALL-PROFILE-DISPATCH-1`)

- **상태**: Pending (Post-1.0)
- **도메인**: Packaging / CLI (`cmd/lionsql`)
- **우선순위**: P2
- **선행 조건**: 1.0 GA 완료 이후 진행 (1.0 핵심 안정화 및 `GA-VALID-3`, `TEST-OCC-FLAT-4`와 분리)

---

## 1. 배경 및 목적

LionSQL은 단일 스토리지 커널(WiredTiger MVCC / OCC, WAL, Volcano CBO, VDBE VM) 위에서 PostgreSQL Wire(`:5433`), SQL Server TDS(`:1433`), HTTP/Web Studio(`:8090`)를 모두 제공한다.

제품/마케팅 관점에서는 이를 **하나의 기술 아키텍처(Single Kernel) 위에 두 개의 명확한 진입점(`for PostgreSQL` / `for SQL Server`)을 얹는 Marketing Architecture**로 제공할 필요가 있다.

- **핵심 차이**: 사실상 기본으로 여는 와이어 포트(`:5433` vs `:1433`)와 생태계별 가이드 문서의 차이
- **구현 방식**: 바이너리를 별도로 빌드하지 않고, BusyBox 스타일의 `argv[0]` 멀티콜 디스패치(심볼릭 링크 우선)로 단일 바이너리에서 프로파일을 자동 선택한다.

---

## 2. 설계 및 구현 범위

### 2.1 `argv[0]` 기반 기본 프로파일 추론 (`cmd/lionsql/server.go`)
- `os.Executable()`는 `filepath.EvalSymlinks`와 결합 시 심볼릭 링크의 원본 바이너리 이름을 반환하므로(참고: `resolveDefaultDataDirFromExe`), 프로파일 판별에는 반드시 **`os.Args[0]`** 을 사용한다.
- `filepath.Base(os.Args[0])`에서 `.exe` 접미사를 제거하고 소문자로 정규화한 뒤 기본 리스너 구성을 결정한다.
  - `lionsql-pg`: `pg = "127.0.0.1:5433"`, `tds = ""` (TDS 비활성)
  - `lionsql-mssql`: `tds = "127.0.0.1:1433"`, `pg = ""` (PGWire 비활성)
  - `lionsql` (기타 미지정 이름 포함): 기존 통합 기본값(`pg = "127.0.0.1:5433"`, `tds = "127.0.0.1:1433"`, `http = "127.0.0.1:8090"`) 유지
- 필요 시 명시적 플래그(`-mode=all|pg|mssql`)도 함께 지원하여 심볼릭 링크를 쓰기 어려운 환경에서도 동일하게 동작하도록 한다.

### 2.2 설정 우선순위 준수 (`[RULE:ConfigHierarchy]`)
- 우선순위: **CLI 플래그(`-pg`, `-tds`, `-http`, `-mode`) > 환경변수 > `argv[0]` 추론 > 내장 기본값**
- `flag.Visit`를 통해 사용자가 `-pg` 또는 `-tds`를 명시적으로 전달했는지 판별하고, 명시된 플래그는 `argv[0]` 프로파일 기본값보다 항상 우선 적용한다.

### 2.3 기동 로그 및 진단 가시성 (`[RULE:ExplicitError]`)
- `lionsql-pg`로 실행했을 때 `:1433`이 열리지 않는 이유를 운영자가 즉시 파악할 수 있도록, 기동 배너/초기 로그에 다음 정보를 1줄로 명시한다.
  - 활성 프로파일명 (`all` / `pg` / `mssql`)
  - 결정 출처 (`argv[0]` / `-mode` flag / `default`)
  - 실제 활성화된 리스너 주소 및 비활성화된 프로토콜 상태

### 2.4 배포 패키징 전략 (하드링크 대신 심볼릭 링크 우선)
- **Unix(macOS/Linux) `tar.gz`, Homebrew, Docker 이미지**:
  - 하드링크는 `zip`/일부 `tar` 추출 옵션, 크로스 파일시스템 복사, 컨테이너 레이어 처리 중 일반 파일로 풀려 **바이너리 용량이 2배로 복제**되거나 링크가 깨질 수 있다.
  - 따라서 배포 아티팩트에서는 **`ln -s lionsql lionsql-pg` / `ln -s lionsql lionsql-mssql` 심볼릭 링크**를 표준으로 사용한다.
- **Windows 배포**:
  - 권한 문제로 심볼릭 링크 생성이 제한될 수 있으므로 `-mode=pg` / `-mode=mssql` 플래그 또는 경량 런처 사용을 기본 가이드로 제공한다.

### 2.5 생태계별 가이드 문서 분리
- 코어 아키텍처 문서는 통합 유지하되, 사용자 진입 문서는 생태계별로 분리한다.
  - **LionSQL for PostgreSQL**: `psql`, `pg` / `psycopg` / `pgx` 연결 문자열, `:5433` 기본 포트, PG ORM(Directus, n8n, Gitea 등) 설정 가이드
  - **LionSQL for SQL Server**: `sqlcmd`, SSMS, `mssql` / `tedious` / ADO.NET 연결 문자열, `:1433` 기본 포트, T-SQL 저장 프로시저/호환 가이드

---

## 3. TDD 검증 계획

1. **프로파일 해석 단위 테스트 (`cmd/lionsql/server_test.go`)**:
   - `os.Args[0]` 입력별(`lionsql`, `/usr/local/bin/lionsql-pg`, `./lionsql-mssql`, `lionsql-pg.exe`) 기본 `pgAddr` / `tdsAddr` 판별 검증
   - 심볼릭 링크 경유 실행 시에도 `resolveDefaultDataDirFromExe`(`bin/../data`) 경로 추론이 깨지지 않음을 함께 검증
2. **플래그 오버라이드 우선순위 테스트**:
   - `lionsql-pg -tds 127.0.0.1:1433`처럼 명시적 플래그가 전달된 경우 `argv[0]` 추론보다 플래그가 우선하는지 검증
3. **기동 로그 출력 검증**:
   - 서버 시작 로그에 활성 프로파일과 리스너 포트 요약이 누락 없이 출력되는지 검증
4. **전체 회귀 검증**:
   - `go build -buildvcs=false -o bin/lionsql ./cmd/lionsql`
   - `go test -v -race ./cmd/lionsql/...`

---

## 4. 완료 기준 (Definition of Done)

- [ ] `argv[0]` 및 `-mode` 기반 프로파일 추론 및 `flag.Visit` 우선순위 적용
- [ ] 기동 로그/배너에 활성 프로파일 및 리스너 상태 명시
- [ ] 단위/통합 테스트(`go test -race ./cmd/lionsql/...`) 100% 통과
- [ ] 릴리즈 패키징 스크립트/Dockerfile 심볼릭 링크 구성 및 PG/MSSQL 퀵스타트 가이드 분리 반영
