package gopay

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/url"
	"os"
	"strconv"
	"strings"
	"sync"
	"time"
)

const APIBase = "https://api.gobiz.co.id"
const AnalyticsBase = "https://api.gojekapi.com"
const AppVersion = "platform-v3.125.0-e1923971"
const clientID = "go-biz-web-new"
const portal = "https://portal.gofoodmerchant.co.id"

type Options struct {
	HTTP                               *http.Client
	APIBase, AnalyticsBase, AppVersion string
	Timeout                            time.Duration
	// DeviceID preserves the authentication device across a two-step OTP flow.
	DeviceID string
}

type Client struct {
	mu                              sync.Mutex
	http                            *http.Client
	api, analytics, version, unique string
	session                         Session
	path                            string
	lock                            *os.File
	store                           SessionStore
	sessionVersion                  int64
}

func NewClient(o Options) *Client {
	if o.HTTP == nil {
		if o.Timeout == 0 {
			o.Timeout = 5 * time.Second
		}
		transport := http.DefaultTransport.(*http.Transport).Clone()
		transport.Proxy = nil
		o.HTTP = &http.Client{Timeout: o.Timeout, Transport: transport, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	}
	if o.APIBase == "" {
		o.APIBase = APIBase
	}
	if o.AnalyticsBase == "" {
		o.AnalyticsBase = AnalyticsBase
	}
	if o.AppVersion == "" {
		o.AppVersion = os.Getenv("QRISMERCHANTID_GOPAY_APP_VERSION")
	}
	if o.AppVersion == "" {
		o.AppVersion = AppVersion
	}
	device := randomID(16)
	device = device[:8] + "-" + device[8:12] + "-4" + device[13:16] + "-8" + device[17:20] + "-" + device[20:]
	if o.DeviceID != "" {
		device = o.DeviceID
	}
	return &Client{http: o.HTTP, api: strings.TrimRight(o.APIBase, "/"), analytics: strings.TrimRight(o.AnalyticsBase, "/"), version: o.AppVersion, unique: device}
}

func OpenClient(path string, o Options) (*Client, error) {
	lock, err := LockSession(path)
	if err != nil {
		return nil, err
	}
	s, err := ReadSession(path)
	if err != nil {
		lock.Close()
		return nil, err
	}
	c := NewClient(o)
	c.session, c.path, c.lock = s, path, lock
	return c, nil
}

func (c *Client) Close() error {
	c.http.CloseIdleConnections()
	if c.lock != nil {
		return c.lock.Close()
	}
	return nil
}
func (c *Client) Session() Session { c.mu.Lock(); defer c.mu.Unlock(); return c.session }
func (c *Client) DeviceID() string { return c.unique }

func (c *Client) headers(r *http.Request, auth bool) {
	r.Header.Set("Accept", "application/json, text/plain, */*")
	r.Header.Set("Accept-Language", "en-US,en;q=0.9")
	r.Header.Set("Authentication-Type", "go-id")
	r.Header.Set("Authorization", strings.TrimSpace("Bearer "+c.session.AccessToken))
	r.Header.Set("Content-Type", "application/json")
	r.Header.Set("Origin", portal)
	r.Header.Set("Referer", portal+"/")
	r.Header.Set("User-Agent", "Mozilla/5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/148.0.0.0 Safari/537.36")
	if auth {
		for key, value := range map[string]string{
			"Accept-Language": "id", "Gojek-Country-Code": "ID", "Gojek-Timezone": "Asia/Jakarta",
			"X-AppVersion": c.version, "X-PhoneMake": "Windows 10 64-bit",
			"X-PhoneModel": "Chrome 148.0.0.0 on Windows 10 64-bit", "X-Platform": "Web",
			"X-User-Locale": "en-US", "X-User-Type": "merchant", "x-DeviceOS": "Web",
			"x-appId": "go-biz-web-dashboard", "x-uniqueid": c.unique,
		} {
			r.Header.Set(key, value)
		}
	}
}

// send never retries. Error text intentionally excludes URLs, bodies and tokens.
func (c *Client) send(ctx context.Context, method, endpoint string, payload any, auth bool) (json.RawMessage, error) {
	var body io.Reader
	if payload != nil {
		b, err := json.Marshal(payload)
		if err != nil {
			return nil, fail(400, "invalid_request")
		}
		body = bytes.NewReader(b)
	}
	r, err := http.NewRequestWithContext(ctx, method, endpoint, body)
	if err != nil {
		return nil, fail(502, "provider_request_failed")
	}
	c.headers(r, auth)
	res, err := c.http.Do(r)
	if err != nil {
		return nil, fail(502, "provider_connection_failed")
	}
	defer res.Body.Close()
	b, err := io.ReadAll(io.LimitReader(res.Body, (4<<20)+1))
	if err != nil || len(b) > 4<<20 {
		return nil, fail(502, "invalid_provider_response")
	}
	if res.StatusCode < 200 || res.StatusCode >= 300 {
		return nil, &Error{Status: res.StatusCode, Code: "provider_request_rejected", RetryAfter: retryAfter(res, time.Now())}
	}
	var envelope map[string]json.RawMessage
	if json.Unmarshal(b, &envelope) != nil || envelope == nil {
		return nil, fail(502, "invalid_provider_response")
	}
	if string(envelope["success"]) == "false" {
		var message string
		_ = json.Unmarshal(envelope["error"], &message)
		if strings.Contains(strings.ToLower(message), "expired token") {
			return nil, fail(401, "provider_auth_required")
		}
		return nil, fail(502, "provider_unsuccessful_response")
	}
	return b, nil
}

// maxRetryAfter caps a provider's Retry-After, so a malformed header cannot park a
// caller for hours.
const maxRetryAfter = 10 * time.Minute

// retryAfter reads Retry-After (delay seconds or an HTTP date) from a 429 response.
func retryAfter(res *http.Response, now time.Time) time.Duration {
	if res.StatusCode != http.StatusTooManyRequests {
		return 0
	}
	value := strings.TrimSpace(res.Header.Get("Retry-After"))
	var wait time.Duration
	if seconds, err := strconv.Atoi(value); err == nil {
		wait = time.Duration(seconds) * time.Second
	} else if at, err := http.ParseTime(value); err == nil {
		wait = at.Sub(now)
	}
	return min(max(wait, 0), maxRetryAfter)
}

func (c *Client) request(ctx context.Context, method, endpoint string, payload, target any) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	b, err := c.send(ctx, method, endpoint, payload, false)
	status, _ := StatusCode(err)
	if err != nil && (status == 401 || status == 403) && c.session.RefreshToken != "" {
		if err = c.refresh(ctx); err != nil {
			return err
		}
		b, err = c.send(ctx, method, endpoint, payload, false)
	}
	if err != nil {
		return err
	}
	if json.Unmarshal(b, target) != nil {
		return fail(502, "invalid_provider_response")
	}
	return nil
}

