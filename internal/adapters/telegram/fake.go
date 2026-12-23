package telegram

import (
	"encoding/json"
	"fmt"
	"log"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"
)

// Sent는 가짜 서버가 받은 sendMessage 한 건이다.
type Sent struct {
	ChatID  int64      `json:"chatId"`
	Text    string     `json:"text"`
	Buttons [][]Button `json:"buttons,omitempty"`
	EditOf  int64      `json:"editOf,omitempty"` // editMessageReplyMarkup이면 고친 메시지 번호(Text 없음)
	At      time.Time  `json:"at"`
}

// Fake는 텔레그램 Bot API 흉내다. 토큰은 검사하지 않는다.
//
//	POST /bot<token>/sendMessage         기록만 한다. Blocked 채팅은 403, FailNext만큼은 500
//	POST /bot<token>/editMessageReplyMarkup  버튼 바꿈도 한 건으로 기록한다(EditOf)
//	POST /bot<token>/getUpdates          쌓인 업데이트를 돌려준다(없으면 timeout까지 기다림)
//	POST /bot<token>/answerCallbackQuery, deleteWebhook   성공만 돌려준다
//	POST /bot<token>/setWebhook, getWebhookInfo  등록한 웹훅 주소를 기억해 돌려준다(배포 점검 deploy/check.sh)
//	GET  /messages                       받은 메시지 목록
//	POST /updates                        사용자 입력 넣기: {"message":{"chat":{"id":1},"text":"/start"}}
//	                                     또는 {"callback_query":{"id":"x","from":{"id":1},"data":"stop:ST100"}}
type Fake struct {
	mu       sync.Mutex
	sent     []Sent
	updates  []Update
	nextID   int64
	Blocked  map[int64]bool
	FailNext int
	Delay    time.Duration // sendMessage 응답 지연(종료 시 처리 중 작업을 만들 때 씀)
	Log      bool          // 받은 메시지를 표준 로그에 남긴다(docker compose 확인용)
	webhook  string
}

func (f *Fake) Messages() []Sent {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]Sent(nil), f.sent...)
}

// Push는 사용자 입력을 쌓는다. update_id는 가짜 서버가 붙인다.
func (f *Fake) Push(u Update) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.nextID++
	u.UpdateID = f.nextID
	f.updates = append(f.updates, u)
}

func (f *Fake) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	switch {
	case r.URL.Path == "/messages":
		_ = json.NewEncoder(w).Encode(f.Messages())
		return
	case r.URL.Path == "/updates" && r.Method == http.MethodPost:
		var u Update
		if err := json.NewDecoder(r.Body).Decode(&u); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		f.Push(u)
		return
	}
	i := strings.LastIndexByte(r.URL.Path, '/')
	if !strings.HasPrefix(r.URL.Path, "/bot") || i < 0 {
		http.NotFound(w, r)
		return
	}
	switch r.URL.Path[i+1:] {
	case "sendMessage":
		f.sendMessage(w, r)
	case "editMessageReplyMarkup":
		f.editMarkup(w, r)
	case "getUpdates":
		f.getUpdates(w, r)
	case "answerCallbackQuery", "deleteWebhook":
		_, _ = w.Write([]byte(`{"ok":true,"result":true}`))
	case "setWebhook":
		var in struct {
			URL string `json:"url"`
		}
		_ = json.NewDecoder(r.Body).Decode(&in)
		f.mu.Lock()
		f.webhook = in.URL
		f.mu.Unlock()
		_, _ = w.Write([]byte(`{"ok":true,"result":true}`))
	case "getWebhookInfo":
		f.mu.Lock()
		defer f.mu.Unlock()
		_ = json.NewEncoder(w).Encode(map[string]any{"ok": true, "result": map[string]any{"url": f.webhook, "pending_update_count": 0}})
	default:
		http.NotFound(w, r)
	}
}

func (f *Fake) sendMessage(w http.ResponseWriter, r *http.Request) {
	var in struct {
		ChatID      json.Number `json:"chat_id"`
		Text        string      `json:"text"`
		ReplyMarkup struct {
			InlineKeyboard [][]Button `json:"inline_keyboard"`
		} `json:"reply_markup"`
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
		f.sent = append(f.sent, Sent{ChatID: chat, Text: in.Text, Buttons: in.ReplyMarkup.InlineKeyboard, At: time.Now()})
		if f.Log {
			log.Printf("telegram fake received chat=%d text=%q buttons=%v", chat, in.Text, in.ReplyMarkup.InlineKeyboard)
		}
		// message_id는 받은 순번(1부터)이다.
		_, _ = fmt.Fprintf(w, `{"ok":true,"result":{"message_id":%d}}`, len(f.sent))
	}
}

func (f *Fake) editMarkup(w http.ResponseWriter, r *http.Request) {
	var in struct {
		ChatID      json.Number `json:"chat_id"`
		MessageID   int64       `json:"message_id"`
		ReplyMarkup struct {
			InlineKeyboard [][]Button `json:"inline_keyboard"`
		} `json:"reply_markup"`
	}
	if err := json.NewDecoder(r.Body).Decode(&in); err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	chat, _ := strconv.ParseInt(in.ChatID.String(), 10, 64)
	f.mu.Lock()
	defer f.mu.Unlock()
	f.sent = append(f.sent, Sent{ChatID: chat, Buttons: in.ReplyMarkup.InlineKeyboard, EditOf: in.MessageID, At: time.Now()})
	if f.Log {
		log.Printf("telegram fake edited chat=%d message=%d buttons=%v", chat, in.MessageID, in.ReplyMarkup.InlineKeyboard)
	}
	_, _ = w.Write([]byte(`{"ok":true,"result":true}`))
}

func (f *Fake) getUpdates(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Offset  int64 `json:"offset"`
		Timeout int   `json:"timeout"`
	}
	_ = json.NewDecoder(r.Body).Decode(&in)
	deadline := time.Now().Add(time.Duration(in.Timeout) * time.Second)
	for {
		f.mu.Lock()
		// offset보다 작은 것은 확인된 것이니 버린다(실제 API와 같다).
		kept := f.updates[:0]
		for _, u := range f.updates {
			if u.UpdateID >= in.Offset {
				kept = append(kept, u)
			}
		}
		f.updates = kept
		out := append([]Update(nil), f.updates...)
		f.mu.Unlock()
		if len(out) > 0 || time.Now().After(deadline) || r.Context().Err() != nil {
			_ = json.NewEncoder(w).Encode(map[string]any{"ok": true, "result": out})
			return
		}
		time.Sleep(20 * time.Millisecond)
	}
}
