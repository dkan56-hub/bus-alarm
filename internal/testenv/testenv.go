// Package testenv는 통합 테스트용 PostgreSQL·Redis 컨테이너를 띄운다(Testcontainers).
// migrations/ 의 SQL·셸 스크립트를 초기화 스크립트로 넣어 운영과 같은 스키마를 쓴다.
package testenv

import (
	"context"
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/testcontainers/testcontainers-go"
	tcpostgres "github.com/testcontainers/testcontainers-go/modules/postgres"
	tcredis "github.com/testcontainers/testcontainers-go/modules/redis"
)

type Env struct {
	DatabaseURL string
	RedisAddr   string
	containers  []testcontainers.Container
}

func Start(ctx context.Context) (*Env, error) {
	_, file, _, _ := runtime.Caller(0)
	migrations := filepath.Join(filepath.Dir(file), "..", "..", "migrations")
	scripts, err := filepath.Glob(filepath.Join(migrations, "*.sql"))
	if err != nil {
		return nil, err
	}
	sh, _ := filepath.Glob(filepath.Join(migrations, "*.sh")) // 002_seed.sh: BUS_API_MODE가 없으니 fake 시드를 넣는다
	scripts = append(scripts, sh...)
	env := &Env{}
	pg, err := tcpostgres.Run(ctx, "postgres:17-alpine",
		tcpostgres.WithDatabase("busalarm"), tcpostgres.WithUsername("busalarm"), tcpostgres.WithPassword("test"),
		tcpostgres.WithInitScripts(scripts...), tcpostgres.BasicWaitStrategies())
	if pg != nil {
		env.containers = append(env.containers, pg)
	}
	if err != nil {
		env.Stop()
		return nil, err
	}
	if env.DatabaseURL, err = pg.ConnectionString(ctx, "sslmode=disable"); err != nil {
		env.Stop()
		return nil, err
	}
	rc, err := tcredis.Run(ctx, "redis:8-alpine")
	if rc != nil {
		env.containers = append(env.containers, rc)
	}
	if err != nil {
		env.Stop()
		return nil, err
	}
	uri, err := rc.ConnectionString(ctx)
	if err != nil {
		env.Stop()
		return nil, err
	}
	env.RedisAddr = strings.TrimPrefix(uri, "redis://")
	return env, nil
}

func (e *Env) Stop() {
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	for _, c := range e.containers {
		_ = c.Terminate(ctx)
	}
}

// Main은 패키지의 TestMain에서 부른다. -short나 SKIP_INTEGRATION이면 컨테이너 없이 돌고 *env는 nil이다.
func Main(m *testing.M, env **Env) {
	flag.Parse()
	if !testing.Short() && os.Getenv("SKIP_INTEGRATION") == "" {
		e, err := Start(context.Background())
		if err != nil {
			fmt.Fprintln(os.Stderr, "testenv:", err)
			os.Exit(1)
		}
		*env = e
	}
	code := m.Run()
	if *env != nil {
		(*env).Stop()
	}
	os.Exit(code)
}
