package gopay

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"
)

const syntheticToken = "synthetic-bridge-token-for-local-testing"

var start = time.Date(2026, 11, 26, 0, 0, 0, 0, time.UTC)
var end = start.Add(time.Hour)

func ptr(n int) *int { return &n }
func raw(id int) RawTransaction {
	return RawTransaction{ID: fmt.Sprintf("tx-%04d", id), Merchant: "merchant", Reference: "order", Gross: 100100, Currency: "IDR", PaymentType: "QRIS", Status: "SETTLEMENT", Time: start.Add(30 * time.Minute).Format(time.RFC3339Nano)}
}

type fakeSource struct {
	rows   []RawTransaction
	total  int
	calls  int
	mutate func(*AnalyticsPage)
}

func (f *fakeSource) Verify(context.Context, string) (Merchant, error) {
	return Merchant{ID: "merchant"}, nil
}
func (f *fakeSource) Page(_ context.Context, _ string, _, _ time.Time, offset int) (AnalyticsPage, error) {
	f.calls++
	limit := min(offset+100, len(f.rows))
	rows := append([]RawTransaction{}, f.rows[min(offset, len(f.rows)):limit]...)
	p := AnalyticsPage{ptr(offset), ptr(100), ptr(f.total), rows}
	if f.mutate != nil {
		f.mutate(&p)
	}
	return p, nil
}
func query() url.Values {
	return url.Values{"account_id": {"merchant"}, "from": {start.Format(time.RFC3339Nano)}, "to": {end.Format(time.RFC3339Nano)}}
}
func engine(t *testing.T, s Source) *Engine {
	t.Helper()
	e, err := NewEngine(s, "merchant", syntheticToken)
	if err != nil {
		t.Fatal(err)
	}
	return e
}

func TestNormalizationRejectsUnsafeTransactions(t *testing.T) {
	changes := []func(*RawTransaction){func(r *RawTransaction) { r.Gross = 100150 }, func(r *RawTransaction) { r.Gross = -100 }, func(r *RawTransaction) { r.Merchant = "wrong" }, func(r *RawTransaction) { r.Currency = "USD" }, func(r *RawTransaction) { r.Status = "UNKNOWN" }, func(r *RawTransaction) { r.Time = "2026-11-26T00:30:00" }, func(r *RawTransaction) { r.ID = "" }, func(r *RawTransaction) { r.PaymentType = "GOPAY" }, func(r *RawTransaction) { r.Reference = "bad\nreference" }}
	for i, change := range changes {
		r := raw(i)
		change(&r)
		if _, _, err := Normalize(r, "merchant", start, end); err == nil {
			t.Fatalf("accepted bad row %d", i)
		}
	}
	for input, want := range map[string]string{"SETTLEMENT": "settled", "CAPTURE": "settled", "REFUND": "refunded", "PARTIAL_REFUND": "partially_refunded", "PENDING": "pending", "FAILED": "failed"} {
		r := raw(0)
		r.Status = input
		got, ok, err := Normalize(r, "merchant", start, end)
		if err != nil || !ok || got.Status != want || got.Amount != 1001 {
			t.Fatal("normalization", got, err)
		}
	}
}

func TestLivePaginationRegressionOutsideRowsDoNotCountOrEndFullPage(t *testing.T) {
	s := &fakeSource{total: 1}
	for i := range 100 {
		r := raw(i)
		r.Time = start.Add(-time.Hour).Format(time.RFC3339Nano)
		s.rows = append(s.rows, r)
	}
	s.rows = append(s.rows, raw(100))
	p, err := engine(t, s).Transactions(context.Background(), query())
	if err != nil {
		t.Fatal(err)
	}
	if s.calls != 2 || len(p.Transactions) != 1 || p.Transactions[0].ID != "tx-0100" {
		t.Fatal("raw page count mistaken for window total")
	}
}

func TestIncompleteDuplicateAndChangedMetadataFailClosed(t *testing.T) {
	cases := []*fakeSource{
		{rows: []RawTransaction{raw(0)}, total: 2},
		{rows: []RawTransaction{raw(0), raw(0)}, total: 2},
		{rows: []RawTransaction{raw(0)}, total: 1, mutate: func(p *AnalyticsPage) { p.From = ptr(1) }},
		{rows: []RawTransaction{raw(0)}, total: 1, mutate: func(p *AnalyticsPage) { p.Size = nil }},
		{rows: []RawTransaction{raw(0)}, total: 1, mutate: func(p *AnalyticsPage) { p.Rows = nil }},
	}
	for i, s := range cases {
		if _, err := engine(t, s).Transactions(context.Background(), query()); err == nil {
			t.Fatalf("accepted incomplete feed %d", i)
		}
	}
}