func (c *Client) refresh(ctx context.Context) error {
	b, err := c.send(ctx, "POST", c.api+"/goid/token", map[string]any{"client_id": clientID, "grant_type": "refresh_token", "data": map[string]string{"refresh_token": c.session.RefreshToken}}, true)
	if err != nil {
		return err
	}
	var candidate Session
	if json.Unmarshal(b, &candidate) != nil || candidate.AccessToken == "" {
		return fail(502, "invalid_refresh_response")
	}
	if candidate.RefreshToken == "" {
		candidate.RefreshToken = c.session.RefreshToken
	}
	if c.path != "" {
		current, err := ReadSession(c.path)
		if err != nil {
			return err
		}
		if current != c.session {
			return fail(503, "session_changed_restart_bridge")
		}
		if err = PrivateJSON(c.path, candidate); err != nil {
			return err
		}
	}
	if c.store != nil {
		version, err := c.store.CompareAndSwap(ctx, c.sessionVersion, candidate)
		if err != nil {
			return err
		}
		c.sessionVersion = version
	}
	c.session = candidate
	return nil
}

type Challenge struct {
	Token     string `json:"otp_token"`
	Length    int    `json:"otp_length"`
	ExpiresIn int    `json:"-"`
}

func (c *Client) RequestOTP(ctx context.Context, phone, country string) (Challenge, error) {
	var result Challenge
	if country == "" {
		country = "62"
	}
	if !digits(country) {
		return result, fail(400, "invalid_country_code")
	}
	phone = strings.NewReplacer(" ", "", "-", "", ".", "", "(", "", ")", "").Replace(strings.TrimSpace(phone))
	phone = strings.TrimPrefix(phone, "+")
	if strings.HasPrefix(phone, country) && len(phone) > len(country)+5 {
		phone = strings.TrimPrefix(phone, country)
	}
	phone = strings.TrimPrefix(phone, "0")
	if !digits(phone) || len(phone) < 7 {
		return result, fail(400, "invalid_phone_number")
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	b, err := c.send(ctx, "POST", c.api+"/goid/login/request", map[string]string{"client_id": clientID, "phone_number": phone, "country_code": country}, true)
	if err != nil {
		return result, err
	}
	var envelope struct {
		Data json.RawMessage `json:"data"`
	}
	if json.Unmarshal(b, &envelope) != nil {
		return result, fail(502, "invalid_otp_challenge")
	}
	if len(envelope.Data) > 0 && string(envelope.Data) != "null" {
		b = envelope.Data
	}
	if json.Unmarshal(b, &result) != nil || strings.TrimSpace(result.Token) == "" {
		return result, fail(502, "invalid_otp_challenge")
	}
	// Optional expiry has appeared as a number or numeric string. A malformed
	// optional field must not discard an otherwise usable OTP challenge.
	var expiry struct {
		Value json.Number `json:"otp_expires_in"`
	}
	if json.Unmarshal(b, &expiry) == nil {
		result.ExpiresIn, _ = strconv.Atoi(expiry.Value.String())
	}
	return result, nil
}

func (c *Client) LoginOTP(ctx context.Context, otp, challenge string) (Session, error) {
	var result Session
	otp = strings.TrimSpace(otp)
	if !digits(otp) || len(otp) < 4 || len(otp) > 10 || strings.TrimSpace(challenge) == "" {
		return result, fail(400, "invalid_otp")
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	b, err := c.send(ctx, "POST", c.api+"/goid/token", map[string]any{"client_id": clientID, "grant_type": "otp", "data": map[string]string{"otp": otp, "otp_token": challenge}}, true)
	if err != nil {
		return result, err
	}
	if json.Unmarshal(b, &result) != nil || result.AccessToken == "" || result.RefreshToken == "" {
		return result, fail(502, "invalid_login_session")
	}
	c.session = result
	return result, nil
}

func digits(s string) bool {
	if s == "" {
		return false
	}
	for _, r := range s {
		if r < '0' || r > '9' {
			return false
		}
	}
	return true
}

type Merchant struct {
	ID   string `json:"id"`
	Name string `json:"merchant_name"`
	Pops []struct {
		ID    string `json:"pop_id"`
		GoPay struct {
			QR string `json:"aspi_qr_string"`
		} `json:"gopay"`
	} `json:"pops"`
}

func (c *Client) Discover(ctx context.Context) ([]Merchant, error) {
	var result struct {
		Hits  []Merchant `json:"hits"`
		Total *int       `json:"total"`
	}
	err := c.request(ctx, "POST", c.api+"/v1/merchants/search", map[string]int{"from": 0, "size": 100}, &result)
	if err != nil {
		return nil, err
	}
	if result.Hits == nil || result.Total == nil || *result.Total != len(result.Hits) {
		return nil, fail(502, "merchant_discovery_incomplete")
	}
	for _, m := range result.Hits {
		if !validID(m.ID) {
			return nil, fail(502, "invalid_merchant_discovery")
		}
	}
	return result.Hits, nil
}

func (c *Client) Verify(ctx context.Context, account string) (Merchant, error) {
	var m Merchant
	err := c.request(ctx, "GET", c.api+"/v1/merchants/"+url.PathEscape(account), nil, &m)
	if err != nil {
		return m, err
	}
	if m.ID != account {
		return m, fail(502, "upstream_account_mismatch")
	}
	return m, nil
}

type RawTransaction struct {
	ID          string `json:"id"`
	Merchant    string `json:"merchant_id"`
	Reference   string `json:"order_id"`
	Gross       int64  `json:"gross_amount"`
	Currency    string `json:"currency"`
	PaymentType string `json:"payment_type"`
	Status      string `json:"transaction_status"`
	Time        string `json:"transaction_time"`
}
type AnalyticsPage struct {
	From  *int             `json:"from"`
	Size  *int             `json:"size"`
	Total *int             `json:"total"`
	Rows  []RawTransaction `json:"transactions"`
}

func (c *Client) Page(ctx context.Context, account string, start, end time.Time, offset int) (AnalyticsPage, error) {
	var result AnalyticsPage
	upper := end.Truncate(time.Millisecond)
	if upper.Before(end) {
		upper = upper.Add(time.Millisecond)
	}
	q := url.Values{"from": {strconv.Itoa(offset)}, "size": {"100"}, "statuses": {""}, "payment_types": {"QRIS"}, "merchant_ids": {account}, "start_time": {start.UTC().Truncate(time.Millisecond).Format("2006-01-02T15:04:05.000Z")}, "end_time": {upper.UTC().Format("2006-01-02T15:04:05.000Z")}}
	err := c.request(ctx, "GET", c.analytics+"/merchant-analytics/v2/merchants/transactions?"+q.Encode(), nil, &result)
	return result, err
}
