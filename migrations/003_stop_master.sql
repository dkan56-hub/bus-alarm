-- 정류소 마스터 동기화(seoul 모드). stops.id는 정류소 고유번호(arsId, 5자리)다.
ALTER TABLE stops
    ADD COLUMN next_stop text,          -- 다음 정류소 이름. 같은 이름의 길 건너 정류소를 구분한다
    ADD COLUMN synced_at timestamptz;   -- 마지막 동기화 시각(시드는 NULL)
