// Package postgres는 예약·사용자·발송 기록 저장소다.
package postgres

import (
	"context"
	"errors"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/dkan56-hub/bus-alarm/internal/domain"
)

var (
	ErrNotFound = errors.New("not found")
	// ErrUnknownStopRoute는 정류소·노선 마스터에 없는 조합이다.
	ErrUnknownStopRoute = errors.New("unknown stop/route")
)

type Store struct{ Pool *pgxpool.Pool }

func Open(ctx context.Context, url string) (*Store, error) {
	pool, err := pgxpool.New(ctx, url)
	if err != nil {
		return nil, err
	}
	return &Store{Pool: pool}, nil
}

func (s *Store) Close() { s.Pool.Close() }

const selectReservation = `
SELECT r.id, u.chat_id, r.stop_id, r.route_no, r.weekdays,
       extract(epoch FROM r.start_time)::int / 60, extract(epoch FROM r.end_time)::int / 60,
       r.stops_before, r.active
FROM reservations r JOIN users u ON u.id = r.user_id`

func scan(row pgx.Row) (domain.Reservation, error) {
	var r domain.Reservation
	var days []int16
	var start, end int
	err := row.Scan(&r.ID, &r.ChatID, &r.StopID, &r.RouteNo, &days, &start, &end, &r.StopsBefore, &r.Active)
	if errors.Is(err, pgx.ErrNoRows) {
		return r, ErrNotFound
	}
	r.Start, r.End = domain.Clock(start), domain.Clock(end)
	for _, d := range days {
		r.Weekdays = append(r.Weekdays, time.Weekday(d))
	}
	return r, err
}

func collect(rows pgx.Rows, err error) ([]domain.Reservation, error) {
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []domain.Reservation
	for rows.Next() {
		r, err := scan(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

// ActiveReservations는 활성 예약 전체다. 시간대 판단은 domain.WatchingAt이 한다.
// ponytail: 매분 활성 예약 전체를 읽는다. 수만 건을 넘으면 요일·시각 조건을 SQL로 내린다.
func (s *Store) ActiveReservations(ctx context.Context) ([]domain.Reservation, error) {
	return collect(s.Pool.Query(ctx, selectReservation+` WHERE r.active ORDER BY r.id`))
}

func (s *Store) Reservation(ctx context.Context, id int64) (domain.Reservation, error) {
	return scan(s.Pool.QueryRow(ctx, selectReservation+` WHERE r.id = $1`, id))
}

func (s *Store) ReservationsByChat(ctx context.Context, chatID int64) ([]domain.Reservation, error) {
	return collect(s.Pool.Query(ctx, selectReservation+` WHERE u.chat_id = $1 ORDER BY r.id`, chatID))
}

// CreateReservation은 사용자를 없으면 만들고 예약을 저장한다. r.Validate()는 호출자가 먼저 부른다.
func (s *Store) CreateReservation(ctx context.Context, r domain.Reservation) (domain.Reservation, error) {
	days := make([]int16, len(r.Weekdays))
	for i, d := range r.Weekdays {
		days[i] = int16(d)
	}
	err := s.Pool.QueryRow(ctx, `
WITH u AS (
  INSERT INTO users (chat_id) VALUES ($1)
  ON CONFLICT (chat_id) DO UPDATE SET chat_id = EXCLUDED.chat_id
  RETURNING id)
INSERT INTO reservations (user_id, stop_id, route_no, weekdays, start_time, end_time, stops_before)
SELECT u.id, $2, $3, $4, make_interval(mins => $5)::time, CASE WHEN $6 = 1440 THEN '24:00'::time ELSE make_interval(mins => $6)::time END, $7
FROM u RETURNING id`,
		r.ChatID, r.StopID, r.RouteNo, days, int(r.Start), int(r.End), r.StopsBefore).Scan(&r.ID)
	var pgErr *pgconn.PgError
	if errors.As(err, &pgErr) && pgErr.Code == "23503" { // foreign_key_violation
		return r, ErrUnknownStopRoute
	}
	r.Active = err == nil
	return r, err
}

// Deactivate는 사용자가 예약을 끈다.
func (s *Store) Deactivate(ctx context.Context, id int64) error {
	tag, err := s.Pool.Exec(ctx, `UPDATE reservations SET active = false, paused_reason = 'user' WHERE id = $1`, id)
	if err == nil && tag.RowsAffected() == 0 {
		return ErrNotFound
	}
	return err
}

// PauseChat은 봇을 차단한(텔레그램 403) 사용자의 예약을 모두 일시 중지한다.
func (s *Store) PauseChat(ctx context.Context, chatID int64) (int64, error) {
	tag, err := s.Pool.Exec(ctx, `
UPDATE reservations SET active = false, paused_reason = 'blocked'
WHERE active AND user_id = (SELECT id FROM users WHERE chat_id = $1)`, chatID)
	return tag.RowsAffected(), err
}

// RecordDelivery는 발송 기록을 남긴다. 같은 (예약, 날짜, 차량)은 한 번만.
func (s *Store) RecordDelivery(ctx context.Context, reservationID int64, date, vehicleID string, sentAt time.Time, delay time.Duration) error {
	_, err := s.Pool.Exec(ctx, `
INSERT INTO deliveries (reservation_id, service_date, vehicle_id, sent_at, delay_ms)
VALUES ($1, $2, $3, $4, $5) ON CONFLICT DO NOTHING`,
		reservationID, date, vehicleID, sentAt, delay.Milliseconds())
	return err
}
