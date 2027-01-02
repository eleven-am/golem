package operation

import (
	"encoding/base64"
	"encoding/json"
	"fmt"
	"time"
	"unicode/utf8"

	"github.com/eleven-am/golem/go/golem"
	graphqlscalar "github.com/eleven-am/golem/go/internal/graphql/scalar"
)

func encodeComputedScalar(name string, value any) (any, error) {
	switch name {
	case "Boolean":
		if result, ok := value.(bool); ok {
			return result, nil
		}
	case "Int":
		if result, ok := exactSigned(value, 32); ok {
			return int32(result), nil
		}
	case "Float":
		if narrow, ok := value.(float32); ok {
			value = float64(narrow)
		}
		if result, err := graphqlscalar.Float(value, 64); err == nil {
			return result, nil
		}
	case "String":
		if result, ok := value.(string); ok && utf8.ValidString(result) {
			return result, nil
		}
	case "BigInt":
		if result, ok := exactSigned(value, 64); ok {
			return graphqlscalar.SerializeBigInt(result), nil
		}
	case "Decimal":
		if result, ok := value.(golem.Decimal); ok {
			return result.String(), nil
		}
	case "UUID":
		if result, ok := value.(golem.UUID); ok {
			return result.String(), nil
		}
	case "Date":
		if result, ok := value.(golem.Date); ok {
			return result.String(), nil
		}
	case "Time":
		if result, ok := value.(golem.Time); ok {
			return result.String(), nil
		}
	case "DateTime":
		if result, ok := value.(time.Time); ok && result.Year() >= 1 && result.Year() <= 9999 && result.Nanosecond()%1_000 == 0 {
			return graphqlscalar.SerializeDateTime(result), nil
		}
	case "Bytes":
		if result, ok := value.([]byte); ok {
			return base64.StdEncoding.EncodeToString(result), nil
		}
	case "JSON":
		if document, ok := value.(interface{ Bytes() []byte }); ok {
			return encodedJSON(document.Bytes())
		}
		encoded, err := json.Marshal(value)
		if err == nil {
			return encodedJSON(encoded)
		}
	}
	return nil, fmt.Errorf("computed scalar %s cannot serialize %T", name, value)
}
