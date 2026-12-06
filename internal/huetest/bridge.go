// Package huetest provides an in-memory fake of the Hue Bridge CLIP v2 API.
//
// The tests in this repository run against this fake, so they need no real
// bridge. It models the behaviours the provider has to cope with: bulbs that
// clamp brightness, bulbs that silently ignore a preset, and bulbs with no
// power-up support at all.
package huetest

import (
	"encoding/json"
	"encoding/pem"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"

	"github.com/codycodes/terraform-provider-hue/internal/hue"
)

// Key is the application key the fake bridge accepts.
const Key = "test-application-key"

// FakeLight describes one bulb on the fake bridge.
type FakeLight struct {
	ID   string
	Name string
	// NoPowerup makes the light report no powerup object.
	NoPowerup bool
	// MinDimLevel, if positive, is the lowest power-up brightness the bulb
	// stores. Lower requests are clamped up to it.
	MinDimLevel float64
	// ColorTemperature gives the bulb tunable white, with a mirek range of
	// MirekMin to MirekMax (153 to 454, as on most Hue bulbs, when zero).
	// Power-up colour temperatures outside the range are clamped to it.
	ColorTemperature   bool
	MirekMin, MirekMax int
	// Color gives the bulb full colour. Without it, the bridge rejects a
	// power-up colour in "color" mode.
	Color bool
	// IgnoredPresets are accepted by the bridge with HTTP 200 but not applied.
	IgnoredPresets []string
	// Room is the name of the room the light's device is in, if any.
	Room string
	// Zones are the names of the zones the light is in.
	Zones []string
}

// DeviceID is the ID of the device that owns a fake light.
func DeviceID(lightID string) string { return "device-" + lightID }

// GroupID is the ID the fake bridge gives a room or zone.
func GroupID(kind, name string) string {
	return kind + "-" + strings.ToLower(strings.ReplaceAll(name, " ", "-"))
}

// Bridge is a fake Hue Bridge served over TLS.
type Bridge struct {
	Server *httptest.Server

	mu     sync.Mutex
	order  []string
	lights map[string]*hue.Light
	specs  map[string]FakeLight
	writes int
	// failNext makes the next N requests fail with HTTP 429.
	failNext int
}

// NewBridge starts a fake bridge holding the given lights. Callers must Close it.
func NewBridge(lights ...FakeLight) *Bridge {
	b := &Bridge{lights: map[string]*hue.Light{}, specs: map[string]FakeLight{}}
	for _, spec := range lights {
		b.AddLight(spec)
	}
	b.Server = httptest.NewTLSServer(http.HandlerFunc(b.handle))
	return b
}

// Close shuts the fake bridge down.
func (b *Bridge) Close() { b.Server.Close() }

// Address is the host:port to use as the provider's bridge_address.
func (b *Bridge) Address() string { return b.Server.Listener.Addr().String() }

// CACertPEM is the certificate that signs the fake bridge's TLS identity.
func (b *Bridge) CACertPEM() string {
	return string(pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: b.Server.Certificate().Raw}))
}

// AddLight adds a bulb in the factory default "safety" preset.
func (b *Bridge) AddLight(spec FakeLight) {
	b.mu.Lock()
	defer b.mu.Unlock()
	l := &hue.Light{
		ID:       spec.ID,
		Metadata: hue.LightMetadata{Name: spec.Name},
		Owner:    &hue.ResourceRef{RID: DeviceID(spec.ID), RType: "device"},
	}
	l.Dimming = &hue.LightDimming{Brightness: 100}
	if spec.MinDimLevel > 0 {
		m := spec.MinDimLevel
		l.Dimming.MinDimLevel = &m
	}
	if spec.ColorTemperature {
		if spec.MirekMin == 0 {
			spec.MirekMin = 153
		}
		if spec.MirekMax == 0 {
			spec.MirekMax = 454
		}
		mirek := 366
		l.ColorTemperature = &hue.LightColorTemperature{
			Mirek:       &mirek,
			MirekSchema: hue.MirekSchema{MirekMinimum: spec.MirekMin, MirekMaximum: spec.MirekMax},
		}
	}
	if spec.Color {
		l.Color = &hue.LightColor{XY: hue.XY{X: 0.4573, Y: 0.41}}
	}
	if !spec.NoPowerup {
		l.Powerup = &hue.Powerup{Preset: hue.PresetSafety, Configured: true}
	}
	b.lights[spec.ID] = l
	b.specs[spec.ID] = spec
	b.order = append(b.order, spec.ID)
}

