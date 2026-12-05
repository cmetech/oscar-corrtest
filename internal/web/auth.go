package web

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"net"
	"net/http"
	"strings"
)

// SecurityMode is the explicit remote-serving authentication boundary.
type SecurityMode string

const (
	SecurityNone         SecurityMode = ""
	SecurityBearer       SecurityMode = "bearer"
	SecurityTrustedProxy SecurityMode = "trusted-proxy"
)

// Security contains resolved process-memory authentication material. It is never persisted.
type Security struct {
	Mode           SecurityMode
	BearerToken    []byte
	SecureCookies  bool
	ProxyHeader    string
	ProxyValue     string
	TrustedProxies []*net.IPNet
}

func (security Security) validate() error {
	switch security.Mode {
	case SecurityNone:
		return nil
	case SecurityBearer:
		if len(security.BearerToken) < 16 {
			return fmt.Errorf("bearer credential must contain at least 16 bytes")
		}
		if !security.SecureCookies {
			return fmt.Errorf("bearer mode requires TLS-secure session cookies")
		}
	case SecurityTrustedProxy:
		if security.ProxyHeader == "" || http.CanonicalHeaderKey(security.ProxyHeader) != security.ProxyHeader || security.ProxyValue == "" || len(security.TrustedProxies) == 0 {
			return fmt.Errorf("trusted-proxy mode requires a canonical identity header, exact value, and trusted proxy networks")
		}
	default:
		return fmt.Errorf("unknown remote security mode %q", security.Mode)
	}
	return nil
}

// authHandler gates every route. Bearer mode accepts only the Authorization header:
// it serves machine clients (campaign worker, CLI); the browser UI runs without bearer mode.
type authHandler struct {
	next     http.Handler
	security Security
}

func newAuthHandler(next http.Handler, security Security) *authHandler {
	return &authHandler{next: next, security: security}
}

func (handler *authHandler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if handler.authorized(r) {
		if handler.security.Mode == SecurityBearer {
			r = r.WithContext(context.WithValue(r.Context(), bearerIdentityKey{}, bearerIdentity(handler.security.BearerToken)))
		}
		handler.next.ServeHTTP(w, r)
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("WWW-Authenticate", `Bearer realm="oscar-corrtest"`)
	http.Error(w, "authentication required", http.StatusUnauthorized)
}

type bearerIdentityKey struct{}

// bearerIdentity is "bearer:" plus the first 8 hex characters of SHA-256(token). The token is never stored.
func bearerIdentity(token []byte) string {
	sum := sha256.Sum256(token)
	return "bearer:" + hex.EncodeToString(sum[:])[:8]
}

// requestBearerIdentity returns the identity set when the request carried a valid Authorization header.
func requestBearerIdentity(r *http.Request) (string, bool) {
	id, ok := r.Context().Value(bearerIdentityKey{}).(string)
	return id, ok
}

func (handler *authHandler) headerAuthorized(r *http.Request) bool {
	value := r.Header.Get("Authorization")
	return strings.HasPrefix(value, "Bearer ") && secureEqual([]byte(strings.TrimPrefix(value, "Bearer ")), handler.security.BearerToken)
}

func (handler *authHandler) authorized(r *http.Request) bool {
	switch handler.security.Mode {
	case SecurityNone:
		return true
	case SecurityBearer:
		return handler.headerAuthorized(r)
	case SecurityTrustedProxy:
		host, _, err := net.SplitHostPort(r.RemoteAddr)
		if err != nil {
			return false
		}
		ip := net.ParseIP(host)
		trusted := false
		for _, network := range handler.security.TrustedProxies {
			if network.Contains(ip) {
				trusted = true
				break
			}
		}
		return trusted && secureEqual([]byte(r.Header.Get(handler.security.ProxyHeader)), []byte(handler.security.ProxyValue))
	default:
		return false
	}
}

func secureEqual(left, right []byte) bool {
	leftHash, rightHash := sha256.Sum256(left), sha256.Sum256(right)
	return hmac.Equal(leftHash[:], rightHash[:])
}
