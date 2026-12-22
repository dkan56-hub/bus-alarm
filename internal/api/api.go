// Package api는 알림 API의 HTTP 처리기다. 헬스 체크와, 텔레그램 봇이 쓸 예약 내부 API.
package api

import (
	"context"
	"crypto/subtle"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"strconv"

	"github.com/dkan56-hub/bus-alarm/internal/adapters/postgres"
	"github.com/dkan56-hub/bus-alarm/internal/adapters/redis"
	"github.com/dkan56-hub/bus-alarm/internal/domain"
)

type Server struct {
	Store *postgres.Store
	RDB   *redis.Client
	Token string // 내부 API 공유 토큰(X-Internal-Token)
}

func (s *Server) Handler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /healthz", s.health)
	mux.HandleFunc("POST /internal/reservations", s.internal(s.create))
	mux.HandleFunc("GET /internal/reservations", s.internal(s.listByChat))
	mux.HandleFunc("GET /internal/reservations/{id}", s.internal(s.get))
	mux.HandleFunc("POST /internal/reservations/{id}/deactivate", s.internal(s.deactivate))
	return mux
}

func (s *Server) internal(h http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if subtle.ConstantTimeCompare([]byte(r.Header.Get("X-Internal-Token")), []byte(s.Token)) != 1 {
			writeErr(w, http.StatusUnauthorized, "unauthorized")
			return
		}
		h(w, r)
	}
}

func (s *Server) health(w http.ResponseWriter, r *http.Request) {
	if err := ping(r.Context(), s); err != nil {
		writeErr(w, http.StatusServiceUnavailable, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]string{"status": "ok"})
}

func ping(ctx context.Context, s *Server) error {
	if err := s.Store.Pool.Ping(ctx); err != nil {
		return err
	}
	return s.RDB.Ping(ctx).Err()
}

func (s *Server) create(w http.ResponseWriter, r *http.Request) {
	var in domain.Reservation
	dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<16))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&in); err != nil {
		writeErr(w, http.StatusBadRequest, err.Error())
		return
	}
	if err := in.Validate(); err != nil {
		writeErr(w, http.StatusBadRequest, err.Error())
		return
	}
	out, err := s.Store.CreateReservation(r.Context(), in)
	if errors.Is(err, postgres.ErrLimit) {
		writeErr(w, http.StatusConflict, "예약은 1인당 5개까지입니다")
		return
	}
	if errors.Is(err, postgres.ErrUnknownStopRoute) {
		writeErr(w, http.StatusBadRequest, "정류소에 없는 노선입니다")
		return
	}
	if err != nil {
		serverErr(w, err)
		return
	}
	writeJSON(w, http.StatusCreated, out)
}

func (s *Server) get(w http.ResponseWriter, r *http.Request) {
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil {
		writeErr(w, http.StatusBadRequest, "bad id")
		return
	}
	res, err := s.Store.Reservation(r.Context(), id)
	if errors.Is(err, postgres.ErrNotFound) {
		writeErr(w, http.StatusNotFound, "not found")
		return
	}
	if err != nil {
		serverErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, res)
}

func (s *Server) listByChat(w http.ResponseWriter, r *http.Request) {
	chat, err := strconv.ParseInt(r.URL.Query().Get("chatId"), 10, 64)
	if err != nil {
		writeErr(w, http.StatusBadRequest, "chatId query required")
		return
	}
	list, err := s.Store.ReservationsByChat(r.Context(), chat)
	if err != nil {
		serverErr(w, err)
		return
	}
	if list == nil {
		list = []domain.Reservation{}
	}
	writeJSON(w, http.StatusOK, list)
}

func (s *Server) deactivate(w http.ResponseWriter, r *http.Request) {
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil {
		writeErr(w, http.StatusBadRequest, "bad id")
		return
	}
	err = s.Store.Deactivate(r.Context(), id)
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

func writeJSON(w http.ResponseWriter, code int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(code)
	_ = json.NewEncoder(w).Encode(v)
}

func writeErr(w http.ResponseWriter, code int, msg string) {
	writeJSON(w, code, map[string]string{"error": msg})
}

func serverErr(w http.ResponseWriter, err error) {
	slog.Error("api", "err", err)
	writeErr(w, http.StatusInternalServerError, "internal error")
}
