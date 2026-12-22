// 개발용 가짜 외부 서비스. FAKE=bus 면 공공 버스 API, FAKE=telegram 이면 텔레그램 Bot API.
package main

import (
	"encoding/json"
	"log"
	"net/http"
	"os"
	"time"

	"github.com/dkan56-hub/bus-alarm/internal/adapters/busapi"
	"github.com/dkan56-hub/bus-alarm/internal/adapters/telegram"
	"github.com/dkan56-hub/bus-alarm/internal/config"
	"github.com/dkan56-hub/bus-alarm/internal/domain"
)

func main() {
	var h http.Handler
	switch os.Getenv("FAKE") {
	case "bus":
		// FAKE_ARRIVALS: {"ST100":[{"routeNo":"146","vehicleId":"V1","remainingStops":2}]}. PUT /arrivals 로 바꿀 수 있다.
		initial := map[string][]domain.Arrival{}
		if s := os.Getenv("FAKE_ARRIVALS"); s != "" {
			if err := json.Unmarshal([]byte(s), &initial); err != nil {
				log.Fatalf("FAKE_ARRIVALS: %v", err)
			}
		}
		h = busapi.NewFake(initial)
	case "telegram":
		h = &telegram.Fake{Log: true}
	default:
		log.Fatal("FAKE=bus|telegram")
	}
	addr := config.Str("ADDR", ":8080")
	log.Printf("fake %s listening on %s", os.Getenv("FAKE"), addr)
	srv := &http.Server{Addr: addr, Handler: h, ReadHeaderTimeout: 5 * time.Second}
	log.Fatal(srv.ListenAndServe())
}
