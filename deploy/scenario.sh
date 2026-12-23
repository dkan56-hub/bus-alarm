#!/usr/bin/env bash
# ② 시나리오 자동 테스트(스테이징·로컬). 텔레그램 웹훅 요청을 흉내 내 /new로 예약하고, 가짜 버스 API의 도착
# 정보를 바꿔 알림이 끝까지 가는지 본다. 목표 5분 이내(대기는 엔진의 1분 주기 두세 번).
#   deploy/scenario.sh <app.env> <테스트 채팅 id> [API 주소]
# 확인: 다음 버스 기준(등록 전부터 조건 안에 있던 차량은 알리지 않음), 새 차량 알림 1회와 발송 기록,
#       발송 지연 5초 이내, 같은 차량 1회(한 주기 더 기다려도 두 번째 발송 없음). 끝나면 테스트 예약을 지운다.
# 봇의 답장·알림은 app.env의 텔레그램으로 실제 발송된다(스테이징: 스테이징 봇 → 테스트 채팅).
# 테스트 채팅은 스테이징 봇에 /start를 한 번 보내 둔 계정이어야 한다. FAKE_TELEGRAM_URL이 있으면 받은 알림 수도 센다.
set -euo pipefail
env_file=$1 chat=$2
set -a; . "$env_file"; set +a
url=${3:-$PUBLIC_URL}
p=$COMPOSE_PROJECT_NAME
fakebus=http://${FAKEBUS_PORT:-127.0.0.1:18081}
stop=ST300 route=402 run=$(date +%s)
old=SCN-OLD-$run new=SCN-NEW-$run
start=$SECONDS

sql() { docker exec -i "$p-postgres-1" psql -U busalarm -d busalarm -tAc "$1"; }
rcli() { docker exec -i "$p-redis-1" redis-cli "$@"; }
step() { echo "[$((SECONDS - start))s] $*"; }
fail() { echo "❌ scenario: $*"; exit 1; }
hook() {
    curl -fsS -o /dev/null -H "X-Telegram-Bot-Api-Secret-Token: $TELEGRAM_WEBHOOK_SECRET" \
        -H 'Content-Type: application/json' -d "$1" "$url/telegram/webhook"
}
say() { hook "{\"update_id\":$RANDOM,\"message\":{\"message_id\":1,\"chat\":{\"id\":$chat},\"text\":\"$1\"}}"; }
press() { hook "{\"update_id\":$RANDOM,\"callback_query\":{\"id\":\"scenario\",\"from\":{\"id\":$chat},\"data\":\"$1\"}}"; }
arrivals() { curl -fsS -o /dev/null -X PUT "$fakebus/arrivals?stopId=$stop" -d "{\"arrivals\":[$1]}"; }
bus() { printf '{"routeNo":"%s","vehicleId":"%s","remainingStops":%d}' "$route" "$1" "$2"; }
deliveries() { sql "SELECT count(*) FROM deliveries WHERE reservation_id = $rid ${1:+AND vehicle_id = '$1'}"; }
alerts() { [ -z "${FAKE_TELEGRAM_URL:-}" ] && echo 0 || curl -fsS "$FAKE_TELEGRAM_URL/messages" | { grep -o "\"chatId\":$chat,\"text\":\"🚌" || true; } | wc -l | tr -d ' '; }
wait_for() { # wait_for <초> <설명> <조건 명령...>
    local secs=$1 what=$2 until=$((SECONDS + $1)); shift 2
    while [ "$SECONDS" -lt "$until" ]; do "$@" && return 0; sleep 1; done
    fail "$what: ${secs}초 안에 안 됨"
}
cleanup() {
    sql "UPDATE reservations SET active = false, deleted_at = now()
         WHERE deleted_at IS NULL AND user_id = (SELECT id FROM users WHERE chat_id = $chat)" >/dev/null || true
    arrivals '' || true
}
trap cleanup EXIT
cleanup # 지난 실행이 남긴 테스트 예약 정리(1인 5개 제한)

alerts_before=$(alerts)
step "등록 전부터 조건 안에 있는 차량 $old(2정거장 전)"
arrivals "$(bus "$old" 2)"

step "웹훅으로 /new 대화: 서울역 → $stop → ${route}번 → 매일 00:00~24:00 → 3정거장 전 → 등록"
say /cancel
say /new
say 서울역
press "stop:$stop"
press "route:$route"
press days:all
say 00:00
say 24:00
press stops:3
press confirm:yes
rid=$(sql "SELECT r.id FROM reservations r JOIN users u ON u.id = r.user_id
           WHERE u.chat_id = $chat AND r.deleted_at IS NULL ORDER BY r.id DESC LIMIT 1")
[ -n "$rid" ] || fail "예약이 만들어지지 않음(봇 로그: docker logs $p-api-1)"
step "예약 $rid 등록됨"

has_seen() { [ -n "$(rcli --scan --pattern "seen:$rid:*")" ]; }
wait_for 90 "엔진의 첫 판정" has_seen
step "첫 판정 끝(이미 본 차량으로 둠). 새 차량 $new 진입"
arrivals "$(bus "$old" 2),$(bus "$new" 3)"

delivered() { [ "$(deliveries "$new")" = 1 ]; }
wait_for 90 "새 차량 알림 발송 기록" delivered
delay=$(sql "SELECT delay_ms FROM deliveries WHERE reservation_id = $rid AND vehicle_id = '$new'")
step "알림 발송됨(지연 ${delay}ms)"
[ "$delay" -le 5000 ] || fail "발송 지연 ${delay}ms > 5000ms"
[ "$(deliveries "$old")" = 0 ] || fail "등록 전부터 있던 차량 $old에 알림이 감(다음 버스 기준 위반)"

step "같은 차량 1회 확인: 한 주기 더 기다림"
sleep 65
[ "$(deliveries)" = 1 ] || fail "발송 기록 $(deliveries)건(1건이어야 함)"
if [ -n "${FAKE_TELEGRAM_URL:-}" ]; then
    got=$(($(alerts) - alerts_before))
    [ "$got" = 1 ] || fail "테스트 채팅이 받은 알림 ${got}건(1건이어야 함)"
fi
echo "✅ scenario: passed in $((SECONDS - start))s (예약 $rid, 지연 ${delay}ms)"
