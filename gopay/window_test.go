package gopay

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"sort"
	"strconv"
	"sync"
	"testing"
	"time"
)

// feed serves the analytics API over a fixed set of transactions, paged like the
// provider: at most 100 pages of 100 rows per window.
type feed struct {
	mu       sync.Mutex
	rows     []RawTransaction
	verifies int
	pages    int
}

func (f *feed) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if r.URL.Path == "/v1/merchants/merchant" {
		f.verifies++
		writeResponse(w, Merchant{ID: "merchant"})
		return
	}
	f.pages++
	q := r.URL.Query()
	from, _ := time.Parse(time.RFC3339Nano, q.Get("start_time"))
	to, _ := time.Parse(time.RFC3339Nano, q.Get("end_time"))
	offset, _ := strconv.Atoi(q.Get("from"))
	var in []RawTransaction
	for _, row := range f.rows {
		at, _ := time.Parse(time.RFC3339Nano, row.Time)
		if !at.Before(from) && !at.After(to) {
			in = append(in, row)
		}
	}
	page := in[min(offset, len(in)):min(offset+100, len(in))]
	writeResponse(w, map[string]any{"from": offset, "size": 100, "total": len(in), "transactions": append([]RawTransaction{}, page...)})
}

func feedRow(id int, at time.Time) RawTransaction {
	r := raw(id)
	r.ID = fmt.Sprintf("tx-%06d", id)
	r.Time = at.UTC().Format(time.RFC3339Nano)
	return r
}

// A window holding more rows than one provider read allows is split, the account is
// verified once, and a row on a chunk boundary is returned once.
func TestTransactionsSplitsLargeWindows(t *testing.T) {
	f := &feed{}
	busy := start.Add(time.Hour) // 12,000 rows in the second hour: over the 10,000 cap
	for i := range 12000 {
		f.rows = append(f.rows, feedRow(i, busy.Add(time.Duration(i)*300*time.Millisecond)))
	}
	f.rows = append(f.rows, feedRow(20000, start.Add(30*time.Minute)), feedRow(20001, start.Add(2*time.Hour)), feedRow(20002, start.Add(150*time.Minute)))
	srv := httptest.NewServer(f)
	defer srv.Close()
	c := NewClient(options(srv))
	defer c.Close()
	rows, err := c.Transactions(context.Background(), "merchant", start, start.Add(3*time.Hour))
	if err != nil {
		t.Fatal(err)
	}
	if len(rows) != 12003 {
		t.Fatal("expected every row exactly once, got", len(rows))
	}
	ids := map[string]bool{}
	for _, r := range rows {
		if ids[r.ID] {
			t.Fatal("duplicate row", r.ID)
		}
		ids[r.ID] = true
	}
	if !sort.SliceIsSorted(rows, func(i, j int) bool { return rows[i].OccurredAt.Before(rows[j].OccurredAt) }) {
		t.Fatal("rows not in time order")
	}
	if f.verifies != 1 {
		t.Fatal("account verified per chunk:", f.verifies)
	}
}

// When even the smallest chunk holds too many rows, the read fails closed.
func TestTransactionsFailsClosedWhenSmallestChunkIsFull(t *testing.T) {
	f := &feed{}
	for i := range 10001 {
		f.rows = append(f.rows, feedRow(i, start.Add(time.Minute)))
	}
	srv := httptest.NewServer(f)
	defer srv.Close()
	c := NewClient(options(srv))
	defer c.Close()
	_, err := c.Transactions(context.Background(), "merchant", start, end)
	if status, code := StatusCode(err); status != 502 || code != "incomplete_upstream_history" {
		t.Fatal("expected incomplete history, got", status, code)
	}
}

func TestRetryAfterIsReadFromRateLimits(t *testing.T) {
	now := time.Date(2026, 11, 26, 0, 0, 0, 0, time.UTC)
	for _, c := range []struct {
		status int
		header string
		want   time.Duration
	}{
		{429, "7", 7 * time.Second},
		{429, now.Add(90 * time.Second).Format(http.TimeFormat), 90 * time.Second},
		{429, "86400", maxRetryAfter},
		{429, "-5", 0},
		{429, "", 0},
		{503, "7", 0},
	} {
		res := &http.Response{StatusCode: c.status, Header: http.Header{"Retry-After": {c.header}}}
		if got := retryAfter(res, now); got != c.want {
			t.Fatalf("status %d Retry-After %q: got %v want %v", c.status, c.header, got, c.want)
		}
	}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Retry-After", "3")
		w.WriteHeader(429)
	}))
	defer srv.Close()
	client := NewClient(options(srv))
	defer client.Close()
	_, err := client.Verify(context.Background(), "merchant")
	var e *Error
	if !asError(err, &e) || e.Status != 429 || e.RetryAfter != 3*time.Second {
		t.Fatalf("429 without Retry-After: %#v", err)
	}
}

func asError(err error, target **Error) bool {
	e, ok := err.(*Error)
	if ok {
		*target = e
	}
	return ok
}
