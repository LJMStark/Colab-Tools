package runner

import (
	"bytes"
	"strings"
	"unicode/utf16"
)

// Pin the distribution so a change in the user's default (e.g. Docker Desktop)
// cannot redirect an account, a credential file, or an existing SSH tunnel.
const WSLDistro = "Ubuntu-24.04"

func decodeWSLOutput(out []byte) string {
	if bytes.HasPrefix(out, []byte{0xff, 0xfe}) || bytes.Contains(out, []byte{0}) {
		units := make([]uint16, 0, len(out)/2)
		for i := 0; i+1 < len(out); i += 2 {
			units = append(units, uint16(out[i])|uint16(out[i+1])<<8)
		}
		return strings.TrimPrefix(string(utf16.Decode(units)), "\ufeff")
	}
	return strings.TrimPrefix(string(out), "\ufeff")
}

func parseWSLVerboseList(out []byte) WSLDistroStatus {
	var status WSLDistroStatus
	seen := make(map[string]bool)
	for _, line := range strings.Split(decodeWSLOutput(out), "\n") {
		fields := strings.Fields(strings.TrimPrefix(strings.TrimSpace(line), "*"))
		// State labels and column headings are localized. Only a complete row
		// with a known final VERSION column is a distribution record.
		if len(fields) < 3 {
			continue
		}
		version := fields[len(fields)-1]
		if version != "1" && version != "2" {
			continue
		}
		name := fields[0]
		if strings.EqualFold(name, WSLDistro) {
			status.Registered = true
			status.Version = uint32(version[0] - '0')
		} else if lower := strings.ToLower(name); strings.HasPrefix(lower, "ubuntu") && !seen[lower] {
			status.OtherUbuntu = append(status.OtherUbuntu, name)
			seen[lower] = true
		}
	}
	return status
}
