package integration

import (
	"net"
	"os"
	"sync"
	"testing"
	"time"

	"github.com/gdns/cmd/server"
	"github.com/gdns/internal/blocklist"
	"github.com/gdns/internal/cache"
	"github.com/redis/go-redis/v9"
)

const rcodeNXDomain = 3

// startServer runs gdns on a random local UDP port with the given Redis address
// and an in-memory blocklist containing doubleclick.net.
func startServer(t *testing.T, redisAddr string) string {
	t.Helper()
	t.Setenv("UDP_PORT", "127.0.0.1:0")

	db, err := blocklist.CreateNewDbConn(":memory:")
	if err != nil {
		t.Fatalf("db: %v", err)
	}
	if err := db.Migrate(t.Context()); err != nil {
		t.Fatalf("migrate: %v", err)
	}
	if _, err := db.Db.Exec("INSERT INTO blocked_domains (domain) VALUES ('doubleclick.net')"); err != nil {
		t.Fatalf("insert: %v", err)
	}
	rc := redis.NewClient(&redis.Options{Addr: redisAddr, DB: 1})
	srv := server.NewServer(*cache.CreateNewRedisClient(rc), *db)
	if err := srv.Start(); err != nil {
		t.Fatalf("start: %v", err)
	}
	t.Cleanup(func() {
		srv.Stop()
		rc.Close()
		db.Db.Close()
	})
	return srv.Conn.LocalAddr().String()
}

// realRedis needs REDIS_URL (for example `docker run -p 6379:6379 redis`).
func realRedis(t *testing.T) string {
	t.Helper()
	addr := os.Getenv("REDIS_URL")
	if addr == "" {
		t.Skip("REDIS_URL not set")
	}
	rc := redis.NewClient(&redis.Options{Addr: addr, DB: 1})
	defer rc.Close()
	if err := rc.FlushDB(t.Context()).Err(); err != nil {
		t.Fatalf("cannot reach redis at %s: %v", addr, err)
	}
	return addr
}

// closedAddr returns an address where nothing is listening.
func closedAddr(t *testing.T) string {
	t.Helper()
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	addr := l.Addr().String()
	l.Close()
	return addr
}

// blackHole accepts connections and never answers, like a Redis that hangs.
func blackHole(t *testing.T) string {
	t.Helper()
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	var mu sync.Mutex
	var conns []net.Conn
	go func() {
		for {
			c, err := l.Accept()
			if err != nil {
				return
			}
			mu.Lock()
			conns = append(conns, c)
			mu.Unlock()
		}
	}()
	t.Cleanup(func() {
		l.Close()
		mu.Lock()
		defer mu.Unlock()
		for _, c := range conns {
			c.Close()
		}
	})
	return l.Addr().String()
}

// The cache is an optimisation: when Redis is down, the resolver must still answer.
func TestCacheDownStillAnswers(t *testing.T) {
	addr := startServer(t, closedAddr(t))

	r, err := ask(addr, "doubleclick.net", typeA, 5*time.Second)
	if err != nil {
		t.Fatal(err)
	}
	if r.Rcode != rcodeNXDomain {
		t.Fatalf("expected NXDOMAIN for a blocked domain, got rcode %d", r.Rcode)
	}
}

// A cache that hangs must not hang the resolver: calls to it need their own short timeout.
func TestCacheHangingStillAnswersQuickly(t *testing.T) {
	addr := startServer(t, blackHole(t))

	start := time.Now()
	r, err := ask(addr, "doubleclick.net", typeA, 1500*time.Millisecond)
	if err != nil {
		t.Fatalf("%v (took %s)", err, time.Since(start))
	}
	if r.Rcode != rcodeNXDomain {
		t.Fatalf("expected NXDOMAIN, got rcode %d", r.Rcode)
	}
}

// One slow lookup must not hold up the others. With a hanging cache every lookup is slow
// (it waits for the cache timeout), so 50 clients finish quickly only if they are
// handled concurrently: handled one by one they need 50 x the cache timeout.
func TestSlowLookupsDoNotBlockOtherClients(t *testing.T) {
	addr := startServer(t, blackHole(t))

	const clients = 50
	start := time.Now()
	var wg sync.WaitGroup
	errs := make(chan error, clients)
	for range clients {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if _, err := ask(addr, "doubleclick.net", typeA, 3*time.Second); err != nil {
				errs <- err
			}
		}()
	}
	wg.Wait()
	close(errs)
	if err := <-errs; err != nil {
		t.Fatalf("a client got no answer: %v", err)
	}
	if elapsed := time.Since(start); elapsed > 2*time.Second {
		t.Fatalf("%d clients took %s; lookups are being handled one at a time", clients, elapsed)
	}
}
