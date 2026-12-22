-- 개발·테스트용 시드. 실제 정류소·노선 동기화로 대체한다.
INSERT INTO stops (id, name) VALUES
    ('ST100', '강남역'),
    ('ST200', '시청앞');
INSERT INTO routes (route_no, name) VALUES
    ('146', '146번'),
    ('360', '360번');
INSERT INTO stop_routes (stop_id, route_no) VALUES
    ('ST100', '146'), ('ST100', '360'), ('ST200', '146');
