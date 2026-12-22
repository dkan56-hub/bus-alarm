-- 개발·테스트용 시드. 실제 정류소·노선 동기화(공공 API)로 대체한다.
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
