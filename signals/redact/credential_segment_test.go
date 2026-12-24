package redact

import "testing"

func TestSegmentWordMatchesWholeSegmentsOnly(t *testing.T) {
	t.Parallel()
	for _, key := range []string{
		"PSK", "Psk", "psk_", "svc_psk_x", "wifiPsk", "WifiPSK", "wifi.psk", "wifi psk", "WIFIPSK",
		"WPA-PSK", "pskKey", "PSKKey", "wpaPSKValue", "wifi_psk", "psk_value", "wifipsk", "wifipsk_value", "WIFIPSK_VALUE",
	} {
		if !credentialKey(key) {
			t.Errorf("credentialKey(%q) = false, want a match", key)
		}
	}
	for _, key := range []string{
		"https_keepalive", "httpsKeepAlive", "HTTPS_KEEPALIVE_SECONDS", "maps_keys", "mapsKeys",
		"steps_key", "ips_key_count", "ipsKeyCount", "jumpskip", "bumpskip", "tips_keys",
		"tipsKeys", "loops_k", "pks", "psks", "pskeep",
	} {
		if credentialKey(key) {
			t.Errorf("credentialKey(%q) = true, want no match", key)
		}
	}
}

// The other nine words of the table stay substring matches: none of them is a
// short word that ordinary names contain, and the names that merely hold them
// are over-masked on purpose, because ssh_key_data and SSH_KEY_PASSPHRASE
// must match.
func TestOtherNewWordsStaySubstringMatches(t *testing.T) {
	t.Parallel()
	for _, key := range []string{
		"ssh_keygen", "sshKeyPath", "ssh_key_data", "SSH_KEY_PASSPHRASE", "passphrase_file",
		"connection_string_timeout", "encryption_key_id", "signing_key_path", "client_assertion_type",
		"X-Amz-Signature-Version", "x_goog_signature",
	} {
		if !credentialKey(key) {
			t.Errorf("credentialKey(%q) = false, want a match", key)
		}
	}
}

func TestSegmentWordIsOneWordInTheTable(t *testing.T) {
	t.Parallel()
	if len(wordTable.segmentKeys) != 1 || wordTable.segmentKeys[0] != normalizeKey("PSK") {
		t.Fatalf("segment words %v, want psk", wordTable.segmentKeys)
	}
	for _, marker := range wordTable.keyMarkers {
		if marker == wordTable.segmentKeys[0] {
			t.Fatal("psk is also a substring marker")
		}
	}
}

func TestEnvironmentNamesFollowTheSegmentRule(t *testing.T) {
	t.Parallel()
	r := New(Options{Environment: []string{
		"HTTPS_KEEPALIVE_SECONDS=360000", "httpsKeepAlive=1234567", "WIFI_PSK=fake-psk-value-9",
	}})
	if got := r.Redact(
		"timeout 360000 ms and 1234567 left",
	); got != "timeout 360000 ms and 1234567 left" {
		t.Errorf("ordinary values were masked: %q", got)
	}
	if got := r.Redact("key fake-psk-value-9 end"); got != "key *** end" {
		t.Errorf("psk value not masked: %q", got)
	}
}
