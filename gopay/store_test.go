package gopay

import (
	"context"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"
)

type memorySessionStore struct {
	mu      sync.Mutex
	session Session
	version int64
	reject  bool
}

func (s *memorySessionStore) Load(context.Context) (Session, int64, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.session, s.version, nil
}
func (s *memorySessionStore) CompareAndSwap(_ context.Context, v int64, next Session) (int64, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.reject || v != s.version {
		return 0, fail(409, "stale_session")
	}
	s.version++
	s.session = next
	return s.version, nil
}

func TestStoredRefreshPersistsBeforeRetryWithoutFiles(t *testing.T) {
	for _, reject := range []bool{false, true} {
		t.Run(map[bool]string{false: "save", true: "conflict"}[reject], func(t *testing.T) {
			store := &memorySessionStore{session: Session{"old", "refresh"}, version: 7, reject: reject}
			dataCalls := 0
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Path == "/goid/token" {
					writeResponse(w, Session{"new", "new-refresh"})
					return
				}
				dataCalls++
				if r.Header.Get("Authorization") == "Bearer old" {
					w.WriteHeader(401)
					return
				}
				s, v, _ := store.Load(r.Context())
				if s.AccessToken != "new" || v != 8 {
					t.Error("retry before durable store")
				}
				writeResponse(w, Merchant{ID: "merchant"})
			}))
			defer srv.Close()
			c, err := OpenStoredClient(context.Background(), store, options(srv))
			if err != nil {
				t.Fatal(err)
			}
			defer c.Close()
			_, err = c.Detail(context.Background(), "merchant")
			if reject {
				assertCode(t, err, 409, "stale_session")
				if dataCalls != 1 || c.Session().AccessToken != "old" {
					t.Fatal("retried/adopted token after persistence failed")
				}
			} else if err != nil || dataCalls != 2 {
				t.Fatal("stored refresh", err)
			}
		})
	}
}
