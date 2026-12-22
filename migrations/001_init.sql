-- 정류소·노선 마스터. fake 모드는 002_seed.sh, seoul 모드는 엔진의 하루 1회 동기화로 채운다.
CREATE TABLE stops (
    id   text PRIMARY KEY,           -- 정류소 고유번호(서울 arsId)
    name text NOT NULL
);

CREATE TABLE routes (
    route_no text PRIMARY KEY,       -- 버스 번호(공공 API 결과와 비교하는 값)
    name     text NOT NULL
);

CREATE TABLE stop_routes (
    stop_id  text NOT NULL REFERENCES stops(id),
    route_no text NOT NULL REFERENCES routes(route_no),
    PRIMARY KEY (stop_id, route_no)
);

CREATE TABLE users (
    id         bigserial PRIMARY KEY,
    chat_id    bigint NOT NULL UNIQUE,  -- 텔레그램 chat_id
    pause_date date,                    -- /pause: 이 날짜(서울)에는 알리지 않는다
    created_at timestamptz NOT NULL DEFAULT now()
);

CREATE TABLE reservations (
    id           bigserial PRIMARY KEY,
    user_id      bigint NOT NULL REFERENCES users(id),
    stop_id      text NOT NULL,
    route_no     text NOT NULL,
    weekdays     smallint[] NOT NULL,          -- 0=일 … 6=토
    start_time   time NOT NULL,
    end_time     time NOT NULL,
    stops_before smallint NOT NULL,            -- N정거장 이내면 알림
    timezone     text NOT NULL DEFAULT 'Asia/Seoul',
    active       boolean NOT NULL DEFAULT true,
    paused_reason text,                        -- 'user'(/off), 'blocked'(텔레그램 403)
    deleted_at   timestamptz,                  -- /delete. 발송 기록을 남기려고 행은 지우지 않는다
    created_at   timestamptz NOT NULL DEFAULT now(),
    FOREIGN KEY (stop_id, route_no) REFERENCES stop_routes(stop_id, route_no),
    CHECK (start_time < end_time),             -- MVP: 자정을 넘는 시간대는 받지 않는다
    CHECK (stops_before BETWEEN 1 AND 20),
    CHECK (cardinality(weekdays) > 0 AND weekdays <@ ARRAY[0,1,2,3,4,5,6]::smallint[])
);
CREATE INDEX reservations_active ON reservations (active) WHERE active AND deleted_at IS NULL;
CREATE INDEX reservations_user ON reservations (user_id) WHERE deleted_at IS NULL;

CREATE TABLE deliveries (
    id             bigserial PRIMARY KEY,
    reservation_id bigint NOT NULL REFERENCES reservations(id),
    service_date   date NOT NULL,
    vehicle_id     text NOT NULL,
    sent_at        timestamptz NOT NULL,
    delay_ms       integer NOT NULL,           -- 도착 판정 → 텔레그램 응답까지
    UNIQUE (reservation_id, service_date, vehicle_id)
);
