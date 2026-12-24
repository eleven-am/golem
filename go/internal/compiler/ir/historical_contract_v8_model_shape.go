package ir

type contractV8ContractIR struct {
	DataIncarnation    *contractV8DataIncarnationContractIR  `json:"dataIncarnation,omitempty"`
	FormatVersion      uint16                                `json:"formatVersion"`
	GraphQLABIVersion  uint16                                `json:"graphqlAbiVersion"`
	Models             []contractV8ModelContractIR           `json:"models"`
	Enums              []contractV8EnumContractIR            `json:"enums"`
	Methods            []contractV8AttachedMethodIR          `json:"methods"`
	ExtensionReceivers []contractV8GoNamedTypeIR             `json:"extensionReceivers,omitempty"`
	CustomOperations   []contractV8CustomOperationContractIR `json:"customOperations"`
	TxOperations       []contractV8TxOperationContractIR     `json:"txOperations,omitempty"`
	GraphQLTypes       []contractV8GraphQLTypeDefinitionIR   `json:"graphqlTypes,omitempty"`
}

type contractV8DataIncarnationContractIR struct {
	Kind    string `json:"kind"`
	Version uint16 `json:"version"`
}

type contractV8ModelContractIR struct {
	ModelID               ModelID                             `json:"modelId"`
	GraphQLName           string                              `json:"graphqlName"`
	GraphQLPlural         string                              `json:"graphqlPlural"`
	Roots                 contractV8GraphQLRootNamesIR        `json:"roots"`
	Fields                []contractV8FieldContractIR         `json:"fields"`
	OptimisticConcurrency *FieldID                            `json:"optimisticConcurrency,omitempty"`
	HookOwnedCreateFields []FieldID                           `json:"hookOwnedCreateFields"`
	Selectors             []contractV8SelectorContractIR      `json:"selectors"`
	FieldModes            []contractV8FieldContractIR         `json:"-"`
	Operations            []Operation                         `json:"operations"`
	Subscriptions         bool                                `json:"subscriptions"`
	Event                 *contractV8EventContractIR          `json:"event,omitempty"`
	ScopeTemplates        []contractV8ScopeTemplateIR         `json:"scopeTemplates,omitempty"`
	FactTemplates         []contractV8FactTemplateIR          `json:"factTemplates,omitempty"`
	Aggregation           *contractV8AggregationContractIR    `json:"aggregation,omitempty"`
	ScopedReads           bool                                `json:"scopedReads"`
	Limits                contractV8LimitContractIR           `json:"limits"`
	Computed              []contractV8ComputedFieldContractIR `json:"computed"`
	Exposed               bool                                `json:"exposed"`
	IndexSearchDisabled   bool                                `json:"indexSearchDisabled,omitempty"`
}

type contractV8GraphQLRootNamesIR struct {
	FindOne         string `json:"findOne"`
	FindMany        string `json:"findMany"`
	Create          string `json:"create"`
	Update          string `json:"update"`
	Upsert          string `json:"upsert"`
	Delete          string `json:"delete"`
	UpdateMany      string `json:"updateMany"`
	DeleteMany      string `json:"deleteMany"`
	Aggregate       string `json:"aggregate"`
	GroupBy         string `json:"groupBy"`
	RelationGroupBy string `json:"relationGroupBy"`
	Events          string `json:"events"`
}

type contractV8FieldContractIR struct {
	FieldID     FieldID     `json:"fieldId"`
	GraphQLName string      `json:"graphqlName"`
	Modes       []FieldMode `json:"modes"`
}

type contractV8SelectorContractIR struct {
	KeyID  KeyID     `json:"keyId"`
	Kind   KeyKind   `json:"kind"`
	Name   string    `json:"name"`
	Fields []FieldID `json:"fields"`
}

type contractV8AggregationContractIR struct {
	Enabled                       bool                                    `json:"enabled"`
	Dimensions                    []FieldID                               `json:"dimensions"`
	DimensionsExplicit            bool                                    `json:"dimensionsExplicit"`
	Measures                      []FieldID                               `json:"measures"`
	MeasuresExplicit              bool                                    `json:"measuresExplicit"`
	RelationDimensions            []contractV8RelationDimensionContractIR `json:"relationDimensions"`
	GraphQLMaxGroups              uint32                                  `json:"graphqlMaxGroups"`
	RelationMaxIntermediateGroups uint32                                  `json:"relationMaxIntermediateGroups"`
}

type contractV8RelationDimensionContractIR struct {
	Name          string       `json:"name"`
	Path          []RelationID `json:"path"`
	TerminalField FieldID      `json:"terminalField"`
}

type contractV8LimitContractIR struct {
	MaxTake         uint32 `json:"maxTake,omitempty"`
	DefaultPageSize uint32 `json:"defaultPageSize,omitempty"`
	MaxPageSize     uint32 `json:"maxPageSize,omitempty"`
}

type contractV8ComputedFieldContractIR struct {
	ExtensionID ExtensionID                           `json:"extensionId"`
	Name        string                                `json:"name"`
	Result      contractV8GraphQLTypeIR               `json:"result"`
	Arguments   []contractV8GraphQLArgumentContractIR `json:"arguments"`
	Requires    []FieldID                             `json:"requires"`
	Resolver    contractV8AttachedMethodIR            `json:"resolver"`
	Batch       *contractV8ComputedBatchContractIR    `json:"batch,omitempty"`
}

type contractV8GraphQLTypeIR struct {
	Kind     GraphQLTypeKind          `json:"kind"`
	Name     string                   `json:"name,omitempty"`
	Nullable bool                     `json:"nullable"`
	Element  *contractV8GraphQLTypeIR `json:"element,omitempty"`
	MaxItems uint32                   `json:"maxItems,omitempty"`
}

type contractV8GraphQLArgumentContractIR struct {
	Name          string                  `json:"name"`
	Type          contractV8GraphQLTypeIR `json:"type"`
	PresenceAware bool                    `json:"presenceAware,omitempty"`
}

type contractV8AttachedMethodIR struct {
	Instance    bool                     `json:"instance,omitempty"`
	ReadScope   bool                     `json:"readScope,omitempty"`
	ModelID     *ModelID                 `json:"modelId,omitempty"`
	PackagePath string                   `json:"packagePath,omitempty"`
	Receiver    contractV8GoNamedTypeIR  `json:"receiver"`
	Name        string                   `json:"name"`
	Kind        string                   `json:"kind"`
	Actor       *contractV8GoNamedTypeIR `json:"actor,omitempty"`
}

type contractV8ComputedBatchContractIR struct {
	KeyField     FieldID                     `json:"keyField"`
	Loader       contractV8AttachedMethodIR  `json:"loader"`
	CacheKey     *contractV8AttachedMethodIR `json:"cacheKey,omitempty"`
	MaxBatchSize uint32                      `json:"maxBatchSize"`
}

type contractV8EnumContractIR struct {
	EnumID      EnumID                          `json:"enumId"`
	GraphQLName string                          `json:"graphqlName"`
	Values      []contractV8EnumValueContractIR `json:"values"`
}

type contractV8EnumValueContractIR struct {
	ValueID     EnumValueID `json:"valueId"`
	GraphQLName string      `json:"graphqlName"`
}
