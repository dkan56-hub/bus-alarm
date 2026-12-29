// Package admin은 운영자 관리 페이지의 API(/admin/api/*), GitHub 로그인(/admin/auth/*),
// 화면 정적 파일(/admin/)이다. 수치는 DB(예약·발송)와 Redis(큐·카운터·하트비트)에서 직접 읽는다.
package admin

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/dkan56-hub/bus-alarm/internal/adapters/postgres"
	"github.com/dkan56-hub/bus-alarm/internal/adapters/redis"
	"github.com/dkan56-hub/bus-alarm/internal/domain"
	"github.com/dkan56-hub/bus-alarm/internal/engine"
)

const (
	pageSize      = 20
	delayTargetMs = 5000 // 목표: 발송 지연 95% 5초 이내
)

type Server struct {
	Store      *postgres.Store
	RDB        *redis.Client
	Auth       *Auth
	DailyLimit int64  // 공공 API 하루 호출 한도(엔진과 같은 값)
	Env        string // 화면에 보이는 환경 이름(APP_ENV)
	StaticDir  string // 화면 빌드 결과(web/admin/dist). 비우면 정적 파일 없음
}

type handler func(w http.ResponseWriter, r *http.Request, actor string)

func (s *Server) Handler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /admin/auth/login", s.Auth.login)
	mux.HandleFunc("GET /admin/auth/callback", s.Auth.callback)
	mux.HandleFunc("POST /admin/auth/logout", s.Auth.logout)
	mux.HandleFunc("GET /admin/api/me", s.authed(s.me))
	mux.HandleFunc("GET /admin/api/dashboard", s.authed(s.dashboard))
	mux.HandleFunc("GET /admin/api/reservations", s.authed(s.reservations))
	mux.HandleFunc("POST /admin/api/reservations/{id}/active", s.authed(s.setActive))
	mux.HandleFunc("GET /admin/api/deliveries", s.authed(s.deliveries))
	mux.HandleFunc("GET /admin/api/dlq", s.authed(s.dlq))
	mux.HandleFunc("POST /admin/api/dlq/{id}/{op}", s.authed(s.dlqAction))
	mux.HandleFunc("GET /admin/api/audit", s.authed(s.audit))
	mux.HandleFunc("GET /admin/api/loadtests", s.authed(s.loadTests))
	if s.StaticDir != "" {
		mux.Handle("GET /admin/", http.StripPrefix("/admin/", http.FileServer(http.Dir(s.StaticDir))))
	}
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		h := w.Header()
		h.Set("X-Frame-Options", "DENY")
		h.Set("X-Content-Type-Options", "nosniff")
		h.Set("Referrer-Policy", "same-origin")
		h.Set("Content-Security-Policy", "default-src 'self'; img-src 'self' data:; frame-ancestors 'none'")
		mux.ServeHTTP(w, r)
	})
}

// authed는 로그인한 운영자만 통과시킨다. 쓰기(POST)는 X-Admin-Request 헤더도 요구한다
// (SameSite=Lax 쿠키에 더한 CSRF 방어: 다른 사이트의 폼은 이 헤더를 붙일 수 없다).
func (s *Server) authed(h handler) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "no-store")
		actor := s.Auth.actor(r)
		if actor == "" {
			writeErr(w, http.StatusUnauthorized, "login required")
			return
		}
		if r.Method != http.MethodGet && r.Header.Get("X-Admin-Request") != "1" {
			writeErr(w, http.StatusForbidden, "X-Admin-Request header required")
			return
		}
		h(w, r, actor)
	}
}

func (s *Server) me(w http.ResponseWriter, r *http.Request, actor string) {
	writeJSON(w, http.StatusOK, map[string]any{"login": actor, "env": s.Env, "devNoAuth": s.Auth.DevNoAuth})
}

// ---- 대시보드 ----

