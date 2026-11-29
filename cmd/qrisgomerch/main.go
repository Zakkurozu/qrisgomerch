// qrisgomerch is a standalone GoPay Merchant client. No gateway or DB required.
package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"os/signal"
	"strconv"
	"syscall"
	"time"

	"github.com/Zakkurozu/qrisgomerch/gopay"
)

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()
	if err := run(ctx, os.Args[1:], os.Stdin, os.Stdout, gopay.Options{}); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return
		}
		var safe *gopay.Error
		if errors.As(err, &safe) {
			fmt.Fprintf(os.Stderr, "Error: %s (HTTP %d)\n", safe.Code, safe.Status)
		} else {
			fmt.Fprintln(os.Stderr, err)
		}
		os.Exit(1)
	}
}

func run(ctx context.Context, args []string, in *os.File, out io.Writer, opts gopay.Options) error {
	f := flag.NewFlagSet("qrisgomerch", flag.ContinueOnError)
	f.SetOutput(out)
	session := f.String("session-file", ".gopay-session.json", "File session JSON (mandiri; tidak membaca project lain)")
	f.Usage = func() {
		fmt.Fprintln(out, "Usage: qrisgomerch [--session-file FILE] login|merchants|detail|qris|transactions|serve [flags]")
		f.PrintDefaults()
	}
	if err := f.Parse(args); err != nil {
		return err
	}
	if f.NArg() == 0 {
		f.Usage()
		return flag.ErrHelp
	}
	command := f.Arg(0)
	sub := flag.NewFlagSet(command, flag.ContinueOnError)
	sub.SetOutput(out)
	sub.StringVar(session, "session-file", *session, "File session JSON")
	var merchant, outlet, country, fromText, toText string
	port := 8103
	switch command {
	case "login":
		sub.StringVar(&country, "country-code", "62", "Kode negara nomor merchant")
	case "merchants":
	case "detail", "qris", "transactions", "serve":
		sub.StringVar(&merchant, "merchant-id", "", "ID merchant yang akan dibaca")
		if command == "qris" {
			sub.StringVar(&outlet, "outlet-id", "", "Pilih outlet jika QRIS ambigu")
		}
		if command == "transactions" {
			sub.StringVar(&fromText, "from", "", "Awal waktu RFC3339; default 24 jam terakhir")
			sub.StringVar(&toText, "to", "", "Akhir waktu RFC3339; default sekarang")
		}
		if command == "serve" {
			sub.IntVar(&port, "port", 8103, "Port HTTP loopback")
		}
	default:
		return fmt.Errorf("unknown command; use login, merchants, detail, qris, transactions, serve")
	}
	if err := sub.Parse(f.Args()[1:]); err != nil {
		return err
	}
	if sub.NArg() != 0 {
		return fmt.Errorf("unexpected arguments")
	}
	if command == "login" {
		return login(ctx, opts, *session, country, in, out)
	}
	if command != "merchants" && merchant == "" {
		return &gopay.Error{Status: 400, Code: "merchant_id_required_use_merchants_command"}
	}
	c, err := gopay.OpenClient(*session, opts)
	if err != nil {
		return err
	}
	defer c.Close()
	encoder := json.NewEncoder(out)
	encoder.SetIndent("", "  ")
	switch command {
	case "merchants":
		ms, err := c.Discover(ctx)
		if err != nil {
			return err
		}
		return encoder.Encode(ms)
	case "detail":
		m, err := c.Detail(ctx, merchant)
		if err != nil {
			return err
		}
		return encoder.Encode(m)
	case "qris":
		payload, err := c.QRIS(ctx, merchant, outlet)
		if err != nil {
			return err
		}
		_, err = fmt.Fprintln(out, payload)
		return err
	case "transactions":
		to := time.Now().UTC()
		if toText != "" {
			to, err = time.Parse(time.RFC3339Nano, toText)
			if err != nil {
				return &gopay.Error{Status: 400, Code: "invalid_to_timestamp"}
			}
		}
		from := to.Add(-24 * time.Hour)
		if fromText != "" {
			from, err = time.Parse(time.RFC3339Nano, fromText)
			if err != nil {
				return &gopay.Error{Status: 400, Code: "invalid_from_timestamp"}
			}
		}
		rows, err := c.Transactions(ctx, merchant, from, to)
		if err != nil {
			return err
		}
		return encoder.Encode(rows)
	case "serve":
		return serve(ctx, c, merchant, port, out)
	}
	return nil
}

func serve(ctx context.Context, c *gopay.Client, merchant string, port int, out io.Writer) error {
	if port < 1 || port > 65535 {
		return &gopay.Error{Status: 400, Code: "invalid_port"}
	}
	e, err := gopay.NewEngine(c, merchant, os.Getenv("QRISMERCHANT_BRIDGE_TOKEN"))
	if err != nil {
		return err
	}
	listener, err := net.Listen("tcp", net.JoinHostPort("127.0.0.1", strconv.Itoa(port)))
	if err != nil {
		return &gopay.Error{Status: 503, Code: "bridge_port_unavailable"}
	}
	server := &http.Server{Handler: e, ReadHeaderTimeout: 5 * time.Second, ReadTimeout: 10 * time.Second, WriteTimeout: 35 * time.Second, IdleTimeout: 60 * time.Second}
	done := make(chan error, 1)
	go func() { done <- server.Serve(listener) }()
	fmt.Fprintf(out, "qrisgomerch listening on 127.0.0.1:%d\n", port)
	select {
	case err := <-done:
		if errors.Is(err, http.ErrServerClosed) {
			return nil
		}
		return &gopay.Error{Status: 503, Code: "bridge_server_stopped"}
	case <-ctx.Done():
		shutdown, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cancel()
		if err := server.Shutdown(shutdown); err != nil {
			_ = server.Close()
			return err
		}
		return nil
	}
}
