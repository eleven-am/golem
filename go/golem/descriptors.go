package golem

// KeyID is the fixed-width stable identity of a primary or unique key.
type KeyID [16]byte

// IdentityKind says whether a key is a model's primary key or one of its
// unique keys.
type IdentityKind string

const (
	PrimaryIdentity IdentityKind = "primary"
	UniqueIdentity  IdentityKind = "unique"
)

// IdentityMetadata describes one primary or unique key of a model: its key ID,
// its kind, and its fields in order. It carries no values and no physical
// identifiers.
type IdentityMetadata struct {
	model  ModelID
	key    KeyID
	kind   IdentityKind
	fields []FieldID
}

// GeneratedIdentityMetadata builds the metadata of one key of model.
// It is called by generated code; applications do not call it directly.
func GeneratedIdentityMetadata(model ModelID, key KeyID, kind IdentityKind, fields ...FieldID) IdentityMetadata {
	return IdentityMetadata{model: model, key: key, kind: kind, fields: append([]FieldID(nil), fields...)}
}

// ModelID returns the model that owns the key.
func (metadata IdentityMetadata) ModelID() ModelID { return metadata.model }

// KeyID returns the key's stable ID.
func (metadata IdentityMetadata) KeyID() KeyID { return metadata.key }

// Kind returns whether the key is primary or unique.
func (metadata IdentityMetadata) Kind() IdentityKind { return metadata.kind }

// Fields returns a copy of the key's fields in order.
func (metadata IdentityMetadata) Fields() []FieldID {
	return append([]FieldID(nil), metadata.fields...)
}
func (metadata IdentityMetadata) clone() IdentityMetadata {
	return GeneratedIdentityMetadata(metadata.model, metadata.key, metadata.kind, metadata.fields...)
}

// IdentitySelector is a typed handle for a compound key of model M.
// Single-field keys use their ScalarField handle instead. It carries key
// metadata only, never key values.
type IdentitySelector[M any] struct {
	metadata IdentityMetadata
	_        func() M
}

// GeneratedIdentitySelector builds an IdentitySelector for one compound key.
// It is reserved for generated code; applications do not call it directly.
func GeneratedIdentitySelector[M any](model ModelID, key KeyID, kind IdentityKind, fields ...FieldID) IdentitySelector[M] {
	return IdentitySelector[M]{metadata: GeneratedIdentityMetadata(model, key, kind, fields...)}
}

// Metadata returns a copy of the key's metadata.
func (selector IdentitySelector[M]) Metadata() IdentityMetadata { return selector.metadata.clone() }

// RelationMetadata describes one relation field of a model: the declaring
// model, the target model, the field, the relation, the field's side of the
// relation, and whether it refers to one row or many.
type RelationMetadata struct {
	model       ModelID
	target      ModelID
	field       FieldID
	id          RelationID
	role        RelationRole
	cardinality RelationCardinality
}

// RelationRole says whether a relation field is on the relation's source side
// or its inverse side.
type RelationRole string

// RelationCardinality says whether a relation field refers to at most one row
// or to many rows.
type RelationCardinality string

const (
	RelationSource  RelationRole        = "source"
	RelationInverse RelationRole        = "inverse"
	RelationToOne   RelationCardinality = "toOne"
	RelationToMany  RelationCardinality = "toMany"
)

// GeneratedRelationMetadata builds the metadata of one relation field.
// It is called by generated code; applications do not call it directly.
func GeneratedRelationMetadata(model, target ModelID, field FieldID, id RelationID, role RelationRole, cardinality RelationCardinality) RelationMetadata {
	return RelationMetadata{model: model, target: target, field: field, id: id, role: role, cardinality: cardinality}
}

// ModelID returns the model that declares the relation field.
func (metadata RelationMetadata) ModelID() ModelID { return metadata.model }

// TargetModelID returns the model the relation field refers to.
func (metadata RelationMetadata) TargetModelID() ModelID { return metadata.target }

// FieldID returns the relation field's ID.
func (metadata RelationMetadata) FieldID() FieldID { return metadata.field }

// RelationID returns the relation's ID.
func (metadata RelationMetadata) RelationID() RelationID { return metadata.id }

// Role returns the field's side of the relation.
func (metadata RelationMetadata) Role() RelationRole { return metadata.role }

// Cardinality returns whether the field refers to one row or many.
func (metadata RelationMetadata) Cardinality() RelationCardinality { return metadata.cardinality }

// GeneratedModelShape is the logical, provider-independent registry payload
// emitted beside a model. Slices are copied at every public boundary.
type GeneratedModelShape struct {
	scanFields  []FieldID
	writeFields []FieldID
	identities  []IdentityMetadata
	relations   []RelationMetadata
}

// GeneratedDescriptorShape builds a model's registry shape from its scan
// fields, write fields, keys, and relations, copying every slice.
// It is called by generated code; applications do not call it directly.
func GeneratedDescriptorShape(scanFields, writeFields []FieldID, identities []IdentityMetadata, relations []RelationMetadata) GeneratedModelShape {
	shape := GeneratedModelShape{scanFields: append([]FieldID(nil), scanFields...), writeFields: append([]FieldID(nil), writeFields...), relations: append([]RelationMetadata(nil), relations...)}
	shape.identities = cloneIdentities(identities)
	return shape
}

