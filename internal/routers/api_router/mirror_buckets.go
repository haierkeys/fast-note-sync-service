package api_router

import (
	"fmt"
	"strconv"
	"strings"
	"unicode/utf16"
)

// mirrorPathBucket computes the 64-bucket FNV-1a shard ID matching the client's
// FileHashManager.bucket(path), iterating UTF-16 code units identically to JS charCodeAt.
func mirrorPathBucket(path string) int {
	var n uint32 = 2166136261
	for _, ch := range utf16.Encode([]rune(path)) {
		n = (n ^ uint32(ch)) * 16777619
	}
	return int((n ^ (n >> 16)) & 63)
}

// parseMirrorBuckets parses an optional comma-separated list of bucket IDs in [0, 63].
// An empty raw string returns filtered=false so callers preserve full inventory behavior.
func parseMirrorBuckets(raw string) (mask uint64, filtered bool, err error) {
	if raw == "" {
		return 0, false, nil
	}
	parts := strings.Split(raw, ",")
	for _, part := range parts {
		s := strings.TrimSpace(part)
		if s == "" {
			return 0, false, fmt.Errorf("empty bucket id")
		}
		v, parseErr := strconv.ParseUint(s, 10, 8)
		if parseErr != nil || v >= 64 {
			return 0, false, fmt.Errorf("invalid bucket id %q", s)
		}
		mask |= 1 << v
	}
	return mask, true, nil
}
