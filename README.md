# bus-alarm

한 번 예약하면 매일 정해진 시간대에 서버가 버스를 대신 지켜보다가 텔레그램으로 알려 주는 예약형 버스 도착 알림 서비스.

- 기획·결정의 정본: 비공개 Notion SSOT(ADR 포함)
- 구성: 텔레그램 봇(예약 요청·응답), 운영자 관리 페이지, 서버(알림 API + 알림 엔진, PostgreSQL, Redis)
- 언어: Go(API·엔진), React + TypeScript(관리 페이지)
- 아키텍처 구조도: _(링크 자리: 공개 가능한 구조도를 만들면 여기에 연결)_
- 라이선스: [MIT](LICENSE) · 보안 문제 알리기: [SECURITY.md](SECURITY.md)

## 직접 띄워 쓰기

누구나 이 저장소로 **자기 봇**을 띄워 쓸 수 있다. 이 절만 읽으면 된다. 아래 다른 절은 자세한 설명과 이 저장소 운영자용 내용이다.

### 무엇을 하나

텔레그램 봇에게 "강남역에서 146번이 3정거장 전에 오면 알려 줘, 평일 7:30~8:30" 같은 예약을 걸어 두면, 매일 그 시간대에 서버가 1분마다 서울 버스 도착 정보를 보고 조건에 맞는 버스가 오면 `🚌 146번이 강남역 3정거장 전이에요(약 5분).`처럼 알려 준다. 앱을 켜 둘 필요가 없다.

![텔레그램 봇 화면: 왼쪽은 /new로 정류소·버스를 고르는 대화, 오른쪽은 /list와 도착 알림](docs/bot-chat.png)

운영자 관리 페이지 캡처는 [docs/admin](docs/admin)에 있다.

### 준비물

