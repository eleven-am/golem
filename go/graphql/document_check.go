package graphql

import (
	"bytes"
	"encoding/json"
	"fmt"
	"strings"

	"github.com/eleven-am/golem/go/golem"
	graphqlschema "github.com/eleven-am/golem/go/internal/graphql/schema"
	policyschema "github.com/eleven-am/golem/go/internal/policy/schema"
	"github.com/vektah/gqlparser/v2/ast"
	"github.com/vektah/gqlparser/v2/parser"
	"github.com/vektah/gqlparser/v2/validator"
)

const DocumentCheckFormatVersion uint16 = 1

const DocumentCheckMaxBytes = 16 << 20
const documentCheckMaxCases = 1000

type DocumentCheckConfig struct {
	SDL                 string
	Limits              Limits
	ListBounds          ListBounds
	Introspection       bool
	ContractFingerprint golem.SchemaDigest
}

type GeneratedDocumentCheckConfig struct {
	Bundle        golem.SchemaBundle
	Limits        Limits
	Introspection bool
}

type documentCheckPolicy struct {
	schema              *ast.Schema
	sdl                 string
	limits              Limits
	listBounds          ListBounds
	introspection       bool
	contractFingerprint golem.SchemaDigest
}

type DocumentChecker struct {
	documentCheckPolicy
}

func newDocumentCheckPolicy(config DocumentCheckConfig) (documentCheckPolicy, error) {
	limits, err := NormalizeLimits(config.Limits)
	if err != nil {
		return documentCheckPolicy{}, err
	}
	schema, err := validator.LoadSchema(validator.Prelude, &ast.Source{Name: "golem.graphql", Input: config.SDL})
	if err != nil {
		return documentCheckPolicy{}, fmt.Errorf("invalid generated GraphQL schema: %w", err)
	}
	bounds := config.ListBounds
	if err := validateListBounds(schema, bounds); err != nil {
		return documentCheckPolicy{}, err
	}
	return documentCheckPolicy{
		schema: schema, sdl: config.SDL, limits: limits, listBounds: bounds,
		introspection: config.Introspection, contractFingerprint: config.ContractFingerprint,
	}, nil
}

func NewDocumentChecker(config DocumentCheckConfig) (*DocumentChecker, error) {
	if config.ContractFingerprint == (golem.SchemaDigest{}) {
		return nil, fmt.Errorf("document checker requires a contract fingerprint")
	}
	policy, err := newDocumentCheckPolicy(config)
	if err != nil {
		return nil, err
	}
	return &DocumentChecker{documentCheckPolicy: policy}, nil
}

func NewGeneratedDocumentChecker(config GeneratedDocumentCheckConfig) (*DocumentChecker, error) {
	compilation, err := policyschema.DecodeActive(config.Bundle)
	if err != nil {
		return nil, err
	}
	limits, err := NormalizeLimits(config.Limits)
	if err != nil {
		return nil, err
	}
	compiler, err := newGeneratedOperationCompiler(compilation, limits)
	if err != nil {
		return nil, err
	}
	bounds, err := compiler.ListBounds()
	if err != nil {
		return nil, fmt.Errorf("GraphQL list bounds: %w", err)
	}
	document, err := graphqlschema.Build(compilation)
	if err != nil {
		return nil, fmt.Errorf("document checker schema: %w", err)
	}
	return NewDocumentChecker(DocumentCheckConfig{
		SDL: document.SDL, Limits: limits, ListBounds: generatedListBounds(bounds),
		Introspection: config.Introspection, ContractFingerprint: config.Bundle.Contract().Fingerprint(),
	})
}

type DocumentCheckCase struct {
	Name          string         `json:"name"`
	Query         string         `json:"query"`
	OperationName string         `json:"operationName,omitempty"`
	Variables     map[string]any `json:"variables,omitempty"`
}

type DocumentCheckBatch struct {
	FormatVersion uint16              `json:"formatVersion"`
	Contract      string              `json:"contract"`
	Cases         []DocumentCheckCase `json:"cases"`
}

type DocumentCheckResult struct {
	Name          string  `json:"name,omitempty"`
	OperationName string  `json:"operationName,omitempty"`
	Operation     string  `json:"operation,omitempty"`
	Cost          *int    `json:"cost"`
	MaxComplexity int     `json:"maxComplexity"`
	Errors        []Error `json:"errors,omitempty"`
}

