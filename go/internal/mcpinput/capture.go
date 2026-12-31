// Package mcpinput preserves provenance for public fixed-tool errors.
package mcpinput

import (
	"context"
	"reflect"
	"sync"
)

// Detail is the public part of a typed application error.
type Detail struct {
	Code    string
	Field   string
	Reason  string
	Message string
	Path    []any
}

// Capture records the only typed public error presented during one request.
type Capture struct {
	codes     map[string]string
	mutex     sync.Mutex
	detail    Detail
	recorded  bool
	ambiguous bool
}

type captureKey struct{}

// Start attaches a fresh error capture to an opted-in fixed read.
func Start(ctx context.Context, codes map[string]string) (context.Context, *Capture) {
	capture := &Capture{codes: codes}
	return context.WithValue(ctx, captureKey{}, capture), capture
}

// Record registers a typed public error if the request has an active capture.
func Record(ctx context.Context, detail Detail) {
	if ctx == nil {
		return
	}
	capture, _ := ctx.Value(captureKey{}).(*Capture)
	if capture == nil || capture.codes[detail.Code] == "" && (detail.Code != "BAD_USER_INPUT" || detail.Field == "" || detail.Reason == "") {
		return
	}
	capture.mutex.Lock()
	defer capture.mutex.Unlock()
	if capture.recorded {
		capture.ambiguous = true
		return
	}
	detail.Path = append([]any(nil), detail.Path...)
	capture.detail, capture.recorded = detail, true
}

// Matches reports whether exactly one recorded failure matches the response.
func (capture *Capture) Matches(detail Detail) bool {
	if capture == nil {
		return false
	}
	capture.mutex.Lock()
	defer capture.mutex.Unlock()
	return capture.recorded && !capture.ambiguous && reflect.DeepEqual(capture.detail, detail)
}
