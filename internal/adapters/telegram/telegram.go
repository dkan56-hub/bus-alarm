// Package telegram은 텔레그램 Bot API sendMessage 클라이언트와, 받은 메시지를 기록만 하는 가짜 서버다.
package telegram

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"
)

// ErrBlocked는 사용자가 봇을 차단했거나 대화를 지운 경우(403)다. 재시도하지 않는다.
var ErrBlocked = errors.New("telegram: blocked by user")

// RetryAfterError는 429 응답이다. 텔레그램이 알려 준 시간 뒤에 다시 보낸다.
type RetryAfterError struct{ After time.Duration }

func (e *RetryAfterError) Error() string { return fmt.Sprintf("telegram: retry after %s", e.After) }

type Client struct {
	BaseURL string // 예: https://api.telegram.org
	Token   string
	HTTP    *http.Client
}

func (c *Client) Send(ctx context.Context, chatID int64, text string) error {
	body, _ := json.Marshal(map[string]any{"chat_id": chatID, "text": text})
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.BaseURL+"/bot"+c.Token+"/sendMessage", bytes.NewReader(body))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := c.HTTP.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	var out struct {
		Description string `json:"description"`
		Parameters  struct {
			RetryAfter int `json:"retry_after"`
		} `json:"parameters"`
	}
	_ = json.NewDecoder(resp.Body).Decode(&out)
	switch resp.StatusCode {
	case http.StatusOK:
		return nil
	case http.StatusForbidden:
		return ErrBlocked
	case http.StatusTooManyRequests:
		return &RetryAfterError{After: time.Duration(max(1, out.Parameters.RetryAfter)) * time.Second}
	default:
		return fmt.Errorf("telegram: status %d: %s", resp.StatusCode, out.Description)
	}
}

// Sent는 가짜 서버가 받은 메시지 한 건이다.
type Sent struct {
	ChatID int64     `json:"chatId"`
	Text   string    `json:"text"`
	At     time.Time `json:"at"`
}

// Fake는 sendMessage를 받아 기록만 한다. Blocked 채팅은 403, FailNext만큼은 500을 돌려준다.
// GET /messages 로 받은 목록을 본다.
type Fake struct {
	mu       sync.Mutex
	sent     []Sent
	Blocked  map[int64]bool
	FailNext int
	Delay    time.Duration // 응답 지연(종료 시 처리 중 작업을 만들 때 씀)
	Log      bool          // 받은 메시지를 표준 로그에 남긴다(docker compose 확인용)
}

func (f *Fake) Messages() []Sent {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]Sent(nil), f.sent...)
}

func (f *Fake) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if r.URL.Path == "/messages" {
		_ = json.NewEncoder(w).Encode(f.Messages())
		return
	}
	if !strings.HasSuffix(r.URL.Path, "/sendMessage") {
		http.NotFound(w, r)
		return
	}
	var in struct {
		ChatID json.Number `json:"chat_id"`
		Text   string      `json:"text"`
	}
	if err := json.NewDecoder(r.Body).Decode(&in); err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	chat, _ := strconv.ParseInt(in.ChatID.String(), 10, 64)
	time.Sleep(f.Delay)
	f.mu.Lock()
	defer f.mu.Unlock()
	switch {
	case f.Blocked[chat]:
		w.WriteHeader(http.StatusForbidden)
		_, _ = w.Write([]byte(`{"ok":false,"error_code":403,"description":"Forbidden: bot was blocked by the user"}`))
	case f.FailNext > 0:
		f.FailNext--
		w.WriteHeader(http.StatusInternalServerError)
		_, _ = w.Write([]byte(`{"ok":false,"error_code":500,"description":"fake failure"}`))
	default:
		f.sent = append(f.sent, Sent{ChatID: chat, Text: in.Text, At: time.Now()})
		if f.Log {
			log.Printf("telegram fake received chat=%d text=%q", chat, in.Text)
		}
		_, _ = w.Write([]byte(`{"ok":true}`))
	}
}
