package redact

import (
	"strings"
	"testing"
)

const (
	pemCanary   = "pem-canary-zq81"
	pemAfter    = "after"
	pemDashes4  = "----"
	labelPublic = "PUBLIC KEY"
	labelCert   = "CERTIFICATE"
	labelPGPPub = "PGP PUBLIC KEY BLOCK"
	labelPGPSig = "PGP SIGNATURE"
	labelPGPMsg = "PGP MESSAGE"
)

func pemHostileInputs(size int) map[string]string {
	repeat := func(unit string) string { return strings.Repeat(unit, size/len(unit)) }
	return map[string]string{
		"begin lines":      repeat("-----BEGIN \n"),
		"begin and label":  repeat("-----BEGIN A "),
		"begin private":    repeat("-----BEGIN PRIVATE KEY"),
		"spaces in label":  "-----BEGIN" + repeat(" "),
		"tabs then dashes": "-----BEGIN A" + repeat("\t ") + "PRIVATE",
		"dashes":           repeat("-"),
		"dash runs":        repeat("---- "),
		"begin dashes":     repeat("----BEGIN----"),
		"open then ends": "-----BEGIN A PRIVATE KEY-----\n" + repeat(
			"-----END B PRIVATE KEY-----\n",
		),
	}
}

func TestPEMHostileInputIsLinear(t *testing.T) {
	t.Parallel()
	const small, big = 96 << 10, 768 << 10
	r := New(Options{})
	checkPEMHostileWork(t, small, big, func(input string) { r.Redact(input) })
}

func TestPEMHostileStreamInputIsLinear(t *testing.T) {
	t.Parallel()
	const small, big = 256 << 10, 2 << 20
	r := New(Options{})
	checkPEMHostileWork(t, small, big, func(input string) {
		stream := openStream(r)
		for _, chunk := range chunksOf(input, 1<<16) {
			stream.RedactChunk(chunk)
		}
		stream.Flush()
	})
}

func checkPEMHostileWork(t *testing.T, small, big int, run func(string)) {
	t.Helper()
	smallInputs, bigInputs := pemHostileInputs(small), pemHostileInputs(big)
	for name := range smallInputs {
		inputs := map[int]string{small: smallInputs[name], big: bigInputs[name]}
		requireLinearWork(t, scalingCheck{name: name, small: small, big: big}, func(size int) {
			run(inputs[size])
		})
	}
}