func (result DocumentCheckResult) OK() bool {
	return result.Cost != nil && len(result.Errors) == 0
}

type DocumentCheckReport struct {
	FormatVersion uint16                `json:"formatVersion"`
	Contract      string                `json:"contract"`
	Cases         []DocumentCheckResult `json:"cases"`
}

func (report DocumentCheckReport) OK() bool {
	if len(report.Cases) == 0 {
		return false
	}
	for _, result := range report.Cases {
		if !result.OK() {
			return false
		}
	}
	return true
}

func (checker *DocumentChecker) Check(request Request) DocumentCheckResult {
	if checker == nil || checker.schema == nil {
		return DocumentCheckResult{Errors: []Error{publicError("INTERNAL_SERVER_ERROR", "document checker is not initialized")}}
	}
	prepared, failure := checker.prepareRequest(request, false)
	result := DocumentCheckResult{Cost: prepared.complexity, MaxComplexity: checker.limits.MaxComplexity}
	if prepared.Operation.Definition != nil {
		result.OperationName = prepared.Operation.Definition.Name
		result.Operation = string(prepared.Operation.Definition.Operation)
	}
	if failure != nil {
		result.Errors = failure.Errors
	}
	return result
}

func (checker *DocumentChecker) CheckBatch(batch DocumentCheckBatch) (DocumentCheckReport, error) {
	if checker == nil || checker.schema == nil {
		return DocumentCheckReport{}, fmt.Errorf("document checker is not initialized")
	}
	if batch.FormatVersion != DocumentCheckFormatVersion {
		return DocumentCheckReport{}, fmt.Errorf("document check format %d is unsupported", batch.FormatVersion)
	}
	if batch.Contract != checker.contractFingerprint.String() {
		return DocumentCheckReport{}, fmt.Errorf("document check contract differs from the backend profile; regenerate both artifacts")
	}
	if len(batch.Cases) == 0 || len(batch.Cases) > documentCheckMaxCases {
		return DocumentCheckReport{}, fmt.Errorf("document check batch requires 1..%d named requests", documentCheckMaxCases)
	}
	names := make(map[string]bool, len(batch.Cases))
	for _, item := range batch.Cases {
		if strings.TrimSpace(item.Name) == "" || names[item.Name] {
			return DocumentCheckReport{}, fmt.Errorf("document check request names must be nonempty and unique")
		}
		names[item.Name] = true
	}
	report := DocumentCheckReport{FormatVersion: DocumentCheckFormatVersion, Contract: batch.Contract, Cases: make([]DocumentCheckResult, 0, len(batch.Cases))}
	for _, item := range batch.Cases {
		result := checker.Check(Request{Query: item.Query, OperationName: item.OperationName, Variables: item.Variables})
		result.Name = item.Name
		report.Cases = append(report.Cases, result)
	}
	return report, nil
}

func ParseDocumentCheckBatch(encoded []byte) (DocumentCheckBatch, error) {
	var batch DocumentCheckBatch
	if err := decodeDocumentCheckJSON(encoded, &batch); err != nil {
		return DocumentCheckBatch{}, fmt.Errorf("document check requests: %w", err)
	}
	return batch, nil
}