| 무엇 | 어디서 | 언제 필요 |
| --- | --- | --- |
| Docker(Docker Desktop 또는 Docker Engine + compose) | [docker.com](https://docs.docker.com/get-docker/) | 항상 |
| 텔레그램 봇 토큰 | 텔레그램에서 [@BotFather](https://t.me/BotFather)에게 `/newbot` | 실제 봇으로 쓸 때 |
| 공공데이터포털 인증키 | [data.go.kr](https://www.data.go.kr) 가입 → 아래 두 서비스 **활용신청**(개발계정) | 실제 버스 정보로 쓸 때 |

공공데이터포털에서 활용신청할 서비스(키는 계정에 하나지만, 서비스마다 따로 신청해야 그 서비스에 쓸 수 있다):

- **서울특별시_정류소정보조회 서비스** ([15000303](https://www.data.go.kr/data/15000303/openapi.do)) — 버스 도착 조회
- **서울특별시_노선정보조회 서비스** ([15000193](https://www.data.go.kr/data/15000193/openapi.do)) — 정류소·노선 목록 받기

개발계정은 서비스마다 **하루 1,000회**까지 부를 수 있다. 앱은 이 한도 안에서 돌도록 나눠 부른다(아래 「제한」).

### 1. 키 없이 맛보기(가짜 모드)

가짜 버스 API와 가짜 텔레그램이 함께 떠서 아무 키도 필요 없다.

```sh
git clone https://github.com/dkan56-hub/bus-alarm.git && cd bus-alarm
cp .env.example .env
docker compose up --build -d
curl -X POST localhost:8082/updates -d '{"message":{"chat":{"id":111},"text":"/new"}}'
curl localhost:8082/messages      # 봇이 보낸 답장
open http://localhost:8080/admin/ # 관리 페이지(로컬은 로그인 없음)
```

이어서 해 볼 명령은 아래 「실행 (docker compose, 가짜 텔레그램)」. 끝나면 `docker compose down -v`.

### 2. 내 컴퓨터에서 실제로 쓰기

봇은 long polling(내 컴퓨터가 텔레그램에 새 메시지를 물어 가는 방식)으로 받으므로 공개 주소·도메인이 필요 없다. 컴퓨터가 켜져 있는 동안만 알림이 온다.

1. `.env`를 열어 아래 값을 채운다. `.env`는 커밋하지 않는다(이미 `.gitignore`에 있다).

   | 항목 | 값 |
   | --- | --- |
   | `TELEGRAM_BOT_TOKEN` | BotFather가 준 토큰 |
   | `BUS_API_MODE` | `seoul` |
   | `BUS_API_KEY` | data.go.kr 마이페이지의 **일반 인증키(Decoding)** |
   | `POSTGRES_PASSWORD`, `INTERNAL_API_TOKEN` | `change-me` 대신 아무 긴 문자열(`openssl rand -hex 24`) |

2. 실행한다. 처음 한 번은 정류소 목록을 받느라 30초쯤 걸린다.

   ```sh
   docker compose down -v   # 가짜 모드로 띄운 적이 있으면 먼저 지운다(가짜 정류소가 남지 않게)
   docker compose -f docker-compose.yml -f docker-compose.telegram.yml up --build -d
   docker compose logs -f api engine   # "bot: long polling started", "stop sync done" 확인
   ```

3. 텔레그램에서 내 봇을 열고 `/start` → `/new`. 정류소 이름(예: `강남역`) → 버튼 → 버스 번호 → 요일 → 시간대 → 몇 정거장 전 → `등록`. 명령 목록은 「봇 명령」.

자세한 설명: 「실제 서울 버스 API로 실행하는 법」, 「실제 텔레그램으로 확인하는 법」. 개발용 compose는 PostgreSQL(5432)·Redis(6379)도 호스트에 열므로 집 컴퓨터 같은 곳에서만 쓰고, 인터넷에 직접 노출된 서버에서는 아래 3번 구성을 쓴다.

### 3. (선택) 내 서버에 올려 24시간 쓰기

`deploy/`에 서버 한 대용 구성이 있다: docker compose + 입구 Caddy(HTTPS 인증서 자동) + 웹훅(텔레그램이 내 서버로 메시지를 보내는 방식). 도메인이 없으면 [sslip.io](https://sslip.io)로 서버 IP를 주소로 쓸 수 있다(예: IP가 `203.0.113.7`이면 `203-0-113-7.sslip.io`, 스테이징은 `staging.203-0-113-7.sslip.io`). 설치 순서·환경 파일·백업·되돌리기는 아래 「서버 배포」를 따른다. 저장소를 포크해 쓰면 이미지는 내 계정의 GHCR(`ghcr.io/<내 계정>/bus-alarm-*`)로 올라가고, 저장소 변수 `DEPLOY_ENABLED=true`를 넣기 전에는 자동 배포가 돌지 않는다.

### 꼭 지킬 규칙: 봇 토큰 하나 = 실행 하나

- 같은 봇 토큰으로 두 곳을 동시에 돌리지 않는다. 텔레그램은 한 봇의 메시지를 한 곳에만 준다.
- 특히 서버(웹훅)에서 돌고 있는 봇 토큰으로 내 컴퓨터에서 long polling을 켜면, 시작할 때 웹훅을 지워 버려 **서버 봇이 메시지를 못 받게 된다**. 시험용은 BotFather로 봇을 하나 더 만들어 쓴다(이 저장소도 운영 봇과 스테이징 봇을 따로 둔다).
- long polling은 api 1대만 돈다. 엔진은 여러 대여도 된다.

### 제한

- **서울 버스만** 된다(서울특별시 버스정보 Open API). 경기·인천 노선도 서울 정류소를 지나면 보이지만, 다른 지역 정류소는 없다.
- **하루 호출 한도**: 개발계정은 서비스마다 하루 1,000회. 도착 조회는 예약 수가 아니라 정류소 수 × 감시 시간(분)만큼 부르므로, 정류소 2곳을 하루 1시간씩이면 약 120회다. 한도를 넘으면 그날 남은 조회를 멈춘다(`BUS_API_DAILY_LIMIT`). 정류소 목록 받기는 하루 900회 안에서 나눠 돌아, 첫날에는 일부 노선이 아직 안 보일 수 있다. 더 필요하면 data.go.kr에서 운영계정으로 올린다.
- 시간대는 한국 시간만, 자정을 넘는 시간대는 두 예약으로 나눈다. 1인당 예약 5개, 예약 하나에 하루 최대 3회 알림.

## 실행 (docker compose, 가짜 텔레그램)

외부 서비스는 가짜로 뜬다(가짜 공공 버스 API, 받은 메시지를 기록만 하는 가짜 텔레그램). 토큰이 필요 없다. 실제 버스 API는 아래 「실제 서울 버스 API로 실행하는 법」.

```sh
cp .env.example .env          # 값 확인. .env는 커밋하지 않는다
docker compose up --build -d  # postgres, redis, api(봇 long polling), engine x2, fakebus, faketelegram

# 사용자 입력을 가짜 텔레그램에 넣는다(봇이 getUpdates로 받아 간다)
curl -X POST localhost:8082/updates -d '{"message":{"chat":{"id":111},"text":"/new"}}'
curl -X POST localhost:8082/updates -d '{"message":{"chat":{"id":111},"text":"강남"}}'
curl -X POST localhost:8082/updates -d '{"callback_query":{"id":"c","from":{"id":111},"data":"stop:ST100"}}'  # 버튼 누르기
curl localhost:8082/messages  # 봇이 보낸 답장·버튼(callback_data)과 알림

# 가짜 버스 도착 정보 바꾸기(다음 정각 분에 엔진이 본다)
curl -X PUT 'localhost:8081/arrivals?stopId=ST100' -d '{"arrivals":[{"routeNo":"146","vehicleId":"V2","remainingStops":1}]}'

# 엔진 지표(Prometheus 텍스트)
curl "$(docker compose port --index 1 engine 9090)/metrics"
```

내부 API(예약 생성·조회·끄기)는 `X-Internal-Token` 헤더(.env의 `INTERNAL_API_TOKEN`)로 부른다: `POST /internal/reservations`, `GET /internal/reservations?chatId=`, `GET /internal/reservations/{id}`, `POST /internal/reservations/{id}/deactivate`.

시드 정류소(fake 모드만): `ST100` 강남역(146, 360), `ST101` 강남역.신논현역 방면(146, 740), `ST200` 시청앞(146, 402), `ST300` 서울역버스환승센터(402, 740). `migrations/002_seed.sh`(`BUS_API_MODE=fake`일 때만 넣는다).

## 실제 서울 버스 API로 실행하는 법

`.env`의 `BUS_API_MODE=seoul`이면 엔진이 서울특별시 버스정보 Open API(`http://ws.bus.go.kr/api/rest`, http만 됨)를 부른다.

1. [공공데이터포털](https://www.data.go.kr)에 로그인해 아래 두 서비스를 각각 **활용신청**한다(개발계정). 인증키는 계정의 키 하나를 두 서비스에 함께 쓰지만, 활용신청하지 않은 서비스는 같은 키로도 401(`등록되지 않은 서비스키`)이 난다.
   - **서울특별시_정류소정보조회 서비스** ([15000303](https://www.data.go.kr/data/15000303/openapi.do)): 도착 조회 `getStationByUid`(정류소 번호 하나로 지나는 모든 노선의 도착 예정 버스 2대씩).
   - **서울특별시_노선정보조회 서비스** ([15000193](https://www.data.go.kr/data/15000193/openapi.do)): 정류소 마스터 동기화 `getBusRouteList`, `getStaionByRoute`.
2. 마이페이지의 **일반 인증키(Decoding)** 를 `.env`에 직접 넣는다(Encoding 키를 넣어도 풀어서 쓴다). 키는 `.env`에만 둔다.
   ```sh
   BUS_API_MODE=seoul
   BUS_API_KEY=<인증키>
   ```
3. 키 확인(실제 API를 부르는 테스트, CI에서는 돌지 않는다):
   ```sh
   set -a; . ./.env; set +a
   docker run --rm -v "$PWD":/src -w /src -e BUS_API_KEY golang:1.27 \
     go test -tags live -run Live -v ./internal/adapters/busapi/
   # TestLiveArrivals: 강남역10번출구(22173) 도착 버스 목록. TestLiveRoutes: 노선 수(노선정보조회 승인 확인)
   ```
4. 실행. 모드를 바꿀 때는 DB 볼륨을 지운다(fake 시드 정류소가 남지 않게).
   ```sh
   docker compose down -v && docker compose up --build -d
   docker compose logs -f engine   # "stop sync done routes=… routeStops=…" 확인
   ```
   엔진은 시작하자마자 정류소 마스터를 한 번 동기화하고, 이후 하루 1회(`lock:stopsync:{날짜}`, 엔진 1대만) 다시 한다. 실패하면 1시간 뒤 다시 하고, 한도 초과면 그날은 쉰다. 동기화가 끝나야 봇에서 정류소를 찾을 수 있다(실측 30초 남짓).

   **하루 호출 한도**: 노선정보조회 개발계정은 하루 1,000회다. 동기화 1번 = 노선 목록 10회(검색어 0~9, 부분 일치) + 노선마다 1회인데, 서울 노선은 1,355개(경기·인천 노선 포함, 2026-12-22)라 한 번에 다 돌면 1,365회로 한도를 넘는다. 그래서 하루 `BUS_SYNC_DAILY_CALLS`(기본 900) 안에서 **아직 안 한 노선 → 가장 오래전에 한 노선** 순으로 나눠 돈다(`route_sync` 테이블). 첫날 890개 노선, 둘째 날 나머지 465개 + 오래된 425개를 하고, 이후 노선마다 약 1.5일에 한 번 새로 고친다. 첫날에는 아직 안 한 노선이 정류소 버튼·노선 버튼에 안 나올 수 있다. 남는 100회는 재시도·확인용이다. 운영계정으로 한도를 늘리면 `BUS_SYNC_DAILY_CALLS`를 1,400 이상으로 올려 하루에 전부 돈다. 도착 조회(정류소정보조회)는 서비스가 달라 이 한도와 따로 센다(`BUS_API_DAILY_LIMIT`).

   실측(2026-12-22 20:53 KST): 첫 동기화 890개 노선 · 호출 900회 · 32초 → 정류소 15,344개, 정류소-노선 40,235개. 정류소 버튼은 `강남역 → 역삼역 방면 (23813)`처럼 다음 정류소와 번호를 함께 보여 준다.
5. 텔레그램(가짜 또는 실제)으로 `/new` → 정류소 이름 → 버튼 → 노선 … 을 등록하면 다음 정각 분부터 실제 도착 정보로 알린다. 실제 텔레그램은 아래 절의 덮어쓰기 파일을 함께 쓴다.

도착 판정: `getStationByUid`에는 남은 정류장 수 숫자 필드가 없어 도착 메시지 `arrmsg1/2`(예: `26분후[7번째 전]`, `곧 도착`)에서 읽는다. `[N번째 전]` → N, `곧 도착` → 0, `출발대기`·`운행종료` 등은 알리지 않는다. 도착 예정 시간은 같은 메시지의 `N분M초후`에서 읽어(반올림) 알림에 `(약 N분)`으로 붙인다. 실제 응답에서 `[N번째 전]` = `staOrd`(요청 정류소 순번) − `sectOrd`(버스 현재 구간 순번)임을 확인했다. 차량은 `vehId1/2`, 노선은 `rtNm`(노선정보조회의 `busRouteNm`과 같은 값).

오류 처리: 결과 코드 `headerCd`([오류 코드표](http://api.bus.go.kr/contents/sub02/errGuide.html)) 4·23(결과 없음)은 빈 결과, 5·6·7과 HTTP 401(미등록 키)은 인증 실패, 8과 HTTP 429는 한도 초과다. 한도 초과 응답을 받으면 그날 남은 조회를 모든 엔진에서 멈춘다(`quota:busapi:{날짜}`를 한도로 채움). 지표 `busalarm_busapi_errors_total{kind="auth|quota|other"}`. 요청 주소에 키가 들어가므로 전송 오류는 주소를 빼고 기록한다.

## 실제 텔레그램으로 확인하는 법

아래는 가짜 버스 API(fake 모드)로 텔레그램만 실제로 바꾸는 순서다. seoul 모드와 함께 써도 된다. 업데이트는 long polling으로 받으므로 공개 URL이 필요 없다.

1. 텔레그램에서 [@BotFather](https://t.me/BotFather)에게 `/newbot`을 보내 봇을 만들고 토큰을 받는다.
2. `.env`를 만들고 토큰을 직접 넣는다. 토큰은 `.env`에만 둔다(커밋·채팅·이슈에 붙이지 않는다).
   ```sh
   cp .env.example .env
   # 편집기로 .env를 열어 TELEGRAM_BOT_TOKEN= 뒤에 토큰을 붙여 넣는다
   ```
3. 실제 텔레그램 설정으로 실행한다(토큰이 비어 있으면 compose가 시작을 거부한다).
   ```sh
   docker compose -f docker-compose.yml -f docker-compose.telegram.yml up --build -d
   docker compose logs -f api   # "bot: long polling started" 확인
   ```
4. 텔레그램에서 만든 봇을 열고 `/start` → `/new`를 보낸다. `강남` → 정류소 버튼 `강남역` → `146번` → `매일` → 시작 `00:00` → 끝 `24:00` → `3정거장 전` → `등록`. `/list`로 확인한다.
5. 가짜 버스 API의 도착 정보를 바꾼다(예약 조건 안: 146번, 3정거장 이내).
   ```sh
   curl -X PUT 'localhost:8081/arrivals?stopId=ST100' -d '{"arrivals":[{"routeNo":"146","vehicleId":"REAL-1","remainingStops":2}]}'
   ```
   예약을 처음 판정할 때 이미 조건 안에 있던 차량은 알리지 않으므로(다음 버스 기준), 등록 후 다음 정각 분이 지난 뒤에 PUT한다.
6. 그다음 정각 분(최대 1분)에 봇이 `🚌 146번이 강남역 2정거장 전이에요.`를 보낸다. 같은 차량으로는 다시 오지 않는다. 다시 받으려면 `vehicleId`를 바꿔 PUT한다(예약 하나에 하루 최대 3회).
7. 끝나면 `docker compose -f docker-compose.yml -f docker-compose.telegram.yml down -v`.

같은 봇 토큰으로 long polling은 한 프로세스만 돌릴 수 있다(api 1대). 운영에서는 웹훅을 쓴다: `TELEGRAM_UPDATES=webhook`, `TELEGRAM_WEBHOOK_SECRET`(임의 문자열), `TELEGRAM_WEBHOOK_URL=https://<공개 주소>/telegram/webhook`. 시작할 때 setWebhook을 등록하고, 비밀 헤더가 맞는 요청만 받는다.

## 운영자 관리 페이지

운영자만 보는 화면이다: 대시보드(30초 새로고침), 예약(검색·상태 필터·켜기/끄기), 발송 기록, 실패 작업(DLQ 다시 보내기·버리기 + 실행 기록), 부하 테스트 결과, 로그인. 별도 서버 없이 api가 `/admin/`에서 화면(`web/admin` 빌드 결과)과 API(`/admin/api/*`)를 함께 낸다. 화면 캡처: [docs/admin](docs/admin).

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

## 서버 배포

> 운영자용: 이 절은 이 저장소 운영자가 실제로 쓰는 구성(서버 1대에 운영·스테이징 두 벌, GitHub Actions 배포)이다. 포크해서 직접 띄우는 사람은 「오너」를 자기 자신으로, 도메인·GitHub 계정·secrets를 자기 것으로 바꿔 읽는다. 서버 주소·채팅 id·키 같은 실제 값은 저장소에 두지 않고 서버의 env 파일과 GitHub secrets에만 둔다.

구성(결정: Notion SSOT ADR, 2026-12-23): AWS Lightsail 서울 서버 1대(Ubuntu, 2GB)에서 docker compose로 **운영·스테이징 두 벌**을 같은 이미지로 띄운다. 외부 입구는 Caddy 하나(80·443, 인증서 자동)이고 도메인으로 운영·스테이징 api를 나눈다. DB·Redis·엔진은 밖에 열지 않는다. 운영 DB는 매일 백업해 Lightsail 버킷(S3 호환)에 올린다.

```
main 병합 ─▶ ci 검사 ─▶ 이미지 GHCR 푸시(api·engine·fakes, 태그=커밋 SHA)
          ─▶ 스테이징 배포(마이그레이션) ─▶ ① 배포 점검 ─▶ ② 시나리오 테스트
          (여기서 멈춤. 실행이 초록이면 그 커밋 SHA가 "스테이징 통과" 태그)

오너가 Actions → production → Run workflow (= 운영 승인)
          ─▶ 태그가 스테이징 ①②를 통과했는지 확인(아니면 거부) ─▶ 운영 배포 ─▶ ① 배포 점검
```

| 파일 | 하는 일 |
| --- | --- |
| `deploy/compose.yml` | 앱 스택(postgres·redis·api·engine 2대, 스테이징은 가짜 버스 API). 운영·스테이징이 같은 파일, `app.env`로 나뉨. 메모리 상한 포함 |
| `deploy/compose.edge.yml`, `deploy/Caddyfile` | 입구 Caddy. 도메인은 `edge.env`. `/internal/*`은 밖에서 404 |
| `deploy/deploy.sh <app.env> <태그>` | 이미지 받기 → 마이그레이션(`migrate.sh`, `schema_migrations`에 기록하며 새 파일만) → 교체 |
| `deploy/check.sh <app.env> [주소]` | ① 헬스, 마이그레이션 전부 적용, 엔진 하트비트 2대, 관리 API 무인증 401, 웹훅 비밀 헤더 없으면 401, 텔레그램 웹훅 등록(getWebhookInfo) |
| `deploy/scenario.sh <app.env> <채팅 id> [주소]` | ② 웹훅 요청 흉내로 `/new` 예약 → 가짜 도착 정보 변경 → 발송 기록 확인 → 테스트 예약 정리. 다음 버스 기준, 같은 차량 1회, 발송 지연 5초 이내 확인 |
| `deploy/backup.sh <backup.env>` | 매일 pg_dump → gzip → 버킷 `daily/`(7일), 일요일분은 `weekly/`(4주) |
| `deploy/server-setup.sh` | 서버 첫 설치(Docker, 방화벽, 스왑, 배포 사용자, 디렉터리, 백업 cron) |
| `deploy/local-test.sh` | 서버 없이 로컬에서 운영·스테이징·Caddy를 함께 띄워 ①②를 돌림 |
| `.github/workflows/deploy.yml` | main 병합 → 검사 → 이미지 → 스테이징 배포·①·② (자동) |
| `.github/workflows/production.yml` | 운영 배포(수동 버튼). 스테이징 통과한 태그만 받는다 |
| `.github/workflows/rollback.yml` | 이전 태그로 되돌리기(수동) |

서버 디렉터리:

```
/srv/bus-alarm/
  edge.env  backup.env                    # 오너가 채움(chmod 600)
  production/app.env  production/deploy/  production/migrations/
  staging/app.env     staging/deploy/     staging/migrations/
```

`deploy/`·`migrations/`는 배포할 때 워크플로가 커밋 그대로 올린다. `app.env`·`edge.env`·`backup.env`는 서버에만 있다(예시: `deploy/*.env.example`, 이름만).

### 오너가 할 일(순서대로)

1. **AWS 계정** 만들기, 루트 계정 MFA, **결제 알림**(Billing → Budgets, 예: 월 $20).
2. **Lightsail 인스턴스**: 서울(ap-northeast-2), Ubuntu 24.04, 2GB 요금제. SSH 키는 Lightsail 기본 키로 접속.
3. **고정 IP** 만들어 인스턴스에 붙이기.
4. **Lightsail 방화벽**(인스턴스 → 네트워킹): 22·80·443 TCP, 443 UDP만. (SSH는 가능하면 내 IP로 제한)
5. **도메인 DNS A 레코드 2개** → 고정 IP. 예: `bus.<도메인>`(운영), `staging.bus.<도메인>`(스테이징).
6. **서버 첫 설치**: 배포 전용 SSH 키를 로컬에서 만든다(`ssh-keygen -t ed25519 -f bus-alarm-deploy -C deploy`). 서버에 `deploy/server-setup.sh`를 올려 `sudo bash server-setup.sh "$(cat bus-alarm-deploy.pub)"`.
   이어서 서버에서 서울 버스 API가 열리는지 시험한다(국내 기관 API가 해외 클라우드 IP를 막는 사례, ADR 확인 항목): `curl -s -o /dev/null -w "%{http_code}\n" "http://ws.bus.go.kr/api/rest/stationinfo/getStationByUid?serviceKey=<키>&arsId=22173"`가 200이 아니거나 시간 초과면 운영 배포 전에 알린다(업체를 네이버 클라우드로 바꾸는 결정).
7. **Lightsail 버킷**(서울) 만들고 액세스 키 발급 → `/srv/bus-alarm/backup.env`.
8. **스테이징 봇**: BotFather `/newbot`으로 운영 봇과 다른 봇을 만든다. 테스트에 쓸 텔레그램 계정으로 스테이징 봇에 `/start`를 한 번 보내고, 그 계정의 채팅 id를 확인한다(@userinfobot 등).
9. **관리 페이지 GitHub OAuth 앱 2개**(운영·스테이징, 콜백 `<PUBLIC_URL>/admin/auth/callback`). 위 「GitHub 로그인 설정」 참고.
10. **서버 환경 파일**: `deploy/edge.env.example` → `/srv/bus-alarm/edge.env`, `deploy/app.env.example` → `/srv/bus-alarm/{production,staging}/app.env`. 값은 서버에서 직접 넣는다(`openssl rand -hex 24` 등). `chmod 600`.
11. **GitHub Environments**(Settings → Environments → New environment): `staging`, `production` 두 개를 만든다. 보호 규칙(Required reviewers)은 두지 않는다(무료 플랜). 운영 승인은 production 워크플로를 손으로 실행하는 것으로 한다. Environment는 secrets를 환경별로 나누는 데만 쓴다.
12. **GitHub secrets**(값은 GitHub에만):

    | 이름 | 위치 | 값 |
    | --- | --- | --- |
    | `SSH_HOST` | 저장소 | 서버 고정 IP |
    | `SSH_USER` | 저장소 | `deploy` |
    | `SSH_PRIVATE_KEY` | 저장소 | 6번 배포 전용 개인 키 전체 |
    | `SSH_KNOWN_HOSTS` | 저장소 | `ssh-keyscan -t ed25519 <고정 IP>` 결과 |
    | `STAGING_TEST_CHAT_ID` | Environment `staging` | 8번 테스트 계정 채팅 id |

    이미지 받기(GHCR)는 워크플로의 `GITHUB_TOKEN`으로 배포 때만 로그인한다(따로 토큰 없음).
    마지막으로 저장소 **변수**(Settings → Secrets and variables → Actions → Variables) `DEPLOY_ENABLED=true`. 이 값이 없으면 main 병합 때 검사(ci)만 돌고 이미지 푸시·배포는 건너뛴다.
13. **주 1회 스냅숏**: Lightsail 인스턴스 → 스냅숏 → 자동 스냅숏 켜기(매일만 있음, 7개 보관) 또는 매주 수동. 디스크 전체 복구용이고 DB는 7번 버킷 백업이 기준이다.

### 첫 배포

1. 위 1~12를 마친 뒤 `main`에 병합(또는 Actions → deploy → 최근 실행 Re-run)한다.
2. **deploy** 실행의 `staging` job: Caddy가 없으면 띄우고 → 스테이징 배포 → ① → ②(약 3분). 테스트 계정에 스테이징 봇의 대화와 알림 1건이 온다. 실행 화면 요약(Summary)에 ①② 결과가 나온다. 여기서 끝난다.
3. **운영 배포 버튼**: GitHub 저장소 → **Actions** 탭 → 왼쪽 목록 **production** → 오른쪽 **Run workflow** → Branch `main` 그대로, `tag`는 비워 두면 스테이징을 가장 최근에 통과한 커밋 → 초록 **Run workflow**. 특정 커밋을 올리려면 `tag`에 커밋 SHA(앞 7자 이상)를 넣는다. 휴대폰 GitHub 앱에서도 같은 메뉴로 실행된다.
4. production 실행은 먼저 그 태그가 deploy 실행의 `staging` job(①②)을 통과했는지 찾는다. 기록이 없으면 "스테이징 점검·시나리오를 통과한 기록이 없는 태그"로 멈추고 아무것도 바꾸지 않는다. 통과했으면 그 커밋의 `deploy/`·`migrations/`로 운영 배포 → Caddy 설정 반영 → ①. 요약에 통과 기록 링크와 ① 결과가 나온다. 처음에는 서울 API 정류소 동기화가 30초 남짓 걸린다(`docker logs busalarm-engine-1`).
5. 운영 봇에 `/start`로 확인한다. 백업은 다음 날 04:30(KST)부터 돈다. 바로 확인하려면 서버에서 `/srv/bus-alarm/production/deploy/backup.sh /srv/bus-alarm/backup.env`.

### 되돌리기

Actions → **rollback** → Run workflow: 환경(production/staging)과 이미지 태그(커밋 SHA, 비우면 직전에 올린 태그). 스테이징 통과 확인은 하지 않는다(이미 운영에 올렸던 태그로 급히 돌아가는 용도). 이전 이미지로 컨테이너를 바꾸고 ①을 돈다. 올렸던 태그 기록: 서버의 `/srv/bus-alarm/<환경>/app.env.tags`.

마이그레이션은 되돌리지 않는다. 스키마는 추가만 하는 방향(새 열은 NULL 허용·기본값)으로 바꿔 이전 이미지가 새 스키마에서도 돌게 한다. 이미 적용된 `migrations/` 파일은 고치지 않고 새 파일을 더한다.

### 복구(DB 백업에서)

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

### 로컬에서 배포 구성 검증

```sh
deploy/local-test.sh          # 이미지 빌드 → Caddy(HTTP) + 운영·스테이징 동시 → ①② → 모두 내림(약 5분)
KEEP=1 deploy/local-test.sh   # 띄운 채로 둔다. http://staging.localhost:18080/healthz. 정리: deploy/local-test.sh down
```

호스트 포트 18080~18084만 쓴다(기본 개발 스택의 8080·5432 등과 겹치지 않음). 텔레그램은 가짜다. 노트북이 잠자기에 들어가면 Docker가 멈춰 시나리오가 시간 초과로 실패하므로 `caffeinate -is deploy/local-test.sh`로 돌린다.

## 봇 명령

`/start` 사용자 연결·사용법, `/new` 대화형 예약(정류소 이름 → 후보 버튼 → 버스 번호 → 평일/매일/직접 → 시작·끝 시각 → 3/5정거장 전 → 확인), `/list`, `/off n`, `/on n`, `/delete n`, `/pause`(오늘만 쉬기), `/cancel`. 대화 진행 상태는 Redis에 10분 동안 둔다. 1인당 예약 5개, 자정을 넘는 시간대는 거절, 예약 하나에 하루 최대 3회 알림.

## 구조

```
cmd/api        알림 API 실행 단위: 헬스 체크, 예약 내부 API, 텔레그램 봇(polling|webhook), 관리 페이지(/admin/)
cmd/engine     알림 엔진 실행 단위(여러 대 가능)
cmd/fakes      가짜 공공 버스 API / 가짜 텔레그램 (FAKE=bus|telegram)
internal/domain    예약 규칙(요일·시간대, 서울 시간), 알림 조건(N정거장 이내), 멱등 키
internal/engine    scheduler → grouper → poller → judge → sender, 지표
internal/adapters  postgres, redis(Streams 소비·잠금·속도 제한), busapi(가짜 | 서울), telegram
internal/api       API HTTP 처리기
internal/bot       텔레그램 봇 대화(/start, /new, /list …)
internal/admin     관리 API(/admin/api/*), GitHub 로그인, 화면 정적 파일
web/admin          관리 페이지 화면(React + TypeScript + Vite)
migrations/        스키마와 시드(SQL)
```

알림 엔진 흐름:

1. **스케줄러**: 1분마다. `lock:schedule:{분}` 잠금으로 엔진이 여러 대여도 그 분에는 한 대만 돈다. 지금 감시 시간대(서울 기준 요일·시각)에 들어온 활성 예약을 고른다(오늘 /pause한 사용자 제외).
2. **정류소별 묶기**: 같은 정류소 예약을 작업 하나로 묶어 조회 큐(Redis Stream `poll`)에 넣는다. 공공 API 호출 수는 예약 수가 아니라 정류소 수에 비례한다.
3. **조회 워커**: 읽기 루프 1개 + 채널 + 처리기 N개. 정류소 결과를 30초 캐시하고, 공공 API 하루 호출 한도(`quota:busapi:{날짜}`)를 넘으면 건너뛰고 지표에 남긴다.
4. **도착 판정**: 정류소 결과를 예약마다 펼쳐 조건을 보고, 예약당 하루 3회 상한(`daily:{예약}:{날짜}`) 안에서 멱등 키 `sent:{예약}:{날짜}:{차량}`(SET NX EX 86400)을 처음 잡은 경우에만 발송 큐(`send`)에 넣는다. 상한 확인·키 잡기·큐 넣기는 Lua 스크립트 하나로 함께 한다.
   **다음 버스 기준**: 예약을 그날 처음 판정할 때(등록 직후나 감시 시간대 시작) 이미 조건 안에 있던 차량은 지금 막 지나가는 버스라 알리지 않고 멱등 키만 잡아 둔다("이미 본 차량", 하루 만료). 그날 첫 판정 표시는 `seen:{예약}:{날짜}`. 그다음부터 조건 밖에서 안으로 새로 들어온 차량을 알린다. 지표 `busalarm_first_look_skipped_total`.
   알림 문구: `🚌 146번이 강남역9번출구 3정거장 전이에요(약 5분).`, 1정거장 이하는 `🚌 146번이 강남역9번출구에 곧 도착해요(약 1분).` 도착 예정 시간이 없으면 괄호를 뺀다.
   노선 표기: 서울 API 노선명은 경기·인천 노선에 지역을 붙인다(`9303하남`, `1007(예약)화성`). 번호와 구분을 나눠 `9303번 (하남)`, `1007번 (예약 화성)`, 서울 노선은 `146번`으로 보인다(버튼·예약 요약·알림 같은 표기). 버튼은 가장 긴 표기에 맞춰 한 줄에 4·3·2·1개. 노선은 번호 자연 정렬(`9` < `146` < `1100` < `M4403` < `N13` < `강남06-1`). 노선이 12개를 넘는 정류소(양재 등)는 10개씩 쪽으로 나누고 `◀ 이전 · 1/7 · 다음 ▶`으로 같은 메시지의 버튼만 바꾼다(editMessageReplyMarkup). 노선 단계에서는 버스 번호를 바로 입력해도 된다: 번호가 정확히 같은 노선 → 없으면 번호가 입력으로 시작하는 노선, 하나면 바로 고르고 여럿이면 후보 버튼(최대 10개), 없으면 다시 묻는다.
5. **발송 워커**: Redis 기반 속도 제한(전체 초당 30건 = 34ms 간격, 채팅당 초당 1건). 실패하면 간격을 2배씩 늘려 재시도(429는 retry_after를 따른다), 계속 실패하면 `send:dlq`. 403(차단)이면 그 사용자의 예약을 일시 중지. 성공하면 `deliveries`에 발송 기록·지연을 남긴다.
6. **안전한 종료**: SIGTERM → 스케줄러 중지 → 조회 큐 읽기 중지·남은 조회 완료 → 발송 큐 읽기 중지·남은 발송 완료 → 종료. ACK 전에 죽은 작업은 1분 뒤 다른 엔진이 `XAUTOCLAIM`으로 가져간다.

지표(`:9090/metrics`): 큐 lag·pending, DLQ 길이, 공공 API 호출·건너뜀·오류·캐시 적중, 발송 수·지연 합계.

## 테스트

호스트에 Go가 없으면 golang 이미지로 돌린다. 통합 테스트는 Testcontainers로 PostgreSQL·Redis를 띄운다.

```sh
go test -short ./...   # 단위 테스트
go test ./...          # 단위 + 통합(Docker 필요)

# Go 없이 Docker로
docker run --rm -v "$PWD":/src -w /src -v /var/run/docker.sock:/var/run/docker.sock \
  -e TESTCONTAINERS_HOST_OVERRIDE=host.docker.internal golang:1.27 go test ./...

# 관리 페이지 화면
cd web/admin && npm ci && npm run lint && npm run typecheck && npm test && npm run build
```

PR 검사(GitHub Actions `ci`): gofmt, go vet, golangci-lint, 단위 테스트, 통합 테스트, 관리 페이지 화면(lint·typecheck·test·build), api·engine 이미지 빌드. main 병합 후에는 `deploy`가 같은 검사를 다시 돌린 뒤 배포한다(「서버 배포」).

## MVP에서 정한 것

- 시간대는 `Asia/Seoul`만. 자정을 넘는 시간대(예: 23:30~00:30)는 받지 않는다. 두 예약으로 나눠 등록한다. 끝 시각 `24:00`은 하루 끝까지.
- 로컬 개발 compose는 마이그레이션을 PostgreSQL 컨테이너 초기화 스크립트로 처음 한 번만 실행한다. 서버는 `deploy/migrate.sh`가 새 파일만 적용한다(`schema_migrations`).
- 마이그레이션이 아직 운영 DB에 적용된 적이 없어 001_init.sql을 직접 고쳐 왔다. 첫 배포 후에는 새 파일로만 바꾼다.
- 봇 답장은 발송 큐를 거치지 않고 바로 보낸다(대화형이라 양이 적다). 사용자가 많아지면 같은 속도 제한을 건다.
- 정류소 동기화는 없어진 정류소·노선을 지우지 않는다(예약이 참조). 노선 목록은 `getBusRouteList`의 검색어가 필수라 숫자 0~9로 찾아 합친다(부분 일치, 숫자 없는 노선 이름은 빠진다).
