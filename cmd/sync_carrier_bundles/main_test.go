package main

import (
	"encoding/json"
	"fmt"
	"strings"
	"testing"
)

// Apple ships several bundles with the same carrier name and first PLMN, which
// generate the same profile ID. MVNO rules must survive that; a rule for the
// whole network must not be added next to the existing one.
func TestExtractRulesKeepsMVNORulesWithTheSameID(t *testing.T) {
	bundle := func(sim string) map[string][]byte {
		return map[string][]byte{"carrier.plist": []byte(fmt.Sprintf(
			`<plist version="1.0"><dict><key>CarrierName</key><string>Host</string><key>SupportedSIMs</key><array><string>%s</string></array></dict></plist>`, sim))}
	}
	rules, skipped := extractRules(map[string]map[string][]byte{
		"Host_A.bundle":         bundle("99901_GID1-01"),
		"Host_Broad.bundle":     bundle("99901"),
		"Host_Wholesale.bundle": bundle("99901_GID1-02"),
		"Unsupported.bundle":    bundle("invalid"),
	})
	encoded, err := json.Marshal(rules)
	if err != nil {
		t.Fatal(err)
	}
	got := string(encoded)
	if len(rules) != 2 || skipped != 1 ||
		!strings.Contains(got, `"id":"ipcc-host-99901","match":{"home_plmns":["99901"],"gid1_prefixes":["01"]}`) ||
		!strings.Contains(got, `"id":"ipcc-host-99901-host_wholesale","match":{"home_plmns":["99901"],"gid1_prefixes":["02"]}`) {
		t.Fatalf("rules = %s, skipped = %d", got, skipped)
	}
}
