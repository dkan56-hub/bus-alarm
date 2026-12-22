// Package config는 환경 변수 읽기 도우미다. 값의 목록은 .env.example에 있다.
package config

import (
	"log"
	"os"
	"strconv"
	"time"
)

func Str(k, def string) string {
	if v := os.Getenv(k); v != "" {
		return v
	}
	return def
}

// Must는 꼭 있어야 하는 값이다. 없으면 시작하지 않는다.
func Must(k string) string {
	v := os.Getenv(k)
	if v == "" {
		log.Fatalf("환경 변수 %s가 필요합니다", k)
	}
	return v
}

func Int(k string, def int) int {
	v, err := strconv.Atoi(Str(k, strconv.Itoa(def)))
	if err != nil {
		log.Fatalf("%s: %v", k, err)
	}
	return v
}

func Dur(k string, def time.Duration) time.Duration {
	v, err := time.ParseDuration(Str(k, def.String()))
	if err != nil {
		log.Fatalf("%s: %v", k, err)
	}
	return v
}
