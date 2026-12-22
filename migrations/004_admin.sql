-- 관리 페이지: 발송 결과, 운영자 실행 기록, 부하 테스트 결과.

-- 발송 기록에 결과·시도 수·남은 정류장을 남긴다. 403(차단)은 지연 없이 기록한다.
ALTER TABLE deliveries
    ADD COLUMN result          text NOT NULL DEFAULT 'sent' CHECK (result IN ('sent', 'blocked')),
    ADD COLUMN attempts        smallint NOT NULL DEFAULT 1,
    ADD COLUMN remaining_stops smallint,
    ALTER COLUMN delay_ms DROP NOT NULL;
CREATE INDEX deliveries_sent_at ON deliveries (sent_at DESC);

-- 운영자가 관리 페이지에서 한 쓰기 동작(예약 켜기/끄기, DLQ 다시 보내기/버리기).
CREATE TABLE admin_audit (
    id     bigserial PRIMARY KEY,
    actor  text NOT NULL,             -- GitHub 로그인(개발 모드는 'dev(local)')
    action text NOT NULL,             -- reservation.on|reservation.off|dlq.retry|dlq.discard
    target text NOT NULL,             -- 예약 id 또는 DLQ 항목 id
    detail jsonb,
    at     timestamptz NOT NULL DEFAULT now()
);

-- 부하 테스트(k6) 회차별 결과. k6 실행 스크립트가 넣는다.
CREATE TABLE load_test_runs (
    id           bigserial PRIMARY KEY,
    ran_at       timestamptz NOT NULL DEFAULT now(),
    reservations integer NOT NULL,
    stops        integer NOT NULL,
    engines      integer NOT NULL,     -- 엔진 대수
    send_workers integer NOT NULL,     -- 엔진 1대의 발송 처리기 수
    sent         integer NOT NULL,     -- 발송 수
    p50_ms       integer NOT NULL,
    p95_ms       integer NOT NULL,
    note         text
);
