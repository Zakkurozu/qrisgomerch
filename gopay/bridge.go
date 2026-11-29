package gopay

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"net/url"
	"regexp"
	"sort"
	"strings"
	"sync"
	"time"
)

type Source interface {
	Verify(context.Context, string) (Merchant, error)
	Page(context.Context, string, time.Time, time.Time, int) (AnalyticsPage, error)
}

type snapshot struct {
	expires    time.Time
	start, end time.Time
	rows       []Transaction
}
type Engine struct {
	source         Source
	account, token string
	mu             sync.Mutex
	scanning       chan struct{}
	snapshots      map[string]snapshot
	now            func() time.Time
}

func validID(s string) bool {
	if len(s) == 0 || len(s) > 191 {
		return false
	}
	for _, r := range s {
		if r < 32 || r == 127 {
			return false
		}
	}
	return true
}

var stampPattern = regexp.MustCompile(`^\d{4}-\d{2}-\d{2}T\d{2}:\d{2}:\d{2}(\.\d{1,9})?(Z|[+-]\d{2}:\d{2})$`)

func parseTime(s string) (time.Time, error) {
	if !stampPattern.MatchString(s) {
		return time.Time{}, fail(400, "invalid_timestamp")
	}
	if !strings.HasSuffix(s, "Z") {
		zone := s[len(s)-5:]
		if zone[:2] > "23" || zone[3:] > "59" {
			return time.Time{}, fail(400, "invalid_timestamp")
		}
	}
	t, err := time.Parse(time.RFC3339Nano, s)
	if err != nil {
		return t, fail(400, "invalid_timestamp")
	}
	return t, nil
}

func Normalize(r RawTransaction, account string, start, end time.Time) (Transaction, bool, error) {
	t := Transaction{ID: r.ID, AccountID: r.Merchant, Amount: r.Gross / 100, Currency: r.Currency, Reference: r.Reference}
	states := map[string]string{"settlement": "settled", "capture": "settled", "pending": "pending", "failed": "failed", "refund": "refunded", "partial_refund": "partially_refunded"}
	t.Status = states[strings.ToLower(r.Status)]
	var err error
	t.OccurredAt, err = parseTime(r.Time)
	if err != nil || !validID(r.ID) || r.Merchant != account || r.Currency != "IDR" || !strings.EqualFold(r.PaymentType, "QRIS") || t.Status == "" || r.Gross <= 0 || r.Gross%100 != 0 || r.Gross > 9007199254740991 {
		return t, false, fail(502, "invalid_upstream_transaction")
	}
	if t.OccurredAt.Before(start) || t.OccurredAt.After(end) {
		return t, false, nil
	}
	if r.Reference != "" && !validID(r.Reference) {
		return t, false, fail(502, "invalid_upstream_reference")
	}
	return t, true, nil
}

func NewEngine(source Source, account, token string) (*Engine, error) {
	if !validID(account) || len(token) < 32 || len(token) > 512 {
		return nil, fail(503, "invalid_bridge_configuration")
	}
	for _, r := range token {
		if r < 33 || r > 126 {
			return nil, fail(503, "invalid_bridge_configuration")
		}
	}
	return &Engine{source: source, account: account, token: token, scanning: make(chan struct{}, 1), snapshots: map[string]snapshot{}, now: time.Now}, nil
}

func (e *Engine) cursor(id string, offset int) string {
	b, _ := json.Marshal(struct {
		ID     string `json:"id"`
		Offset int    `json:"offset"`
	}{id, offset})
	data := base64.RawURLEncoding.EncodeToString(b)
	h := hmac.New(sha256.New, []byte(e.token))
	h.Write([]byte(data))
	return data + "." + hex.EncodeToString(h.Sum(nil))
}

// errWindowFull is returned when a window holds more rows than the provider pages out.
// Its code matches the other incomplete-feed failures, so the bridge contract is
// unchanged; Client.Transactions recognises it and reads smaller windows instead.
var errWindowFull = &Error{Status: 502, Code: "incomplete_upstream_history"}

// collect reads every provider page of [start, end] and returns the validated in-window
// transactions in time order. It fails closed on any sign of an incomplete or unstable
// feed; the provider serves at most 100 pages (10,000 rows) for one window.
func (e *Engine) collect(ctx context.Context, start, end time.Time) ([]Transaction, error) {
	rows := []Transaction{}
	seen := map[string]bool{}
	total := -1
	complete := false
	for page := 0; page < 100; page++ {
		b, err := e.source.Page(ctx, e.account, start, end, page*100)
		if err != nil {
			return nil, err
		}
		if b.From == nil || *b.From != page*100 || b.Size == nil || *b.Size != 100 || b.Total == nil || *b.Total < 0 || b.Rows == nil || len(b.Rows) > 100 || (total >= 0 && total != *b.Total) {
			return nil, fail(502, "incomplete_upstream_history")
		}
		total = *b.Total
		for _, raw := range b.Rows {
			t, inWindow, err := Normalize(raw, e.account, start, end)
			if err != nil {
				return nil, err
			}
			if seen[raw.ID] {
				return nil, fail(502, "unstable_upstream_history")
			}
			seen[raw.ID] = true
			if inWindow {
				rows = append(rows, t)
			}
		}
		if len(b.Rows) < 100 {
			complete = true
			break
		}
	}
	if !complete {
		return nil, errWindowFull
	}
	if len(rows) != total {
		return nil, fail(502, "incomplete_upstream_history")
	}
	sort.Slice(rows, func(i, j int) bool {
		if rows[i].OccurredAt.Equal(rows[j].OccurredAt) {
			return rows[i].ID < rows[j].ID
		}
		return rows[i].OccurredAt.Before(rows[j].OccurredAt)
	})
	return rows, nil
}

