# Learning Terraform provider development

A companion to this repository for someone writing their first provider. It
explains the ideas, then points at the exact place in this code where each one
shows up. Read it with the source open.

Versions used here: Terraform 1.17, `terraform-plugin-framework` 1.19,
`terraform-plugin-testing` 1.16, Go 1.27.

## 1. What a provider is

A provider is a standalone program. Terraform (often called "core") starts it
as a child process and talks to it over gRPC using the **plugin protocol**.

The split of work is the most useful thing to learn first:

| Terraform core does | The provider does |
|---|---|
| Parses `.tf` files and evaluates expressions | Declares which resources exist and their schemas |
| Builds the dependency graph, runs things in parallel | Validates values |
| Stores and locks state | Calls the real API |
| Computes the diff and shows the plan | Reports what the real world looks like |

A provider never reads `.tf` files and never writes the state file. It answers
questions such as "here is the config and the old state, what would the new
state be?" and "make it so, then tell me the result".

You do not write gRPC code yourself. A Go library does it. There are two:

- **terraform-plugin-framework**: the current one, used here. Use it for
  anything new.
- **terraform-plugin-sdk/v2 (SDKv2)**: the older one. Many big providers and
  most older tutorials use it. If you see `schema.Resource{...}` and
  `d.Get("name")`, that is SDKv2. The concepts transfer, the API does not.

This provider speaks **protocol version 6**, the current version, which needs
Terraform 1.0 or newer.

## 2. Three values for every attribute: config, plan, state

Every resource attribute exists in up to three places:

- **Config**: what the user wrote in HCL.
- **State**: what Terraform recorded after the last apply or refresh.
- **Plan**: what the state is expected to be after this apply.

Each value can also be in one of two special conditions that Go's own types
cannot express:

- **null**: not set at all. `brightness` omitted from config is null, not `0`.
- **unknown**: will have a value, but not until apply. In plan output this is
  `(known after apply)`.

That is why models use `types.String`, `types.Bool`, `types.Float64` instead
of `string`, `bool`, `float64`. See `lightPowerupModel` in
`internal/provider/light_powerup_resource.go`, and note how the code asks
`.IsNull()` and `.IsUnknown()` before using a value. Forgetting about unknown
is the classic first-provider bug: `ValidateConfig` in that file returns early
when `preset` is unknown for exactly this reason.

## 3. What Terraform calls, and when

Each row is a method you can find in `light_powerup_resource.go`.

**`terraform validate`**

| Step | Method |
|---|---|
| Ask for schemas | `Schema` |
| Check the config | attribute `Validators`, then `ValidateConfig` |

**`terraform plan`**

| Step | Method |
|---|---|
| Configure the provider | `hueProvider.Configure` (in `provider.go`), then each resource's `Configure` |
| Refresh each existing resource | `Read` |
| Propose the new state | attribute `PlanModifiers`, then `ModifyPlan` |

**`terraform apply`** repeats the plan, then:

| Planned action | Method |
|---|---|
| create | `Create` |
| update in place | `Update` |
| destroy | `Delete` |
| replace | `Delete` then `Create` |

**`terraform import`** calls `ImportState`, then `Read`.

Two things surprise people:

1. **The provider process is short-lived.** It starts fresh for each command.
   Nothing kept in memory survives, so everything a resource needs later must
   go into state.
2. **`Read` runs constantly.** It is what makes drift detection work. A `Read`
   that returns something slightly different from what `Create` stored
   produces a plan that never settles, known as a "perpetual diff".

## 4. Anatomy of a resource

A framework resource is a Go type with methods. The required ones:

| Method | Job |
|---|---|
| `Metadata` | The type name, here `hue_light_powerup` |
| `Schema` | The attributes |
| `Create`, `Read`, `Update`, `Delete` | The lifecycle |

Extra features come from implementing extra interfaces. The block of
`var _ resource.ResourceWithX = &lightPowerupResource{}` lines at the top of
the file lists the ones in use. Those lines do nothing at runtime. They make
the compiler confirm the type really satisfies each interface.

The body of almost every CRUD method follows one pattern:

```go
var plan lightPowerupModel
resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...) // 1. decode
if resp.Diagnostics.HasError() { return }
// 2. call the API
// 3. copy the API's answer into the model
resp.Diagnostics.Append(resp.State.Set(ctx, &plan)...) // 4. save state
```

`Create` and `Update` read from `req.Plan`. `Read` and `Delete` read from
`req.State`.

### Schema attribute flags

| Flags | Meaning | Example here |
|---|---|---|
| `Required` | User must set it | `light_id`, `preset` |
| `Optional` | User may set it | `on`, `brightness` |
| `Computed` | Provider sets it, user cannot | `effective_brightness` |
| `Optional` + `Computed` | User may set it, otherwise the provider fills it in | not used here |
| `Sensitive` | Hidden in CLI output (still stored in state in plain text) | `application_key` |

