package server

import (
	"encoding/json"
	"errors"
	"sync"

	"github.com/nlink-jp/mcp"
	"github.com/nlink-jp/mcp/internal/jsonw"
)

// Info is what the protocol's own answers carry (design §3.3).
type Info struct {
	Server       mcp.Implementation
	Instructions string
	Capabilities json.RawMessage // nil means {"tools":{}}
	TTLMillis    int64           // 0 means 300000; negative is an error
	CacheScope   string          // "" means "private"; only "public" or "private"
}

const (
	defaultTTLMillis  = 300000
	defaultCacheScope = "private"
)

func (i Info) normalized() (Info, error) {
	if i.TTLMillis < 0 {
		return i, errors.New("server: TTLMillis must not be negative")
	}
	if i.TTLMillis == 0 {
		i.TTLMillis = defaultTTLMillis
	}
	switch i.CacheScope {
	case "":
		i.CacheScope = defaultCacheScope
	case "public", "private":
	default:
		return i, errors.New(`server: CacheScope must be "public" or "private"`)
	}
	if i.Capabilities == nil {
		i.Capabilities = json.RawMessage(`{"tools":{}}`)
	} else if !isObject(i.Capabilities) || !json.Valid(i.Capabilities) {
		return i, errors.New("server: Capabilities must be a JSON object")
	}
	return i, nil
}

// Frontend is the era-selection state machine of design §3.3. It remembers
// whether this process received initialize and which legacy version was
// negotiated. It is safe for concurrent use.
type Frontend struct {
	mu            sync.Mutex
	info          Info
	initialized   bool
	legacyVersion string
}

// NewFrontend returns a Frontend answering with info.
func NewFrontend(info Info) (*Frontend, error) {
	n, err := info.normalized()
	if err != nil {
		return nil, err
	}
	return &Frontend{info: n}, nil
}

// SetInfo replaces the info used from the next answer on — for a relay that
// learns it only after opening its upstream.
func (f *Frontend) SetInfo(info Info) error {
	n, err := info.normalized()
	if err != nil {
		return err
	}
	f.mu.Lock()
	f.info = n
	f.mu.Unlock()
	return nil
}

// Info returns the current, normalized info.
func (f *Frontend) currentInfo() Info {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.info
}

// Initialized reports whether initialize was received, and the legacy version
// negotiated by the latest one.
func (f *Frontend) Initialized() (bool, string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.initialized, f.legacyVersion
}

// Route handles an inspected line (design §3.3). A non-nil reply is to be
// written. With mine true, the caller handles the message using out, whose
// Version holds the checked modern version or the negotiated legacy version.
func (f *Frontend) Route(in Incoming) (out Incoming, reply []byte, mine bool) {
	switch in.Kind {
	case KindInvalid: // 1
		return in, ErrorReply(in.ID, in.Problem), false
	case KindResponse: // 2: this server sends no requests
		return in, nil, false
	case KindNotification: // 3
		if in.Method == "notifications/cancelled" {
			return in, nil, true
		}
		return in, nil, false
	}

	// Requests.
	if in.Method == "initialize" { // 4
		return in, f.initialize(in), false
	}
	if in.Modern { // 5
		return f.routeModern(in)
	}
	return f.routeLegacy(in) // 6
}

func (f *Frontend) initialize(in Incoming) []byte {
	version := mcp.VersionLegacy2025_11_25
	if in.Params != nil {
		var p struct {
			ProtocolVersion json.RawMessage `json:"protocolVersion"`
		}
		if json.Unmarshal(in.Params, &p) == nil {
			var requested string
			if json.Unmarshal(p.ProtocolVersion, &requested) == nil {
				for _, v := range mcp.LegacyVersions() {
					if v == requested {
						version = v
					}
				}
			}
		}
	}
	f.mu.Lock()
	f.initialized = true
	f.legacyVersion = version
	info := f.info
	f.mu.Unlock()

	res, _ := jsonw.Marshal(struct {
		ProtocolVersion string             `json:"protocolVersion"`
		Capabilities    json.RawMessage    `json:"capabilities"`
		ServerInfo      mcp.Implementation `json:"serverInfo"`
		Instructions    string             `json:"instructions,omitempty"`
	}{version, info.Capabilities, info.Server, info.Instructions})
	return resultReply(in.ID, res)
}