func (e *Engine) Transactions(ctx context.Context, q url.Values) (Page, error) {
	result := Page{Transactions: []Transaction{}}
	for key, v := range q {
		if (key != "account_id" && key != "from" && key != "to" && key != "cursor") || len(v) != 1 {
			return result, fail(400, "invalid_query")
		}
	}
	if q.Get("account_id") != e.account {
		return result, fail(403, "account_forbidden")
	}
	start, err := parseTime(q.Get("from"))
	if err != nil {
		return result, err
	}
	end, err := parseTime(q.Get("to"))
	if err != nil {
		return result, err
	}
	if start.After(end) || end.Sub(start) > 720*time.Hour {
		return result, fail(400, "invalid_window")
	}
	e.mu.Lock()
	for id, s := range e.snapshots {
		if !s.expires.After(e.now()) {
			delete(e.snapshots, id)
		}
	}
	e.mu.Unlock()
	var id string
	var rows []Transaction
	offset := 0
	if cursor := q.Get("cursor"); cursor != "" {
		if len(cursor) > 2048 {
			return result, fail(400, "invalid_cursor")
		}
		parts := strings.Split(cursor, ".")
		if len(parts) != 2 {
			return result, fail(400, "invalid_cursor")
		}
		h := hmac.New(sha256.New, []byte(e.token))
		h.Write([]byte(parts[0]))
		if !hmac.Equal([]byte(parts[1]), []byte(hex.EncodeToString(h.Sum(nil)))) {
			return result, fail(400, "invalid_cursor")
		}
		b, err := base64.RawURLEncoding.DecodeString(parts[0])
		if err != nil {
			return result, fail(400, "invalid_cursor")
		}
		var v struct {
			ID     string `json:"id"`
			Offset int    `json:"offset"`
		}
		if json.Unmarshal(b, &v) != nil || v.ID == "" || v.Offset < 100 || v.Offset%100 != 0 {
			return result, fail(400, "invalid_cursor")
		}
		id, offset = v.ID, v.Offset
		e.mu.Lock()
		s, ok := e.snapshots[id]
		e.mu.Unlock()
		if !ok {
			return result, fail(410, "cursor_expired")
		}
		if !s.start.Equal(start) || !s.end.Equal(end) || offset >= len(s.rows) {
			return result, fail(400, "invalid_cursor")
		}
		rows = s.rows
	} else {
		select {
		case e.scanning <- struct{}{}:
			defer func() { <-e.scanning }()
		default:
			return result, fail(503, "bridge_busy")
		}
		e.mu.Lock()
		full := len(e.snapshots) >= 8
		e.mu.Unlock()
		if full {
			return result, fail(503, "bridge_busy")
		}
		scan, cancel := context.WithTimeout(ctx, 25*time.Second)
		defer cancel()
		profile, err := e.source.Verify(scan, e.account)
		if err != nil {
			return result, err
		}
		if profile.ID != e.account {
			return result, fail(502, "upstream_account_mismatch")
		}
		if rows, err = e.collect(scan, start, end); err != nil {
			return result, err
		}
		id = randomID(18)
		if len(rows) > 100 {
			e.mu.Lock()
			e.snapshots[id] = snapshot{e.now().Add(5 * time.Minute), start, end, rows}
			e.mu.Unlock()
		}
	}
	limit := min(offset+100, len(rows))
	result.Transactions = append(result.Transactions, rows[offset:limit]...)
	if limit < len(rows) {
		result.NextCursor = e.cursor(id, limit)
	}
	return result, nil
}

func (e *Engine) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	var body any
	var err error
	if subtle.ConstantTimeCompare([]byte(r.Header.Get("Authorization")), []byte("Bearer "+e.token)) != 1 {
		err = fail(401, "unauthorized")
	} else if r.Method != "GET" {
		err = fail(405, "method_not_allowed")
	} else {
		switch r.URL.Path {
		case "/health":
			body = map[string]string{"status": "ok", "adapter": "qrismerchant-go"}
		case "/transactions":
			var q url.Values
			if len(r.URL.RawQuery) > 8192 {
				err = fail(400, "invalid_query")
				break
			}
			q, err = url.ParseQuery(r.URL.RawQuery)
			if err != nil || len(q) > 8 {
				err = fail(400, "invalid_query")
				break
			}
			body, err = e.Transactions(r.Context(), q)
		default:
			err = fail(404, "not_found")
		}
	}
	if err != nil {
		status, code := StatusCode(err)
		if code == "provider_request_rejected" || code == "provider_auth_required" {
			if status == 401 || status == 403 {
				status, code = 503, "provider_auth_required"
			} else if status == 429 {
				code = "provider_unavailable"
			} else {
				status, code = 502, "provider_unavailable"
			}
		}
		if status == 429 || status == 503 {
			w.Header().Set("Retry-After", "15")
		}
		w.WriteHeader(status)
		body = map[string]string{"error": code}
	}
	_ = json.NewEncoder(w).Encode(body)
}
