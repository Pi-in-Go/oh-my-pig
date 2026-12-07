// Package secrets implements omp's secrets detection, placeholder obfuscation,
// named-secret vault, and wire-alias projection.
//
// upstream: packages/coding-agent/src/secrets/*
package secrets

import (
	"crypto/rand"
	"encoding/binary"
	"regexp"
	"strconv"
	"strings"
)

// IDPattern is the canonical secret ID regex.
// upstream: packages/coding-agent/src/secrets/id.ts:3 (`p9`)
var IDPattern = regexp.MustCompile(`^[a-z0-9][a-z0-9._-]{0,63}$`)

var (
	reNonIDChars = regexp.MustCompile(`[^a-z0-9._-]+`)
	reMultiDash  = regexp.MustCompile(`-{2,}`)
	reEdgeSep    = regexp.MustCompile(`^[-._]+|[-._]+$`)
	reTrailSep   = regexp.MustCompile(`[-._]+$`)
)

// NormalizeID validates and normalizes a raw secret ID into a canonical slug.
// Returns ("", false) if the result does not match IDPattern.
// upstream: packages/coding-agent/src/secrets/id.ts:4-8 (`pu`)
func NormalizeID(raw string) (string, bool) {
	s := strings.ToLower(strings.TrimSpace(raw))
	s = reNonIDChars.ReplaceAllString(s, "-")
	s = reMultiDash.ReplaceAllString(s, "-")
	s = reEdgeSep.ReplaceAllString(s, "")
	if len(s) > 64 {
		s = reTrailSep.ReplaceAllString(s[:64], "")
	}
	if !IDPattern.MatchString(s) {
		return "", false
	}
	return s, true
}

// GenerateEphemeralID returns a unique `e-<6-char-base36>` ID not in existing.
// upstream: packages/coding-agent/src/secrets/id.ts:9-16 (`ZNe`)
func GenerateEphemeralID(existing map[string]bool) string {
	var buf [8]byte
	for {
		_, _ = rand.Read(buf[3:8]) // 5 random bytes, big-endian uint40
		buf[0], buf[1], buf[2] = 0, 0, 0
		val := binary.BigEndian.Uint64(buf[:])
		b36 := strconv.FormatUint(val, 36)
		if len(b36) > 6 {
			b36 = b36[len(b36)-6:]
		}
		for len(b36) < 6 {
			b36 = "0" + b36
		}
		id := "e-" + b36
		if existing == nil || !existing[id] {
			return id
		}
	}
}