func (f *Frontend) routeModern(in Incoming) (Incoming, []byte, bool) {
	rawVersion, ok := in.Meta[mcp.MetaProtocolVersion]
	var version string
	if !ok || json.Unmarshal(rawVersion, &version) != nil { // 5.1
		return in, ErrorReply(in.ID, problem(mcp.CodeInvalidParams, "missing or invalid "+mcp.MetaProtocolVersion)), false
	}
	if !supportedModern(version) { // 5.2
		data, _ := jsonw.Marshal(struct {
			Supported []string `json:"supported"`
			Requested string   `json:"requested"`
		}{mcp.ModernVersions(), clip(version)})
		return in, ErrorReply(in.ID, &mcp.Error{Code: mcp.CodeUnsupportedProtocolVersion, Message: "Unsupported protocol version", Data: data}), false
	}
	if caps, ok := in.Meta[mcp.MetaClientCapabilities]; !ok || !isObject(caps) { // 5.3
		return in, ErrorReply(in.ID, problem(mcp.CodeInvalidParams, "missing or invalid "+mcp.MetaClientCapabilities)), false
	}
	if ci, ok := in.Meta[mcp.MetaClientInfo]; ok && !isObject(ci) { // 5.4
		return in, ErrorReply(in.ID, problem(mcp.CodeInvalidParams, "invalid "+mcp.MetaClientInfo)), false
	}
	switch in.Method {
	case "server/discover": // 5.5
		return in, f.discover(in), false
	case "ping": // 5.6: removed in 2026-07-28
		return in, ErrorReply(in.ID, problem(mcp.CodeMethodNotFound, "method not found: ping")), false
	}
	in.Version = version
	return in, nil, true // 5.7
}

func supportedModern(v string) bool {
	for _, m := range mcp.ModernVersions() {
		if m == v {
			return true
		}
	}
	return false
}

func (f *Frontend) discover(in Incoming) []byte {
	info := f.currentInfo()
	res, _ := jsonw.Marshal(struct {
		ResultType        string                     `json:"resultType"`
		SupportedVersions []string                   `json:"supportedVersions"`
		Capabilities      json.RawMessage            `json:"capabilities"`
		Instructions      string                     `json:"instructions,omitempty"`
		TTLMs             int64                      `json:"ttlMs"`
		CacheScope        string                     `json:"cacheScope"`
		Meta              map[string]json.RawMessage `json:"_meta"`
	}{"complete", mcp.ModernVersions(), info.Capabilities, info.Instructions, info.TTLMillis, info.CacheScope, serverInfoMeta(info)})
	return resultReply(in.ID, res)
}

func serverInfoMeta(info Info) map[string]json.RawMessage {
	si, _ := jsonw.Marshal(info.Server)
	return map[string]json.RawMessage{mcp.MetaServerInfo: si}
}

func (f *Frontend) routeLegacy(in Incoming) (Incoming, []byte, bool) {
	switch in.Method {
	case "ping": // 6.1
		return in, resultReply(in.ID, json.RawMessage(`{}`)), false
	case "server/discover": // 6.2
		return in, ErrorReply(in.ID, problem(mcp.CodeInvalidParams, "server/discover requires "+mcp.MetaProtocolVersion+" in _meta")), false
	}
	initialized, version := f.Initialized()
	if !initialized { // 6.3
		return in, ErrorReply(in.ID, problem(mcp.CodeInvalidParams, "no initialize received and no "+mcp.MetaProtocolVersion+" in _meta")), false
	}
	in.Version = version
	return in, nil, true // 6.4
}

// ShapeResult puts a result the caller built into the shape of the request's
// era (design §3.4). For modern it adds resultType "complete" and
// _meta.serverInfo; for legacy it returns result unchanged. result must be a
// JSON object without resultType.
func ShapeResult(in Incoming, info Info, result json.RawMessage) ([]byte, error) {
	if !isObject(result) {
		return nil, errors.New("server: a result must be a JSON object")
	}
	var obj map[string]json.RawMessage
	if err := json.Unmarshal(result, &obj); err != nil {
		return nil, err
	}
	if !in.Modern {
		return compact(result), nil
	}
	if _, ok := obj["resultType"]; ok {
		return nil, errors.New("server: the result already has resultType")
	}
	obj["resultType"] = json.RawMessage(`"complete"`)
	meta := map[string]json.RawMessage{}
	if raw, ok := obj["_meta"]; ok {
		if !isObject(raw) || json.Unmarshal(raw, &meta) != nil {
			return nil, errors.New("server: the result's _meta must be an object")
		}
	}
	si, err := jsonw.Marshal(info.Server)
	if err != nil {
		return nil, err
	}
	meta[mcp.MetaServerInfo] = si
	m, err := jsonw.Marshal(meta)
	if err != nil {
		return nil, err
	}
	obj["_meta"] = m
	return jsonw.Marshal(obj)
}
