package telegram

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

// 전송 오류에 요청 주소(봇 토큰 포함)가 들어가지 않아야 로그에 토큰이 남지 않는다.
func TestErrorsDoNotLeakToken(t *testing.T) {
	const token = "123456:SECRET-TOKEN-VALUE"
	c := &Client{BaseURL: "http://127.0.0.1:1", Token: token, HTTP: &http.Client{Timeout: time.Second}}
	err := c.Send(context.Background(), 1, "hi")
	if err == nil || strings.Contains(err.Error(), "SECRET") {
		t.Fatalf("err = %v", err)
	}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusBadRequest)
		_, _ = w.Write([]byte(`{"ok":false,"description":"Bad Request: chat not found"}`))
	}))
	defer srv.Close()
	c.BaseURL = srv.URL
	if err := c.Send(context.Background(), 1, "hi"); err == nil || strings.Contains(err.Error(), "SECRET") || !strings.Contains(err.Error(), "chat not found") {
		t.Fatalf("err = %v", err)
	}
}

func TestFakeUpdatesRoundTrip(t *testing.T) {
	f := &Fake{}
	srv := httptest.NewServer(f)
	defer srv.Close()
	c := &Client{BaseURL: srv.URL, Token: "t", HTTP: srv.Client()}
	var m Message
	m.Chat.ID, m.Text = 9, "/start"
	f.Push(Update{Message: &m})
	f.Push(Update{Message: &m})
	ups, err := c.GetUpdates(context.Background(), 0, time.Second)
	if err != nil || len(ups) != 2 || ups[0].Message.Text != "/start" {
		t.Fatalf("getUpdates = %+v %v", ups, err)
	}
	// offset으로 확인한 것은 다시 오지 않는다.
	ups, err = c.GetUpdates(context.Background(), ups[1].UpdateID+1, 0)
	if err != nil || len(ups) != 0 {
		t.Fatalf("after offset = %+v %v", ups, err)
	}
	if err := c.SendButtons(context.Background(), 9, "pick", [][]Button{{{Text: "A", Data: "a"}}}); err != nil {
		t.Fatal(err)
	}
	if got := f.Messages(); len(got) != 1 || got[0].Buttons[0][0].Data != "a" {
		t.Fatalf("messages = %+v", got)
	}
}

// 배포 점검(deploy/check.sh)이 가짜 텔레그램에서도 웹훅 등록을 확인할 수 있어야 한다.
func TestFakeWebhookInfo(t *testing.T) {
	srv := httptest.NewServer(&Fake{})
	defer srv.Close()
	c := &Client{BaseURL: srv.URL, Token: "t", HTTP: srv.Client()}
	if err := c.SetWebhook(context.Background(), "https://x.test/telegram/webhook", "s"); err != nil {
		t.Fatal(err)
	}
	res, err := srv.Client().Get(srv.URL + "/bott/getWebhookInfo")
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	var b strings.Builder
	_, _ = io.Copy(&b, res.Body)
	if !strings.Contains(b.String(), `"url":"https://x.test/telegram/webhook"`) {
		t.Fatalf("getWebhookInfo = %s", b.String())
	}
}
