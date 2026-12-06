// Package hue is a small client for the Philips Hue Bridge CLIP v2 API.
//
// It knows nothing about Terraform. Keeping the API client separate from the
// provider code is the most common provider layout: the client can be unit
// tested on its own, and the provider code only translates between Terraform
// state and client calls.
package hue

import (
	"bytes"
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/codycodes/terraform-provider-hue/certs"
)

// Power-up presets understood by the bridge.
const (
	PresetSafety      = "safety"
	PresetPowerfail   = "powerfail"
	PresetLastOnState = "last_on_state"
	PresetCustom      = "custom"
)

// Presets lists every valid value of Powerup.Preset.
var Presets = []string{PresetSafety, PresetPowerfail, PresetLastOnState, PresetCustom}

// Modes used inside a custom power-up configuration.
const (
	ModeOn       = "on"
	ModeDimming  = "dimming"
	ModePrevious = "previous"
	// Modes of PowerupColor. ModePrevious also applies.
	ModeColorTemperature = "color_temperature"
	ModeColor            = "color"
)

// ErrNotFound is returned when the bridge does not know the requested light.
var ErrNotFound = errors.New("hue: resource not found")

// Light is the subset of the bridge's "light" resource this provider uses.
type Light struct {
	ID       string        `json:"id"`
	Metadata LightMetadata `json:"metadata"`
	// Owner is the device the light belongs to. Rooms list devices, not
	// lights, so this is how a light is matched to its room.
	Owner   *ResourceRef  `json:"owner,omitempty"`
	Dimming *LightDimming `json:"dimming,omitempty"`
	// Color is nil for lights that cannot show colours.
	Color *LightColor `json:"color,omitempty"`
	// ColorTemperature is nil for lights without tunable white.
	ColorTemperature *LightColorTemperature `json:"color_temperature,omitempty"`
	// Powerup is nil for lights that have no power-up support at all
	// (commonly older or third-party Zigbee bulbs).
	Powerup *Powerup `json:"powerup,omitempty"`
}

type LightMetadata struct {
	Name string `json:"name"`
}

type LightDimming struct {
	Brightness  float64  `json:"brightness"`
	MinDimLevel *float64 `json:"min_dim_level,omitempty"`
}

// SupportsColor reports whether a light has any colour feature, and so
// whether its power-up configuration takes a "color" object.
func (l *Light) SupportsColor() bool { return l.Color != nil || l.ColorTemperature != nil }

type LightColor struct {
	XY XY `json:"xy"`
}

type LightColorTemperature struct {
	// Mirek is nil when the light currently shows a colour outside the
	// white range.
	Mirek       *int        `json:"mirek"`
	MirekSchema MirekSchema `json:"mirek_schema"`
}

// MirekSchema is the colour temperature range a light supports. Lower mirek
// is cooler: 153 is about 6500 K, 500 is 2000 K.
type MirekSchema struct {
	MirekMinimum int `json:"mirek_minimum"`
	MirekMaximum int `json:"mirek_maximum"`
}

// XY is a point in the CIE 1931 colour space. Both values are 0 to 1.
type XY struct {
	X float64 `json:"x"`
	Y float64 `json:"y"`
}

// ResourceRef points at another bridge resource.
type ResourceRef struct {
	RID   string `json:"rid"`
	RType string `json:"rtype"`
}

// Group is a room or a zone. A room's children are devices; a zone's
// children are lights. LightIDs resolves either to light IDs.
type Group struct {
	ID       string        `json:"id"`
	Metadata GroupMetadata `json:"metadata"`
	Children []ResourceRef `json:"children"`
}

type GroupMetadata struct {
	Name      string `json:"name"`
	Archetype string `json:"archetype"`
}

// Powerup is the power-on (power recovery) behaviour of a light.
type Powerup struct {
	Preset     string          `json:"preset"`
	Configured bool            `json:"configured"` // read-only; set by the bridge
	On         *PowerupOn      `json:"on,omitempty"`
	Dimming    *PowerupDimming `json:"dimming,omitempty"`
	Color      *PowerupColor   `json:"color,omitempty"`
}