### Validators and plan modifiers

- A **validator** rejects bad values before anything is planned:
  `stringvalidator.OneOf(...)` on `preset`, `float64validator.Between(0, 100)`
  on `brightness`. Rules involving more than one attribute go in
  `ValidateConfig`.
- A **plan modifier** changes the plan. `stringplanmodifier.RequiresReplace()`
  on `light_id` says a new value cannot be updated in place. The other one you
  will meet soon is `UseStateForUnknown()`, which stops a computed attribute
  that never changes from showing `(known after apply)` on every update.

## 5. The rule that shapes provider design

After an apply, Terraform compares the state you returned with the plan it
showed the user. For any attribute that had a known planned value, they must
match. If not, the apply fails with:

```
Error: Provider produced inconsistent result after apply
```

This is deliberate. The plan is a promise to the user.

This provider has a real example. A user sets `brightness = 0`, and a bulb
with a minimum dim level stores `2`. Writing `2` into `brightness` breaks the
rule. Writing `0` would hide the truth. The answer is in `apply`:

- `brightness` keeps the planned value, `0`.
- A separate computed attribute, `effective_brightness`, records `2`.
- A warning diagnostic tells the user.

`Read` then has to avoid a perpetual diff. It sees `2` on the bridge and must
decide whether that is "still the clamped result of my `0`" or "someone
changed it". It compares against the stored `effective_brightness`. Trace this
through `TestAccLightPowerup_clampedBrightness` and
`TestAccLightPowerup_drift`: together they pin down both halves.

When an API normalises, rounds, clamps, or reorders your input, this
"configured value plus computed actual value" pattern is one standard answer.

## 6. Resources that are not really created or deleted

Terraform assumes things can be created and destroyed. A bulb's power-on
setting always exists. This is common: settings, defaults, and singleton
configs all look like this. The convention used here:

- `Create` means "start managing it and set it".
- `Delete` means "reset it to the default", and the plan says so
  (see the destroy branch at the top of `ModifyPlan`).

Decide and document this early. It is the main design decision for this kind
of resource.

## 7. Diagnostics, and logging

Providers do not return Go errors to Terraform. They append **diagnostics**,
which are errors or warnings with a summary, a detail, and optionally the
attribute they concern:

```go
resp.Diagnostics.AddAttributeError(path.Root("preset"), "Light did not accept the preset", "…")
```

Attaching the attribute path lets Terraform point at the exact line of HCL.
Write the detail for the user: say what happened and what they can do.

For debugging output use `tflog` (see the `tflog.Debug` call in `apply`).
Never `fmt.Println`: stdout belongs to the plugin protocol. View logs with:

```sh
TF_LOG_PROVIDER=DEBUG terraform apply
```

## 8. Testing

**Unit tests** (`internal/hue/client_test.go`) test the API client as ordinary
Go code.

**Acceptance tests** (`internal/provider/provider_test.go`) are the important
ones. Each runs the real `terraform` binary against your provider through
real plan and apply cycles. They only run when `TF_ACC=1` is set, because for
most providers they create real, billable infrastructure.

A test is a list of steps. Each step applies a config, then asserts:

```go
resource.Test(t, resource.TestCase{
    ProtoV6ProviderFactories: factories,
    Steps: []resource.TestStep{
        {
            Config: `resource "hue_light_powerup" "test" { … }`,
            ConfigPlanChecks:  …, // what the plan intends
            ConfigStateChecks: …, // what ended up in state
        },
        {ResourceName: "hue_light_powerup.test", ImportState: true, ImportStateVerify: true},
    },
})
```

Things the framework does for you without being asked:

- After each apply it plans again and fails if that plan is not empty. This
  catches perpetual diffs.
- After the last step it destroys everything. `CheckDestroy` lets you confirm
  the real thing is gone (here: back on `safety`).

A good minimum for any resource: create, update, import, and one test per
interesting failure.

**Old and new assertion styles.** You will see `Check:
resource.TestCheckResourceAttr(...)` in most existing providers. It compares
everything as strings. The newer `ConfigStateChecks` with `statecheck` and
`knownvalue` is type-aware, and is what this repository mostly uses.

**A limitation found while writing these tests.** The test framework cannot
read back resources that use `for_each` with string keys, and fails with
"for_each is not supported". That is why the data source test uses `count`,
even though `for_each` is what you would write in real configs. The
`for_each` form was verified by hand with the CLI instead.

**Testing without the real API.** This repository uses a fake bridge
(`internal/huetest`). That is unusual. Most providers test against the real
service. A fake is fast and free, but it only proves the provider matches
your *understanding* of the API. Before trusting this provider, run it
against a real bridge.

## 8b. Documentation

