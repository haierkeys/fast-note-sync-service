package app

import (
	"strings"

	"golang.org/x/mod/semver"
)

const (
	// CurrentSyncProtocolVersion is the highest WebSocket sync protocol version advertised by this server.
	CurrentSyncProtocolVersion = 3
	// WSCloseCodeUpgradeRequired is the custom WebSocket close code (4426, mirroring HTTP 426)
	// sent to pv>=3 clients when rejected by the minimum client/protocol version gate.
	WSCloseCodeUpgradeRequired = 4426
	// WSCloseReasonVersionTooOld is the close reason sent alongside WSCloseCodeUpgradeRequired.
	WSCloseReasonVersionTooOld = "ClientVersionTooOld"
)

// SyncProtocolPolicy exposes server-configured vNext sync capabilities and client version gates.
type SyncProtocolPolicy struct {
	NoteCommitEnabled     bool
	ResourceCommitEnabled bool
	RequireNoteCommit     bool
	RequireResourceCommit bool
	MinClientVersion      string
	MinProtocolVersion    int
}

// SyncProtocolProvider is an optional interface implemented by AppContainer to supply vNext policy.
type SyncProtocolProvider interface {
	SyncProtocolPolicy() SyncProtocolPolicy
}

// VersionGateError is the structured error payload returned when a client fails
// the server's minimum client version or minimum protocol version gate.
type VersionGateError struct {
	Reason                string `json:"reason"`
	MinClientVersion      string `json:"minClientVersion,omitempty"`
	MinProtocolVersion    int    `json:"minProtocolVersion,omitempty"`
	ClientVersion         string `json:"clientVersion,omitempty"`
	ClientProtocolVersion int    `json:"clientProtocolVersion"`
	ServerVersion         string `json:"serverVersion,omitempty"`
	UpgradeRequired       bool   `json:"upgradeRequired"`
}

func normalizeSemver(v string) string {
	v = strings.TrimSpace(v)
	if v == "" {
		return ""
	}
	if !strings.HasPrefix(v, "v") && !strings.HasPrefix(v, "V") {
		v = "v" + v
	} else if strings.HasPrefix(v, "V") {
		v = "v" + v[1:]
	}
	if !semver.IsValid(v) {
		return ""
	}
	return v
}

// CheckVersionGate validates whether a WebSocket client meets the server's minimum protocol
// and plugin version requirements. When requireClientVersion is false (during initial WS
// Authorization when clientVersion may only be supplied later in ClientInfo), an empty
// clientVersion defers the semver check until ClientInfo / message interception.
func CheckVersionGate(policy SyncProtocolPolicy, serverVersion, clientType, clientVersion string, protoVersion int, requireClientVersion bool) *VersionGateError {
	if policy.MinProtocolVersion > 0 && protoVersion < policy.MinProtocolVersion {
		return &VersionGateError{
			Reason:                "PROTOCOL_VERSION_TOO_OLD",
			MinClientVersion:      strings.TrimSpace(policy.MinClientVersion),
			MinProtocolVersion:    policy.MinProtocolVersion,
			ClientVersion:         strings.TrimSpace(clientVersion),
			ClientProtocolVersion: protoVersion,
			ServerVersion:         strings.TrimSpace(serverVersion),
			UpgradeRequired:       true,
		}
	}
	minVer := normalizeSemver(policy.MinClientVersion)
	if minVer == "" {
		return nil
	}
	// WebGUI browser sessions are served directly by this server binary and are not Obsidian plugin builds.
	if strings.EqualFold(strings.TrimSpace(clientType), "web") {
		return nil
	}
	trimmedClient := strings.TrimSpace(clientVersion)
	if trimmedClient == "" {
		if !requireClientVersion {
			return nil
		}
		return &VersionGateError{
			Reason:                "CLIENT_VERSION_TOO_OLD",
			MinClientVersion:      strings.TrimPrefix(minVer, "v"),
			MinProtocolVersion:    policy.MinProtocolVersion,
			ClientVersion:         "",
			ClientProtocolVersion: protoVersion,
			ServerVersion:         strings.TrimSpace(serverVersion),
			UpgradeRequired:       true,
		}
	}
	clientSemver := normalizeSemver(trimmedClient)
	if clientSemver == "" || semver.Compare(clientSemver, minVer) < 0 {
		return &VersionGateError{
			Reason:                "CLIENT_VERSION_TOO_OLD",
			MinClientVersion:      strings.TrimPrefix(minVer, "v"),
			MinProtocolVersion:    policy.MinProtocolVersion,
			ClientVersion:         trimmedClient,
			ClientProtocolVersion: protoVersion,
			ServerVersion:         strings.TrimSpace(serverVersion),
			UpgradeRequired:       true,
		}
	}
	return nil
}

// BuildAuthCapabilities returns the vNext capability advertisement merged into Authorization ACK data.
func BuildAuthCapabilities(policy SyncProtocolPolicy) map[string]any {
	commitEnabled := policy.NoteCommitEnabled || policy.ResourceCommitEnabled
	commitBlock := map[string]any{
		"enabled":               commitEnabled,
		"version":               1,
		"note":                  policy.NoteCommitEnabled,
		"resource":              policy.ResourceCommitEnabled,
		"requireNoteCommit":     policy.RequireNoteCommit,
		"requireResourceCommit": policy.RequireResourceCommit,
		"tombstoneRevision":     true,
		"revisionFormat":        "sha256:lastTime:mtime:bytes",
	}
	caps := map[string]any{
		"protocolVersion":  CurrentSyncProtocolVersion,
		"clientOpId":       true,
		"conflictSnapshot": true,
		"resourceHeads":    true,
		"commitProtocol":   commitBlock,
	}
	if v := strings.TrimSpace(policy.MinClientVersion); v != "" {
		caps["minClientVersion"] = strings.TrimPrefix(v, "v")
	}
	if policy.MinProtocolVersion > 0 {
		caps["minProtocolVersion"] = policy.MinProtocolVersion
	}
	return caps
}

func (w *WebsocketServer) protocolPolicy() SyncProtocolPolicy {
	if provider, ok := w.app.(SyncProtocolProvider); ok {
		return provider.SyncProtocolPolicy()
	}
	return SyncProtocolPolicy{}
}
