// Package authz decides token issuance and MediaMTX connect hooks.
package authz

import (
	"crypto/sha256"
	"crypto/x509"
	"encoding/hex"
	"errors"
	"regexp"

	"mavlink-device-video-service/internal/policy"
	"mavlink-device-video-service/internal/token"
)

const (
	ActionPublish = "publish"
	ActionRead    = "read"
	ProtoSRT      = "srt"
	ProtoWebRTC   = "webrtc"
)

var (
	ErrNoPolicy  = errors.New("policy_not_loaded")
	ErrBadPath   = errors.New("bad_path")
	ErrBadAction = errors.New("bad_action")
	ErrUnknown   = errors.New("unknown_fingerprint")
	ErrRole      = errors.New("role_action")
	ErrOwner     = errors.New("path_owner")
	ErrGrant     = errors.New("no_grant")
	ErrProtocol  = errors.New("protocol_action")
)

// streamPath is the only path video-control will authorize.
var streamPath = regexp.MustCompile(`^dm/([A-Za-z0-9_-]{1,64})/cam[0-9]{1,2}$`)

// DMLinkID returns the endpoint id embedded in a stream path.
func DMLinkID(path string) (string, bool) {
	m := streamPath.FindStringSubmatch(path)
	if m == nil {
		return "", false
	}
	return m[1], true
}

// DecideToken applies the issuance rules. allow is false for every failure.
// reason is for logs; HTTP maps some reasons to 400 or 503.
func DecideToken(fp, action, path string, view *policy.View) (endpointID, role string, reason error, allow bool) {
	if view == nil {
		return "", "", ErrNoPolicy, false
	}
	dmID, ok := DMLinkID(path)
	if !ok {
		return "", "", ErrBadPath, false
	}
	if action != ActionPublish && action != ActionRead {
		return "", "", ErrBadAction, false
	}
	endpointID, role, ok = view.LookupByFingerprint(fp)
	if !ok {
		return "", "", ErrUnknown, false
	}
	switch role {
	case policy.RoleDMLink:
		if action != ActionPublish {
			return endpointID, role, ErrRole, false
		}
		if dmID != endpointID {
			return endpointID, role, ErrOwner, false
		}
		return endpointID, role, nil, true
	case policy.RoleGCS:
		if action != ActionRead {
			return endpointID, role, ErrRole, false
		}
		if !view.HasGrant(endpointID, dmID) {
			return endpointID, role, ErrGrant, false
		}
		return endpointID, role, nil, true
	default:
		return endpointID, role, ErrRole, false
	}
}

// SessionAllowed re-checks a live session against the current snapshot.
func SessionAllowed(fp, endpointID, role, action, path string, view *policy.View) bool {
	if view == nil || fp == "" || endpointID == "" {
		return false
	}
	id, gotRole, reason, allow := DecideToken(fp, action, path, view)
	return allow && reason == nil && id == endpointID && gotRole == role
}

// MediaMTXRequest is the JSON body MediaMTX 1.21.4 posts to an HTTP auth hook.
type MediaMTXRequest struct {
	User      string `json:"user"`
	Password  string `json:"password"`
	Token     string `json:"token"`
	IP        string `json:"ip"`
	Action    string `json:"action"`
	Path      string `json:"path"`
	Protocol  string `json:"protocol"`
	ID        string `json:"id"`
	Query     string `json:"query"`
	UserAgent string `json:"userAgent"`
}

// DecideMediaMTX allows only SRT publish or WebRTC read with a matching token.
// The secret is req.Token when set, otherwise req.Password (SRT streamid).
func DecideMediaMTX(req MediaMTXRequest, tokens *token.Store) (token.Record, error) {
	if tokens == nil {
		return token.Record{}, ErrNoPolicy
	}
	var action string
	switch {
	case req.Protocol == ProtoSRT && req.Action == ActionPublish:
		action = ActionPublish
	case req.Protocol == ProtoWebRTC && req.Action == ActionRead:
		action = ActionRead
	default:
		return token.Record{}, ErrProtocol
	}
	secret := req.Token
	if secret == "" {
		secret = req.Password
	}
	return tokens.Check(action, req.Path, secret)
}

// Fingerprint identifies a client certificate the way the Router and Management
// do: lowercase hex SHA-256 of the DER certificate, no colons. The policy
// snapshot carries the same value for every endpoint.
func Fingerprint(cert *x509.Certificate) string {
	sum := sha256.Sum256(cert.Raw)
	return hex.EncodeToString(sum[:])
}
