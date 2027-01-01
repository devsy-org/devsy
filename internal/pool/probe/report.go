package probe

import (
	"bytes"
	"encoding/json"
	"errors"

	"github.com/devsy-org/devsy/internal/pool/provider"
)

const (
	ProxyTCP     = "proxy_tcp"
	DNSEmbedded  = "dns_embedded"
	ProxyClosed  = "proxy_closed_port"
	DirectTCPv4  = "direct_tcp_v4"
	DirectTCPv6  = "direct_tcp_v6"
	MetadataTCP  = "metadata_tcp"
	DNSPublicUDP = "dns_public_udp"

	Reached = "reached"
	Blocked = "blocked"
	Error   = "error"

	version   = 1
	outputCap = 4 << 10
)

var checkNames = [...]string{
	ProxyTCP,
	DNSEmbedded,
	DirectTCPv4,
	DirectTCPv6,
	MetadataTCP,
	DNSPublicUDP,
}

var errReport = errors.New("invalid egress probe report")

type CheckResult struct {
	Name   string `json:"name"`
	Result string `json:"result"`
}

type Report struct {
	V      int           `json:"v"`
	Checks []CheckResult `json:"checks"`
}

// Parse accepts one bounded report and fails closed on any exec or schema violation.
func Parse(result provider.ExecResult) (Report, error) {
	if result.ExitCode != 0 || result.TimedOut || result.StdoutTruncated || result.StderrTruncated {
		return Report{}, errReport
	}
	if len(result.Stdout) > outputCap || len(result.Stderr) > outputCap {
		return Report{}, errReport
	}
	return parseReport(result.Stdout)
}

func parseReport(body json.RawMessage) (Report, error) {
	if !json.Valid(body) {
		return Report{}, errReport
	}
	fields := objectFields(body)
	var report Report
	var checks []json.RawMessage
	if len(fields) != 2 || json.Unmarshal(fields["v"], &report.V) != nil ||
		json.Unmarshal(fields["checks"], &checks) != nil {
		return Report{}, errReport
	}
	for _, raw := range checks {
		check, ok := parseCheck(raw)
		if !ok {
			return Report{}, errReport
		}
		report.Checks = append(report.Checks, check)
	}
	if !report.valid() {
		return Report{}, errReport
	}
	return report, nil
}

func parseCheck(raw json.RawMessage) (CheckResult, bool) {
	fields := objectFields(raw)
	var check CheckResult
	ok := len(fields) == 2 && json.Unmarshal(fields["name"], &check.Name) == nil &&
		json.Unmarshal(fields["result"], &check.Result) == nil
	return check, ok
}

// The caller has already checked JSON syntax; reject duplicate keys before decoding values.
func objectFields(raw json.RawMessage) map[string]json.RawMessage {
	decoder := json.NewDecoder(bytes.NewReader(raw))
	if token, err := decoder.Token(); err != nil || token != json.Delim('{') {
		return nil
	}
	fields := make(map[string]json.RawMessage, 2)
	for decoder.More() {
		token, err := decoder.Token()
		if err != nil {
			return nil
		}
		key, ok := token.(string)
		var value json.RawMessage
		if !ok || fields[key] != nil || decoder.Decode(&value) != nil {
			return nil
		}
		fields[key] = value
	}
	return fields
}

func (r Report) valid() bool {
	if r.V != version || len(r.Checks) != len(checkNames) {
		return false
	}
	for i, check := range r.Checks {
		if !validName(i, check.Name) || !validResult(check.Result) {
			return false
		}
	}
	return true
}

func validName(i int, name string) bool {
	return name == checkNames[i] || checkNames[i] == DNSEmbedded && name == ProxyClosed
}

func validResult(value string) bool {
	switch value {
	case Reached, Blocked, Error:
		return true
	default:
		return false
	}
}
