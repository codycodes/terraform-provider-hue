package hue_test

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/codycodes/terraform-provider-hue/internal/hue"
	"github.com/codycodes/terraform-provider-hue/internal/huetest"
)

func newClient(t *testing.T, b *huetest.Bridge, mutate func(*hue.Config)) *hue.Client {
	t.Helper()
	cfg := hue.Config{
		Address:           b.Address(),
		ApplicationKey:    huetest.Key,
		CACertPEM:         b.CACertPEM(),
		RequestsPerSecond: 1000,
	}
	if mutate != nil {
		mutate(&cfg)
	}
	c, err := hue.NewClient(cfg)
	if err != nil {
		t.Fatalf("NewClient: %v", err)
	}
	return c
}

func TestNewClientValidation(t *testing.T) {
	cases := map[string]hue.Config{
		"empty address": {ApplicationKey: "k"},
		"scheme":        {Address: "https://192.168.1.2", ApplicationKey: "k"},
		"empty key":     {Address: "192.168.1.2"},
		"bad CA":        {Address: "192.168.1.2", ApplicationKey: "k", CACertPEM: "not a cert"},
	}
	for name, cfg := range cases {
		if _, err := hue.NewClient(cfg); err == nil {
			t.Errorf("%s: expected an error", name)
		}
	}
}

