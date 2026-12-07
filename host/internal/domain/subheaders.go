package domain

import (
	"math"
	"strconv"
	"strings"
)

// Two response headers a subscription panel sends beside the body.

// Usage is the quota a panel reports in `subscription-userinfo`. Bytes, and an
// expiry in unix seconds (0 for "none stated").
type Usage struct {
	Upload   int64 `json:"upload"`
	Download int64 `json:"download"`
	Total    int64 `json:"total"`
	Expire   int64 `json:"expire,omitempty"`
}

// ParseUserInfo reads `upload=1; download=2; total=3; expire=1700000000`.
// nil when no recognised field is present.
func ParseUserInfo(value string) *Usage {
	if strings.TrimSpace(value) == "" {
		return nil
	}
	var u Usage
	found := false
	for _, part := range strings.Split(value, ";") {
		k, v, ok := strings.Cut(part, "=")
		if !ok {
			continue
		}
		n, err := strconv.ParseFloat(strings.TrimSpace(v), 64)
		if err != nil || math.IsNaN(n) || math.IsInf(n, 0) {
			continue
		}
		switch strings.TrimSpace(k) {
		case "upload":
			u.Upload, found = int64(n), true
		case "download":
			u.Download, found = int64(n), true
		case "total":
			u.Total, found = int64(n), true
		case "expire":
			found = true
			if n > 0 {
				u.Expire = int64(n)
			}
		}
	}
	if !found {
		return nil
	}
	return &u
}

// ParseProfileTitle reads `profile-title`, which some panels send as
// `base64:<encoded>` so it can carry non-ASCII.
func ParseProfileTitle(value string) string {
	trimmed := strings.TrimSpace(value)
	if strings.HasPrefix(strings.ToLower(trimmed), "base64:") {
		decoded, ok := TryDecodeBase64(trimmed[len("base64:"):])
		if !ok {
			return ""
		}
		return strings.TrimSpace(decoded)
	}
	return trimmed
}
