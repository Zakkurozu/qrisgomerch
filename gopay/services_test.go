package gopay

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strconv"
	"testing"
	"time"

	"github.com/Zakkurozu/qrisgomerch/qris"
)

func qrPayload(name string) string {
	p := fmt.Sprintf("00020153033605802ID59%02d%s6304", len(name), name)
	return p + qris.CRC16(p)
}

func TestStaticQRISServiceSelectsOutletAndValidates(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		writeResponse(w, map[string]any{"id": "merchant", "pops": []any{
			map[string]any{"pop_id": "a", "gopay": map[string]string{"aspi_qr_string": qrPayload("A")}},
			map[string]any{"pop_id": "b", "gopay": map[string]string{"aspi_qr_string": qrPayload("B")}},
		}})
	}))
	defer srv.Close()
	c := NewClient(options(srv))
	defer c.Close()
	_, err := c.QRIS(context.Background(), "merchant", "")
	assertCode(t, err, 409, "qris_missing_or_ambiguous_select_outlet")
	payload, err := c.QRIS(context.Background(), "merchant", "b")
	if err != nil || payload != qrPayload("B") {
		t.Fatal("wrong QRIS selection", err)
	}
	_, err = c.QRIS(context.Background(), "merchant", "missing")
	if err == nil {
		t.Fatal("missing outlet accepted")
	}
	var m Merchant
	m.ID = "merchant"
	if err := json.Unmarshal([]byte(`{"id":"merchant","pops":[{"pop_id":"bad","gopay":{"aspi_qr_string":"invalid"}}]}`), &m); err != nil {
		t.Fatal(err)
	}
	_, err = SelectQRIS(m, "")
	assertCode(t, err, 502, "invalid_provider_qris")
}

func TestTransactionsReadsCompleteFeedWithoutGateway(t *testing.T) {
	calls := 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/v1/merchants/merchant" {
			writeResponse(w, Merchant{ID: "merchant"})
			return
		}
		if r.URL.Path != "/merchant-analytics/v2/merchants/transactions" {
			w.WriteHeader(501)
			return
		}
		calls++
		offset, _ := strconv.Atoi(r.URL.Query().Get("from"))
		rows := []RawTransaction{}
		for i := offset; i < min(offset+100, 102); i++ {
			row := raw(i)
			if i == 0 {
				row.Time = start.Add(-time.Hour).Format(time.RFC3339Nano)
			}
			rows = append(rows, row)
		}
		writeResponse(w, map[string]any{"from": offset, "size": 100, "total": 101, "transactions": rows})
	}))
	defer srv.Close()
	c := NewClient(options(srv))
	defer c.Close()
	rows, err := c.Transactions(context.Background(), "merchant", start, end)
	if err != nil {
		t.Fatal(err)
	}
	if len(rows) != 101 || calls != 2 || rows[0].Amount != 1001 {
		t.Fatal("incomplete read or wrong amount", len(rows), calls)
	}
}
