package ir

type contractV8EventContractIR struct {
	PayloadTypeName    string                       `json:"payloadTypeName"`
	IdentityTypeName   string                       `json:"identityTypeName,omitempty"`
	MetadataFields     []string                     `json:"metadataFields"`
	DeleteSnapshotFull bool                         `json:"deleteSnapshotFull"`
	Schema             contractV8EventSchemaShapeIR `json:"schema"`
	SchemaFingerprint  Fingerprint                  `json:"schemaFingerprint"`
}

type contractV8EventSchemaShapeIR struct {
	FormatVersion  uint16                         `json:"formatVersion"`
	ModelID        ModelID                        `json:"modelId"`
	PrimaryKeyID   KeyID                          `json:"primaryKeyId"`
	IdentityFields []contractV8EventFieldSchemaIR `json:"identityFields"`
	SnapshotFields []contractV8EventFieldSchemaIR `json:"snapshotFields"`
	Enums          []contractV8EventEnumSchemaIR  `json:"enums"`
}

type contractV8EventFieldSchemaIR struct {
	FieldID  FieldID                 `json:"fieldId"`
	Type     contractV8LogicalTypeIR `json:"type"`
	Nullable bool                    `json:"nullable"`
}

type contractV8LogicalTypeIR struct {
	Kind         LogicalTypeKind          `json:"kind"`
	EnumID       *EnumID                  `json:"enumId,omitempty"`
	Element      *contractV8LogicalTypeIR `json:"element,omitempty"`
	Precision    *uint16                  `json:"precision,omitempty"`
	Scale        *uint16                  `json:"scale,omitempty"`
	MaxLength    *uint32                  `json:"maxLength,omitempty"`
	JSONSchemaID *string                  `json:"jsonSchemaId,omitempty"`
	Capability   *CapabilityID            `json:"capability,omitempty"`
}

type contractV8EventEnumSchemaIR struct {
	EnumID  EnumID        `json:"enumId"`
	Members []EnumValueID `json:"members"`
}

type contractV8ScopeTemplateIR struct {
	ID          ScopeTemplateID              `json:"id"`
	Name        string                       `json:"name"`
	Arguments   contractV8GoNamedTypeIR      `json:"arguments"`
	Parameters  []contractV8ScopeParameterIR `json:"parameters"`
	Expression  contractV8ScopeExpressionIR  `json:"expression"`
	Fingerprint Fingerprint                  `json:"fingerprint"`
}

type contractV8GoNamedTypeIR struct {
	PackagePath string `json:"packagePath"`
	Name        string `json:"name"`
}

type contractV8ScopeParameterIR struct {
	Name string                  `json:"name"`
	Type contractV8LogicalTypeIR `json:"type"`
	Many bool                    `json:"many"`
}

type contractV8ScopeExpressionIR struct {
	ModelID       ModelID                       `json:"modelId"`
	Operator      string                        `json:"operator"`
	FieldID       FieldID                       `json:"fieldId,omitempty"`
	RelationID    RelationID                    `json:"relationId,omitempty"`
	TargetModelID ModelID                       `json:"targetModelId,omitempty"`
	Parameter     string                        `json:"parameter,omitempty"`
	Literals      []contractV8TypedLiteralIR    `json:"literals,omitempty"`
	Children      []contractV8ScopeExpressionIR `json:"children,omitempty"`
}

type contractV8TypedLiteralIR struct {
	Kind      LiteralKind `json:"kind"`
	Canonical string      `json:"canonical"`
}

type contractV8FactTemplateIR struct {
	ID              FactTemplateID               `json:"id"`
	Name            string                       `json:"name"`
	ScopeTemplateID ScopeTemplateID              `json:"scopeTemplateId"`
	Arguments       contractV8GoNamedTypeIR      `json:"arguments"`
	Parameters      []contractV8ScopeParameterIR `json:"parameters"`
	Expression      contractV8ScopeExpressionIR  `json:"expression"`
	Fingerprint     Fingerprint                  `json:"fingerprint"`
}
