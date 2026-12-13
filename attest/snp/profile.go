package main

// The stand-alone verifier mirrors the framing, label and key checks in
// wire/wire.go and protocol/registration.go. It does not import the node.
import (
	"crypto/ed25519"
	"encoding/binary"
	"strings"
	"unicode"
	"unicode/utf8"
)

// Frame prepends each bounded field with its four-byte big-endian byte
// length. Pass a unique protocol/domain string as the first field.
func Frame(fields ...string) []byte {
	var out []byte
	for _, field := range fields {
		out = binary.BigEndian.AppendUint32(out, uint32(len(field)))
		out = append(out, field...)
	}
	return out
}

func validLabel(s string, limit int) bool {
	if len(s) == 0 || len(s) > limit || !utf8.ValidString(s) || strings.TrimSpace(s) != s {
		return false
	}
	for _, r := range s {
		if !unicode.IsPrint(r) {
			return false
		}
	}
	return true
}

// ValidModel reports whether a model name can be placed in an offer.
func ValidModel(model string) bool { return validLabel(model, 256) }

// ValidSigningKey screens a public identity or policy pin before verification.
// Reject noncanonical y coordinates and every point killed by the cofactor.
// This is a prefilter. ed25519.Verify still validates the point and signature.
func ValidSigningKey(id string) bool {
	y, _ := pin(id, ed25519.PublicKeySize)
	if y == nil {
		return false
	}
	y[31] &= 0x7f // The high bit is the sign of x. Either sign is weak.
	// y >= p-1 (p = 2^255-19) includes the order-two point and all
	// noncanonical encodings. Compare in little-endian field order.
	if y[31] == 0x7f && y[0] >= 0xec {
		large := true
		for _, b := range y[1:31] {
			large = large && b == 0xff
		}
		if large {
			return false
		}
	}
	switch enc(y) {
	case "AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA", // y = 0
		"AQAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA", // y = 1
		"JuiVj8KyJ7BFw_SJ8u-Y8NXfrAXTxjM5sTgCiG1T_AU", // order eight
		"xxdqcD1N2E-6PAt2DRBnDyogU_osOczGTsf9d5KsA3o":
		return false
	}
	return true
}
