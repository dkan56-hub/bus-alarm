#!/bin/sh
# 개발·테스트용 정류소·노선 시드. BUS_API_MODE=fake(기본)일 때만 넣는다.
# seoul 모드는 엔진이 공공 API로 하루 1회 동기화한다(internal/engine/stopsync.go).
# PostgreSQL 컨테이너가 빈 볼륨에서 처음 뜰 때 실행된다(compose가 postgres에 BUS_API_MODE를 넘긴다).
# 실행 권한이 없으면 entrypoint가 source하므로 exit를 쓰지 않는다.
if [ "${BUS_API_MODE:-fake}" != fake ]; then
    echo "seed: BUS_API_MODE=$BUS_API_MODE, skipped"
else
psql -v ON_ERROR_STOP=1 --username "$POSTGRES_USER" --dbname "$POSTGRES_DB" <<'SQL'
INSERT INTO stops (id, name) VALUES
    ('ST100', '강남역'),
    ('ST101', '강남역.신논현역 방면'),
    ('ST200', '시청앞'),
    ('ST300', '서울역버스환승센터');
INSERT INTO routes (route_no, name) VALUES
    ('146', '146번'),
    ('360', '360번'),
    ('402', '402번'),
    ('740', '740번');
INSERT INTO stop_routes (stop_id, route_no) VALUES
    ('ST100', '146'), ('ST100', '360'),
    ('ST101', '146'), ('ST101', '740'),
    ('ST200', '146'), ('ST200', '402'),
    ('ST300', '402'), ('ST300', '740');
SQL
fi