type Dashboard struct {
	Reservations struct {
		Active      int `json:"active"`
		Users       int `json:"users"`
		PausedToday int `json:"pausedToday"`
	} `json:"reservations"`
	Watching struct {
		Stops        int `json:"stops"`
		Reservations int `json:"reservations"`
	} `json:"watching"`
	Delay struct {
		Count    int `json:"count"`
		P50Ms    int `json:"p50Ms"`
		P95Ms    int `json:"p95Ms"`
		TargetMs int `json:"targetMs"`
	} `json:"delay"`
	BusAPI struct {
		Used  int64 `json:"used"`
		Limit int64 `json:"limit"`
		Now   int64 `json:"now"` // 오늘 봇의 「지금 보기」(/now) 수. 캐시로 답한 것도 센다
	} `json:"busApi"`
	Hourly [24]int `json:"hourly"` // 오늘(서울) 시간대별 발송 수
	Engine struct {
		PollWaiting int64    `json:"pollWaiting"` // 아직 안 읽음 + 처리 중
		SendWaiting int64    `json:"sendWaiting"`
		DLQ         int64    `json:"dlq"`
		Instances   []string `json:"instances"`
		Scheduler   string   `json:"scheduler"` // 지금(또는 직전) 분의 스케줄 담당
		CacheHits   int64    `json:"cacheHits"` // 최근 1시간
		BusCalls    int64    `json:"busCalls"`
		BusErrors   int64    `json:"busErrors"`
	} `json:"engine"`
	At time.Time `json:"at"`
}

func (s *Server) dashboard(w http.ResponseWriter, r *http.Request, _ string) {
	d, err := s.Dashboard(r.Context(), time.Now())
	if err != nil {
		serverErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, d)
}

// Dashboard는 대시보드 수치를 계산한다.
func (s *Server) Dashboard(ctx context.Context, now time.Time) (*Dashboard, error) {
	d := &Dashboard{At: now}
	today := domain.ServiceDate(now)
	db := s.Store.Pool
	err := db.QueryRow(ctx, `
SELECT count(*) FILTER (WHERE r.active),
       count(DISTINCT r.user_id) FILTER (WHERE r.active),
       count(*) FILTER (WHERE r.active AND u.pause_date = $1::date)
FROM reservations r JOIN users u ON u.id = r.user_id WHERE r.deleted_at IS NULL`, today).
		Scan(&d.Reservations.Active, &d.Reservations.Users, &d.Reservations.PausedToday)
	if err != nil {
		return nil, err
	}
	// 스케줄러와 같은 규칙(활성·쉬는 날 제외·지금 시간대)으로 감시 중인 예약과 정류소를 센다.
	active, err := s.Store.ActiveReservations(ctx, today)
	if err != nil {
		return nil, err
	}
	stops := map[string]bool{}
	for _, res := range active {
		if res.WatchingAt(now) {
			d.Watching.Reservations++
			stops[res.StopID] = true
		}
	}
	d.Watching.Stops = len(stops)

	d.Delay.TargetMs = delayTargetMs
	err = db.QueryRow(ctx, `
SELECT count(*),
       coalesce(round(percentile_cont(0.5) WITHIN GROUP (ORDER BY delay_ms)), 0)::int,
       coalesce(round(percentile_cont(0.95) WITHIN GROUP (ORDER BY delay_ms)), 0)::int
FROM deliveries WHERE result = 'sent' AND sent_at > $1::timestamptz - interval '1 hour'`, now).
		Scan(&d.Delay.Count, &d.Delay.P50Ms, &d.Delay.P95Ms)
	if err != nil {
		return nil, err
	}
	rows, err := db.Query(ctx, `
SELECT extract(hour FROM sent_at AT TIME ZONE 'Asia/Seoul')::int, count(*)
FROM deliveries WHERE result = 'sent' AND service_date = $1::date GROUP BY 1`, today)
	if err != nil {
		return nil, err
	}
	for rows.Next() {
		var h, n int
		if err := rows.Scan(&h, &n); err != nil {
			rows.Close()
			return nil, err
		}
		d.Hourly[h] = n
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return nil, err
	}

	// Redis: 호출 한도 카운터, 큐, 하트비트, 스케줄 잠금, 분 단위 통계.
	used, err := s.RDB.Get(ctx, engine.QuotaKey(today)).Int64()
	if err != nil && !errors.Is(err, redis.Nil) {
		return nil, err
	}
	d.BusAPI.Used, d.BusAPI.Limit = min(used, s.DailyLimit), s.DailyLimit // 한도를 넘은 시도도 카운터에 더해진다
	if d.BusAPI.Now, err = s.RDB.Get(ctx, engine.NowCountKey(today)).Int64(); err != nil && !errors.Is(err, redis.Nil) {
		return nil, err
	}
	for stream, dst := range map[string]*int64{engine.PollStream: &d.Engine.PollWaiting, engine.SendStream: &d.Engine.SendWaiting} {
		lag, pending, err := redis.Backlog(ctx, s.RDB, stream, engine.Group)
		if err != nil && !strings.Contains(err.Error(), "no such key") {
			return nil, err
		}
		*dst = lag + pending
	}
	if d.Engine.DLQ, err = s.RDB.XLen(ctx, engine.DLQStream).Result(); err != nil {
		return nil, err
	}
	alive := strconv.FormatInt(now.Add(-3*engine.HeartbeatEvery).Unix(), 10)
	if d.Engine.Instances, err = s.RDB.ZRangeArgs(ctx, redis.ZRangeArgs{Key: engine.EnginesKey, ByScore: true, Start: alive, Stop: "+inf"}).Result(); err != nil {
		return nil, err
	}
	for _, m := range []time.Time{now, now.Add(-time.Minute)} {
		if owner, err := s.RDB.Get(ctx, "lock:schedule:"+m.UTC().Format("200601021504")).Result(); err == nil {
			d.Engine.Scheduler = owner
			break
		}
	}
	for name, dst := range map[string]*int64{engine.StatCacheHit: &d.Engine.CacheHits, engine.StatBusCall: &d.Engine.BusCalls, engine.StatBusError: &d.Engine.BusErrors} {
		keys := make([]string, 60)
		for i := range keys {
			keys[i] = engine.StatKey(name, now.Add(-time.Duration(i)*time.Minute))
		}
		vals, err := s.RDB.MGet(ctx, keys...).Result()
		if err != nil {
			return nil, err
		}
		for _, v := range vals {
			if str, ok := v.(string); ok {
				n, _ := strconv.ParseInt(str, 10, 64)
				*dst += n
			}
		}
	}
	return d, nil
}

