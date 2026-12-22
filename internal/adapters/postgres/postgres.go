// Package postgres는 예약·사용자·발송 기록 저장소다.
package postgres

import (
	"context"
	"errors"
	"strings"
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
	// ErrLimit는 1인당 예약 수(domain.MaxReservationsPerUser)를 넘은 경우다.
	ErrLimit = errors.New("reservation limit reached")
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
SELECT r.id, u.chat_id, r.stop_id, s.name, r.route_no, r.weekdays,
       extract(epoch FROM r.start_time)::int / 60, extract(epoch FROM r.end_time)::int / 60,
       r.stops_before, r.active
FROM reservations r JOIN users u ON u.id = r.user_id JOIN stops s ON s.id = r.stop_id
WHERE r.deleted_at IS NULL`

func scan(row pgx.Row) (domain.Reservation, error) {
	var r domain.Reservation
	var days []int16
	var start, end int
	err := row.Scan(&r.ID, &r.ChatID, &r.StopID, &r.StopName, &r.RouteNo, &days, &start, &end, &r.StopsBefore, &r.Active)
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

// ActiveReservations는 date(서울)에 쉬지 않는 사용자의 활성 예약 전체다. 시간대 판단은 domain.WatchingAt이 한다.
// ponytail: 매분 활성 예약 전체를 읽는다. 수만 건을 넘으면 요일·시각 조건을 SQL로 내린다.
func (s *Store) ActiveReservations(ctx context.Context, date string) ([]domain.Reservation, error) {
	return collect(s.Pool.Query(ctx, selectReservation+`
AND r.active AND u.pause_date IS DISTINCT FROM $1::date ORDER BY r.id`, date))
}

func (s *Store) Reservation(ctx context.Context, id int64) (domain.Reservation, error) {
	return scan(s.Pool.QueryRow(ctx, selectReservation+` AND r.id = $1`, id))
}

func (s *Store) ReservationsByChat(ctx context.Context, chatID int64) ([]domain.Reservation, error) {
	return collect(s.Pool.Query(ctx, selectReservation+` AND u.chat_id = $1 ORDER BY r.id`, chatID))
}

// EnsureUser는 chat_id로 사용자를 연결한다(/start). 이미 있으면 그대로 둔다.
func (s *Store) EnsureUser(ctx context.Context, chatID int64) (int64, error) {
	var id int64
	err := s.Pool.QueryRow(ctx, `
INSERT INTO users (chat_id) VALUES ($1)
ON CONFLICT (chat_id) DO UPDATE SET chat_id = EXCLUDED.chat_id
RETURNING id`, chatID).Scan(&id)
	return id, err
}

// CountReservations는 사용자의 (삭제하지 않은) 예약 수다.
func (s *Store) CountReservations(ctx context.Context, chatID int64) (int, error) {
	var n int
	err := s.Pool.QueryRow(ctx, `
SELECT count(*) FROM reservations r JOIN users u ON u.id = r.user_id
WHERE u.chat_id = $1 AND r.deleted_at IS NULL`, chatID).Scan(&n)
	return n, err
}

// CreateReservation은 사용자를 없으면 만들고 예약을 저장한다. 1인당 예약 수를 넘으면 ErrLimit.
// r.Validate()는 호출자가 먼저 부른다.
func (s *Store) CreateReservation(ctx context.Context, r domain.Reservation) (domain.Reservation, error) {
	days := make([]int16, len(r.Weekdays))
	for i, d := range r.Weekdays {
		days[i] = int16(d)
	}
	err := pgx.BeginFunc(ctx, s.Pool, func(tx pgx.Tx) error {
		var userID int64
		// 사용자 행을 잠가 같은 사용자의 동시 등록이 한도를 넘지 않게 한다.
		err := tx.QueryRow(ctx, `
INSERT INTO users (chat_id) VALUES ($1)
ON CONFLICT (chat_id) DO UPDATE SET chat_id = EXCLUDED.chat_id
RETURNING id`, r.ChatID).Scan(&userID)
		if err != nil {
			return err
		}
		var n int
		if err := tx.QueryRow(ctx, `SELECT count(*) FROM reservations WHERE user_id = $1 AND deleted_at IS NULL`, userID).Scan(&n); err != nil {
			return err
		}
		if n >= domain.MaxReservationsPerUser {
			return ErrLimit
		}
		return tx.QueryRow(ctx, `
INSERT INTO reservations (user_id, stop_id, route_no, weekdays, start_time, end_time, stops_before)
VALUES ($1, $2, $3, $4, make_interval(mins => $5)::time,
        CASE WHEN $6 = 1440 THEN '24:00'::time ELSE make_interval(mins => $6)::time END, $7)
RETURNING id, (SELECT name FROM stops WHERE id = $2)`,
			userID, r.StopID, r.RouteNo, days, int(r.Start), int(r.End), r.StopsBefore).Scan(&r.ID, &r.StopName)
	})
	var pgErr *pgconn.PgError
	if errors.As(err, &pgErr) && pgErr.Code == "23503" { // foreign_key_violation
		return r, ErrUnknownStopRoute
	}
	r.Active = err == nil
	return r, err
}

// SetActive는 사용자가 예약을 끄거나(/off) 다시 켠다(/on).
func (s *Store) SetActive(ctx context.Context, id int64, active bool) error {
	tag, err := s.Pool.Exec(ctx, `
UPDATE reservations SET active = $2, paused_reason = CASE WHEN $2 THEN NULL ELSE 'user' END
WHERE id = $1 AND deleted_at IS NULL`, id, active)
	if err == nil && tag.RowsAffected() == 0 {
		return ErrNotFound
	}
	return err
}

// Delete는 예약을 지운다(/delete). 발송 기록 때문에 행은 남기고 표시만 한다.
func (s *Store) Delete(ctx context.Context, id int64) error {
	tag, err := s.Pool.Exec(ctx, `UPDATE reservations SET active = false, deleted_at = now() WHERE id = $1 AND deleted_at IS NULL`, id)
	if err == nil && tag.RowsAffected() == 0 {
		return ErrNotFound
	}
	return err
}

// PauseOn은 그 사용자의 알림을 date(서울) 하루 쉰다(/pause).
func (s *Store) PauseOn(ctx context.Context, chatID int64, date string) error {
	_, err := s.Pool.Exec(ctx, `UPDATE users SET pause_date = $2::date WHERE chat_id = $1`, chatID, date)
	return err
}

// Stop은 정류소 하나다. Next는 다음 정류소 이름(진행 방향 구분, 시드는 빈 값).
type Stop struct{ ID, Name, Next string }

// SearchStops는 이름에 q가 들어간 정류소를 최대 limit개 찾는다.
func (s *Store) SearchStops(ctx context.Context, q string, limit int) ([]Stop, error) {
	q = strings.NewReplacer(`\`, `\\`, "%", `\%`, "_", `\_`).Replace(q)
	rows, err := s.Pool.Query(ctx, `
SELECT id, name, coalesce(next_stop, '') FROM stops WHERE name ILIKE '%' || $1 || '%'
ORDER BY length(name), name, id LIMIT $2`, q, limit)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, pgx.RowToStructByPos[Stop])
}

// Stop은 정류소 하나다. 없으면 ErrNotFound.
func (s *Store) Stop(ctx context.Context, id string) (Stop, error) {
	var st Stop
	err := s.Pool.QueryRow(ctx, `SELECT id, name, coalesce(next_stop, '') FROM stops WHERE id = $1`, id).Scan(&st.ID, &st.Name, &st.Next)
	if errors.Is(err, pgx.ErrNoRows) {
		return st, ErrNotFound
	}
	return st, err
}

// StopRow는 동기화로 받은 정류소 하나다.
type StopRow struct{ ID, Name, Next string }

// UpsertRouteStops는 노선 하나와 그 노선이 지나는 정류소들을 한 트랜잭션으로 넣거나 고치고, 노선 동기화 시각을 남긴다.
func (s *Store) UpsertRouteStops(ctx context.Context, busRouteID, routeNo string, stops []StopRow) error {
	b := &pgx.Batch{}
	b.Queue(`INSERT INTO route_sync (bus_route_id, synced_at) VALUES ($1, now())
ON CONFLICT (bus_route_id) DO UPDATE SET synced_at = now()`, busRouteID)
	b.Queue(`INSERT INTO routes (route_no, name) VALUES ($1, $1 || '번') ON CONFLICT DO NOTHING`, routeNo)
	for _, st := range stops {
		b.Queue(`
INSERT INTO stops (id, name, next_stop, synced_at) VALUES ($1, $2, nullif($3, ''), now())
ON CONFLICT (id) DO UPDATE SET name = excluded.name, next_stop = coalesce(excluded.next_stop, stops.next_stop), synced_at = now()`,
			st.ID, st.Name, st.Next)
		b.Queue(`INSERT INTO stop_routes (stop_id, route_no) VALUES ($1, $2) ON CONFLICT DO NOTHING`, st.ID, routeNo)
	}
	return pgx.BeginFunc(ctx, s.Pool, func(tx pgx.Tx) error { return tx.SendBatch(ctx, b).Close() })
}

// RouteSyncedAt은 노선 ID별 마지막 동기화 시각이다(한 번도 안 한 노선은 없음).
func (s *Store) RouteSyncedAt(ctx context.Context) (map[string]time.Time, error) {
	rows, err := s.Pool.Query(ctx, `SELECT bus_route_id, synced_at FROM route_sync`)
	if err != nil {
		return nil, err
	}
	out := map[string]time.Time{}
	var id string
	var at time.Time
	_, err = pgx.ForEachRow(rows, []any{&id, &at}, func() error { out[id] = at; return nil })
	return out, err
}

// RoutesAt은 정류소를 지나는 버스 번호들이다.
func (s *Store) RoutesAt(ctx context.Context, stopID string) ([]string, error) {
	rows, err := s.Pool.Query(ctx, `SELECT route_no FROM stop_routes WHERE stop_id = $1 ORDER BY route_no`, stopID)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, pgx.RowTo[string])
}

// Deactivate는 사용자가 예약을 끈다.
func (s *Store) Deactivate(ctx context.Context, id int64) error { return s.SetActive(ctx, id, false) }

// PauseChat은 봇을 차단한(텔레그램 403) 사용자의 예약을 모두 일시 중지한다.
func (s *Store) PauseChat(ctx context.Context, chatID int64) (int64, error) {
	tag, err := s.Pool.Exec(ctx, `
UPDATE reservations SET active = false, paused_reason = 'blocked'
WHERE active AND user_id = (SELECT id FROM users WHERE chat_id = $1)`, chatID)
	return tag.RowsAffected(), err
}

// Delivery는 발송 기록 1건이다. Result는 "sent" 또는 "blocked"(텔레그램 403, 지연 없음).
type Delivery struct {
	ReservationID  int64
	Date           string
	VehicleID      string
	SentAt         time.Time
	Delay          time.Duration
	Result         string
	Attempts       int
	RemainingStops int
}

// RecordDelivery는 발송 기록을 남긴다. 같은 (예약, 날짜, 차량)은 한 번만.
func (s *Store) RecordDelivery(ctx context.Context, d Delivery) error {
	var delay *int64
	if d.Result == "sent" {
		ms := d.Delay.Milliseconds()
		delay = &ms
	}
	_, err := s.Pool.Exec(ctx, `
INSERT INTO deliveries (reservation_id, service_date, vehicle_id, sent_at, delay_ms, result, attempts, remaining_stops)
VALUES ($1, $2, $3, $4, $5, $6, $7, $8) ON CONFLICT DO NOTHING`,
		d.ReservationID, d.Date, d.VehicleID, d.SentAt, delay, d.Result, d.Attempts, d.RemainingStops)
	return err
}
