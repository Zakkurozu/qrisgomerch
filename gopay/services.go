package gopay

import (
	"context"
	"sort"
	"strings"
	"time"

	"github.com/Zakkurozu/qrisgomerch/qris"
)

// Detail returns the merchant profile and verifies that its identity matches.
func (c *Client) Detail(ctx context.Context, merchant string) (Merchant, error) {
	return c.Verify(ctx, merchant)
}

// QRIS reads and validates one unambiguous static QRIS from the merchant profile.
// Specify outlet when several different QRIS payloads are available.
func (c *Client) QRIS(ctx context.Context, merchant, outlet string) (string, error) {
	m, err := c.Detail(ctx, merchant)
	if err != nil {
		return "", err
	}
	return SelectQRIS(m, outlet)
}

func SelectQRIS(m Merchant, outlet string) (string, error) {
	candidates := map[string]bool{}
	for _, pop := range m.Pops {
		if pop.GoPay.QR != "" && (outlet == "" || pop.ID == outlet) {
			candidates[strings.TrimSpace(pop.GoPay.QR)] = true
		}
	}
	if len(candidates) != 1 {
		return "", fail(409, "qris_missing_or_ambiguous_select_outlet")
	}
	for payload := range candidates {
		if qris.Validate(payload) != nil {
			return "", fail(502, "invalid_provider_qris")
		}
		return payload, nil
	}
	return "", fail(502, "invalid_provider_qris")
}

// Transaction windows: a long window is read in chunks of at most maxChunk, and a
// chunk holding more rows than the provider pages out (10,000) is halved until
// minChunk. Rows on a shared chunk boundary are returned once.
const (
	maxChunk = time.Hour
	minChunk = 5 * time.Minute
	// chunkTimeout bounds one chunk, as the bridge bounds one scan.
	chunkTimeout = 25 * time.Second
)

// Transactions reads all provider pages, validates the feed, filters exact time
// bounds and returns integer-rupiah transactions in time order. The account is
// verified once per call. No invoice matching is done.
func (c *Client) Transactions(ctx context.Context, merchant string, from, to time.Time) ([]Transaction, error) {
	e, err := NewEngine(c, merchant, randomID(32))
	if err != nil {
		return nil, err
	}
	if from.After(to) || to.Sub(from) > 720*time.Hour {
		return nil, fail(400, "invalid_window")
	}
	profile, err := c.Verify(ctx, merchant)
	if err != nil {
		return nil, err
	}
	if profile.ID != merchant {
		return nil, fail(502, "upstream_account_mismatch")
	}
	rows := []Transaction{}
	seen := map[string]bool{}
	var read func(start, end time.Time) error
	read = func(start, end time.Time) error {
		scan, cancel := context.WithTimeout(ctx, chunkTimeout)
		part, err := e.collect(scan, start, end)
		cancel()
		if err == errWindowFull && end.Sub(start) > minChunk {
			mid := start.Add(end.Sub(start) / 2)
			if err = read(start, mid); err != nil {
				return err
			}
			return read(mid, end)
		}
		if err != nil {
			return err
		}
		for _, t := range part {
			if !seen[t.ID] {
				seen[t.ID] = true
				rows = append(rows, t)
			}
		}
		return nil
	}
	for start := from; ; start = start.Add(maxChunk) {
		end := start.Add(maxChunk)
		if end.After(to) {
			end = to
		}
		if err = read(start, end); err != nil {
			return nil, err
		}
		if !end.Before(to) {
			break
		}
	}
	sort.Slice(rows, func(i, j int) bool {
		if rows[i].OccurredAt.Equal(rows[j].OccurredAt) {
			return rows[i].ID < rows[j].ID
		}
		return rows[i].OccurredAt.Before(rows[j].OccurredAt)
	})
	return rows, nil
}
