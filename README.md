# bus-alarm

한 번 예약하면 매일 정해진 시간대에 서버가 버스를 대신 지켜보다가 텔레그램으로 알려 주는 예약형 버스 도착 알림 서비스.

- 기획·결정의 정본: 비공개 Notion SSOT(ADR 포함)
- 구성: 텔레그램 봇(예약 요청·응답), 운영자 관리 페이지, 서버(알림 API + 알림 엔진, PostgreSQL, Redis)
- 언어: Go(API·엔진), React + TypeScript(관리 페이지, 아직 없음)
- 아키텍처 구조도: _(링크 자리: 공개 가능한 구조도를 만들면 여기에 연결)_

## 실행 (docker compose, 가짜 텔레그램)

외부 서비스는 가짜로 뜬다(가짜 공공 버스 API, 받은 메시지를 기록만 하는 가짜 텔레그램). 토큰이 필요 없다.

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

시드 정류소: `ST100` 강남역(146, 360), `ST101` 강남역.신논현역 방면(146, 740), `ST200` 시청앞(146, 402), `ST300` 서울역버스환승센터(402, 740). `migrations/002_seed.sql`.

## 실제 텔레그램으로 확인하는 법

버스 도착 정보는 계속 가짜 API를 쓰고, 텔레그램만 실제로 바꾼다. 업데이트는 long polling으로 받으므로 공개 URL이 필요 없다.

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
6. 다음 정각 분(최대 1분)에 봇이 `🚌 146번이 강남역 2정거장 전이에요.`를 보낸다. 같은 차량으로는 다시 오지 않는다. 다시 받으려면 `vehicleId`를 바꿔 PUT한다(예약 하나에 하루 최대 3회).
7. 끝나면 `docker compose -f docker-compose.yml -f docker-compose.telegram.yml down -v`.

같은 봇 토큰으로 long polling은 한 프로세스만 돌릴 수 있다(api 1대). 운영에서는 웹훅을 쓴다: `TELEGRAM_UPDATES=webhook`, `TELEGRAM_WEBHOOK_SECRET`(임의 문자열), `TELEGRAM_WEBHOOK_URL=https://<공개 주소>/telegram/webhook`. 시작할 때 setWebhook을 등록하고, 비밀 헤더가 맞는 요청만 받는다.

## 봇 명령

`/start` 사용자 연결·사용법, `/new` 대화형 예약(정류소 이름 → 후보 버튼 → 버스 번호 → 평일/매일/직접 → 시작·끝 시각 → 3/5정거장 전 → 확인), `/list`, `/off n`, `/on n`, `/delete n`, `/pause`(오늘만 쉬기), `/cancel`. 대화 진행 상태는 Redis에 10분 동안 둔다. 1인당 예약 5개, 자정을 넘는 시간대는 거절, 예약 하나에 하루 최대 3회 알림.

## 구조

```
cmd/api        알림 API 실행 단위: 헬스 체크, 예약 내부 API, 텔레그램 봇(polling|webhook)
cmd/engine     알림 엔진 실행 단위(여러 대 가능)
cmd/fakes      가짜 공공 버스 API / 가짜 텔레그램 (FAKE=bus|telegram)
internal/domain    예약 규칙(요일·시간대, 서울 시간), 알림 조건(N정거장 이내), 멱등 키
internal/engine    scheduler → grouper → poller → judge → sender, 지표
internal/adapters  postgres, redis(Streams 소비·잠금·속도 제한), busapi, telegram
internal/api       API HTTP 처리기
internal/bot       텔레그램 봇 대화(/start, /new, /list …)
migrations/        스키마와 시드(SQL)
```

알림 엔진 흐름:

1. **스케줄러**: 1분마다. `lock:schedule:{분}` 잠금으로 엔진이 여러 대여도 그 분에는 한 대만 돈다. 지금 감시 시간대(서울 기준 요일·시각)에 들어온 활성 예약을 고른다(오늘 /pause한 사용자 제외).
2. **정류소별 묶기**: 같은 정류소 예약을 작업 하나로 묶어 조회 큐(Redis Stream `poll`)에 넣는다. 공공 API 호출 수는 예약 수가 아니라 정류소 수에 비례한다.
3. **조회 워커**: 읽기 루프 1개 + 채널 + 처리기 N개. 정류소 결과를 30초 캐시하고, 공공 API 하루 호출 한도(`quota:busapi:{날짜}`)를 넘으면 건너뛰고 지표에 남긴다.
4. **도착 판정**: 정류소 결과를 예약마다 펼쳐 조건을 보고, 예약당 하루 3회 상한(`daily:{예약}:{날짜}`) 안에서 멱등 키 `sent:{예약}:{날짜}:{차량}`(SET NX EX 86400)을 처음 잡은 경우에만 발송 큐(`send`)에 넣는다. 상한 확인·키 잡기·큐 넣기는 Lua 스크립트 하나로 함께 한다.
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
```

PR 검사(GitHub Actions `ci`): gofmt, go vet, golangci-lint, 단위 테스트, 통합 테스트, api·engine 이미지 빌드.

## MVP에서 정한 것

- 시간대는 `Asia/Seoul`만. 자정을 넘는 시간대(예: 23:30~00:30)는 받지 않는다. 두 예약으로 나눠 등록한다. 끝 시각 `24:00`은 하루 끝까지.
- 마이그레이션은 PostgreSQL 컨테이너 초기화 스크립트로 처음 한 번만 실행한다. 운영 전에 마이그레이션 도구를 붙인다.
- 마이그레이션이 아직 운영 DB에 적용된 적이 없어 001_init.sql을 직접 고쳐 왔다. 첫 배포 후에는 새 파일로만 바꾼다.
- 봇 답장은 발송 큐를 거치지 않고 바로 보낸다(대화형이라 양이 적다). 사용자가 많아지면 같은 속도 제한을 건다.
- 실제 공공 API 연결, 관리 페이지, GHCR 푸시·배포는 다음 작업.
