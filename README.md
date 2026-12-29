# bus-alarm

텔레그램 봇에게 "강남역에서 146번이 3정거장 전에 오면 알려 줘, 평일 7:30~8:30" 같은 예약을 한 번 걸어 두면, 매일 그 시간대에 서버가 1분마다 서울 버스 도착 정보를 보고 조건에 맞는 버스가 오면 `🚌 146번이 강남역 3정거장 전이에요(약 5분).`처럼 알려 준다. 앱을 켜 둘 필요가 없다.

누구나 이 저장소로 **자기 봇**을 띄워 쓸 수 있다.

![텔레그램 봇 화면: 왼쪽은 /new로 정류소·버스를 고르는 대화, 오른쪽은 /list와 도착 알림](docs/bot-chat.png)

## 준비물

| 무엇 | 어디서 | 언제 필요 |
| --- | --- | --- |
| Docker(Docker Desktop 또는 Docker Engine + compose) | [docker.com](https://docs.docker.com/get-docker/) | 항상 |
| 텔레그램 봇 토큰 | 텔레그램에서 [@BotFather](https://t.me/BotFather)에게 `/newbot` | 실제 봇으로 쓸 때 |
| 공공데이터포털 인증키 | [data.go.kr](https://www.data.go.kr) 가입 → 아래 두 서비스 **활용신청**(개발계정) | 실제 버스 정보로 쓸 때 |

공공데이터포털에서 활용신청할 서비스(키는 계정에 하나지만, 서비스마다 따로 신청해야 그 서비스에 쓸 수 있다):

- **서울특별시_정류소정보조회 서비스** ([15000303](https://www.data.go.kr/data/15000303/openapi.do)) — 버스 도착 조회
- **서울특별시_노선정보조회 서비스** ([15000193](https://www.data.go.kr/data/15000193/openapi.do)) — 정류소·노선 목록 받기

## 실행

### 1. 키 없이 맛보기(가짜 모드)

가짜 버스 API와 가짜 텔레그램이 함께 떠서 아무 키도 필요 없다.

```sh
git clone https://github.com/dkan56-hub/bus-alarm.git && cd bus-alarm
cp .env.example .env
docker compose up --build -d
curl -X POST localhost:8082/updates -d '{"message":{"chat":{"id":111},"text":"/new"}}'
curl localhost:8082/messages      # 봇이 보낸 답장
```

끝나면 `docker compose down -v`. 가짜 모드에서 더 해 볼 명령은 [docs/development.md](docs/development.md#가짜-모드로-실행)에 있다.

### 2. 내 컴퓨터에서 실제로 쓰기

봇이 텔레그램에 새 메시지를 직접 물어 가므로(long polling) 공개 주소·도메인이 필요 없다. 컴퓨터가 켜져 있는 동안만 알림이 온다.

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

3. 텔레그램에서 내 봇을 열고 `/start` → `/new`.

이 구성은 PostgreSQL(5432)·Redis(6379)도 내 컴퓨터에 열므로 집 컴퓨터 같은 곳에서만 쓴다. 인터넷에 바로 연결된 서버라면 아래 「내 서버에서 24시간 쓰기」를 따른다.

## 봇 쓰는 법

| 명령 | 하는 일 |
| --- | --- |
| `/new` | 예약 만들기: 정류소 이름(예: `강남역`) → 정류소 버튼(또는 표지판의 5자리 정류소 번호, 예: `22173`) → 버스 번호 → 요일(평일·매일·직접) → 시작·끝 시각 → 3/5정거장 전 → `등록` |
| `/now 22173 146` | 지금 도착 보기: 정류소 번호와 버스 번호를 보내면 `🚌 146번 · 강남역10번출구: 첫차 4정거장 전(약 7분), 다음 차 9정거장 전(약 18분)`처럼 답한다. `/now 22173`만 보내면 버스 버튼이 나온다 |
| `/list` | 내 예약 목록(앞에 붙은 번호를 아래 명령에 쓴다). 예약마다 「지금 보기」 버튼이 있다 |
| `/off n`, `/on n` | n번 예약 끄기·다시 켜기 |
| `/delete n` | n번 예약 지우기 |
| `/pause` | 오늘만 알림 쉬기 |
| `/cancel` | 하던 `/new` 대화 그만두기 |

「지금 보기」(`/now`, `/list` 버튼)는 한 사람이 하루 20번까지다. 예약 알림에 쓸 조회를 남기려고, 오늘 남은 버스 API 호출이 하루 한도의 30% 아래로 내려가면 「지금 보기」만 멈춘다. 두 값은 `.env`의 `NOW_DAILY_LIMIT`, `NOW_MIN_QUOTA_PERCENT`로 바꾼다.

알림 규칙:

- 예약한 시간대에만 1분마다 보고, 버스가 정한 정거장 수 안으로 **새로 들어오면** 알린다. 예약을 처음 볼 때 이미 가까이 와 있던 버스는 막 지나가는 버스로 보고 알리지 않는다(다음 버스 기준).
- 같은 버스로는 한 번만 알리고, 예약 하나에 하루 최대 3회.
- 1인당 예약 5개. 시간대는 한국 시간만이고 자정을 넘는 시간대(예: 23:30~00:30)는 두 예약으로 나눠 건다. 끝 시각 `24:00`은 하루 끝까지.

## (선택) 내 서버에서 24시간 쓰기

`deploy/`에 서버 한 대용 구성(docker compose + HTTPS 인증서를 자동으로 받는 Caddy + 텔레그램이 내 서버로 메시지를 보내는 웹훅)이 있다. 도메인이 없으면 [sslip.io](https://sslip.io)로 서버 IP를 주소로 쓸 수 있다. 설치 순서와 환경 파일은 [docs/deploy.md](docs/deploy.md), 백업·되돌리기·관리 페이지는 [docs/operations.md](docs/operations.md)에 있다.

## 제한

- **서울 버스만** 된다(서울특별시 버스정보 Open API). 경기·인천 노선도 서울 정류소를 지나면 보이지만, 다른 지역 정류소는 없다.
- **하루 호출 한도**: 개발계정은 서비스마다 하루 1,000회. 도착 조회는 예약 수가 아니라 정류소 수 × 감시 시간(분)만큼 부르므로, 정류소 2곳을 하루 1시간씩이면 약 120회다. 「지금 보기」도 같은 한도를 쓴다(30초 안에 다시 본 정류소는 새로 부르지 않는다). 한도를 넘으면 그날 남은 조회를 멈춘다. 정류소 목록은 하루 900회 안에서 나눠 받아, 첫날에는 일부 노선이 아직 안 보일 수 있다. 더 필요하면 data.go.kr에서 운영계정으로 올린다.
- **봇 토큰 하나 = 실행 하나**: 텔레그램은 한 봇의 메시지를 한 곳에만 준다. 같은 토큰으로 두 곳을 함께 돌리지 않는다. 특히 서버에서 돌고 있는 봇 토큰으로 내 컴퓨터에서 켜면, 시작할 때 서버 쪽 연결(웹훅)을 지워 **서버 봇이 메시지를 못 받게 된다**. 시험용은 BotFather로 봇을 하나 더 만들어 쓴다.

## 라이선스

[MIT](LICENSE). 보안 문제는 [SECURITY.md](SECURITY.md)로 알려 주세요.
