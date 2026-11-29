package gopay

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

func writeResponse(w http.ResponseWriter, v any) {
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(v)
}
func options(server *httptest.Server) Options {
	return Options{APIBase: server.URL, AnalyticsBase: server.URL}
}
func saveSession(t *testing.T, path string, s Session) {
	t.Helper()
	if err := PrivateJSON(path, s); err != nil {
		t.Fatal(err)
	}
}
func assertCode(t *testing.T, err error, status int, code string) {
	t.Helper()
	got, c := StatusCode(err)
	if err == nil || got != status || c != code {
		t.Fatalf("got %v (%d %s), expected %d %s", err, got, c, status, code)
	}
}

func TestOTPWireProtocolAndNoSecretErrors(t *testing.T) {
	var paths []string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		paths = append(paths, r.URL.Path)
		if r.Method != "POST" || r.Header.Get("X-AppVersion") != AppVersion || r.Header.Get("Authentication-Type") != "go-id" || r.Header.Get("Origin") != portal || r.Header.Get("X-User-Type") != "merchant" {
			t.Error("incorrect auth headers")
		}
		var body map[string]any
		_ = json.NewDecoder(r.Body).Decode(&body)
		if body["client_id"] != clientID {
			t.Error("incorrect client ID")
		}
		if r.URL.Path == "/goid/login/request" {
			if body["phone_number"] != "85112345678" || body["country_code"] != "62" || body["login_type"] != nil {
				t.Error("incorrect normalized phone payload")
			}
			w.WriteHeader(201)
			writeResponse(w, map[string]any{"success": true, "data": map[string]any{"otp_token": "synthetic-challenge", "otp_length": 4}})
		} else {
			data, _ := body["data"].(map[string]any)
			if body["grant_type"] != "otp" || data["otp"] != "1234" || data["otp_token"] != "synthetic-challenge" {
				t.Error("incorrect OTP payload")
			}
			writeResponse(w, Session{"synthetic-access", "synthetic-refresh"})
		}
	}))
	defer server.Close()
	c := NewClient(options(server))
	challenge, err := c.RequestOTP(context.Background(), "+62 (851) 1234-5678", "62")
	if err != nil {
		t.Fatal(err)
	}
	s, err := c.LoginOTP(context.Background(), "1234", challenge.Token)
	if err != nil {
		t.Fatal(err)
	}
	if s.AccessToken != "synthetic-access" || challenge.Length != 4 || len(paths) != 2 {
		t.Fatal("OTP exchange incomplete")
	}
	_, err = c.LoginOTP(context.Background(), "bad-code", challenge.Token)
	assertCode(t, err, 400, "invalid_otp")
	_, err = c.RequestOTP(context.Background(), "bad-number", "62")
	assertCode(t, err, 400, "invalid_phone_number")
	if len(paths) != 2 {
		t.Fatal("invalid input made HTTP calls")
	}
}

func TestOTPFailureHasNoRetriesOrProviderBody(t *testing.T) {
	for _, status := range []int{404, 429, 500} {
		t.Run(http.StatusText(status), func(t *testing.T) {
			calls := 0
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				calls++
				w.WriteHeader(status)
				writeResponse(w, map[string]string{"message": "sensitive-body-must-not-escape"})
			}))
			defer srv.Close()
			_, err := NewClient(options(srv)).RequestOTP(context.Background(), "085112345678", "62")
			if err == nil || strings.Contains(err.Error(), "sensitive") || calls != 1 {
				t.Fatal("error leaked or retried")
			}
		})
	}
}

func TestChallengeMustBeSuccessfulAndContainToken(t *testing.T) {
	for _, body := range []string{`{"success":false,"data":{"otp_token":"unsafe"}}`, `{"data":{}}`, `[]`, `{"data":{"otp_token":42}}`} {
		t.Run(body, func(t *testing.T) {
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { _, _ = w.Write([]byte(body)) }))
			defer srv.Close()
			_, err := NewClient(options(srv)).RequestOTP(context.Background(), "085112345678", "62")
			if err == nil {
				t.Fatal("invalid challenge accepted")
			}
		})
	}
}