// RemoveLight deletes a bulb, as if it had been removed in the Hue app.
func (b *Bridge) RemoveLight(id string) {
	b.mu.Lock()
	defer b.mu.Unlock()
	delete(b.lights, id)
}

// Powerup returns a copy of a light's current power-up config, or nil.
func (b *Bridge) Powerup(id string) *hue.Powerup {
	b.mu.Lock()
	defer b.mu.Unlock()
	l, ok := b.lights[id]
	if !ok || l.Powerup == nil {
		return nil
	}
	return clone(l.Powerup)
}

// SetPowerup changes a light behind Terraform's back, to simulate drift.
func (b *Bridge) SetPowerup(id string, p hue.Powerup) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.lights[id].Powerup = clone(&p)
}

// Writes is the number of PUT requests the bridge has applied.
func (b *Bridge) Writes() int {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.writes
}

// FailNext makes the next n requests fail with HTTP 429.
func (b *Bridge) FailNext(n int) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.failNext = n
}

func clone(p *hue.Powerup) *hue.Powerup {
	raw, _ := json.Marshal(p)
	var out hue.Powerup
	_ = json.Unmarshal(raw, &out)
	return &out
}

func (b *Bridge) handle(w http.ResponseWriter, r *http.Request) {
	b.mu.Lock()
	defer b.mu.Unlock()

	if b.failNext > 0 {
		b.failNext--
		w.WriteHeader(http.StatusTooManyRequests)
		return
	}
	if r.Header.Get("hue-application-key") != Key {
		writeJSON(w, http.StatusForbidden, nil, "unauthorized user")
		return
	}

	switch r.URL.Path {
	case "/clip/v2/resource/room":
		writeJSON(w, http.StatusOK, b.groups("room"), "")
		return
	case "/clip/v2/resource/zone":
		writeJSON(w, http.StatusOK, b.groups("zone"), "")
		return
	}

	const prefix = "/clip/v2/resource/light"
	if !strings.HasPrefix(r.URL.Path, prefix) {
		writeJSON(w, http.StatusNotFound, nil, "Not Found")
		return
	}
	id := strings.TrimPrefix(strings.TrimPrefix(r.URL.Path, prefix), "/")

	if id == "" {
		if r.Method != http.MethodGet {
			writeJSON(w, http.StatusMethodNotAllowed, nil, "method not allowed")
			return
		}
		all := []*hue.Light{}
		for _, lid := range b.order {
			if l, ok := b.lights[lid]; ok {
				all = append(all, l)
			}
		}
		writeJSON(w, http.StatusOK, all, "")
		return
	}

	light, ok := b.lights[id]
	if !ok {
		writeJSON(w, http.StatusNotFound, nil, "Not Found")
		return
	}

	switch r.Method {
	case http.MethodGet:
		writeJSON(w, http.StatusOK, []*hue.Light{light}, "")
	case http.MethodPut:
		raw, err := io.ReadAll(r.Body)
		var body struct {
			Powerup *hue.Powerup `json:"powerup"`
		}
		if err != nil || json.Unmarshal(raw, &body) != nil || body.Powerup == nil {
			writeJSON(w, http.StatusBadRequest, nil, "invalid body")
			return
		}
		// Like a real bridge, reject fields the API reports but does not accept.
		var fields struct {
			Powerup map[string]json.RawMessage `json:"powerup"`
		}
		_ = json.Unmarshal(raw, &fields)
		if _, ok := fields.Powerup["configured"]; ok {
			writeJSON(w, http.StatusBadRequest, nil, "attribute (.powerup.configured) cannot be written for resource")
			return
		}
		if light.Powerup == nil {
			writeJSON(w, http.StatusBadRequest, nil, "device (light) has no powerup feature")
			return
		}
		if msg := colorError(light, body.Powerup.Color); msg != "" {
			writeJSON(w, http.StatusBadRequest, nil, msg)
			return
		}
		b.writes++
		b.apply(light, body.Powerup)
		writeJSON(w, http.StatusOK, []map[string]string{{"rid": id, "rtype": "light"}}, "")
	default:
		writeJSON(w, http.StatusMethodNotAllowed, nil, "method not allowed")
	}
}

