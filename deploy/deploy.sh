#!/usr/bin/env bash
# 앱 스택 하나를 이미지 태그로 올린다: 이미지 받기 → 마이그레이션 → 컨테이너 교체.
#   deploy/deploy.sh /srv/bus-alarm/staging/app.env <태그>
# 되돌리기도 같다(이전 태그로 다시 실행). 올린 태그는 <app.env>.tags에 한 줄씩 남는다.
# PULL=0이면 이미지를 받지 않는다(로컬에서 빌드한 이미지로 검증할 때).
set -euo pipefail
env_file=$(cd "$(dirname "$1")" && pwd)/$(basename "$1")
tag=${2:?usage: deploy.sh <app.env> <image tag>}
export IMAGE_TAG=$tag
compose() { docker compose -f "$(dirname "$0")/compose.yml" --env-file "$env_file" "$@"; }

[ "${PULL:-1}" = 0 ] || compose pull -q
compose run --rm migrate
compose up -d --remove-orphans --wait --wait-timeout 120
echo "$(date -u +%FT%TZ) $tag" >>"$env_file.tags"
docker image prune -f >/dev/null
echo "deployed $tag ($(grep -m1 '^COMPOSE_PROJECT_NAME=' "$env_file" | cut -d= -f2))"
