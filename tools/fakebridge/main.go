// Command fakebridge runs the in-memory fake Hue Bridge used by the tests, so
// the provider can be tried from the terraform CLI without real bulbs.
package main

import (
	"fmt"
	"os"
	"os/signal"

	"github.com/codycodes/terraform-provider-hue/internal/hue"
	"github.com/codycodes/terraform-provider-hue/internal/huetest"
)

func main() {
	b := huetest.NewBridge(
		huetest.FakeLight{ID: "11111111-aaaa-4000-8000-000000000001", Name: "Desk lamp", ColorTemperature: true, Color: true, Room: "Office", Zones: []string{"Upstairs"}},
		huetest.FakeLight{ID: "11111111-aaaa-4000-8000-000000000002", Name: "Hallway", MinDimLevel: 2, ColorTemperature: true, Room: "Hallway", Zones: []string{"Upstairs"}},
		huetest.FakeLight{ID: "11111111-aaaa-4000-8000-000000000003", Name: "Third party bulb", IgnoredPresets: []string{hue.PresetLastOnState}, Room: "Office"},
		huetest.FakeLight{ID: "11111111-aaaa-4000-8000-000000000004", Name: "Old bulb", NoPowerup: true},
	)
	defer b.Close()

	fmt.Println("Fake Hue Bridge is running. In another terminal:")
	fmt.Println()
	fmt.Printf("  export HUE_BRIDGE_ADDRESS=%s\n", b.Address())
	fmt.Printf("  export HUE_APPLICATION_KEY=%s\n", huetest.Key)
	fmt.Println("  export HUE_INSECURE_SKIP_VERIFY=true")
	fmt.Println()
	fmt.Println("Press Ctrl+C to stop. All state is lost on exit.")

	stop := make(chan os.Signal, 1)
	signal.Notify(stop, os.Interrupt)
	<-stop
}
