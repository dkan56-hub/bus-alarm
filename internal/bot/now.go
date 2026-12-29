package bot

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/dkan56-hub/bus-alarm/internal/adapters/postgres"
	"github.com/dkan56-hub/bus-alarm/internal/adapters/redis"
	"github.com/dkan56-hub/bus-alarm/internal/domain"
	"github.com/dkan56-hub/bus-alarm/internal/engine"
)

// 「지금 보기」 한도의 기본값(환경 변수 NOW_DAILY_LIMIT, NOW_MIN_QUOTA_PERCENT).
const (
	DefaultNowDailyLimit      = 20
	DefaultNowMinQuotaPercent = 30
)

var stopNoRe = regexp.MustCompile(`^(\d{2})-?(\d{3})번?$`)

// parseStopNo는 정류장 표지판의 5자리 번호("22173", "22-173", "22173번")를 정류소 ID로 바꾼다.
// 번호 모양이 아니면 입력을 그대로 돌려주고 false다(가짜 모드의 시드 ID "ST100"은 이대로 찾는다).
func parseStopNo(s string) (string, bool) {
	if m := stopNoRe.FindStringSubmatch(s); m != nil {
		return m[1] + m[2], true
	}
	return s, false
}

// nowCommand는 /now 정류소번호 [버스]다. 버스가 없거나 하나로 정해지지 않으면 노선 버튼으로 묻는다.
func (b *Bot) nowCommand(ctx context.Context, chat int64, arg string) error {
	stopArg, route, _ := strings.Cut(arg, " ")
	if stopArg == "" {
		return b.say(ctx, chat, "정류소 번호(정류장 표지판의 5자리 숫자)와 버스 번호를 함께 보내 주세요. 예: /now 22173 146\n버스 번호를 빼면 그 정류소의 버스를 보여 드려요.")
	}
	no, _ := parseStopNo(stopArg)
	stop, err := b.Store.Stop(ctx, no)
	if errors.Is(err, postgres.ErrNotFound) {
		return b.say(ctx, chat, fmt.Sprintf("%q 정류소를 찾지 못했어요. 정류장 표지판의 5자리 번호를 확인해 주세요. 예: /now 22173 146", stopArg))
	}
	if err != nil {
		return err
	}
	c := &conv{Now: true}
	if route = strings.TrimSpace(route); route == "" {
		return b.askRoute(ctx, chat, c, stop, stopLabel(stop))
	}
	c.StopID, c.StopName, c.Step = stop.ID, stop.Name, stepRoute
	return b.pickRouteByText(ctx, chat, c, route)
}

// nowButton은 /list의 「지금 보기」 버튼이다. val은 "정류소:노선".
func (b *Bot) nowButton(ctx context.Context, chat int64, val string) error {
	stopID, route, _ := strings.Cut(val, ":")
	stop, err := b.Store.Stop(ctx, stopID)
	if errors.Is(err, postgres.ErrNotFound) {
		return b.say(ctx, chat, "정류소 정보가 바뀌었어요. /list 를 다시 열어 주세요.")
	}
	if err != nil {
		return err
	}
	return b.answerNow(ctx, chat, stop.ID, stop.Name, route)
}

func nowUserKey(chat int64, date string) string {
	return "now:user:" + strconv.FormatInt(chat, 10) + ":" + date
}

// untilMidnight은 서울 기준 오늘이 끝날 때까지 남은 시간이다.
func untilMidnight(now time.Time) time.Duration {
	y, m, d := now.In(domain.Seoul).Date()
	return time.Date(y, m, d+1, 0, 0, 0, 0, domain.Seoul).Sub(now)
}

// answerNow는 한도를 확인하고 지금 도착 정보로 답한다.
// 공공 API 남은 호출이 적으면 캐시가 있어도 멈춘다(예약 알림 몫을 남긴다). 이때는 사용자 횟수를 쓰지 않는다.
func (b *Bot) answerNow(ctx context.Context, chat int64, stopID, stopName, route string) error {
	now := b.now()
	date := domain.ServiceDate(now)
	low, err := b.Engine.QuotaBelow(ctx, date, b.NowMinQuotaPercent)
	if err != nil {
		return err
	}
	if low {
		return b.say(ctx, chat, "오늘 남은 버스 조회는 예약 알림에 쓰려고 「지금 보기」를 잠시 멈췄어요. 내일 다시 써 주세요.")
	}
	ok, _, err := redis.TakeQuota(ctx, b.RDB, nowUserKey(chat, date), int64(b.NowDailyLimit), untilMidnight(now))
	if err != nil {
		return err
	}
	if !ok {
		return b.say(ctx, chat, fmt.Sprintf("「지금 보기」는 하루 %d번까지예요. 내일 다시 써 주세요. 예약 알림은 그대로 보내 드려요.", b.NowDailyLimit))
	}
	arrivals, err := b.Engine.Arrivals(ctx, stopID, date)
	if err != nil {
		slog.Error("bot: now arrivals", "stop", stopID, "err", err)
		return b.say(ctx, chat, "지금은 버스 정보를 가져오지 못했어요. 잠시 뒤 다시 해 주세요.")
	}
	if err := b.countNow(ctx, date); err != nil {
		slog.Warn("bot: now count", "err", err) // 관리 화면용 수치라 답은 보낸다
	}
	return b.say(ctx, chat, domain.NowMessage(route, stopName, arrivals))
}

func (b *Bot) countNow(ctx context.Context, date string) error {
	pipe := b.RDB.Pipeline()
	pipe.Incr(ctx, engine.NowCountKey(date))
	pipe.Expire(ctx, engine.NowCountKey(date), 48*time.Hour)
	_, err := pipe.Exec(ctx)
	return err
}
