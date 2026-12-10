package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"testing"
	"time"

	"vocat/internal/device"
	"vocat/internal/modem"
	"vocat/internal/store"
)

// fakeModemClient is a minimal scripted modem.Client for exercising flight-mode
// orchestration without hardware.
type fakeModemClient struct {
	steps []fakeStep
	index int
}

type fakeStep struct {
	command string
	lines   []string
}

func (client *fakeModemClient) Execute(_ context.Context, command string) (modem.Response, error) {
	if client.index >= len(client.steps) {
		return modem.Response{}, fmt.Errorf("unexpected command %q", command)
	}
	step := client.steps[client.index]
	client.index++
	if command != step.command {
		return modem.Response{}, fmt.Errorf("command %q, want %q", command, step.command)
	}
	return modem.Response{Command: command, Lines: step.lines, Final: "OK"}, nil
}

func (client *fakeModemClient) WaitURC(context.Context, func(string) bool) (string, error) {
	return "", errors.New("no URC scripted")
}

func (client *fakeModemClient) Close() error { return nil }

func (client *fakeModemClient) assertExhausted(t *testing.T) {
	t.Helper()
	if client.index != len(client.steps) {
		t.Fatalf("consumed %d of %d scripted commands", client.index, len(client.steps))
	}
}

type fakeDiscoverer struct{ candidates []modem.Candidate }

func (discoverer fakeDiscoverer) Discover(context.Context) ([]modem.Candidate, error) {
	return discoverer.candidates, nil
}

type fakeOpener struct{ client modem.Client }

func (opener fakeOpener) Open(context.Context, modem.Port) (modem.Client, error) {
	return opener.client, nil
}

const testDeviceID = "quectel-test"

func newTestManager(t *testing.T, client modem.Client) *device.Manager {
	t.Helper()
	manager, err := device.NewManager(device.Options{
		Discoverer: fakeDiscoverer{candidates: []modem.Candidate{{
			ID:      testDeviceID,
			Product: "EC20",
			ATPort:  modem.Port{Path: "/dev/ttyUSB2", Role: modem.PortRoleAT},
		}}},
		Opener:         fakeOpener{client: client},
		CommandTimeout: time.Second,
		LongTimeout:    time.Second,
	})
	if err != nil {
		t.Fatalf("NewManager: %v", err)
	}
	if err := manager.Start(context.Background()); err != nil {
		t.Fatalf("Start: %v", err)
	}
	t.Cleanup(func() { _ = manager.Stop(context.Background()) })
	return manager
}

func newTestStore(t *testing.T) *store.Store {
	t.Helper()
	database, err := store.Open(context.Background(), ":memory:")
	if err != nil {
		t.Fatalf("store.Open: %v", err)
	}
	t.Cleanup(func() { _ = database.Close() })
	return database
}

func testLogger() *slog.Logger {
	return slog.New(slog.NewTextHandler(io.Discard, nil))
}

// A mainland China (MCC 460) SIM is treated like any other card: a new card
// without a policy gets the default RF-safe VoWiFi policy.
func TestDefaultSafeCardPolicyAppliesToMCC460SIM(t *testing.T) {
	client := &fakeModemClient{steps: []fakeStep{
		{command: "AT+CFUN?", lines: []string{"+CFUN: 1"}},
		{command: "AT+CFUN=4"},
		{command: "AT+CFUN?", lines: []string{"+CFUN: 4"}},
	}}
	manager := newTestManager(t, client)
	database := newTestStore(t)

	snapshot := &device.Snapshot{
		DeviceID: testDeviceID,
		SIMReady: true,
		IMSI:     "460001234567890",
		ICCID:    "89860012345678901234",
	}
	enforceDefaultSafeCardPolicy(context.Background(), testLogger(), database, manager, testDeviceID, snapshot)
	client.assertExhausted(t)

	policy, err := database.CardPolicy(context.Background(), snapshot.ICCID)
	if err != nil {
		t.Fatalf("CardPolicy: %v", err)
	}
	if policy.Source != "default" || !policy.VoWiFiEnabled || !policy.AirplaneEnabled {
		t.Fatalf("policy = %#v, want the default VoWiFi/airplane policy", policy)
	}
}

func TestProvisionedDeviceTypeRecognizesNativeWWAN(t *testing.T) {
	native := modem.Candidate{
		HardwareKind: "wwan",
		USBPath:      "/sys/devices/pci0000:00/0000:00:00.0/wwan/wwan0",
		QMIControl:   "/dev/wwan0qmi0",
		ATPort:       modem.Port{Path: "/dev/wwan0at0"},
	}
	if got := provisionedDeviceType(native); got != store.DeviceTypeWiFi410 {
		t.Fatalf("native WWAN type = %q, want %q", got, store.DeviceTypeWiFi410)
	}

	usb := modem.Candidate{
		USBPath:    "/sys/bus/usb/devices/1-6",
		QMIControl: "/dev/cdc-wdm0",
		ATPort:     modem.Port{Path: "/dev/ttyUSB2"},
	}
	if got := provisionedDeviceType(usb); got != store.DeviceTypePCIeEC20EC25 {
		t.Fatalf("USB modem type = %q, want %q", got, store.DeviceTypePCIeEC20EC25)
	}

	// The verified ZXIC USB identity gets the dedicated type so the VoWiFi
	// adapter dispatch selects the ZXIC dialect. A sibling product under the
	// same vendor is not classified: a vendor ID alone does not identify a
	// chipset or its AT dialect.
	zxic := modem.Candidate{
		VendorID: "19d2", ProductID: "0536",
		ATPort: modem.Port{Path: "/dev/ttyUSB2"},
	}
	if got := provisionedDeviceType(zxic); got != store.DeviceTypeZXIC {
		t.Fatalf("ZXIC type = %q, want %q", got, store.DeviceTypeZXIC)
	}

	unverifiedZxic := modem.Candidate{
		VendorID: "19d2", ProductID: "ffff",
		ATPort: modem.Port{Path: "/dev/ttyUSB2"},
	}
	if got := provisionedDeviceType(unverifiedZxic); got == store.DeviceTypeZXIC {
		t.Fatalf("unverified ZXIC sibling type = %q, want a non-ZXIC type", got)
	}
}

func TestProvisionDiscoveredDevicesSkipsIssueAndNoAT(t *testing.T) {
	database, err := store.Open(context.Background(), ":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer database.Close()

	manager, err := device.NewManager(device.Options{
		Discoverer: fakeDiscoverer{candidates: []modem.Candidate{
			{
				ID:             "mhi-wwan0",
				HardwareKind:   "wwan",
				DiscoveryIssue: "at_port_missing",
			},
			{
				ID:           "mhi-wwan1",
				HardwareKind: "wwan",
			},
			{
				ID:           "valid-modem",
				HardwareKind: "usb",
				Product:      "EC20",
				ATPort:       modem.Port{Path: "/dev/ttyUSB2", Role: modem.PortRoleAT},
			},
		}},
		Opener: fakeOpener{},
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := manager.Start(context.Background()); err != nil {
		t.Fatal(err)
	}
	defer manager.Stop(context.Background())

	if err := provisionDiscoveredDevices(context.Background(), database, manager); err != nil {
		t.Fatal(err)
	}
	devices, err := database.ListDevices(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if len(devices) != 1 || devices[0].ID != "valid-modem" {
		t.Fatalf("provisioned devices = %#v, want only valid-modem", devices)
	}
}