// groups builds rooms (children are devices) or zones (children are lights)
// from the lights that still exist, in the order the names first appear.
func (b *Bridge) groups(kind string) []hue.Group {
	out := []hue.Group{}
	index := map[string]int{}
	for _, id := range b.order {
		if _, ok := b.lights[id]; !ok {
			continue
		}
		spec := b.specs[id]
		names, child := spec.Zones, hue.ResourceRef{RID: id, RType: "light"}
		if kind == "room" {
			names, child = nil, hue.ResourceRef{RID: DeviceID(id), RType: "device"}
			if spec.Room != "" {
				names = []string{spec.Room}
			}
		}
		for _, name := range names {
			i, ok := index[name]
			if !ok {
				i = len(out)
				index[name] = i
				out = append(out, hue.Group{
					ID:       GroupID(kind, name),
					Metadata: hue.GroupMetadata{Name: name, Archetype: "other"},
					Children: []hue.ResourceRef{},
				})
			}
			out[i].Children = append(out[i].Children, child)
		}
	}
	return out
}

func (b *Bridge) apply(light *hue.Light, want *hue.Powerup) {
	spec := b.specs[light.ID]
	for _, ignored := range spec.IgnoredPresets {
		if ignored == want.Preset {
			return
		}
	}
	next := clone(want)
	next.Configured = true
	if next.Preset != hue.PresetCustom {
		next.On, next.Dimming, next.Color = nil, nil, nil
	}
	if c := next.Color; c != nil && c.ColorTemperature != nil {
		m := &c.ColorTemperature.Mirek
		*m = min(max(*m, spec.MirekMin), spec.MirekMax)
	}
	if d := next.Dimming; d != nil && d.Dimming != nil && d.Dimming.Brightness < spec.MinDimLevel {
		d.Dimming.Brightness = spec.MinDimLevel
	}
	light.Powerup = next
}

// colorError returns why the bridge would reject a power-up colour for this
// light, or "" if it accepts it. The messages are modelled on the bridge's
// and are unconfirmed on hardware.
func colorError(light *hue.Light, c *hue.PowerupColor) string {
	if c == nil {
		return ""
	}
	if !light.SupportsColor() {
		return "device (light) has no color feature"
	}
	switch c.Mode {
	case hue.ModePrevious:
	case hue.ModeColorTemperature:
		if light.ColorTemperature == nil || c.ColorTemperature == nil {
			return "invalid value for .powerup.color.color_temperature"
		}
	case hue.ModeColor:
		if light.Color == nil || c.Color == nil {
			return "invalid value for .powerup.color.color"
		}
	default:
		return "invalid value for .powerup.color.mode"
	}
	return ""
}

func writeJSON(w http.ResponseWriter, status int, data any, errDescription string) {
	out := map[string]any{"errors": []any{}, "data": []any{}}
	if data != nil {
		out["data"] = data
	}
	if errDescription != "" {
		out["errors"] = []map[string]string{{"description": errDescription}}
	}
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(out)
}
