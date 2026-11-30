# Architecture

SnapRef is a local-first browser automation engine. It does not host browsers
and it does not search for a personal Chrome installation.

## Packages

| Package | Responsibility |
| --- | --- |
| `browser` | Sessions, CDP transport, snapshots, revision-bound refs, actionability, managed runtimes, recordings, telemetry |
| `contract` | Closed operation, permission, and result registry |
| `script` | YAML, JSON, and Starlark plans against an open session |
| `mcp` | Policy-gated MCP stdio server |
| `productshot` | Shot and record packs |
| `processtree` | Vendored MIT subprocess-tree cancellation used by release and benchmark tools |
| `cmd/snapref` | Standalone CLI, live self-test, and checkout demo receipts |
| `cmd/snapref-release` | Reproducible local archive builder |
| `cmd/snapref-benchmark` | Diagnostic runtime comparison |

## Authority boundaries

Named CLI sessions are isolated profiles under `SNAPREF_HOME` (default
`~/.snapref/browser`). Headless managed runtimes are the default. `auto` uses
only verified managed runtimes or an explicit external path (`SNAPREF_CHROME`,
`LaunchOptions.Chrome` or `OpenOptions.ChromePath`).

Snapshot refs are revision-bound. A later snapshot invalidates prior refs.
Actuation rechecks the live fingerprint and fails closed on drift. A bounded
one-second retry requires the same page URL, snapshot mapping, selector, root
context, and fingerprint during a UI transition. Navigation invalidates the
ref. The retry cannot relocate a target.

Select actuation uses the visible option label. It requires one enabled match,
uses the native selected-index setter, and emits `input` and `change`. The
option label is not retained in CLI, MCP, or command telemetry.

MCP drive, host-read, host-write, and origin grants are independent. A grant
for one authority does not imply another.

## Host adapters

Host adapters may wrap this module. They are not part of the SnapRef release
archive. Private product handoffs stay in the host.

## Process lifecycle

`processtree` is vendored at reviewed `v0.1.0-rc.1`. Release and benchmark
commands use it so a cancelled `go build` or comparison child cannot leak
descendants. SnapRef does not depend on a sibling Go module.

A session viewport (`RemoteSetDeviceEmulation`) is held by one detached
holder process per session. The browser keeps a device override only while
the DevTools connection that set it is open, and closing that connection
clears it for the page. The holder keeps one page connection open with the
override applied, and other connections skip their own apply while it
serves the current spec. It exits when the viewport is cleared, the session
closes or is replaced, or the browser exits. A host registers
`EmulationHolderLauncher` (usually `DetachedHolderLauncher`) and routes the
hidden `__hold-viewport` subcommand to `RunHoldViewport`. Without a launcher,
each connection re-applies the override for its own lifetime only.

The spec's optional colour scheme (`prefers-color-scheme` light or dark) and
reduced motion (`prefers-reduced-motion` reduce or no-preference) are part of
the same override and the same holder. One `Emulation.setEmulatedMedia` call
carries both, because each call replaces the page's whole feature list. The
holder checks the page's media match as well as its size, so a client that
sets and drops its own media override is repaired like a size change. A
one-shot capture size keeps the session's scheme and reduced motion unless it
names its own. Stateless launches take `LaunchOptions.ColorScheme` and
`LaunchOptions.ReducedMotion` and set them before the page loads.

Every eval path awaits a returned Promise and returns the value by value.
A full-page capture scrolls the page to the top first, so sticky and fixed
elements render where they belong, and then restores the scroll position.
