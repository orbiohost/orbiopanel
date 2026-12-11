package commands

import (
	"bufio"
	"bytes"
	"errors"
	"net"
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

// userHZ is the kernel's clock tick for /proc/stat (USER_HZ, 100 on every
// Linux architecture we run on).
const userHZ = 100

// ParseProcStatCPU returns the CPU time spent not idle (user, nice, system,
// irq, softirq and steal; guest time is already inside user) in seconds,
// from the aggregate "cpu" line of /proc/stat.
func ParseProcStatCPU(b []byte) (float64, error) {
	sc := bufio.NewScanner(bytes.NewReader(b))
	sc.Buffer(make([]byte, 0, 4096), maxProcFile)
	for sc.Scan() {
		f := strings.Fields(sc.Text())
		if len(f) == 0 || f[0] != "cpu" {
			continue
		}
		if len(f) < 9 {
			return 0, errMalformed
		}
		var busy uint64
		for _, i := range []int{1, 2, 3, 6, 7, 8} { // user nice system . . irq softirq steal
			v, err := strconv.ParseUint(f[i], 10, 64)
			if err != nil || v > 1<<62 {
				return 0, errMalformed
			}
			busy += v
		}
		return float64(busy) / userHZ, nil
	}
	return 0, errMalformed
}

// virtualIface reports interfaces that are not the host's own traffic:
// loopback and the bridges and veth pairs of containers (their traffic is
// already counted on the physical interface).
func virtualIface(name string) bool {
	if name == "lo" {
		return true
	}
	for _, p := range []string{"docker", "br-", "veth", "virbr", "cni", "flannel", "tun", "tap"} {
		if strings.HasPrefix(name, p) {
			return true
		}
	}
	return false
}

// ParseNetDev sums received and sent bytes over the physical interfaces in
// /proc/net/dev.
func ParseNetDev(b []byte) (rx, tx uint64, err error) {
	sc := bufio.NewScanner(bytes.NewReader(b))
	sc.Buffer(make([]byte, 0, 4096), maxProcFile)
	seen := false
	for sc.Scan() {
		name, rest, ok := strings.Cut(sc.Text(), ":")
		if !ok {
			continue
		}
		name = strings.TrimSpace(name)
		f := strings.Fields(rest)
		if len(f) < 16 {
			return 0, 0, errMalformed
		}
		r, err1 := strconv.ParseUint(f[0], 10, 64)
		t, err2 := strconv.ParseUint(f[8], 10, 64)
		if err1 != nil || err2 != nil {
			return 0, 0, errMalformed
		}
		seen = true
		if virtualIface(name) {
			continue
		}
		rx += r
		tx += t
	}
	if !seen {
		return 0, 0, errMalformed
	}
	return rx, tx, nil
}

// maxTrafficHosts caps how many hosts ParseCaddyTraffic returns.
const maxTrafficHosts = 10000

// HostCount is one host's request count and response bytes.
type HostCount struct{ Requests, Bytes uint64 }

// ParseCaddyTraffic reads Caddy's Prometheus text metrics and sums, per
// host, the requests and response bytes of the reverse_proxy handler (the
// one that serves a site; redirects and error pages are not counted).
// Hosts Caddy groups as "_other" are skipped.
func ParseCaddyTraffic(b []byte) (map[string]HostCount, error) {
	out := map[string]HostCount{}
	sc := bufio.NewScanner(bytes.NewReader(b))
	sc.Buffer(make([]byte, 0, 64<<10), 1<<20)
	for sc.Scan() {
		line := sc.Text()
		var isReq bool
		switch {
		case strings.HasPrefix(line, "caddy_http_requests_total{"):
			isReq = true
		case strings.HasPrefix(line, "caddy_http_response_size_bytes_sum{"):
		default:
			continue
		}
		open := strings.IndexByte(line, '{')
		end := strings.LastIndexByte(line, '}')
		if end < open {
			return nil, errMalformed
		}
		labels, err := parsePromLabels(line[open+1 : end])
		if err != nil {
			return nil, err
		}
		if labels["handler"] != "reverse_proxy" {
			continue
		}
		host := strings.ToLower(labels["host"])
		if h, _, err := net.SplitHostPort(host); err == nil {
			host = h // a request to a non-default port
		}
		if host == "" || host == "_other" || len(host) > 253 {
			continue
		}
		vf := strings.Fields(line[end+1:])
		if len(vf) == 0 {
			return nil, errMalformed
		}
		v, err := strconv.ParseFloat(vf[0], 64)
		if err != nil || !(v >= 0 && v < 1e19) {
			return nil, errMalformed
		}
		c, ok := out[host]
		if !ok && len(out) >= maxTrafficHosts {
			continue
		}
		if isReq {
			c.Requests += uint64(v)
		} else {
			c.Bytes += uint64(v)
		}
		out[host] = c
	}
	if err := sc.Err(); err != nil {
		return nil, err
	}
	return out, nil
}

// parsePromLabels parses `a="x",b="y"` with Prometheus escapes (\\, \", \n).
func parsePromLabels(s string) (map[string]string, error) {
	out := map[string]string{}
	for len(s) > 0 {
		eq := strings.IndexByte(s, '=')
		if eq <= 0 || eq+1 >= len(s) || s[eq+1] != '"' {
			return nil, errMalformed
		}
		key := strings.TrimSpace(s[:eq])
		s = s[eq+2:]
		var v strings.Builder
		closed := false
		for i := 0; i < len(s); i++ {
			c := s[i]
			if c == '\\' && i+1 < len(s) {
				i++
				switch s[i] {
				case 'n':
					v.WriteByte('\n')
				default:
					v.WriteByte(s[i])
				}
				continue
			}
			if c == '"' {
				s = s[i+1:]
				closed = true
				break
			}
			v.WriteByte(c)
		}
		if !closed {
			return nil, errMalformed
		}
		out[key] = v.String()
		s = strings.TrimPrefix(strings.TrimSpace(s), ",")
	}
	return out, nil
}
