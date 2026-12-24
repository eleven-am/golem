package ir

import (
	"bytes"
	"encoding/json"
	"fmt"
	"reflect"
)

// Frozen from github.com/eleven-am/golem/go@v0.11.5. The independent DTOs in
// the historical_contract_v8 shape files and the normalization in
// historical_contract_v8_normalize.go preserve the released format-8 bytes. Format 9 adds the
// resolved nested write level of relation fields; it cannot enter a format-8
// document by relabelling. See the provenance test.
const (
	historicalContractV8Release         = "v0.11.5"
	historicalContractV8TypesSHA256     = "e960b416ee6364c12027f276b048f4df842d74d295a36652e55f0a00794ff49d"
	historicalContractV8CanonicalSHA256 = "2103848c8d576a8e418e1cb6d815cdb5587e5d38cd2d9ebedde522bbc2e2590b"
)

// DecodeHistoricalContractV8 verifies released canonical bytes before projecting
// the closed retained DTO into current memory. FormatVersion remains 8 and no
// relation field carries a nested write level; this is not an active format-9
// contract.
func DecodeHistoricalContractV8(payload []byte) (ContractIR, error) {
	canonical, err := decodeHistoricalContractV8(payload)
	if err != nil {
		return ContractIR{}, err
	}
	var projected ContractIR
	if err := decodeExactContractJSON(canonical, &projected); err != nil {
		return ContractIR{}, fmt.Errorf("historical contract v8 projection: %w", err)
	}
	return projected, nil
}

// FingerprintHistoricalContractV8 checks exact released canonical encoding and
// uses the original fingerprint domain, never current CanonicalContract.
func FingerprintHistoricalContractV8(payload []byte) (Fingerprint, error) {
	canonical, err := decodeHistoricalContractV8(payload)
	if err != nil {
		return "", err
	}
	return fingerprint("golem:contract-fingerprint:v1", canonical), nil
}

func decodeHistoricalContractV8(payload []byte) ([]byte, error) {
	if err := validateContractJSONEnvelope(payload, 8); err != nil {
		return nil, err
	}
	var retained contractV8ContractIR
	if err := decodeExactContractJSON(payload, &retained); err != nil {
		return nil, fmt.Errorf("historical contract v8 decode: %w", err)
	}
	if err := validateContractV8Vocabulary(reflect.ValueOf(retained), 0); err != nil {
		return nil, err
	}
	normalizeContractV8(&retained)
	canonical, err := json.Marshal(retained)
	if err != nil {
		return nil, err
	}
	if !bytes.Equal(canonical, payload) {
		return nil, fmt.Errorf("historical contract v8 is not in released canonical normalized form")
	}
	return canonical, nil
}

var contractV8Enums = map[reflect.Type][]string{
	reflect.TypeOf(FieldMode("")):                 {"visible", "hidden", "readOnly", "writeOnly", "immutable", "system", "internal"},
	reflect.TypeOf(KeyKind("")):                   {"primary", "unique"},
	reflect.TypeOf(Operation("")):                 {"findOne", "findMany", "create", "update", "upsert", "delete", "updateMany", "deleteMany", "aggregate", "groupBy", "relationGroupBy"},
	reflect.TypeOf(GraphQLTypeKind("")):           {"scalar", "enum", "model", "list", "object", "inputObject", "predicate", "selector", "createInput", "updateInput", "updateManyInput"},
	reflect.TypeOf(CustomOperationKind("")):       {"query", "mutation"},
	reflect.TypeOf(CustomOperationCapability("")): {"callerOnly"},
	reflect.TypeOf(CustomInvalidationKind("")):    {"readableRows", "policyFacts"},
	reflect.TypeOf(LiteralKind("")):               {"bool", "integer", "float", "decimal", "string", "bytes", "uuid", "date", "time", "dateTime", "json", "enum", "list"},
	reflect.TypeOf(LogicalTypeKind("")):           {"bool", "int16", "int32", "int64", "float32", "float64", "decimal", "string", "bytes", "uuid", "date", "time", "dateTime", "json", "enum", "scalarList"},
}

func validateContractV8Vocabulary(value reflect.Value, depth int) error {
	if depth > 1024 {
		return fmt.Errorf("historical contract v8 nesting exceeds 1024")
	}
	if vocabulary, ok := contractV8Enums[value.Type()]; ok {
		for _, allowed := range vocabulary {
			if value.String() == allowed {
				return nil
			}
		}
		return fmt.Errorf("historical contract v8 unsupported %s value", value.Type().Name())
	}
	switch value.Kind() {
	case reflect.Pointer:
		if !value.IsNil() {
			return validateContractV8Vocabulary(value.Elem(), depth+1)
		}
	case reflect.Struct:
		for i := 0; i < value.NumField(); i++ {
			if err := validateContractV8Vocabulary(value.Field(i), depth+1); err != nil {
				return err
			}
		}
	case reflect.Slice:
		for i := 0; i < value.Len(); i++ {
			if err := validateContractV8Vocabulary(value.Index(i), depth+1); err != nil {
				return err
			}
		}
	}
	return nil
}