type PowerupOn struct {
	Mode string   `json:"mode"`
	On   *OnState `json:"on,omitempty"`
}

type OnState struct {
	On bool `json:"on"`
}

type PowerupDimming struct {
	Mode    string        `json:"mode"`
	Dimming *DimmingState `json:"dimming,omitempty"`
}

type DimmingState struct {
	Brightness float64 `json:"brightness"`
}

// PowerupColor is the colour part of a custom power-up configuration. Mode is
// ModeColorTemperature (set ColorTemperature), ModeColor (set Color) or
// ModePrevious.
type PowerupColor struct {
	Mode             string                 `json:"mode"`
	ColorTemperature *ColorTemperatureState `json:"color_temperature,omitempty"`
	Color            *ColorState            `json:"color,omitempty"`
}

type ColorTemperatureState struct {
	Mirek int `json:"mirek"`
}

type ColorState struct {
	XY XY `json:"xy"`
}

// Config holds everything needed to talk to one bridge.
type Config struct {
	// Address is the bridge host or host:port, without a scheme.
	Address string
	// ApplicationKey is sent in the hue-application-key header.
	ApplicationKey string
	// CACertPEM replaces the CAs trusted for the bridge certificate. When
	// empty, the Hue root CAs embedded in this provider are used.
	CACertPEM string
	// BridgeID, if set, must match the bridge certificate. Hue bridge
	// certificates are issued to the bridge ID, not to its IP address. When
	// empty, the certificate must still chain to a trusted CA, but which
	// bridge answered is not checked.
	BridgeID string
	// InsecureSkipVerify disables TLS certificate verification.
	InsecureSkipVerify bool
	// RequestsPerSecond caps the request rate. Zero means DefaultRequestsPerSecond.
	RequestsPerSecond float64
}

// DefaultRequestsPerSecond stays at the roughly 10 requests per second the
// bridge tolerates for light commands.
const DefaultRequestsPerSecond = 10

// Client talks to a single Hue Bridge. It is safe for concurrent use, which
// matters because Terraform operates on up to 10 resources in parallel.
type Client struct {
	baseURL string
	key     string
	http    *http.Client

	mu       sync.Mutex
	interval time.Duration
	next     time.Time
}

// NewClient validates cfg and builds a Client. It does not contact the bridge.
func NewClient(cfg Config) (*Client, error) {
	if cfg.Address == "" {
		return nil, errors.New("bridge address is empty")
	}
	if strings.Contains(cfg.Address, "://") || strings.Contains(cfg.Address, "/") {
		return nil, fmt.Errorf("bridge address %q must be a host or host:port, without a scheme or path", cfg.Address)
	}
	if cfg.ApplicationKey == "" {
		return nil, errors.New("application key is empty")
	}

	tlsCfg := &tls.Config{MinVersion: tls.VersionTLS12}
	if cfg.InsecureSkipVerify {
		// The caller explicitly opted out of verification.
		tlsCfg.InsecureSkipVerify = true
	} else {
		roots := cfg.CACertPEM
		if roots == "" {
			roots = certs.HueRootCAs
		}
		pool := x509.NewCertPool()
		if !pool.AppendCertsFromPEM([]byte(roots)) {
			return nil, errors.New("CA certificate contains no valid PEM certificate")
		}
		// Go's built-in check compares the certificate with the host dialled,
		// an IP address here, and ignores the Common Name, which is where Hue
		// bridges put their ID. So the built-in check is switched off and
		// verifyBridge does the equivalent checks itself.
		tlsCfg.InsecureSkipVerify = true
		tlsCfg.VerifyConnection = func(cs tls.ConnectionState) error {
			return verifyBridge(cs, pool, cfg.BridgeID)
		}
	}

	rps := cfg.RequestsPerSecond
	if rps <= 0 {
		rps = DefaultRequestsPerSecond
	}

	return &Client{
		baseURL: "https://" + cfg.Address + "/clip/v2",
		key:     cfg.ApplicationKey,
		http: &http.Client{
			Timeout:   15 * time.Second,
			Transport: &http.Transport{TLSClientConfig: tlsCfg},
		},
		interval: time.Duration(float64(time.Second) / rps),
	}, nil
}

