# 서버 배포

내 서버에 올려 24시간 쓰는 방법이다. 내 컴퓨터에서만 쓰려면 [README](../README.md)로 충분하다. 백업·되돌리기·복구·관리 페이지는 [operations.md](operations.md).

## 내 서버에 올리기(포크해 쓰는 사람)

`deploy/`에 서버 한 대용 구성이 있다: docker compose + 입구 Caddy(HTTPS 인증서 자동) + 웹훅(텔레그램이 내 서버로 메시지를 보내는 방식). 도메인이 없으면 [sslip.io](https://sslip.io)로 서버 IP를 주소로 쓸 수 있다(예: IP가 `203.0.113.7`이면 `203-0-113-7.sslip.io`, 스테이징은 `staging.203-0-113-7.sslip.io`). 설치 순서·환경 파일은 아래 [「이 저장소의 운영 구성」](#이-저장소의-운영-구성)을 따른다. 저장소를 포크해 쓰면 이미지는 내 계정의 GHCR(`ghcr.io/<내 계정>/bus-alarm-*`)로 올라가고, 저장소 변수 `DEPLOY_ENABLED=true`를 넣기 전에는 자동 배포가 돌지 않는다.

서버(웹훅)에서 돌고 있는 봇 토큰으로 다른 곳에서 long polling을 켜면 시작할 때 웹훅을 지워 버려 서버 봇이 메시지를 못 받게 된다. 이 저장소도 운영 봇과 스테이징 봇을 따로 둔다.

## 이 저장소의 운영 구성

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
| `deploy/scenario.sh <app.env> <채팅 id> [주소]` | ② 웹훅 요청 흉내로 `/now` 조회(캐시·횟수 확인) → `/new` 예약 → 가짜 도착 정보 변경 → 발송 기록 확인 → 테스트 예약 정리. 다음 버스 기준, 같은 차량 1회, 발송 지연 5초 이내 확인 |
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
9. **관리 페이지 GitHub OAuth 앱 2개**(운영·스테이징, 콜백 `<PUBLIC_URL>/admin/auth/callback`). [operations.md 「GitHub 로그인 설정」](operations.md#github-로그인-설정로컬-외-환경) 참고.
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

### 로컬에서 배포 구성 검증

```sh
deploy/local-test.sh          # 이미지 빌드 → Caddy(HTTP) + 운영·스테이징 동시 → ①② → 모두 내림(약 5분)
KEEP=1 deploy/local-test.sh   # 띄운 채로 둔다. http://staging.localhost:18080/healthz. 정리: deploy/local-test.sh down
```

호스트 포트 18080~18084만 쓴다(기본 개발 스택의 8080·5432 등과 겹치지 않음). 텔레그램은 가짜다. 노트북이 잠자기에 들어가면 Docker가 멈춰 시나리오가 시간 초과로 실패하므로 `caffeinate -is deploy/local-test.sh`로 돌린다.
