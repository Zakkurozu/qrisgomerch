// Package qris provides the static QRIS validation helpers used during setup.
package qris

import (
	"errors"
	"fmt"
	"strconv"
)

type Tag struct {
	ID    string
	Value string
}

func Parse(payload string) ([]Tag, error) {
	tags := []Tag{}
	for at := 0; at < len(payload); {
		if at+4 > len(payload) || !digits(payload[at:at+4]) {
			return nil, errors.New("invalid QRIS TLV header")
		}
		n, _ := strconv.Atoi(payload[at+2 : at+4])
		id := payload[at : at+2]
		at += 4
		if at+n > len(payload) {
			return nil, errors.New("truncated QRIS TLV value")
		}
		tags = append(tags, Tag{id, payload[at : at+n]})
		at += n
	}
	return tags, nil
}

func GetTag(payload, id string) (string, bool, error) {
	tags, err := Parse(payload)
	if err != nil {
		return "", false, err
	}
	for _, tag := range tags {
		if tag.ID == id {
			return tag.Value, true, nil
		}
	}
	return "", false, nil
}

func CRC16(payload string) string {
	crc := uint16(0xffff)
	for _, b := range []byte(payload) {
		crc ^= uint16(b) << 8
		for range 8 {
			if crc&0x8000 != 0 {
				crc = (crc << 1) ^ 0x1021
			} else {
				crc <<= 1
			}
		}
	}
	return fmt.Sprintf("%04X", crc)
}

func Validate(payload string) error {
	if len(payload) < 8 || payload[len(payload)-8:len(payload)-4] != "6304" || CRC16(payload[:len(payload)-4]) != payload[len(payload)-4:] {
		return errors.New("invalid QRIS checksum")
	}
	parsed, err := Parse(payload)
	if err != nil {
		return err
	}
	tags := map[string]string{}
	for _, tag := range parsed {
		if _, exists := tags[tag.ID]; exists {
			return errors.New("duplicate QRIS tag")
		}
		tags[tag.ID] = tag.Value
	}
	if tags["53"] != "360" || tags["58"] != "ID" {
		return errors.New("QRIS must use IDR and country ID")
	}
	return nil
}

func digits(s string) bool {
	for _, r := range s {
		if r < '0' || r > '9' {
			return false
		}
	}
	return s != ""
}
