package commands

import (
	"bufio"
	"bytes"
	"errors"
	"strconv"
	"strings"
)

// maxProcFile caps how much of any /proc or /etc file we read.
const maxProcFile = 64 << 10

var errMalformed = errors.New("malformed input")

// ParseUptime parses /proc/uptime ("12345.67 54321.00") into whole seconds.
func ParseUptime(b []byte) (uint64, error) {
	fields := strings.Fields(string(b))
	if len(fields) < 1 {
		return 0, errMalformed
	}
	f, err := strconv.ParseFloat(fields[0], 64)
	if err != nil || !(f >= 0 && f <= 1e12) { // also rejects NaN
		return 0, errMalformed
	}
	return uint64(f), nil
}

// ParseLoadavg parses the first three fields of /proc/loadavg.
func ParseLoadavg(b []byte) (l1, l5, l15 float64, err error) {
	fields := strings.Fields(string(b))
	if len(fields) < 3 {
		return 0, 0, 0, errMalformed
	}
	var out [3]float64
	for i := range 3 {
		v, perr := strconv.ParseFloat(fields[i], 64)
		if perr != nil || !(v >= 0 && v <= 1e9) { // also rejects NaN
			return 0, 0, 0, errMalformed
		}
		out[i] = v
	}
	return out[0], out[1], out[2], nil
}

// ParseMeminfo returns MemTotal and MemAvailable in bytes from /proc/meminfo.
func ParseMeminfo(b []byte) (total, available uint64, err error) {
	var haveTotal, haveAvail bool
	sc := bufio.NewScanner(bytes.NewReader(b))
	sc.Buffer(make([]byte, 0, 4096), maxProcFile)
	for sc.Scan() {
		key, rest, ok := strings.Cut(sc.Text(), ":")
		if !ok {
			continue
		}
		fields := strings.Fields(rest)
		if len(fields) == 0 {
			continue
		}
		v, perr := strconv.ParseUint(fields[0], 10, 64)
		if perr != nil {
			continue
		}
		mult := uint64(1)
		if len(fields) > 1 && fields[1] == "kB" {
			mult = 1024
		}
		if v > (1<<63)/mult {
			return 0, 0, errMalformed
		}
		switch key {
		case "MemTotal":
			total, haveTotal = v*mult, true
		case "MemAvailable":
			available, haveAvail = v*mult, true
		}
	}
	if err := sc.Err(); err != nil {
		return 0, 0, err
	}
	if !haveTotal || !haveAvail {
		return 0, 0, errMalformed
	}
	return total, available, nil
}

// ParseOSReleasePrettyName returns PRETTY_NAME from /etc/os-release, unquoted.
// The result is limited to printable ASCII and 128 bytes.
func ParseOSReleasePrettyName(b []byte) string {
	sc := bufio.NewScanner(bytes.NewReader(b))
	sc.Buffer(make([]byte, 0, 4096), maxProcFile)
	for sc.Scan() {
		key, val, ok := strings.Cut(strings.TrimSpace(sc.Text()), "=")
		if !ok || key != "PRETTY_NAME" {
			continue
		}
		val = strings.TrimSpace(val)
		if len(val) >= 2 && (val[0] == '"' || val[0] == '\'') && val[len(val)-1] == val[0] {
			val = val[1 : len(val)-1]
		}
		return sanitizePrintable(val, 128)
	}
	return ""
}

func sanitizePrintable(s string, maxLen int) string {
	var sb strings.Builder
	for i := 0; i < len(s) && sb.Len() < maxLen; i++ {
		c := s[i]
		if c >= 0x20 && c < 0x7f {
			sb.WriteByte(c)
		}
	}
	return sb.String()
}
