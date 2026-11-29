// Package gopay provides standalone GoPay Merchant OTP, sessions and read-only data services.
package gopay

import (
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"syscall"
	"time"
)

type Error struct {
	Status int
	Code   string
	// RetryAfter is the wait the provider asked for with HTTP 429 (Retry-After), or
	// zero when it gave none.
	RetryAfter time.Duration
}

func (e *Error) Error() string           { return e.Code }
func fail(status int, code string) error { return &Error{Status: status, Code: code} }

type Session struct {
	AccessToken  string `json:"access_token"`
	RefreshToken string `json:"refresh_token"`
}

func ReadJSON(path string, value any) error {
	f, err := os.Open(path)
	if err != nil {
		return fail(503, "configuration_or_session_unreadable")
	}
	defer f.Close()
	d := json.NewDecoder(io.LimitReader(f, 4<<20))
	if err = d.Decode(value); err != nil {
		return fail(503, "invalid_configuration_or_session")
	}
	var extra any
	if d.Decode(&extra) != io.EOF {
		return fail(503, "invalid_configuration_or_session")
	}
	return nil
}

func ReadSession(path string) (Session, error) {
	var s Session
	if err := ReadJSON(path, &s); err != nil {
		return s, err
	}
	if s.AccessToken == "" || s.RefreshToken == "" {
		return s, fail(503, "session_incomplete_login_again")
	}
	return s, nil
}

// PrivateJSON replaces a private file atomically; existing session files from
// Python use the same format. Never log the value passed here.
func PrivateJSON(path string, value any) error {
	b, err := json.MarshalIndent(value, "", "  ")
	if err != nil {
		return fail(503, "private_file_encode_failed")
	}
	return PrivateWrite(path, append(b, '\n'))
}

func PrivateWrite(path string, b []byte) error {
	f, err := os.CreateTemp(filepath.Dir(path), ".qmid-*.tmp")
	if err != nil {
		return fail(503, "private_file_write_failed")
	}
	defer os.Remove(f.Name())
	defer f.Close()
	if _, err = f.Write(b); err == nil {
		err = f.Sync()
	}
	if err == nil {
		err = f.Close()
	}
	if err == nil {
		err = os.Rename(f.Name(), path)
	}
	if err != nil {
		return fail(503, "private_file_write_failed")
	}
	return nil
}

// LockSession shares the flock used by the legacy Python bridge (macOS/Linux).
func LockSession(path string) (*os.File, error) {
	f, err := os.OpenFile(path+".qmid-bridge.lock", os.O_CREATE|os.O_RDWR, 0600)
	if err != nil {
		return nil, fail(503, "session_lock_failed")
	}
	if err = f.Chmod(0600); err == nil {
		err = syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB)
	}
	if err != nil {
		f.Close()
		return nil, fail(409, "session_in_use_stop_bridge_first")
	}
	return f, nil
}

func randomID(n int) string {
	b := make([]byte, n)
	if _, err := rand.Read(b); err != nil {
		panic("system random source unavailable")
	}
	return hex.EncodeToString(b)
}

func StatusCode(err error) (int, string) {
	var e *Error
	if errors.As(err, &e) {
		return e.Status, e.Code
	}
	return 502, "provider_unavailable"
}