func TestSnapshotCursorReplayWindowTamperingAndExpiry(t *testing.T) {
	s := &fakeSource{total: 101}
	for i := range 101 {
		s.rows = append(s.rows, raw(i))
	}
	e := engine(t, s)
	now := time.Now()
	e.now = func() time.Time { return now }
	p, err := e.Transactions(context.Background(), query())
	if err != nil || len(p.Transactions) != 100 || p.NextCursor == "" {
		t.Fatal("first page", err)
	}
	q := query()
	q.Set("cursor", p.NextCursor)
	for range 2 {
		last, err := e.Transactions(context.Background(), q)
		if err != nil || len(last.Transactions) != 1 || last.NextCursor != "" {
			t.Fatal("cursor replay", err)
		}
	}
	if s.calls != 2 {
		t.Fatal("cursor refetched provider history")
	}
	q.Set("to", end.Add(time.Second).Format(time.RFC3339Nano))
	_, err = e.Transactions(context.Background(), q)
	assertCode(t, err, 400, "invalid_cursor")
	q = query()
	q.Set("cursor", p.NextCursor+"x")
	_, err = e.Transactions(context.Background(), q)
	assertCode(t, err, 400, "invalid_cursor")
	q.Set("cursor", p.NextCursor)
	now = now.Add(6 * time.Minute)
	_, err = e.Transactions(context.Background(), q)
	assertCode(t, err, 410, "cursor_expired")
}

func TestQueryScopeAndNanosecondBounds(t *testing.T) {
	s := &fakeSource{rows: []RawTransaction{raw(0)}, total: 1}
	e := engine(t, s)
	for _, q := range []url.Values{{"account_id": {"wrong"}}, {"account_id": {"merchant", "merchant"}}, {"account_id": {"merchant"}, "from": {"invalid"}}, {"account_id": {"merchant"}, "extra": {"value"}}} {
		if _, err := e.Transactions(context.Background(), q); err == nil {
			t.Fatal("bad scope or query accepted")
		}
	}
	tm, err := parseTime("2026-11-26T00:00:00.000000002Z")
	if err != nil || tm.Sub(start) != 2 {
		t.Fatal("nanosecond precision")
	}
	for _, v := range []string{"2026-11-26T00:00:00+24:00", "2026-11-26T00:00:00+00:60", "2026-11-26T00:00:00.1234567891Z"} {
		if _, err := parseTime(v); err == nil {
			t.Fatal("accepted invalid timestamp", v)
		}
	}
}

func TestStandaloneBridgeHTTPContract(t *testing.T) {
	e := engine(t, &fakeSource{rows: []RawTransaction{raw(0)}, total: 1})
	server := httptest.NewServer(e)
	defer server.Close()
	r, _ := http.NewRequest("GET", server.URL+"/transactions?"+query().Encode(), nil)
	r.Header.Set("Authorization", "Bearer "+syntheticToken)
	res, err := server.Client().Do(r)
	if err != nil {
		t.Fatal(err)
	}
	var p Page
	err = json.NewDecoder(res.Body).Decode(&p)
	res.Body.Close()
	if err != nil || res.StatusCode != 200 || len(p.Transactions) != 1 || p.Transactions[0].Amount != 1001 {
		t.Fatal("standalone bridge HTTP contract", err)
	}
	for _, test := range []struct {
		path, token string
		status      int
	}{{"/health", "", 401}, {"/health", syntheticToken, 200}, {"/transactions?account_id=wrong", syntheticToken, 403}, {"/transactions?bad=%zz", syntheticToken, 400}} {
		r, _ := http.NewRequest("GET", server.URL+test.path, nil)
		r.Header.Set("Authorization", "Bearer "+test.token)
		res, err := server.Client().Do(r)
		if err != nil {
			t.Fatal(err)
		}
		res.Body.Close()
		if res.StatusCode != test.status {
			t.Fatalf("%s: %d", test.path, res.StatusCode)
		}
	}
}

func TestProviderAuthAndRateLimitMapping(t *testing.T) {
	for _, status := range []int{401, 403, 429, 500} {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.WriteHeader(status)
			_, _ = w.Write([]byte("sensitive upstream response"))
		}))
		c := NewClient(options(srv))
		e := engine(t, c)
		r := httptest.NewRequest("GET", "/transactions?"+query().Encode(), nil)
		r.Header.Set("Authorization", "Bearer "+syntheticToken)
		w := httptest.NewRecorder()
		e.ServeHTTP(w, r)
		want := 502
		if status == 401 || status == 403 {
			want = 503
		} else if status == 429 {
			want = 429
		}
		if w.Code != want || strings.Contains(w.Body.String(), "sensitive") {
			t.Fatal("unsafe error mapping", w.Code, w.Body.String())
		}
		srv.Close()
	}
}
