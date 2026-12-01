package integration

import (
	"testing"
	"time"
)

// These need REDIS_URL and network access to the upstream resolver, like TestResolver.

func requireOnly(t *testing.T, r *reply, want uint16, rdlen int) {
	t.Helper()
	if r.Rcode != 0 || len(r.Answers) == 0 {
		t.Fatalf("expected an answer, got rcode %d with %d records", r.Rcode, len(r.Answers))
	}
	for _, a := range r.Answers {
		if a.Type != want || a.RdLen != rdlen {
			t.Fatalf("expected only type %d with %d bytes of data, got type %d with %d bytes", want, rdlen, a.Type, a.RdLen)
		}
	}
}

// An AAAA query must be answered with AAAA records (16 bytes of data), not an A record.
func TestAAAAQueryGetsAAAAAnswer(t *testing.T) {
	addr := startServer(t, realRedis(t))

	r, err := ask(addr, "google.com", typeAAAA, 5*time.Second)
	if err != nil {
		t.Fatal(err)
	}
	requireOnly(t, r, typeAAAA, 16)
	if r.Trailing != 0 {
		t.Fatalf("%d stray bytes after the last record", r.Trailing)
	}
}

// The cache must not serve a cached A answer to a later AAAA query for the same name.
func TestCacheKeepsTypesApart(t *testing.T) {
	addr := startServer(t, realRedis(t))

	a, err := ask(addr, "google.com", typeA, 5*time.Second)
	if err != nil {
		t.Fatal(err)
	}
	requireOnly(t, a, typeA, 4)

	aaaa, err := ask(addr, "google.com", typeAAAA, 5*time.Second)
	if err != nil {
		t.Fatal(err)
	}
	requireOnly(t, aaaa, typeAAAA, 16)
}

// www.github.com is a CNAME to github.com. The reply must carry the CNAME and the
// A record, with every length matching its data.
func TestCNAMEChainIsAnsweredCorrectly(t *testing.T) {
	addr := startServer(t, realRedis(t))

	r, err := ask(addr, "www.github.com", typeA, 5*time.Second)
	if err != nil {
		t.Fatal(err)
	}
	if r.Trailing != 0 {
		t.Fatalf("%d stray bytes after the last record", r.Trailing)
	}
	var cname, a bool
	for _, rec := range r.Answers {
		switch rec.Type {
		case typeCNAME:
			cname = true
		case typeA:
			a = true
			if rec.RdLen != 4 {
				t.Fatalf("A record with %d bytes of data", rec.RdLen)
			}
		}
	}
	if !cname || !a {
		t.Fatalf("expected a CNAME and an A record, got %+v", r.Answers)
	}
}
