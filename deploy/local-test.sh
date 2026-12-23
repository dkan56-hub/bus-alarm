#!/usr/bin/env bash
# 서버 없이 로컬 Docker에서 배포 구성을 검증한다: 이미지 빌드 → Caddy(HTTP) + 운영·스테이징 스택을 동시에
# → ① check.sh 두 벌 → ② scenario.sh(스테이징). 텔레그램은 가짜, 비밀 값은 모두 임시 값이다.
#   deploy/local-test.sh          끝나면 모두 내린다(볼륨 포함)
#   KEEP=1 deploy/local-test.sh   띄운 채로 둔다. 정리: KEEP=1로 남긴 뒤 deploy/local-test.sh down
# 호스트 포트: 18080(Caddy), 18081·18083(가짜 버스), 18082·18084(가짜 텔레그램). 8080·5432 등은 쓰지 않는다.
set -euo pipefail
cd "$(dirname "$0")/.."
dir=${TMPDIR:-/tmp}/busalarm-local-test
repo=busalarm-local/bus-alarm tag=test
edge() { docker compose -p busalarm-edge -f deploy/compose.edge.yml --env-file "$dir/edge.env" "$@"; }
down() {
    for e in production staging; do
        [ -f "$dir/$e.env" ] && docker compose -f deploy/compose.yml --env-file "$dir/$e.env" --profile '*' down -v --remove-orphans
    done
    [ -f "$dir/edge.env" ] && edge down -v
    rm -rf "$dir"
}
[ "${1:-}" = down ] && { down; exit 0; }

mkdir -p "$dir"
for app in api engine fakes; do
    docker build -q --build-arg APP=$app -t "$repo-$app:$tag" . >/dev/null
done
printf 'PROD_SITE=http://prod.localhost\nSTAGING_SITE=http://staging.localhost\nHTTP_PORT=18080\nHTTPS_PORT=18443\n' >"$dir/edge.env"
appenv() { # appenv <프로젝트> <app_env> <가짜 버스 포트> <가짜 텔레그램 포트> <사이트>
    cat <<ENV
COMPOSE_PROJECT_NAME=$1
COMPOSE_PROFILES=fakebus,faketelegram
IMAGE_REPO=$repo
PUBLIC_URL=http://$5.localhost:18080
APP_ENV=$2
POSTGRES_PASSWORD=local-$RANDOM
INTERNAL_API_TOKEN=local-$RANDOM
TELEGRAM_API_URL=http://faketelegram:8080
FAKE_TELEGRAM_URL=http://127.0.0.1:$4
TELEGRAM_BOT_TOKEN=local-token
TELEGRAM_WEBHOOK_SECRET=local-secret-$RANDOM
BUS_API_MODE=fake
FAKEBUS_PORT=127.0.0.1:$3
FAKETELEGRAM_PORT=127.0.0.1:$4
ADMIN_GITHUB_ALLOW=nobody
GITHUB_CLIENT_ID=local
GITHUB_CLIENT_SECRET=local
ADMIN_SESSION_KEY=local-session-key-local-session-key
ENV
}
appenv busalarm production 18083 18084 prod >"$dir/production.env"
appenv busalarm-staging staging 18081 18082 staging >"$dir/staging.env"
trap '[ "${KEEP:-}" = 1 ] || down' EXIT

edge up -d
PULL=0 deploy/deploy.sh "$dir/production.env" "$tag"
PULL=0 deploy/deploy.sh "$dir/staging.env" "$tag"
deploy/check.sh "$dir/production.env"
deploy/check.sh "$dir/staging.env"
deploy/scenario.sh "$dir/staging.env" 111
echo "local-test: passed"
