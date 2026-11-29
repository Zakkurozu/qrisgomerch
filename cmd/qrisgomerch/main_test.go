package main

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Zakkurozu/qrisgomerch/gopay"
)

func TestStandaloneLoginThenDiscovery(t *testing.T) {
	for _, code := range []string{"1234", ""} {
		t.Run("otp_"+code, func(t *testing.T) {
			requests := 0
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				requests++
				switch r.URL.Path {
				case "/goid/login/request":
					_ = json.NewEncoder(w).Encode(map[string]any{"data": map[string]any{"otp_token": "synthetic-challenge", "otp_length": 4}})
				case "/goid/token":
					_ = json.NewEncoder(w).Encode(gopay.Session{AccessToken: "synthetic-secret-access", RefreshToken: "synthetic-secret-refresh"})
				case "/v1/merchants/search":
					if r.Header.Get("Authorization") != "Bearer synthetic-secret-access" {
						t.Error("session not loaded")
					}
					_ = json.NewEncoder(w).Encode(map[string]any{"total": 1, "hits": []map[string]string{{"id": "merchant-a", "merchant_name": "Synthetic"}}})
				default:
					w.WriteHeader(501)
				}
			}))
			defer srv.Close()
			input, w, err := os.Pipe()
			if err != nil {
				t.Fatal(err)
			}
			defer input.Close()
			_, _ = w.WriteString("085112345678\n" + code + "\n")
			_ = w.Close()
			path := filepath.Join(t.TempDir(), "account-a.session.json")
			var output bytes.Buffer
			opts := gopay.Options{APIBase: srv.URL}
			err = run(context.Background(), []string{"login", "--session-file", path}, input, &output, opts)
			if err != nil {
				t.Fatal(err)
			}
			if strings.Contains(output.String(), "synthetic-secret") || strings.Contains(output.String(), "synthetic-challenge") {
				t.Fatal("credentials printed")
			}
			if code == "" {
				if requests != 1 {
					t.Fatal("empty OTP sent verification")
				}
				if _, err = os.Stat(path); !os.IsNotExist(err) {
					t.Fatal("empty OTP created session")
				}
				return
			}
			session, err := gopay.ReadSession(path)
			if err != nil || session.AccessToken != "synthetic-secret-access" || requests != 2 {
				t.Fatal("session not saved", err)
			}
			output.Reset()
			err = run(context.Background(), []string{"--session-file", path, "merchants"}, input, &output, opts)
			if err != nil {
				t.Fatal(err)
			}
			if !strings.Contains(output.String(), "merchant-a") || strings.Contains(output.String(), "synthetic-secret") || requests != 3 {
				t.Fatal("standalone discovery failed")
			}
		})
	}
}

func TestUnknownOrGatewayCommandsNeverMakeProviderCalls(t *testing.T) {
	for _, command := range []string{"prepare", "register", "checkout", "status", "invalid"} {
		var output bytes.Buffer
		if err := run(context.Background(), []string{command}, os.Stdin, &output, gopay.Options{}); err == nil {
			t.Fatal("unexpected gateway command", command)
		}
	}
}
