package graphql

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"maps"
	"math"
	"slices"
)

const maxMCPPageCursor = 4096

// MCPPage describes the selected public fields used for a fixed read tool's cursor.
type MCPPage struct {
	Root, Key        string
	Fields           []MCPPageField
	Default, Maximum uint32
}

// MCPPageField maps a selected response key to its corresponding selector field.
type MCPPageField struct {
	Output, Input string
}

type mcpPageCursor struct {
	Version int            `json:"v"`
	Tool    string         `json:"tool"`
	Values  map[string]any `json:"values"`
}

func cloneMCPPage(page *MCPPage) (*MCPPage, error) {
	if page == nil {
		return nil, nil
	}
	if page.Root == "" || page.Default == 0 || page.Default > page.Maximum || page.Maximum >= math.MaxInt32 ||
		len(page.Fields) == 0 || page.Key == "" && len(page.Fields) != 1 {
		return nil, fmt.Errorf("invalid MCP pagination configuration")
	}
	inputs, outputs := map[string]bool{}, map[string]bool{}
	for _, field := range page.Fields {
		if field.Output == "" || field.Input == "" || inputs[field.Input] || outputs[field.Output] {
			return nil, fmt.Errorf("MCP pagination requires distinct selector fields")
		}
		inputs[field.Input], outputs[field.Output] = true, true
	}
	owned := *page
	owned.Fields = slices.Clone(page.Fields)
	return &owned, nil
}

func (page *MCPPage) arguments(tool string, input map[string]any) (map[string]any, int, error) {
	count := int(page.Default)
	if value, ok := input["take"]; ok {
		var err error
		count, err = mcpPageTake(value, int(page.Maximum))
		if err != nil {
			return nil, 0, err
		}
	}
	if _, found := input["skip"]; found {
		return nil, 0, fmt.Errorf("skip is unavailable for MCP pagination")
	}
	args := make(map[string]any, len(input)+2)
	maps.Copy(args, input)
	args["take"], args["skip"] = count+1, 0
	if value := input["cursor"]; value != nil {
		cursor, ok := value.(string)
		if !ok {
			return nil, 0, fmt.Errorf("invalid MCP cursor")
		}
		selector, err := page.decodeCursor(tool, cursor)
		if err != nil {
			return nil, 0, err
		}
		args["cursor"], args["skip"] = selector, 1
	}
	return args, count, nil
}

func mcpPageTake(value any, maximum int) (int, error) {
	var number int64
	var err error
	switch typed := value.(type) {
	case int:
		number = int64(typed)
	case int32:
		number = int64(typed)
	case int64:
		number = typed
	case uint32:
		number = int64(typed)
	case json.Number:
		number, err = typed.Int64()
	case float64:
		if typed >= 1 && typed <= float64(maximum) && typed == math.Trunc(typed) {
			number = int64(typed)
		}
	}
	if err != nil || number < 1 || number > int64(maximum) {
		return 0, fmt.Errorf("take must be an integer between 1 and %d", maximum)
	}
	return int(number), nil
}

func (page *MCPPage) decodeCursor(tool, token string) (map[string]any, error) {
	invalid := fmt.Errorf("invalid MCP cursor")
	if token == "" || len(token) > maxMCPPageCursor {
		return nil, invalid
	}
	raw, err := base64.RawURLEncoding.Strict().DecodeString(token)
	if err != nil {
		return nil, invalid
	}
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.UseNumber()
	decoder.DisallowUnknownFields()
	var cursor mcpPageCursor
	if err := decoder.Decode(&cursor); err != nil || decoder.Decode(new(any)) != io.EOF ||
		cursor.Version != 1 || cursor.Tool != tool || len(cursor.Values) != len(page.Fields) {
		return nil, invalid
	}
	// Only the encoding emitted by this runtime is accepted. In particular,
	// duplicate object keys cannot silently collapse into a selector map.
	canonical, err := json.Marshal(cursor)
	if err != nil || !bytes.Equal(raw, canonical) {
		return nil, invalid
	}
	for _, field := range page.Fields {
		if !isMCPKeyValue(cursor.Values[field.Input]) {
			return nil, invalid
		}
	}
	if page.Key != "" {
		return map[string]any{page.Key: cursor.Values}, nil
	}
	return cursor.Values, nil
}

func isMCPKeyValue(value any) bool {
	switch value.(type) {
	case string, bool, json.Number:
		return true
	default:
		return false
	}
}

func (page *MCPPage) nextCursor(tool string, row any) string {
	object, ok := row.(map[string]any)
	if !ok {
		return ""
	}
	values := make(map[string]any, len(page.Fields))
	for _, field := range page.Fields {
		value := object[field.Output]
		switch value.(type) {
		case string, bool, json.Number, int, int16, int32, int64, uint, uint16, uint32, uint64, float32, float64:
			values[field.Input] = value
		default:
			return ""
		}
	}
	payload, err := json.Marshal(mcpPageCursor{Version: 1, Tool: tool, Values: values})
	if err != nil || base64.RawURLEncoding.EncodedLen(len(payload)) > maxMCPPageCursor {
		return ""
	}
	return base64.RawURLEncoding.EncodeToString(payload)
}

func (page *MCPPage) response(tool string, count int, response Response) Response {
	data, ok := response.Data.(map[string]any)
	if !ok || data[page.Root] == nil {
		return response
	}
	var rows []any
	switch items := data[page.Root].(type) {
	case []any:
		rows = items
	case []map[string]any:
		rows = make([]any, len(items))
		for index, row := range items {
			rows[index] = row
		}
	default:
		return response
	}
	var next any
	if len(rows) > count {
		rows = rows[:count]
		if len(response.Errors) == 0 {
			cursor := page.nextCursor(tool, rows[count-1])
			if cursor == "" {
				return Response{Errors: []Error{publicError("INTERNAL_SERVER_ERROR", "MCP pagination could not create a continuation cursor")}}
			}
			next = cursor
		}
	}
	result := maps.Clone(data)
	result[page.Root] = map[string]any{"rows": append([]any{}, rows...), "next": next}
	response.Data = result
	return response
}
