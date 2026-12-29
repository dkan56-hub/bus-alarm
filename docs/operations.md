# 운영

서버에 올린 뒤 운영자가 쓰는 내용이다. 서버 설치·배포와 아래에 나오는 ① 배포 점검(`deploy/check.sh`)은 [deploy.md](deploy.md#이-저장소의-운영-구성).

## 되돌리기

Actions → **rollback** → Run workflow: 환경(production/staging)과 이미지 태그(커밋 SHA, 비우면 직전에 올린 태그). 스테이징 통과 확인은 하지 않는다(이미 운영에 올렸던 태그로 급히 돌아가는 용도). 이전 이미지로 컨테이너를 바꾸고 ①을 돈다. 올렸던 태그 기록: 서버의 `/srv/bus-alarm/<환경>/app.env.tags`.

마이그레이션은 되돌리지 않는다. 스키마는 추가만 하는 방향(새 열은 NULL 허용·기본값)으로 바꿔 이전 이미지가 새 스키마에서도 돌게 한다. 이미 적용된 `migrations/` 파일은 고치지 않고 새 파일을 더한다.

## 복구(DB 백업에서)

```sh
# 서버에서(deploy 사용자). 날짜는 버킷의 daily/ 또는 weekly/ 목록에서 고른다.
cd /srv/bus-alarm && set -a && . ./backup.env && set +a
docker run --rm -v /tmp:/b --env-file backup.env amazon/aws-cli s3 ls "s3://$BACKUP_BUCKET/daily/"
docker run --rm -v /tmp:/b --env-file backup.env amazon/aws-cli s3 cp "s3://$BACKUP_BUCKET/daily/2027-01-05.sql.gz" /b/restore.sql.gz
docker stop busalarm-api-1 busalarm-engine-1 busalarm-engine-2
gunzip -c /tmp/restore.sql.gz | docker exec -i busalarm-postgres-1 psql -q -v ON_ERROR_STOP=1 -U busalarm -d busalarm
docker start busalarm-api-1 busalarm-engine-1 busalarm-engine-2
production/deploy/check.sh production/app.env
```

덤프는 `--clean --if-exists`라 같은 DB에 덮어쓴다(그 사이 데이터는 사라진다). Redis(멱등 키·큐)는 백업하지 않는다. 복구 당일 같은 차량 알림이 한 번 더 갈 수 있다. 서버 전체가 망가졌으면 Lightsail 스냅숏으로 새 인스턴스를 만들고 고정 IP를 옮긴 뒤 위 복구를 한다.

## 운영자 관리 페이지

운영자만 보는 화면이다: 대시보드(30초 새로고침), 예약(검색·상태 필터·켜기/끄기), 발송 기록, 실패 작업(DLQ 다시 보내기·버리기 + 실행 기록), 부하 테스트 결과, 로그인. 별도 서버 없이 api가 `/admin/`에서 화면(`web/admin` 빌드 결과)과 API(`/admin/api/*`)를 함께 낸다. 화면 캡처: [admin](admin).

### 로컬에서 열기(로그인 생략)

`.env`에 다음 두 줄이 있으면(`.env.example` 기본값) 로그인 없이 열린다. `APP_ENV`가 `local`이 아닌데 `ADMIN_DEV_NOAUTH=1`이면 api가 시작을 거부한다.

```sh
APP_ENV=local
ADMIN_DEV_NOAUTH=1
```

```sh
docker compose up --build -d
open http://localhost:8080/admin/
```

스키마가 바뀌었으므로(`migrations/004_admin.sql`) 예전 볼륨이 있으면 `docker compose down -v` 후 다시 띄운다(초기화 스크립트는 빈 볼륨에서만 돈다).

화면만 고칠 때는 `cd web/admin && npm ci && npm run dev`(Vite 개발 서버가 `/admin/api`를 localhost:8080으로 넘긴다).

### GitHub 로그인 설정(로컬 외 환경)

1. GitHub → Settings → Developer settings → OAuth Apps → **New OAuth App**
   - Application name: `bus-alarm admin`(아무 이름)
   - Homepage URL: 관리 페이지 주소. 로컬 확인이면 `http://localhost:8080`
   - Authorization callback URL: `<주소>/admin/auth/callback`. 로컬이면 `http://localhost:8080/admin/auth/callback`
2. 만든 앱에서 **Client ID**를 복사하고 **Generate a new client secret**으로 Client Secret을 만든다.
3. `.env`에 넣는다. Client Secret과 세션 키는 `.env`에만 둔다(커밋·채팅·이슈에 붙이지 않는다).
   ```sh
   ADMIN_DEV_NOAUTH=              # 비워야 GitHub 로그인을 쓴다
   ADMIN_BASE_URL=http://localhost:8080   # OAuth 앱의 주소와 같게. https면 쿠키에 Secure가 붙는다
   ADMIN_GITHUB_ALLOW=<내 GitHub 계정>  # 들어올 수 있는 GitHub 계정(쉼표로 여러 개)
   GITHUB_CLIENT_ID=<Client ID>
   GITHUB_CLIENT_SECRET=<Client Secret>
   ADMIN_SESSION_KEY=<openssl rand -hex 32 결과>
   ```
4. `docker compose up -d api` 후 `http://localhost:8080/admin/` → GitHub로 로그인. 허용 목록 밖 계정은 403.

로그인 흐름: `/admin/auth/login`(state 쿠키) → GitHub → `/admin/auth/callback`(state 확인, 코드로 토큰을 받아 GitHub 로그인 확인, 토큰은 저장하지 않음) → 허용 목록 확인 → 서명된(HMAC-SHA256) 세션 쿠키(12시간, HttpOnly, SameSite=Lax). 쓰기 API는 `X-Admin-Request: 1` 헤더도 요구한다(CSRF 방어). 관리 설정이 하나도 없으면 관리 페이지는 꺼진다.

### 수치는 어디서 오나

| 화면 값 | 출처 |
| --- | --- |
| 활성 예약·사용자·오늘 쉬기 | DB `reservations`, `users.pause_date` |
| 지금 감시 중인 정류소·예약 | 스케줄러와 같은 규칙(활성, 쉬는 날 제외, 지금 요일·시간대)으로 DB에서 계산 |
| 발송 지연 중앙값·95%(최근 1시간), 시간대별 발송 수(오늘) | DB `deliveries`(결과 `sent`만) |
| 공공 API 오늘 호출/한도 | Redis `quota:busapi:{날짜}` / `BUS_API_DAILY_LIMIT` |
| 오늘 「지금 보기」 수 | Redis `now:count:{날짜}`(캐시로 답한 것 포함) |
| 조회·발송 큐 대기, DLQ | Redis Streams(그룹 lag + pending, `send:dlq` 길이) |
| 엔진 인스턴스, 스케줄 담당 | 엔진이 10초마다 남기는 하트비트(ZSET `engines`, 30초 넘게 소식 없으면 제외), `lock:schedule:{분}`의 주인 |
| 캐시 적중률·API 호출·오류(최근 1시간) | 엔진이 남기는 분 단위 카운터 `stat:{이름}:{분}`(2시간 보관) 최근 60개 합 |

엔진 `/metrics`는 프로세스별 누적값이라 "최근 1시간"이나 여러 대 합계를 낼 수 없어 쓰지 않는다(Prometheus용으로 그대로 둔다).

### 부하 테스트 결과 넣기

k6 실행 스크립트가 회차마다 `load_test_runs`에 한 줄을 넣는다(95% 지연 5초 이내면 통과). 손으로 넣는 예:

```sh
docker compose exec -T postgres psql -U busalarm -d busalarm -c \
  "INSERT INTO load_test_runs (reservations, stops, engines, send_workers, sent, p50_ms, p95_ms, note)
   VALUES (100000, 2000, 4, 32, 81220, 1700, 4100, 'k6 peak 1h')"
```
