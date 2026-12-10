package device

import (
	"context"
	"testing"
)

// injectSnapshot stores a snapshot on the managed device so guards observe its
// IMSI without replaying the full readSnapshot AT transcript.
func injectSnapshot(t *testing.T, manager *Manager, id string, snapshot *Snapshot) {
	t.Helper()
	state, err := manager.lookup(id)
	if err != nil {
		t.Fatalf("lookup: %v", err)
	}
	manager.setResult(id, state, snapshot, nil)
}

func TestCardMCCMNC(t *testing.T) {
	t.Parallel()
	if mcc, _ := CardMCCMNC("460001234567890"); mcc != "460" {
		t.Fatalf("CardMCCMNC mcc = %q, want 460", mcc)
	}
	if mcc, mnc := CardMCCMNCWithLength("454006395879502", 2); mcc != "454" || mnc != "00" {
		t.Fatalf("CardMCCMNCWithLength = (%q, %q), want (454, 00)", mcc, mnc)
	}
	for _, bad := range []string{"", "4600", "4600X1234"} {
		if mcc, _ := CardMCCMNC(bad); mcc != "" {
			t.Fatalf("CardMCCMNC(%q) mcc = %q, want empty", bad, mcc)
		}
	}
}

func TestPlaceholderIMSIIsNotTreatedAsARealCarrier(t *testing.T) {
	t.Parallel()
	if !IsPlaceholderIMSI("460000000000000") {
		t.Fatal("all-zero subscriber identity should be treated as an unprovisioned placeholder")
	}
	if IsPlaceholderIMSI("460001234567890") {
		t.Fatal("real subscriber identity was classified as a placeholder")
	}
	if mcc, mnc := CardMCCMNC("460000000000000"); mcc != "" || mnc != "" {
		t.Fatalf("placeholder MCC/MNC = %q/%q, want empty", mcc, mnc)
	}
}

// A mainland China (MCC 460) SIM is served like any other card.
func TestSetNetworkAllowedForMCC460SIM(t *testing.T) {
	client := &transcriptClient{steps: []clientStep{
		{command: "AT+CGACT?", response: okResponse("+CGACT: 1,0")},
		{command: `AT+CGDCONT=1,"IPV4V6","internet"`, response: okResponse()},
		{command: "AT+CGATT=1", response: okResponse()},
		{command: "AT+CGACT=1,1", response: okResponse()},
	}}
	manager, id := newStartedATDataTestManager(t, client, &fakeATHostLink{})
	injectSnapshot(t, manager, id, &Snapshot{DeviceID: id, IMSI: "460001234567890"})
	result, err := manager.SetNetwork(context.Background(), id, NetworkRequest{
		Enabled: true, APN: "internet", IPVersion: "IPV4V6",
	})
	if err != nil {
		t.Fatalf("enable network: %v", err)
	}
	if !result.Enabled {
		t.Fatalf("enable result = %#v", result)
	}
	client.assertDone(t)
}
