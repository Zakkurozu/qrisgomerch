package qris

import "testing"

func TestParseTagsAndValidateChecksum(t *testing.T) {
	payload := "00020153033605802ID6304"
	payload += CRC16(payload)
	if err := Validate(payload); err != nil {
		t.Fatal(err)
	}
	value, ok, err := GetTag(payload, "53")
	if err != nil || !ok || value != "360" {
		t.Fatal("currency tag")
	}
	if _, ok, err = GetTag(payload, "99"); ok || err != nil {
		t.Fatal("missing tag")
	}
	for _, bad := range []string{"abc", "000299x", payload[:len(payload)-1] + "X", "0002016304ABCD"} {
		if Validate(bad) == nil {
			t.Fatal("accepted malformed QRIS", bad)
		}
	}
	if CRC16("123456789") != "29B1" {
		t.Fatal("CRC16-CCITT reference vector")
	}
}
