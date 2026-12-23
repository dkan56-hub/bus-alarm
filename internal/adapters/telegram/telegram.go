// Package telegram은 텔레그램 Bot API 클라이언트와, 받은 메시지를 기록만 하는 가짜 서버다.
//
// 봇 토큰은 요청 주소(/bot<token>/…)에만 들어간다. 전송 오류는 주소를 빼고 돌려주므로
// 로그에 토큰이 남지 않는다.
package telegram

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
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

// Update는 봇이 받는 사용자 입력 하나다(메시지 또는 인라인 버튼 누름).
type Update struct {
	UpdateID      int64          `json:"update_id"`
	Message       *Message       `json:"message,omitempty"`
	CallbackQuery *CallbackQuery `json:"callback_query,omitempty"`
}

type Message struct {
	MessageID int64 `json:"message_id"`
	Chat      struct {
		ID int64 `json:"id"`
	} `json:"chat"`
	Text string `json:"text"`
}

type CallbackQuery struct {
	ID   string `json:"id"`
	From struct {
		ID int64 `json:"id"`
	} `json:"from"`
	Data    string   `json:"data"`
	Message *Message `json:"message,omitempty"` // 버튼이 달린 메시지
}

// Button은 인라인 버튼이다. 누르면 Data가 CallbackQuery로 돌아온다(최대 64바이트).
type Button struct {
	Text string `json:"text"`
	Data string `json:"callback_data"`
}

func (c *Client) call(ctx context.Context, method string, in, out any) error {
	body, err := json.Marshal(in)
	if err != nil {
		return err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.BaseURL+"/bot"+c.Token+"/"+method, bytes.NewReader(body))
	if err != nil {
		return fmt.Errorf("telegram %s: bad request", method) // 원래 오류에는 주소(토큰)가 들어 있다
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := c.HTTP.Do(req)
	if err != nil {
		var ue *url.Error
		if errors.As(err, &ue) {
			err = ue.Err // 주소(토큰)를 뺀다
		}
		return fmt.Errorf("telegram %s: %w", method, err)
	}
	defer resp.Body.Close()
	var env struct {
		Result      json.RawMessage `json:"result"`
		Description string          `json:"description"`
		Parameters  struct {
			RetryAfter int `json:"retry_after"`
		} `json:"parameters"`
	}
	_ = json.NewDecoder(resp.Body).Decode(&env)
	switch resp.StatusCode {
	case http.StatusOK:
		if out != nil {
			return json.Unmarshal(env.Result, out)
		}
		return nil
	case http.StatusForbidden:
		return ErrBlocked
	case http.StatusTooManyRequests:
		return &RetryAfterError{After: time.Duration(max(1, env.Parameters.RetryAfter)) * time.Second}
	default:
		return fmt.Errorf("telegram %s: status %d: %s", method, resp.StatusCode, env.Description)
	}
}

// Send는 글만 보낸다(엔진 알림).
func (c *Client) Send(ctx context.Context, chatID int64, text string) error {
	return c.SendButtons(ctx, chatID, text, nil)
}

// SendButtons는 인라인 버튼(줄 단위)과 함께 보낸다.
func (c *Client) SendButtons(ctx context.Context, chatID int64, text string, rows [][]Button) error {
	in := map[string]any{"chat_id": chatID, "text": text}
	if len(rows) > 0 {
		in["reply_markup"] = map[string]any{"inline_keyboard": rows}
	}
	return c.call(ctx, "sendMessage", in, nil)
}

// EditButtons는 이미 보낸 메시지의 인라인 버튼만 바꾼다(글은 그대로).
func (c *Client) EditButtons(ctx context.Context, chatID, messageID int64, rows [][]Button) error {
	return c.call(ctx, "editMessageReplyMarkup", map[string]any{
		"chat_id": chatID, "message_id": messageID, "reply_markup": map[string]any{"inline_keyboard": rows},
	}, nil)
}

// AnswerCallback은 버튼 누름을 받았다고 알린다(텔레그램 앱의 로딩 표시를 멈춘다).
func (c *Client) AnswerCallback(ctx context.Context, id string) error {
	return c.call(ctx, "answerCallbackQuery", map[string]any{"callback_query_id": id}, nil)
}

var allowedUpdates = []string{"message", "callback_query"}

// GetUpdates는 offset 이후 업데이트를 최대 timeout 동안 기다려 받는다(long polling).
// HTTP 클라이언트 Timeout은 timeout보다 길어야 한다.
func (c *Client) GetUpdates(ctx context.Context, offset int64, timeout time.Duration) ([]Update, error) {
	var out []Update
	err := c.call(ctx, "getUpdates", map[string]any{
		"offset": offset, "timeout": int(timeout.Seconds()), "allowed_updates": allowedUpdates,
	}, &out)
	return out, err
}

// SetWebhook은 운영용 웹훅을 등록한다. 텔레그램이 보낼 때 secret을 헤더에 넣는다.
func (c *Client) SetWebhook(ctx context.Context, hookURL, secret string) error {
	return c.call(ctx, "setWebhook", map[string]any{
		"url": hookURL, "secret_token": secret, "allowed_updates": allowedUpdates,
	}, nil)
}

// DeleteWebhook은 웹훅을 지운다. 웹훅이 있으면 getUpdates가 409로 실패하므로 long polling 전에 부른다.
func (c *Client) DeleteWebhook(ctx context.Context) error {
	return c.call(ctx, "deleteWebhook", map[string]any{}, nil)
}