// verifyBridge checks that the bridge's certificate chains to a trusted root
// and, when bridgeID is set, that it was issued to that bridge.
func verifyBridge(cs tls.ConnectionState, roots *x509.CertPool, bridgeID string) error {
	if len(cs.PeerCertificates) == 0 {
		return errors.New("bridge presented no certificate")
	}
	leaf := cs.PeerCertificates[0]
	intermediates := x509.NewCertPool()
	for _, cert := range cs.PeerCertificates[1:] {
		intermediates.AddCert(cert)
	}
	_, err := leaf.Verify(x509.VerifyOptions{Roots: roots, Intermediates: intermediates})
	if err != nil {
		return fmt.Errorf("bridge certificate is not signed by a trusted Hue CA: %w", err)
	}
	if bridgeID == "" {
		return nil
	}
	// Newer certificates may list the ID as a DNS name; older ones only in
	// the Common Name. IDs are hex, so compare without regard to case.
	if leaf.VerifyHostname(strings.ToLower(bridgeID)) == nil || strings.EqualFold(leaf.Subject.CommonName, bridgeID) {
		return nil
	}
	return fmt.Errorf("bridge certificate was issued to %q, not to bridge ID %q", leaf.Subject.CommonName, bridgeID)
}

// ListLights returns every light known to the bridge.
func (c *Client) ListLights(ctx context.Context) ([]Light, error) {
	var lights []Light
	return lights, c.get(ctx, "/resource/light", &lights)
}

// ListRooms returns every room. Each light is in at most one room.
func (c *Client) ListRooms(ctx context.Context) ([]Group, error) {
	var rooms []Group
	return rooms, c.get(ctx, "/resource/room", &rooms)
}

// ListZones returns every zone. A light can be in several zones.
func (c *Client) ListZones(ctx context.Context) ([]Group, error) {
	var zones []Group
	return zones, c.get(ctx, "/resource/zone", &zones)
}

// LightIDs returns the IDs of the lights in a room or zone, sorted. Children
// that are devices are matched to lights through each light's owner.
func LightIDs(g Group, lights []Light) []string {
	devices := map[string]bool{}
	direct := map[string]bool{}
	for _, child := range g.Children {
		switch child.RType {
		case "device":
			devices[child.RID] = true
		case "light":
			direct[child.RID] = true
		}
	}
	ids := []string{}
	for _, l := range lights {
		if direct[l.ID] || (l.Owner != nil && devices[l.Owner.RID]) {
			ids = append(ids, l.ID)
		}
	}
	sort.Strings(ids)
	return ids
}

// GetLight returns one light, or ErrNotFound.
func (c *Client) GetLight(ctx context.Context, id string) (*Light, error) {
	var lights []Light
	if err := c.get(ctx, "/resource/light/"+id, &lights); err != nil {
		return nil, err
	}
	if len(lights) == 0 {
		return nil, ErrNotFound
	}
	return &lights[0], nil
}

// powerupWrite is the writable part of Powerup. The bridge sets "configured"
// itself and rejects a request that includes it.
type powerupWrite struct {
	Preset  string          `json:"preset"`
	On      *PowerupOn      `json:"on,omitempty"`
	Dimming *PowerupDimming `json:"dimming,omitempty"`
	Color   *PowerupColor   `json:"color,omitempty"`
}

// SetPowerup writes the power-up behaviour of a light. p.Configured is not
// sent. The bridge accepts writes that a bulb later ignores or adjusts, so
// callers should GetLight afterwards and compare.
func (c *Client) SetPowerup(ctx context.Context, id string, p Powerup) error {
	w := powerupWrite{Preset: p.Preset, On: p.On, Dimming: p.Dimming, Color: p.Color}
	body, err := json.Marshal(map[string]powerupWrite{"powerup": w})
	if err != nil {
		return err
	}
	_, err = c.do(ctx, http.MethodPut, "/resource/light/"+id, body)
	return err
}