func TestRefreshPersistsBeforeRetryAndSerializesConcurrentRequests(t *testing.T) {
	path := filepath.Join(t.TempDir(), "session.json")
	saveSession(t, path, Session{"old", "refresh-old"})
	var mu sync.Mutex
	refreshes := 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/goid/token" {
			mu.Lock()
			refreshes++
			mu.Unlock()
			var body struct {
				Grant string            `json:"grant_type"`
				Data  map[string]string `json:"data"`
			}
			_ = json.NewDecoder(r.Body).Decode(&body)
			if body.Grant != "refresh_token" || body.Data["refresh_token"] != "refresh-old" {
				t.Error("incorrect refresh wire payload")
			}
			writeResponse(w, Session{"new", "refresh-new"})
			return
		}
		if r.Header.Get("Authorization") == "Bearer old" {
			w.WriteHeader(401)
			return
		}
		s, err := ReadSession(path)
		if err != nil || s.AccessToken != "new" || s.RefreshToken != "refresh-new" {
			t.Error("retry before durable session rotation")
		}
		if r.Header.Get("X-AppVersion") != "" {
			t.Error("auth-only headers leaked onto data request")
		}
		writeResponse(w, Merchant{ID: "merchant"})
	}))
	defer srv.Close()
	c, err := OpenClient(path, options(srv))
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	var wg sync.WaitGroup
	for range 5 {
		wg.Go(func() {
			if _, err := c.Verify(context.Background(), "merchant"); err != nil {
				t.Error(err)
			}
		})
	}
	wg.Wait()
	if refreshes != 1 {
		t.Fatalf("rotations %d", refreshes)
	}
	info, _ := os.Stat(path)
	if info.Mode().Perm() != 0600 {
		t.Fatal("session permissions")
	}
}

func TestRefreshNeverOverwritesReplacedLogin(t *testing.T) {
	path := filepath.Join(t.TempDir(), "session.json")
	saveSession(t, path, Session{"old", "old-refresh"})
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/goid/token" {
			_ = PrivateJSON(path, Session{"other-account", "other-refresh"})
			writeResponse(w, Session{"rotated-old", "rotated-refresh"})
			return
		}
		w.WriteHeader(403)
	}))
	defer srv.Close()
	c, err := OpenClient(path, options(srv))
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	_, err = c.Verify(context.Background(), "merchant")
	assertCode(t, err, 503, "session_changed_restart_bridge")
	s, _ := ReadSession(path)
	if s.AccessToken != "other-account" || c.Session().AccessToken != "old" {
		t.Fatal("replacement login was overwritten or adopted incorrectly")
	}
	if _, err = OpenClient(path, options(srv)); err == nil {
		t.Fatal("second bridge got same session lock")
	}
}

func TestRefreshRetryBoundedAndRedirectNotFollowed(t *testing.T) {
	refresh, data := 0, 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/goid/token" {
			refresh++
			writeResponse(w, Session{"rotated", "rotated-refresh"})
			return
		}
		data++
		w.WriteHeader(401)
	}))
	defer srv.Close()
	c := NewClient(options(srv))
	c.session = Session{"old", "refresh"}
	_, err := c.Verify(context.Background(), "merchant")
	assertCode(t, err, 401, "provider_request_rejected")
	if refresh != 1 || data != 2 {
		t.Fatal("unbounded auth retry")
	}
	hits := 0
	target := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { hits++ }))
	defer target.Close()
	redirect := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { http.Redirect(w, r, target.URL, 302) }))
	defer redirect.Close()
	_, err = NewClient(options(redirect)).Discover(context.Background())
	if err == nil || hits != 0 {
		t.Fatal("redirect followed")
	}
}

func TestAnalyticsBoundsAndMalformedNumbers(t *testing.T) {
	start := time.Date(2026, 11, 26, 0, 0, 0, 2, time.UTC)
	end := start.Add(time.Hour)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		q := r.URL.Query()
		if q.Get("start_time") != "2026-11-26T00:00:00.000Z" || q.Get("end_time") != "2026-11-26T01:00:00.001Z" || q.Get("payment_types") != "QRIS" || q.Get("merchant_ids") != "merchant" || q.Get("statuses") != "" {
			t.Error("incorrect analytics query")
		}
		_, _ = w.Write([]byte(`{"from":0,"size":100,"total":1,"transactions":[{"gross_amount":100.5}]}`))
	}))
	defer srv.Close()
	_, err := NewClient(options(srv)).Page(context.Background(), "merchant", start, end, 0)
	if err == nil {
		t.Fatal("fractional provider number accepted")
	}
}
