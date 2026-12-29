package engine

import (
	"log"
	"net/http"

	"github.com/dkan56-hub/bus-alarm/internal/adapters/busapi"
	"github.com/dkan56-hub/bus-alarm/internal/config"
)

// ConfigFromEnv는 기본 설정에 공공 API 한도·캐시 환경 변수를 반영한다. 엔진과 api(봇의 /now)가 같은 값을 쓰게 한다.
func ConfigFromEnv() Config {
	cfg := DefaultConfig()
	cfg.DailyLimit = int64(config.Int("BUS_API_DAILY_LIMIT", int(cfg.DailyLimit)))
	cfg.CacheTTL = config.Dur("BUS_API_CACHE_TTL", cfg.CacheTTL)
	return cfg
}

// BusFromEnv는 BUS_API_MODE로 공공 버스 API를 고른다. 두 번째 값은 seoul일 때만 있다(정류소 동기화용).
//
//	fake   가짜 서버 BUS_API_URL, 시드 정류소
//	seoul  서울 버스정보 Open API, BUS_API_KEY, 정류소 하루 1회 동기화
func BusFromEnv(httpc *http.Client) (Bus, *busapi.Seoul) {
	switch mode := config.Str("BUS_API_MODE", "fake"); mode {
	case "fake":
		return &busapi.Client{BaseURL: config.Must("BUS_API_URL"), HTTP: httpc}, nil
	case "seoul":
		s := &busapi.Seoul{BaseURL: config.Str("BUS_SEOUL_URL", busapi.SeoulURL), Key: config.Must("BUS_API_KEY"), HTTP: httpc}
		return s, s
	default:
		log.Fatalf("BUS_API_MODE는 fake|seoul: %q", mode)
		return nil, nil
	}
}