// wait blocks until the next request slot is free, spacing requests evenly.
func (c *Client) wait(ctx context.Context) error {
	c.mu.Lock()
	now := time.Now()
	slot := c.next
	if slot.Before(now) {
		slot = now
	}
	c.next = slot.Add(c.interval)
	c.mu.Unlock()

	if delay := slot.Sub(now); delay > 0 {
		timer := time.NewTimer(delay)
		defer timer.Stop()
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-timer.C:
		}
	}
	return nil
}

type response struct {
	Errors []struct {
		Description string `json:"description"`
	} `json:"errors"`
	Data json.RawMessage `json:"data"`
}

const maxAttempts = 4

// get fetches a resource list and decodes its "data" array into out.
func (c *Client) get(ctx context.Context, path string, out any) error {
	data, err := c.do(ctx, http.MethodGet, path, nil)
	if err != nil {
		return err
	}
	if err := json.Unmarshal(data, out); err != nil {
		return fmt.Errorf("GET %s: decoding response: %w", path, err)
	}
	return nil
}

// do sends one API call, retrying when the bridge says it is busy, and
// returns the response's "data" field.
func (c *Client) do(ctx context.Context, method, path string, body []byte) (json.RawMessage, error) {
	for attempt := 1; ; attempt++ {
		data, retry, err := c.attempt(ctx, method, path, body)
		if !retry || attempt == maxAttempts {
			return data, err
		}
		backoff := time.Duration(attempt) * 250 * time.Millisecond
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-time.After(backoff):
		}
	}
}

func (c *Client) attempt(ctx context.Context, method, path string, body []byte) (data json.RawMessage, retry bool, err error) {
	if err := c.wait(ctx); err != nil {
		return nil, false, err
	}

	req, err := http.NewRequestWithContext(ctx, method, c.baseURL+path, bytes.NewReader(body))
	if err != nil {
		return nil, false, err
	}
	req.Header.Set("hue-application-key", c.key)
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}

	resp, err := c.http.Do(req)
	if err != nil {
		return nil, false, fmt.Errorf("%s %s: %w", method, path, err)
	}
	defer resp.Body.Close()

	raw, err := io.ReadAll(io.LimitReader(resp.Body, 8<<20))
	if err != nil {
		return nil, false, fmt.Errorf("%s %s: reading response: %w", method, path, err)
	}

	switch resp.StatusCode {
	case http.StatusNotFound:
		return nil, false, ErrNotFound
	case http.StatusTooManyRequests, http.StatusServiceUnavailable:
		return nil, true, fmt.Errorf("%s %s: bridge is busy (HTTP %d)", method, path, resp.StatusCode)
	case http.StatusUnauthorized, http.StatusForbidden:
		return nil, false, fmt.Errorf("%s %s: bridge rejected the application key (HTTP %d)", method, path, resp.StatusCode)
	}

	var parsed response
	if jsonErr := json.Unmarshal(raw, &parsed); jsonErr != nil {
		return nil, false, fmt.Errorf("%s %s: HTTP %d with a body that is not JSON: %w", method, path, resp.StatusCode, jsonErr)
	}
	// The bridge reports problems in "errors", sometimes alongside HTTP 200
	// or 207, so the status code alone is not enough.
	if len(parsed.Errors) > 0 {
		msgs := make([]string, len(parsed.Errors))
		for i, e := range parsed.Errors {
			msgs[i] = e.Description
		}
		return nil, false, fmt.Errorf("%s %s: bridge returned: %s", method, path, strings.Join(msgs, "; "))
	}
	if resp.StatusCode >= 300 {
		return nil, false, fmt.Errorf("%s %s: unexpected HTTP %d", method, path, resp.StatusCode)
	}

	return parsed.Data, false, nil
}
