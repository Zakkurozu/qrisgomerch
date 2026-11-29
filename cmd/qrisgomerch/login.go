package main

import (
	"bufio"
	"context"
	"fmt"
	"github.com/Zakkurozu/qrisgomerch/gopay"
	"golang.org/x/term"
	"io"
	"os"
	"strings"
	"time"
)

func login(ctx context.Context, opts gopay.Options, path, country string, in *os.File, out io.Writer) error {
	lock, err := gopay.LockSession(path)
	if err != nil {
		return err
	}
	defer lock.Close()
	reader := bufio.NewReader(in)
	fmt.Fprint(out, "Nomor HP GoPay Merchant (08... / +628...): ")
	phone, err := reader.ReadString('\n')
	if err != nil {
		return &gopay.Error{Status: 400, Code: "phone_input_required"}
	}
	options := opts
	options.Timeout = 30 * time.Second
	c := gopay.NewClient(options)
	fmt.Fprintln(out, "Meminta satu challenge OTP; tidak ada retry otomatis.")
	challenge, err := c.RequestOTP(ctx, phone, country)
	if err != nil {
		return err
	}
	fmt.Fprintln(out, "Provider menerima challenge OTP. Ini belum membuktikan SMS sudah diterima HP.")
	if challenge.Length > 0 && challenge.Length <= 10 {
		fmt.Fprintf(out, "Panjang kode menurut provider: %d digit.\n", challenge.Length)
	}
	fmt.Fprint(out, "OTP (Enter jika tidak masuk, untuk berhenti): ")
	var code string
	if term.IsTerminal(int(in.Fd())) {
		// Restore terminal state on cancellation as well as successful input.
		state, err := term.GetState(int(in.Fd()))
		if err != nil {
			return &gopay.Error{Status: 400, Code: "terminal_unavailable"}
		}
		defer term.Restore(int(in.Fd()), state)
		finished := make(chan struct{})
		defer close(finished)
		go func() {
			select {
			case <-ctx.Done():
				_ = term.Restore(int(in.Fd()), state)
				_ = in.Close()
			case <-finished:
			}
		}()
		b, err := term.ReadPassword(int(in.Fd()))
		fmt.Fprintln(out)
		if err != nil {
			return &gopay.Error{Status: 400, Code: "otp_input_cancelled"}
		}
		code = string(b)
	} else {
		code, err = reader.ReadString('\n')
		if err != nil && err != io.EOF {
			return &gopay.Error{Status: 400, Code: "otp_input_cancelled"}
		}
	}
	code = strings.TrimSpace(code)
	if code == "" {
		fmt.Fprintln(out, "Dihentikan tanpa verifikasi atau permintaan OTP ulang.")
		return nil
	}
	session, err := c.LoginOTP(ctx, code, challenge.Token)
	if err != nil {
		return err
	}
	if err = gopay.PrivateJSON(path, session); err != nil {
		return err
	}
	fmt.Fprintln(out, "Login berhasil. Session tersimpan; token tidak ditampilkan.")
	return nil
}