// ---- 예약 ----

type Reservation struct {
	ID          int64  `json:"id"`
	ChatTail    string `json:"chatTail"` // chat id 끝 4자리만
	StopID      string `json:"stopId"`
	StopName    string `json:"stopName"`
	RouteNo     string `json:"routeNo"`
	Weekdays    []int  `json:"weekdays"`
	Start       string `json:"start"`
	End         string `json:"end"`
	StopsBefore int    `json:"stopsBefore"`
	Status      string `json:"status"` // on | off | paused_today | blocked
	SentToday   int    `json:"sentToday"`
	MaxPerDay   int    `json:"maxPerDay"`
}

func (s *Server) reservations(w http.ResponseWriter, r *http.Request, _ string) {
	q := strings.TrimSpace(r.URL.Query().Get("q"))
	status := r.URL.Query().Get("status")
	switch status {
	case "", "on", "off", "paused_today", "blocked":
	default:
		writeErr(w, http.StatusBadRequest, "bad status")
		return
	}
	page, _ := strconv.Atoi(r.URL.Query().Get("page"))
	page = max(page, 1)
	today := domain.ServiceDate(time.Now())
	like := strings.NewReplacer(`\`, `\\`, "%", `\%`, "_", `\_`).Replace(q)
	rows, err := s.Store.Pool.Query(r.Context(), `
SELECT id, chat_tail, stop_id, stop_name, route_no, weekdays, start_s, end_s, stops_before, status, count(*) OVER ()
FROM (
  SELECT r.id, right(u.chat_id::text, 4) AS chat_tail, r.stop_id, s.name AS stop_name, r.route_no, r.weekdays,
         to_char(r.start_time, 'HH24:MI') AS start_s, to_char(r.end_time, 'HH24:MI') AS end_s, r.stops_before,
         CASE WHEN NOT r.active AND r.paused_reason = 'blocked' THEN 'blocked'
              WHEN NOT r.active THEN 'off'
              WHEN u.pause_date = $1::date THEN 'paused_today'
              ELSE 'on' END AS status
  FROM reservations r JOIN users u ON u.id = r.user_id JOIN stops s ON s.id = r.stop_id
  WHERE r.deleted_at IS NULL
    AND ($2 = '' OR s.name ILIKE '%' || $2 || '%' OR r.stop_id ILIKE $2 || '%' OR r.route_no = $3
         OR u.chat_id::text LIKE '%' || $2)
) t
WHERE $4 = '' OR status = $4
ORDER BY id DESC LIMIT $5 OFFSET $6`, today, like, q, status, pageSize, (page-1)*pageSize)
	if err != nil {
		serverErr(w, err)
		return
	}
	defer rows.Close()
	out := struct {
		Items    []Reservation `json:"items"`
		Total    int           `json:"total"`
		Page     int           `json:"page"`
		PageSize int           `json:"pageSize"`
	}{Items: []Reservation{}, Page: page, PageSize: pageSize}
	for rows.Next() {
		var res Reservation
		var days []int16
		if err := rows.Scan(&res.ID, &res.ChatTail, &res.StopID, &res.StopName, &res.RouteNo, &days,
			&res.Start, &res.End, &res.StopsBefore, &res.Status, &out.Total); err != nil {
			serverErr(w, err)
			return
		}
		for _, d := range days {
			res.Weekdays = append(res.Weekdays, int(d))
		}
		res.MaxPerDay = domain.MaxAlertsPerDay
		out.Items = append(out.Items, res)
	}
	if err := rows.Err(); err != nil {
		serverErr(w, err)
		return
	}
	// 오늘 보낸 알림 수: 엔진의 하루 상한 카운터(daily:{예약}:{날짜}).
	if len(out.Items) > 0 {
		keys := make([]string, len(out.Items))
		for i, it := range out.Items {
			keys[i] = "daily:" + strconv.FormatInt(it.ID, 10) + ":" + today
		}
		vals, err := s.RDB.MGet(r.Context(), keys...).Result()
		if err != nil {
			serverErr(w, err)
			return
		}
		for i, v := range vals {
			if str, ok := v.(string); ok {
				out.Items[i].SentToday, _ = strconv.Atoi(str)
			}
		}
	}
	writeJSON(w, http.StatusOK, out)
}

func (s *Server) setActive(w http.ResponseWriter, r *http.Request, actor string) {
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil {
		writeErr(w, http.StatusBadRequest, "bad id")
		return
	}
	var in struct {
		Active *bool `json:"active"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<10)).Decode(&in); err != nil || in.Active == nil {
		writeErr(w, http.StatusBadRequest, `body {"active": true|false} required`)
		return
	}
	action := map[bool]string{true: "reservation.on", false: "reservation.off"}[*in.Active]
	err = s.audited(r.Context(), actor, action, strconv.FormatInt(id, 10), nil, func(tx pgx.Tx) error {
		tag, err := tx.Exec(r.Context(), `
UPDATE reservations SET active = $2, paused_reason = CASE WHEN $2 THEN NULL ELSE 'admin' END
WHERE id = $1 AND deleted_at IS NULL`, id, *in.Active)
		if err == nil && tag.RowsAffected() == 0 {
			return postgres.ErrNotFound
		}
		return err
	})
	if errors.Is(err, postgres.ErrNotFound) {
		writeErr(w, http.StatusNotFound, "not found")
		return
	}
	if err != nil {
		serverErr(w, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// audited는 운영자 쓰기 동작을 admin_audit에 남기며 실행한다. do가 실패하면 기록도 남기지 않는다.
func (s *Server) audited(ctx context.Context, actor, action, target string, detail any, do func(pgx.Tx) error) error {
	return pgx.BeginFunc(ctx, s.Store.Pool, func(tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, `INSERT INTO admin_audit (actor, action, target, detail) VALUES ($1, $2, $3, $4)`,
			actor, action, target, detail); err != nil {
			return err
		}
		return do(tx)
	})
}

// ---- 발송 기록 ----

type Delivery struct {
	ID             int64     `json:"id"`
	SentAt         time.Time `json:"sentAt"`
	ReservationID  int64     `json:"reservationId"`
	StopName       string    `json:"stopName"`
	RouteNo        string    `json:"routeNo"`
	VehicleID      string    `json:"vehicleId"`
	RemainingStops *int      `json:"remainingStops"`
	DelayMs        *int      `json:"delayMs"`
	Result         string    `json:"result"` // sent | blocked
	Attempts       int       `json:"attempts"`
}

func (s *Server) deliveries(w http.ResponseWriter, r *http.Request, _ string) {
	limit, _ := strconv.Atoi(r.URL.Query().Get("limit"))
	if limit <= 0 || limit > 500 {
		limit = 100
	}
	rows, err := s.Store.Pool.Query(r.Context(), `
SELECT d.id, d.sent_at, d.reservation_id, s.name, r.route_no, d.vehicle_id, d.remaining_stops, d.delay_ms, d.result, d.attempts
FROM deliveries d JOIN reservations r ON r.id = d.reservation_id JOIN stops s ON s.id = r.stop_id
ORDER BY d.sent_at DESC, d.id DESC LIMIT $1`, limit)
	if err != nil {
		serverErr(w, err)
		return
	}
	list, err := pgx.CollectRows(rows, pgx.RowToStructByPos[Delivery])
	if err != nil {
		serverErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, nonNil(list))
}

// ---- 실패 작업(DLQ) ----

type DeadJob struct {
	ID            string    `json:"id"`
	At            time.Time `json:"at"`
	Kind          string    `json:"kind"` // 지금은 발송만 DLQ로 간다(조회 실패는 다음 분에 다시 넣는다)
	ReservationID string    `json:"reservationId"`
	RouteNo       string    `json:"routeNo"`
	ChatTail      string    `json:"chatTail"`
	VehicleID     string    `json:"vehicleId"`
	Error         string    `json:"error"`
	Attempts      string    `json:"attempts"`
}

func (s *Server) dlq(w http.ResponseWriter, r *http.Request, _ string) {
	msgs, err := s.RDB.XRevRangeN(r.Context(), engine.DLQStream, "+", "-", 100).Result()
	if err != nil {
		serverErr(w, err)
		return
	}
	out := make([]DeadJob, 0, len(msgs))
	var ids []int64
	for _, m := range msgs {
		f := func(k string) string { v, _ := m.Values[k].(string); return v }
		ms, _ := strconv.ParseInt(strings.SplitN(m.ID, "-", 2)[0], 10, 64)
		chat := f("chatId")
		out = append(out, DeadJob{ID: m.ID, At: time.UnixMilli(ms), Kind: "send", ReservationID: f("reservationId"),
			ChatTail: chat[max(0, len(chat)-4):], VehicleID: f("vehicleId"), Error: f("error"), Attempts: f("attempts")})
		if id, err := strconv.ParseInt(f("reservationId"), 10, 64); err == nil {
			ids = append(ids, id)
		}
	}
	if len(ids) > 0 {
		rows, err := s.Store.Pool.Query(r.Context(), `SELECT id::text, route_no FROM reservations WHERE id = ANY($1)`, ids)
		if err != nil {
			serverErr(w, err)
			return
		}
		routes := map[string]string{}
		for rows.Next() {
			var id, route string
			if err := rows.Scan(&id, &route); err == nil {
				routes[id] = route
			}
		}
		rows.Close()
		for i := range out {
			out[i].RouteNo = routes[out[i].ReservationID]
		}
	}
	writeJSON(w, http.StatusOK, out)
}

// retryDLQ: DLQ 항목(ARGV[1])을 발송 큐(KEYS[2])에 원래 값으로 다시 넣고 DLQ(KEYS[1])에서 지운다. 한 번에 한다
// (두 번 눌러도 한 번만 들어간다). 없으면 0.
var retryDLQ = redis.NewScript(`
local e = redis.call('XRANGE', KEYS[1], ARGV[1], ARGV[1])
if #e == 0 then return 0 end
local f, out = e[1][2], {}
for i = 1, #f, 2 do
  if f[i] ~= 'error' and f[i] ~= 'sourceId' and f[i] ~= 'attempts' then
    out[#out + 1] = f[i]; out[#out + 1] = f[i + 1]
  end
end
redis.call('XADD', KEYS[2], 'MAXLEN', '~', ARGV[2], '*', unpack(out))
redis.call('XDEL', KEYS[1], ARGV[1])
return 1`)

func (s *Server) dlqAction(w http.ResponseWriter, r *http.Request, actor string) {
	id, op := r.PathValue("id"), r.PathValue("op")
	if op != "retry" && op != "discard" {
		writeErr(w, http.StatusNotFound, "unknown action")
		return
	}
	ctx := r.Context()
	msgs, err := s.RDB.XRange(ctx, engine.DLQStream, id, id).Result()
	if err != nil {
		writeErr(w, http.StatusBadRequest, "bad id")
		return
	}
	if len(msgs) == 0 {
		writeErr(w, http.StatusNotFound, "not found")
		return
	}
	v := msgs[0].Values
	detail := map[string]any{"reservationId": v["reservationId"], "vehicleId": v["vehicleId"], "error": v["error"]}
	err = s.audited(ctx, actor, "dlq."+op, id, detail, func(pgx.Tx) error {
		var n int64
		var err error
		if op == "retry" {
			n, err = retryDLQ.Run(ctx, s.RDB, []string{engine.DLQStream, engine.SendStream}, id, 100_000).Int64()
		} else {
			n, err = s.RDB.XDel(ctx, engine.DLQStream, id).Result()
		}
		if err == nil && n == 0 {
			return postgres.ErrNotFound // 그 사이 다른 요청이 처리했다
		}
		return err
	})
	if errors.Is(err, postgres.ErrNotFound) {
		writeErr(w, http.StatusNotFound, "not found")
		return
	}
	if err != nil {
		serverErr(w, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

type AuditEntry struct {
	ID     int64           `json:"id"`
	Actor  string          `json:"actor"`
	Action string          `json:"action"`
	Target string          `json:"target"`
	Detail json.RawMessage `json:"detail"`
	At     time.Time       `json:"at"`
}

func (s *Server) audit(w http.ResponseWriter, r *http.Request, _ string) {
	rows, err := s.Store.Pool.Query(r.Context(), `SELECT id, actor, action, target, coalesce(detail, 'null'::jsonb), at FROM admin_audit ORDER BY id DESC LIMIT 50`)
	if err != nil {
		serverErr(w, err)
		return
	}
	list, err := pgx.CollectRows(rows, pgx.RowToStructByPos[AuditEntry])
	if err != nil {
		serverErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, nonNil(list))
}

// ---- 부하 테스트 ----

type LoadTestRun struct {
	ID           int64     `json:"id"`
	RanAt        time.Time `json:"ranAt"`
	Reservations int       `json:"reservations"`
	Stops        int       `json:"stops"`
	Engines      int       `json:"engines"`
	SendWorkers  int       `json:"sendWorkers"`
	Sent         int       `json:"sent"`
	P50Ms        int       `json:"p50Ms"`
	P95Ms        int       `json:"p95Ms"`
	Note         *string   `json:"note"`
	Passed       bool      `json:"passed"` // 95% 지연이 목표 이내
}

func (s *Server) loadTests(w http.ResponseWriter, r *http.Request, _ string) {
	rows, err := s.Store.Pool.Query(r.Context(), `
SELECT id, ran_at, reservations, stops, engines, send_workers, sent, p50_ms, p95_ms, note, p95_ms <= $1
FROM load_test_runs ORDER BY ran_at DESC LIMIT 100`, delayTargetMs)
	if err != nil {
		serverErr(w, err)
		return
	}
	list, err := pgx.CollectRows(rows, pgx.RowToStructByPos[LoadTestRun])
	if err != nil {
		serverErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, nonNil(list))
}

// ---- 공통 ----

func nonNil[T any](s []T) []T {
	if s == nil {
		return []T{}
	}
	return s
}

func writeJSON(w http.ResponseWriter, code int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(code)
	_ = json.NewEncoder(w).Encode(v)
}

func writeErr(w http.ResponseWriter, code int, msg string) {
	writeJSON(w, code, map[string]string{"error": msg})
}

func serverErr(w http.ResponseWriter, err error) {
	slog.Error("admin", "err", err)
	writeErr(w, http.StatusInternalServerError, "internal error")
}
