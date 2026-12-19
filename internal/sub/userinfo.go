// Package sub handles subscription fetching, Subscription-Userinfo parsing,
// validation, atomic profile swaps, reload rollback coordination, and
// scheduled auto-updates.
package sub

import (
	"fmt"
	"strconv"
	"strings"
	"time"

	"boxarchive/internal/config"
)

// ParseUserInfo parses an HTTP Subscription-Userinfo header such as:
// "upload=1024; download=2048; total=10737418240; expire=1767225600"
func ParseUserInfo(header string) config.SubUserInfo {
	var info config.SubUserInfo
	header = strings.TrimSpace(header)
	if header == "" {
		return info
	}

	parts := strings.FieldsFunc(header, func(r rune) bool {
		return r == ';' || r == ','
	})
	for _, part := range parts {
		kv := strings.SplitN(strings.TrimSpace(part), "=", 2)
		if len(kv) != 2 {
			continue
		}
		key := strings.ToLower(strings.TrimSpace(kv[0]))
		valStr := strings.TrimSpace(kv[1])
		val, err := strconv.ParseInt(valStr, 10, 64)
		if err != nil {
			if f, ferr := strconv.ParseFloat(valStr, 64); ferr == nil {
				val = int64(f)
			} else {
				continue
			}
		}
		switch key {
		case "upload":
			info.Upload = max(0, val)
			info.Present = true
		case "download":
			info.Download = max(0, val)
			info.Present = true
		case "total":
			info.Total = max(0, val)
			info.Present = true
		case "expire":
			info.Expire = max(0, val)
			info.Present = true
		}
	}
	return info
}

// FormatBytes formats a byte count into human-readable units.
func FormatBytes(b int64) string {
	if b < 0 {
		b = 0
	}
	const unit = 1024
	if b < unit {
		return fmt.Sprintf("%d B", b)
	}
	div, exp := int64(unit), 0
	for n := b / unit; n >= unit && exp < 4; n /= unit {
		div *= unit
		exp++
	}
	suffixes := []string{"KB", "MB", "GB", "TB", "PB"}
	return fmt.Sprintf("%.2f %s", float64(b)/float64(div), suffixes[exp])
}

// FormatUserInfoSummary returns a concise Chinese display summary for UI cards.
func FormatUserInfoSummary(info config.SubUserInfo) string {
	if !info.Present {
		return ""
	}
	used := info.Upload + info.Download
	var parts []string
	if info.Total > 0 {
		parts = append(parts, fmt.Sprintf("流量 %s / %s", FormatBytes(used), FormatBytes(info.Total)))
	} else {
		parts = append(parts, fmt.Sprintf("已用 %s", FormatBytes(used)))
	}
	if info.Expire > 0 {
		t := time.Unix(info.Expire, 0).Local()
		parts = append(parts, fmt.Sprintf("到期 %s", t.Format("2006-01-02")))
	}
	return strings.Join(parts, " · ")
}
