package ir

type contractV8CustomOperationContractIR struct {
	Invalidation *contractV8CustomInvalidationIR       `json:"invalidation,omitempty"`
	Pagination   *contractV8CustomPaginationIR         `json:"pagination,omitempty"`
	ExtensionID  ExtensionID                           `json:"extensionId"`
	Operation    CustomOperationKind                   `json:"operation"`
	Name         string                                `json:"name"`
	Arguments    []contractV8GraphQLArgumentContractIR `json:"arguments"`
	Result       contractV8GraphQLTypeIR               `json:"result"`
	Resolver     contractV8AttachedMethodIR            `json:"resolver"`
	Capability   CustomOperationCapability             `json:"capability"`
}

type contractV8CustomInvalidationIR struct {
	SubscriptionField string                                     `json:"subscriptionField"`
	Dependencies      []contractV8CustomInvalidationDependencyIR `json:"dependencies"`
}

type contractV8CustomInvalidationDependencyIR struct {
	ID              ExtensionID                `json:"id"`
	Name            string                     `json:"name"`
	Kind            CustomInvalidationKind     `json:"kind"`
	ModelID         ModelID                    `json:"modelId"`
	Binder          contractV8AttachedMethodIR `json:"binder"`
	Fields          []FieldID                  `json:"fields,omitempty"`
	ScopeTemplateID ScopeTemplateID            `json:"scopeTemplateId,omitempty"`
	FactTemplateIDs []FactTemplateID           `json:"factTemplateIds,omitempty"`
}

type contractV8CustomPaginationIR struct {
	DefaultTake   uint32                  `json:"defaultTake"`
	MaxTake       uint32                  `json:"maxTake"`
	MaxCandidates uint32                  `json:"maxCandidates"`
	Revision      string                  `json:"revision"`
	Item          contractV8GraphQLTypeIR `json:"item"`
}

type contractV8TxOperationContractIR struct {
	ExtensionID ExtensionID                `json:"extensionId"`
	Name        string                     `json:"name"`
	Operation   contractV8AttachedMethodIR `json:"operation"`
}

type contractV8GraphQLTypeDefinitionIR struct {
	Page    bool                             `json:"page,omitempty"`
	Kind    GraphQLTypeKind                  `json:"kind"`
	Name    string                           `json:"name"`
	Go      contractV8GoNamedTypeIR          `json:"go"`
	Fields  []contractV8GraphQLObjectFieldIR `json:"fields"`
	RowGate string                           `json:"rowGate,omitempty"`
	OneOf   bool                             `json:"oneOf,omitempty"`
}

type contractV8GraphQLObjectFieldIR struct {
	Name          string                  `json:"name"`
	GoName        string                  `json:"goName"`
	Type          contractV8GraphQLTypeIR `json:"type"`
	PresenceAware bool                    `json:"presenceAware,omitempty"`
}