// ModelMetadata is the immutable, provider-independent registry entry of one
// model: its ID, field orders, keys, and relation fields. Accessors return
// copies.
type ModelMetadata struct {
	id          ModelID
	scanFields  []FieldID
	writeFields []FieldID
	identities  []IdentityMetadata
	relations   []RelationMetadata
}

// ModelID returns the model's ID.
func (metadata ModelMetadata) ModelID() ModelID { return metadata.id }

// ScanFields returns a copy of the model's persisted scalar fields in scan
// order.
func (metadata ModelMetadata) ScanFields() []FieldID {
	return append([]FieldID(nil), metadata.scanFields...)
}

// WriteFields returns a copy of the persisted fields that are neither
// generated nor read-only, in declaration order. A field with a runtime default
// stays in this list; which fields an operation accepts is decided per
// operation.
func (metadata ModelMetadata) WriteFields() []FieldID {
	return append([]FieldID(nil), metadata.writeFields...)
}

// Identities returns copies of the model's primary and unique keys.
func (metadata ModelMetadata) Identities() []IdentityMetadata {
	return cloneIdentities(metadata.identities)
}

// Relations returns a copy of the model's relation fields.
func (metadata ModelMetadata) Relations() []RelationMetadata {
	return append([]RelationMetadata(nil), metadata.relations...)
}
func (metadata ModelMetadata) clone() ModelMetadata {
	return ModelMetadata{id: metadata.id, scanFields: metadata.ScanFields(), writeFields: metadata.WriteFields(), identities: metadata.Identities(), relations: metadata.Relations()}
}

// PackageDescriptors lists the model metadata of one generated package, with
// the package's generation digest when it is stamped.
type PackageDescriptors struct {
	generation SchemaDigest
	models     []ModelMetadata
}

// ApplicationDescriptors is the model metadata of every generated package in
// an application, all sharing one generation digest. It is built by
// GeneratedApplicationDescriptors and supplied to the runtime configuration.
type ApplicationDescriptors struct {
	generation SchemaDigest
	packages   []PackageDescriptors
}

// GeneratedPackageDescriptors builds an unstamped package descriptor list,
// whose zero generation digest GeneratedApplicationDescriptors refuses.
// It is called by generated code; applications do not call it directly.
func GeneratedPackageDescriptors(models ...ModelMetadata) PackageDescriptors {
	result := PackageDescriptors{models: make([]ModelMetadata, len(models))}
	for index, model := range models {
		result.models[index] = model.clone()
	}
	return result
}

// GeneratedStampedPackageDescriptors builds a package descriptor list stamped
// with generation. It is called by generated code; applications do not call it directly.
func GeneratedStampedPackageDescriptors(generation SchemaDigest, models ...ModelMetadata) PackageDescriptors {
	result := GeneratedPackageDescriptors(models...)
	result.generation = generation
	return result
}

// GenerationDigest returns the package's generation digest, or the zero
// digest when the package is unstamped.
func (descriptors PackageDescriptors) GenerationDigest() SchemaDigest { return descriptors.generation }

// GeneratedApplicationDescriptors combines package descriptors into the
// application descriptors, returning a *GenerationDigestError when expected is
// zero or a package carries another digest. It is called by generated code;
// applications do not call it directly.
func GeneratedApplicationDescriptors(expected SchemaDigest, packages ...PackageDescriptors) (ApplicationDescriptors, error) {
	digests := make([]SchemaDigest, len(packages))
	for index, pkg := range packages {
		digests[index] = pkg.generation
	}
	if err := validateGenerationDigests("descriptors", expected, digests); err != nil {
		return ApplicationDescriptors{}, err
	}
	result := ApplicationDescriptors{generation: expected, packages: make([]PackageDescriptors, len(packages))}
	for index, pkg := range packages {
		result.packages[index] = GeneratedStampedPackageDescriptors(pkg.generation, pkg.Models()...)
	}
	return result, nil
}

// GenerationDigest returns the application's generation digest.
func (descriptors ApplicationDescriptors) GenerationDigest() SchemaDigest {
	return descriptors.generation
}

// Models returns copies of the package's model metadata.
func (descriptors PackageDescriptors) Models() []ModelMetadata {
	result := make([]ModelMetadata, len(descriptors.models))
	for index, model := range descriptors.models {
		result[index] = model.clone()
	}
	return result
}

// Models returns copies of every model's metadata, in package order.
func (descriptors ApplicationDescriptors) Models() []ModelMetadata {
	var result []ModelMetadata
	for _, pkg := range descriptors.packages {
		result = append(result, pkg.Models()...)
	}
	return result
}

// Lookup returns the metadata of model id, and false when no package
// declares it.
func (descriptors ApplicationDescriptors) Lookup(id ModelID) (ModelMetadata, bool) {
	for _, model := range descriptors.Models() {
		if model.id == id {
			return model, true
		}
	}
	return ModelMetadata{}, false
}

func cloneIdentities(values []IdentityMetadata) []IdentityMetadata {
	result := make([]IdentityMetadata, len(values))
	for index, value := range values {
		result[index] = value.clone()
	}
	return result
}
