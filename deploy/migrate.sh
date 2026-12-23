#!/bin/sh
# migrations/의 파일을 이름 순서로 한 번씩만 적용한다(schema_migrations에 기록).
# compose의 migrate 서비스(postgres 이미지, PG* 환경 변수)로 실행한다. 새 스키마는 새 파일로만 추가한다.
set -eu
psql -qv ON_ERROR_STOP=1 -c "CREATE TABLE IF NOT EXISTS schema_migrations (name text PRIMARY KEY, applied_at timestamptz NOT NULL DEFAULT now())"
for f in /migrations/*; do
    n=$(basename "$f")
    [ -n "$(psql -tAc "SELECT 1 FROM schema_migrations WHERE name = '$n'")" ] && continue
    echo "migrate: $n"
    case "$n" in
    *.sql) psql -qv ON_ERROR_STOP=1 -1 -f "$f" -c "INSERT INTO schema_migrations (name) VALUES ('$n')" ;;
    *.sh) sh "$f" && psql -qc "INSERT INTO schema_migrations (name) VALUES ('$n')" ;;
    *) echo "migrate: unknown file $n" >&2; exit 1 ;;
    esac
done
echo "migrate: done ($(psql -tAc 'SELECT count(*) FROM schema_migrations') applied)"
