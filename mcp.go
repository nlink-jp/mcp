package mcp

// Protocol versions this layer speaks (design §2, ADR-030 §3).
const (
	VersionModern2026_07_28 = "2026-07-28"
	VersionLegacy2025_11_25 = "2025-11-25"
	VersionLegacy2025_06_18 = "2025-06-18"
	VersionLegacy2024_11_05 = "2024-11-05"
)

// ModernVersions returns the modern versions this layer speaks, newest first.
// It returns a new slice on every call, so no caller can change the list.
func ModernVersions() []string {
	return []string{VersionModern2026_07_28}
}

// LegacyVersions returns the legacy (initialize-based) versions this layer
// speaks, newest first. 2025-03-26 is deliberately absent: it requires
// accepting JSON-RPC batches, which this layer does not do. A new slice is
// returned on every call.
func LegacyVersions() []string {
	return []string{VersionLegacy2025_11_25, VersionLegacy2025_06_18, VersionLegacy2024_11_05}
}

// Era is how a peer speaks: legacy opens with an initialize handshake, modern
// carries version and capabilities in each request's _meta.
type Era int

const (
	EraLegacy Era = iota
	EraModern
)

func (e Era) String() string {
	switch e {
	case EraLegacy:
		return "legacy"
	case EraModern:
		return "modern"
	}
	return "unknown"
}

// Reserved _meta keys (spec 2026-07-28, basic §_meta).
const (
	MetaProtocolVersion    = "io.modelcontextprotocol/protocolVersion"
	MetaClientCapabilities = "io.modelcontextprotocol/clientCapabilities"
	MetaClientInfo         = "io.modelcontextprotocol/clientInfo"
	MetaLogLevel           = "io.modelcontextprotocol/logLevel"
	MetaServerInfo         = "io.modelcontextprotocol/serverInfo"
)

// Implementation names a client or a server and its version.
type Implementation struct {
	Name    string `json:"name"`
	Version string `json:"version"`
}