func TestListAndGet(t *testing.T) {
	b := huetest.NewBridge(
		huetest.FakeLight{ID: "a", Name: "Desk"},
		huetest.FakeLight{ID: "b", Name: "Old bulb", NoPowerup: true},
	)
	defer b.Close()
	c := newClient(t, b, nil)
	ctx := context.Background()

	lights, err := c.ListLights(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if len(lights) != 2 || lights[0].Metadata.Name != "Desk" || lights[1].Powerup != nil {
		t.Fatalf("unexpected lights: %+v", lights)
	}

	got, err := c.GetLight(ctx, "a")
	if err != nil {
		t.Fatal(err)
	}
	if got.Powerup == nil || got.Powerup.Preset != hue.PresetSafety {
		t.Fatalf("unexpected powerup: %+v", got.Powerup)
	}

	if _, err := c.GetLight(ctx, "missing"); !errors.Is(err, hue.ErrNotFound) {
		t.Fatalf("want ErrNotFound, got %v", err)
	}
}

func TestSetPowerupCustomAndClamp(t *testing.T) {
	b := huetest.NewBridge(huetest.FakeLight{ID: "a", Name: "Desk", MinDimLevel: 2})
	defer b.Close()
	c := newClient(t, b, nil)
	ctx := context.Background()

	err := c.SetPowerup(ctx, "a", hue.Powerup{
		Preset:     hue.PresetCustom,
		Configured: true,
		On:         &hue.PowerupOn{Mode: hue.ModeOn, On: &hue.OnState{On: true}},
		Dimming:    &hue.PowerupDimming{Mode: hue.ModeDimming, Dimming: &hue.DimmingState{Brightness: 0}},
	})
	if err != nil {
		t.Fatal(err)
	}
	got, err := c.GetLight(ctx, "a")
	if err != nil {
		t.Fatal(err)
	}
	if got.Powerup.Preset != hue.PresetCustom || got.Powerup.Dimming.Dimming.Brightness != 2 {
		t.Fatalf("want custom clamped to 2, got %+v", got.Powerup)
	}
}

func TestBridgeErrorsSurface(t *testing.T) {
	b := huetest.NewBridge(huetest.FakeLight{ID: "b", Name: "Old bulb", NoPowerup: true})
	defer b.Close()
	ctx := context.Background()

	err := newClient(t, b, nil).SetPowerup(ctx, "b", hue.Powerup{Preset: hue.PresetPowerfail})
	if err == nil || !strings.Contains(err.Error(), "no powerup feature") {
		t.Fatalf("want the bridge's error description, got %v", err)
	}

	wrongKey := newClient(t, b, func(c *hue.Config) { c.ApplicationKey = "wrong" })
	if _, err := wrongKey.ListLights(ctx); err == nil || !strings.Contains(err.Error(), "application key") {
		t.Fatalf("want an application key error, got %v", err)
	}
}

func TestTLSVerification(t *testing.T) {
	b := huetest.NewBridge(huetest.FakeLight{ID: "a", Name: "Desk"})
	defer b.Close()
	ctx := context.Background()

	untrusted := newClient(t, b, func(c *hue.Config) { c.CACertPEM = "" })
	if _, err := untrusted.ListLights(ctx); err == nil {
		t.Fatal("expected a certificate error without the CA")
	}

	insecure := newClient(t, b, func(c *hue.Config) { c.CACertPEM = ""; c.InsecureSkipVerify = true })
	if _, err := insecure.ListLights(ctx); err != nil {
		t.Fatalf("insecure client should connect: %v", err)
	}

	// The fake's certificate is valid for "example.com" but not for this name.
	wrongName := newClient(t, b, func(c *hue.Config) { c.BridgeID = "ECB5FAFFFE000000" })
	if _, err := wrongName.ListLights(ctx); err == nil {
		t.Fatal("expected a certificate name mismatch")
	}
	rightName := newClient(t, b, func(c *hue.Config) { c.BridgeID = "EXAMPLE.COM" })
	if _, err := rightName.ListLights(ctx); err != nil {
		t.Fatalf("bridge_id should be used as the expected certificate name: %v", err)
	}
}

func TestRetriesWhenBusy(t *testing.T) {
	b := huetest.NewBridge(huetest.FakeLight{ID: "a", Name: "Desk"})
	defer b.Close()
	c := newClient(t, b, nil)

	b.FailNext(2)
	if _, err := c.ListLights(context.Background()); err != nil {
		t.Fatalf("should succeed after retrying: %v", err)
	}

	b.FailNext(100)
	if _, err := c.ListLights(context.Background()); err == nil || !strings.Contains(err.Error(), "busy") {
		t.Fatalf("want a busy error after giving up, got %v", err)
	}
}

func TestRateLimit(t *testing.T) {
	b := huetest.NewBridge(huetest.FakeLight{ID: "a", Name: "Desk"})
	defer b.Close()
	c := newClient(t, b, func(c *hue.Config) { c.RequestsPerSecond = 20 })

	start := time.Now()
	for range 5 {
		if _, err := c.ListLights(context.Background()); err != nil {
			t.Fatal(err)
		}
	}
	// 5 requests at 20/s leave 4 gaps of 50ms.
	if elapsed := time.Since(start); elapsed < 190*time.Millisecond {
		t.Fatalf("5 requests at 20/s finished in %v, want at least 200ms", elapsed)
	}
}

func TestRoomsAndZones(t *testing.T) {
	b := huetest.NewBridge(
		huetest.FakeLight{ID: "b", Name: "Lamp", Room: "Living room", Zones: []string{"Downstairs"}},
		huetest.FakeLight{ID: "a", Name: "Ceiling", Room: "Living room", Zones: []string{"Downstairs", "Evening"}},
		huetest.FakeLight{ID: "c", Name: "Bedside", Room: "Bedroom"},
		huetest.FakeLight{ID: "d", Name: "Loose"},
	)
	defer b.Close()
	c := newClient(t, b, nil)
	ctx := context.Background()

	lights, err := c.ListLights(ctx)
	if err != nil {
		t.Fatal(err)
	}
	rooms, err := c.ListRooms(ctx)
	if err != nil {
		t.Fatal(err)
	}
	zones, err := c.ListZones(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if len(rooms) != 2 || len(zones) != 2 {
		t.Fatalf("want 2 rooms and 2 zones, got %d and %d", len(rooms), len(zones))
	}

	// Room children are devices, so this exercises matching by owner.
	if got := hue.LightIDs(rooms[0], lights); strings.Join(got, ",") != "a,b" {
		t.Fatalf("living room lights = %v, want [a b] sorted", got)
	}
	// Zone children are lights.
	if got := hue.LightIDs(zones[1], lights); strings.Join(got, ",") != "a" {
		t.Fatalf("evening zone lights = %v, want [a]", got)
	}
	if got := hue.LightIDs(hue.Group{}, lights); len(got) != 0 {
		t.Fatalf("empty group should have no lights, got %v", got)
	}
}