func (policy *documentCheckPolicy) prepareRequest(request Request, byteLimitsChecked bool) (preparedRequest, *Response) {
	prepared := preparedRequest{}
	fail := func(failures ...Error) (preparedRequest, *Response) {
		response := Response{Errors: failures}
		return prepared, &response
	}
	limits := policy.limits
	invalidVariables := publicError("BAD_USER_INPUT", "GraphQL variables are invalid")
	encodedVariables, err := json.Marshal(request.Variables)
	if err != nil {
		return fail(invalidVariables)
	}
	if !byteLimitsChecked && len(encodedVariables) > limits.MaxVariableBytes {
		return fail(limitError(limitVariableBytes, limits.MaxVariableBytes, nil))
	}
	ownedVariables := map[string]any{}
	if string(encodedVariables) != "null" {
		decoder := json.NewDecoder(bytes.NewReader(encodedVariables))
		decoder.UseNumber()
		if err := decoder.Decode(&ownedVariables); err != nil {
			return fail(invalidVariables)
		}
	}
	request.Variables = ownedVariables
	if !byteLimitsChecked {
		encodedEnvelope, err := json.Marshal(requestEnvelope{Query: request.Query, OperationName: request.OperationName, Variables: encodedVariables})
		if err != nil || len(encodedEnvelope) > limits.MaxRequestBytes {
			return fail(limitError(limitRequestBytes, limits.MaxRequestBytes, nil))
		}
	}
	if request.Query == "" {
		return fail(publicError("BAD_REQUEST", "GraphQL request requires a query"))
	}
	if exceedsLexicalTokenLimit(request.Query, limits.MaxTokens) {
		return fail(limitError(limitTokens, limits.MaxTokens, nil))
	}
	document, err := parser.ParseQuery(&ast.Source{Name: "request.graphql", Input: request.Query})
	if err != nil {
		return fail(publicError("GRAPHQL_PARSE_FAILED", "GraphQL parsing failed"))
	}
	if validationErrors := validator.Validate(policy.schema, document); len(validationErrors) != 0 {
		if diagnostic := enumInputDiagnostic(policy.schema, document, request.OperationName, request.Variables); diagnostic != nil {
			return fail(*diagnostic)
		}
		return fail(presentValidationErrors(validationErrors)...)
	}
	if len(document.Fragments) > limits.MaxFragments {
		return fail(limitError(limitFragments, limits.MaxFragments, nil))
	}
	if documentASTNodesExceed(document, limits.MaxASTNodes) {
		return fail(limitError(limitASTNodes, limits.MaxASTNodes, nil))
	}
	definition := document.Operations.ForName(request.OperationName)
	if definition == nil {
		return fail(publicError("GRAPHQL_VALIDATION_FAILED", "GraphQL operation was not found"))
	}
	prepared.Operation.Definition = definition
	shape := boundedOperationShape(definition.SelectionSet, document.Fragments, limits)
	if shape.malformed {
		return fail(invalidDocumentError())
	}
	if shape.limit != nil {
		return fail(limitError(shape.limit, limits.valueOf(shape.limit), nil))
	}
	if !policy.introspection && shape.introspection {
		return fail(publicError("GRAPHQL_VALIDATION_FAILED", "GraphQL introspection is disabled"))
	}
	inputNodes, inputDepth, listItems, inputBytes := inputShape(request.Variables, 1)
	switch {
	case inputNodes > limits.MaxInputNodes:
		return fail(limitError(limitInputNodes, limits.MaxInputNodes, nil))
	case inputDepth > limits.MaxInputDepth:
		return fail(limitError(limitInputDepth, limits.MaxInputDepth, nil))
	case listItems > limits.MaxListItems:
		return fail(limitError(limitListItems, limits.MaxListItems, nil))
	case inputBytes > limits.MaxVariableBytes:
		return fail(limitError(limitVariableBytes, limits.MaxVariableBytes, nil))
	}
	coerced, err := validator.VariableValues(policy.schema, definition, request.Variables)
	if err != nil {
		if diagnostic := enumInputDiagnostic(policy.schema, document, request.OperationName, request.Variables); diagnostic != nil {
			return fail(*diagnostic)
		}
		return fail(invalidVariables)
	}
	if bound := resolvedInputLimit(policy.schema, definition, document.Fragments, coerced, limits); bound != nil {
		return fail(limitError(bound, limits.valueOf(bound), nil))
	}
	complexity, err := operationComplexity(definition.SelectionSet, document.Fragments, coerced, policy.listBounds, map[string]bool{}, false, complexityPage{})
	if err != nil {
		return fail(invalidDocumentError())
	}
	prepared.complexity = &complexity
	if complexity > limits.MaxComplexity {
		return fail(limitError(limitComplexity, limits.MaxComplexity, &complexity))
	}
	meta := rootMetaSelection{schemas: map[string]bool{}, types: map[string]bool{}}
	if err := meta.collect(definition.SelectionSet, document.Fragments, coerced, map[string]bool{}); err != nil {
		return fail(invalidDocumentError())
	}
	if len(meta.schemas) > maxIntrospectionSchemaRoots {
		return fail(limitError(limitSchemaRoots, maxIntrospectionSchemaRoots, nil))
	}
	if len(meta.types) > maxIntrospectionTypeRoots {
		return fail(limitError(limitTypeRoots, maxIntrospectionTypeRoots, nil))
	}
	prepared.Operation = Operation{Document: document, Definition: definition, Variables: coerced}
	prepared.rootMeta = len(meta.schemas) != 0 || len(meta.types) != 0 || meta.typename
	return prepared, nil
}
