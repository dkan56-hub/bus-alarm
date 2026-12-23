#!/usr/bin/env bash
# ① 배포 직후 자동 점검. 서버와 로컬 compose 모두에서 돈다(Docker가 있는 호스트에서 실행).
#   deploy/check.sh <app.env> [API 주소]   (API 주소 기본값: app.env의 PUBLIC_URL)
# DB·Redis는 app.env의 COMPOSE_PROJECT_NAME 컨테이너로 접속한다. 하나라도 실패하면 종료 코드 1.
set -uo pipefail
env_file=$1
set -a; . "$env_file"; set +a
url=${2:-$PUBLIC_URL}
p=$COMPOSE_PROJECT_NAME
here=$(dirname "$0")
sql() { docker exec -i "$p-postgres-1" psql -U busalarm -d busalarm -tAc "$1"; }
rcli() { docker exec -i "$p-redis-1" redis-cli "$@"; }
code() { curl -s -o /dev/null -w '%{http_code}' "$@"; }

fails=0
check() { # check <이름> <결과> <조건 명령...>
    local name=$1 got=$2; shift 2
    if "$@"; then r="✅"; else r="❌"; fails=$((fails + 1)); fi
    echo "$r $name: $got"
}

h=$(code "$url/healthz")
check "헬스(/healthz)" "$h" [ "$h" = 200 ]

applied=$(sql "SELECT count(*) FROM schema_migrations" 2>/dev/null || echo 0)
files=$(find "$here/../migrations" -maxdepth 1 -type f | wc -l | tr -d ' ')
check "마이그레이션" "$applied/$files 적용" [ "$applied" = "$files" ]

# 엔진은 10초마다 하트비트를 남긴다. 막 올라온 직후를 위해 30초까지 기다린다.
for _ in $(seq 15); do
    engines=$(rcli ZCOUNT engines $(($(date +%s) - 30)) +inf)
    [ "${engines:-0}" -ge 2 ] && break
    sleep 2
done
check "엔진 하트비트" "${engines:-0}대" [ "${engines:-0}" -ge 2 ]

a=$(code "$url/admin/api/dashboard")
check "관리 API 무인증" "$a" [ "$a" = 401 ]

w=$(code -X POST -d '{}' "$url/telegram/webhook")
check "웹훅 비밀 헤더 없이" "$w" [ "$w" = 401 ]

# 가짜 텔레그램은 컨테이너 안 주소라 호스트에서는 FAKE_TELEGRAM_URL로 부른다. 서버 app.env에는 둘 다 없어 실제 API를 쓴다. 토큰이 든 주소는 출력하지 않는다.
# api는 서버가 뜬 뒤에 setWebhook을 하므로 막 교체된 직후를 위해 3초마다 30초까지 기다린다.
want="$PUBLIC_URL/telegram/webhook"
for _ in $(seq 10); do
    info=$(curl -s "${FAKE_TELEGRAM_URL:-${TELEGRAM_API_URL:-https://api.telegram.org}}/bot$TELEGRAM_BOT_TOKEN/getWebhookInfo" | sed 's#\\/#/#g')
    grep -q "\"url\":\"$want\"" <<<"$info" && break
    sleep 3
done
hook_err=$(printf '%s' "$info" | grep -o '"last_error_message":"[^"]*"' || true)
check "텔레그램 웹훅 등록" "${hook_err:-오류 없음}" grep -q "\"url\":\"$want\"" <<<"$info"

if [ "$fails" != 0 ]; then echo "check: $fails failed ($p)"; exit 1; fi
echo "check: all passed ($p)"
