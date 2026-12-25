package isis

import (
	"net/http"
	"strings"
)

const (
	assertionHeader      = "X-Isis-Assertion"
	eventStreamMediaType = "text/event-stream"
)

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
