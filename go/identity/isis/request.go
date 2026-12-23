package isis

import (
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"strings"
)

const (
	assertionHeader      = "X-Isis-Assertion"
	eventStreamMediaType = "text/event-stream"
)

func fromTrustedPeer(request *http.Request, trusted []netip.Prefix) bool {
	host, _, err := net.SplitHostPort(request.RemoteAddr)
	if err != nil {
		host = request.RemoteAddr
	}
	address, err := netip.ParseAddr(host)
	if err != nil {
		return false
	}
	address = address.Unmap()
	for _, prefix := range trusted {
		if prefix.Contains(address) {
			return true
		}
	}
	return false
}

func canonicalOrigin(raw string) string {
	location, err := url.Parse(strings.TrimRight(raw, "/"))
	if err != nil || location.Scheme == "" || location.Host == "" {
		return strings.TrimRight(raw, "/")
	}
	scheme := strings.ToLower(location.Scheme)
	host := strings.ToLower(location.Hostname())
	port := location.Port()
	if (scheme == "https" && port == "443") || (scheme == "http" && port == "80") {
		port = ""
	}
	if port != "" {
		host = net.JoinHostPort(host, port)
	} else if strings.Contains(host, ":") {
		host = "[" + host + "]"
	}
	return scheme + "://" + host
}

func isWebSocketUpgrade(request *http.Request) bool {
	return request.Method == http.MethodGet &&
		strings.EqualFold(request.Header.Get("Upgrade"), "websocket") &&
		headerHasToken(request.Header, "Connection", "upgrade")
}

func acceptsEventStream(request *http.Request) bool {
	for _, value := range request.Header.Values("Accept") {
		for _, part := range strings.Split(value, ",") {
			mediaType, _, _ := strings.Cut(part, ";")
			if strings.EqualFold(strings.TrimSpace(mediaType), eventStreamMediaType) {
				return true
			}
		}
	}
	return false
}

func headerHasToken(header http.Header, name string, token string) bool {
	for _, value := range header.Values(name) {
		for _, part := range strings.Split(value, ",") {
			if strings.EqualFold(strings.TrimSpace(part), token) {
				return true
			}
		}
	}
	return false
}

func presentedScheme(request *http.Request) string {
	scheme, _, _ := strings.Cut(request.Header.Get("Authorization"), " ")
	if strings.EqualFold(scheme, "DPoP") {
		return "DPoP"
	}
	return "Bearer"
}