The Registry shows one page per resource and data source. Nobody writes the
attribute lists by hand: `tfplugindocs` starts the provider, asks Terraform for
its schema, and fills in every attribute from its `MarkdownDescription`. That
is why the descriptions in `Schema` methods are worth writing well: they are
the reference docs.

You add the parts a schema cannot know:

- **Examples:** `examples/resources/<name>/resource.tf`,
  `examples/data-sources/<name>/data-source.tf`, and optionally
  `examples/provider/provider.tf` and `examples/resources/<name>/import.sh`.
  They are found by file name, with no configuration. This repository writes
  the provider and import snippets into its templates instead, which works
  just as well.
- **Templates (optional):** a `.md.tmpl` in `templates/` replaces the default
  layout for one page. This repository uses one for the provider index and
  one for `hue_light_powerup` to add a "Behaviour" section.

`//go:generate` in `main.go` makes `go generate ./...` (or `make docs`) rerun
it. Commit `docs/`, and regenerate whenever the schema changes; `make
docs-check` catches pages that have fallen out of step.

One design detail shows up here too. `hue_rooms` and `hue_zones` are one Go
type configured twice (`groups_data_source.go`), because the bridge returns
rooms and zones in the same shape. Sharing code between similar data sources
is fine, as long as each still gets its own name and description.

## 9. The development loop

1. `make install` builds the binary into your Go bin directory.
2. `dev_overrides` in `~/.terraformrc` (see the README) makes Terraform use
   that binary and skip `terraform init`.
3. Edit, `make install`, `terraform plan`. Repeat.

To use a debugger, the binary accepts `-debug` (see `main.go`). Start it under
delve, and it prints a `TF_REATTACH_PROVIDERS=...` value. Export that in the
shell where you run `terraform`, and Terraform connects to your already
running, breakpoint-ready process instead of starting its own.

## 10. Newer framework features not used here

Each exists as a package in `terraform-plugin-framework`. None is needed for a
first provider, but the names are worth knowing:

| Feature | What it is for |
|---|---|
| Provider-defined functions (`function`) | Pure functions callable as `provider::hue::name(...)` |
| Ephemeral resources (`ephemeral`) | Values fetched at run time and never written to state, such as short-lived tokens |
| Write-only attributes | Arguments, typically secrets, that are sent to the API but never stored |
| Resource identity (`resource/identityschema`) | A structured ID for a resource, used by import blocks |
| List resources (`list`) | Lets `terraform query` discover existing objects to import |
| Actions (`action`) | One-off operations that are not CRUD, such as "restart" |

Each needs a recent Terraform version. Check the framework documentation for
the minimum before using one.

## 11. Exercises

In rough order of difficulty. Each teaches one concept.

1. **Add a computed `name` attribute** to `hue_light_powerup` holding the
   light's name. Run a plan that changes `preset` and watch `name` show as
   `(known after apply)`. Fix it with `stringplanmodifier.UseStateForUnknown()`.
   *Teaches: computed attributes and plan modifiers.*
2. **Add a `hue_light` data source** that looks up one light by name and
   errors if zero or several match, replacing the `one([for ...])` pattern.
   *Teaches: data sources with arguments.*
3. **Add `color_temperature_mirek`** for the `custom` preset (now done: see
   `planColor` in the resource for one way to do it). The body is
   `"color": {"mode": "color_temperature", "color_temperature": {"mirek": 366}}`.
   Extend the fake bridge first, write a failing acceptance test, then the
   code. *Teaches: the full change workflow.*
4. **Change an attribute's type and write a state upgrader**
   (`ResourceWithUpgradeState`). *Teaches: schema versioning.*
5. **Run it against your real bridge**, starting with one light. Check whether
   real bulbs clamp or ignore values the way the fake assumes.
6. **Publish it.** The Registry needs the code in its own repository named
   `terraform-provider-hue`, documentation generated by `tfplugindocs`, and
   GPG-signed releases built by GoReleaser. HashiCorp's
   `terraform-provider-scaffolding-framework` template repository has the
   release workflow ready to copy.

## 12. Where to read more

- HashiCorp's Plugin Framework documentation and its "Custom Framework
  Providers" tutorial on developer.hashicorp.com.
- `hashicorp/terraform-provider-scaffolding-framework` on GitHub: the official
  starting template.
- The source of a small, well-kept framework provider. Reading
  `hashicorp/terraform-provider-random` or `hashicorp/terraform-provider-tls`
  end to end is time well spent.

## Glossary

| Term | Meaning |
|---|---|
| Core | The `terraform` CLI itself |
| Plugin protocol | The gRPC contract between core and providers |
| Schema | The declared attributes of a provider, resource, or data source |
| Drift | A difference between state and reality, caused outside Terraform |
| Perpetual diff | A plan that keeps proposing the same change after every apply |
| Diagnostics | Errors and warnings returned to the user |
| Acceptance test | A test that runs real Terraform against the provider |
| `dev_overrides` | CLI setting that makes Terraform use a locally built provider |
