#!/usr/bin/env bash
# 운영 DB 매일 백업: pg_dump → gzip → S3 호환 버킷. 매일분 7일, 주간분(일요일) 4주 보관.
#   deploy/backup.sh <backup.env> [프로젝트 이름, 기본 busalarm]
# 서버 cron(server-setup.sh가 등록)이 매일 04:30(KST)에 부른다. aws CLI는 amazon/aws-cli 이미지로 쓴다.
# 복구: docs/operations.md 「복구(DB 백업에서)」.
set -euo pipefail
env_file=$(cd "$(dirname "$1")" && pwd)/$(basename "$1")
p=${2:-busalarm}
set -a; . "$env_file"; set +a
today=$(TZ=Asia/Seoul date +%F)
tmp=$(mktemp -d)
trap 'rm -rf "$tmp"' EXIT
s3() {
    docker run --rm --network host -v "$tmp":/b --env-file "$env_file" amazon/aws-cli \
        ${S3_ENDPOINT:+--endpoint-url "$S3_ENDPOINT"} s3 "$@"
}

docker exec "$p-postgres-1" pg_dump -U busalarm -d busalarm --clean --if-exists | gzip >"$tmp/db.sql.gz"
gzip -t "$tmp/db.sql.gz"
s3 cp --only-show-errors /b/db.sql.gz "s3://$BACKUP_BUCKET/daily/$today.sql.gz"
# 일요일분은 weekly에도 둔다(BACKUP_WEEKLY=1이면 요일과 상관없이).
if [ "$(TZ=Asia/Seoul date +%u)" = 7 ] || [ -n "${BACKUP_WEEKLY:-}" ]; then
    s3 cp --only-show-errors /b/db.sql.gz "s3://$BACKUP_BUCKET/weekly/$today.sql.gz"
fi
echo "backup: $today ($(du -h "$tmp/db.sql.gz" | cut -f1))"

# 보관 기간 정리. 파일 이름의 날짜(YYYY-MM-DD)가 기준보다 오래되면 지운다(문자열 비교 = 날짜 비교).
prune() { # prune <접두사> <보관 일수>
    local cutoff
    cutoff=$(TZ=Asia/Seoul date -d "-$2 days" +%F 2>/dev/null || TZ=Asia/Seoul date -v-"$2"d +%F)
    { s3 ls "s3://$BACKUP_BUCKET/$1/" || true; } | awk '{print $4}' | while read -r f; do
        if [ -n "$f" ] && [[ "${f%.sql.gz}" < "$cutoff" ]]; then
            s3 rm --only-show-errors "s3://$BACKUP_BUCKET/$1/$f"
            echo "backup: pruned $1/$f"
        fi
    done
}
prune daily 7
prune weekly 28
