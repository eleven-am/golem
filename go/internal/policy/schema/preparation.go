package schema

import (
	"encoding/json"
	"sync"

	"github.com/eleven-am/golem/go/golem"
	compilerir "github.com/eleven-am/golem/go/internal/compiler/ir"
	"github.com/eleven-am/golem/go/internal/operationargs"
)

type Prepared struct {
	bundle             golem.SchemaBundle
	historical         bool
	compilationJSON    []byte
	operationsJSON     []byte
	operationJSON      map[compilerir.ExtensionID][]byte
	incarnation        bool
	registry           func() (*Registry, error)
	arguments          func() (*operationargs.Registry, error)
	invalidations      func() error
	extensionReceivers []golem.RuntimeExtensionDeclaration
	reviewedModels     map[golem.Provider]compilerir.Fingerprint
}

func PrepareActive(bundle golem.SchemaBundle) (*Prepared, error) {
	return prepareBundle(bundle, false)
}

func prepareBundle(bundle golem.SchemaBundle, historical bool) (*Prepared, error) {
	value, err := golem.RuntimePrepareSchemaBundle(bundle, historical, func() (any, error) {
		return newPreparation(bundle, historical)
	})
	if err != nil {
		return nil, preparationError(err)
	}
	prepared, ok := value.(*Prepared)
	if !ok || prepared == nil || prepared.historical != historical || !golem.RuntimeSameSchemaBundle(prepared.bundle, bundle) {
		return nil, fail(CodeBundle, "preparation", "prepared metadata does not belong to this bundle and admission mode")
	}
	return prepared, nil
}

func newPreparation(bundle golem.SchemaBundle, historical bool) (*Prepared, error) {
	compilation, err := decodeBundle(bundle, historical)
	if err != nil {
		return nil, err
	}
	encoded, err := json.Marshal(compilation)
	if err != nil {
		return nil, fail(CodeBundle, "preparation", "%v", err)
	}
	operations, err := json.Marshal(compilation.Contract.CustomOperations)
	if err != nil {
		return nil, fail(CodeContract, "contract.customOperations", "%v", err)
	}
	receivers, err := extensionReceiverInventory(compilation.Contract)
	if err != nil {
		return nil, fail(CodeContract, "contract.extensionReceivers", "%v", err)
	}
	prepared := &Prepared{bundle: bundle, historical: historical, compilationJSON: encoded,
		operationsJSON: operations, operationJSON: make(map[compilerir.ExtensionID][]byte, len(compilation.Contract.CustomOperations)),
		incarnation:        compilation.Contract.DataIncarnation != nil,
		extensionReceivers: receivers,
	}
	for _, provider := range bundle.Providers() {
		snapshot, err := bundle.ReviewedMigrationModel(provider.Provider())
		if err != nil {
			return nil, fail(CodeBundle, "migration.model", "%v", err)
		}
		if len(snapshot) == 0 {
			continue
		}
		fingerprint, err := compilerir.ReviewedModelFingerprint(compilation.Model, snapshot)
		if err != nil {
			return nil, fail(CodeBundle, "migration.model", "%v", err)
		}
		if prepared.reviewedModels == nil {
			prepared.reviewedModels = make(map[golem.Provider]compilerir.Fingerprint)
		}
		prepared.reviewedModels[provider.Provider()] = fingerprint
	}
	for _, operation := range compilation.Contract.CustomOperations {
		if _, present := prepared.operationJSON[operation.ExtensionID]; present {
			continue
		}
		payload, err := json.Marshal(operation)
		if err != nil {
			return nil, fail(CodeContract, "contract.customOperations", "%v", err)
		}
		prepared.operationJSON[operation.ExtensionID] = payload
	}
	prepared.registry = sync.OnceValues(func() (*Registry, error) { return buildRegistry(bundle, historical, compilation) })
	prepared.arguments = sync.OnceValues(func() (*operationargs.Registry, error) { return operationargs.New(compilation) })
	prepared.invalidations = sync.OnceValue(func() error { return compilerir.ValidateGraphQLInvalidations(compilation.Contract) })
	return prepared, nil
}

func (prepared *Prepared) ReviewedModelFingerprint(provider golem.Provider) compilerir.Fingerprint {
	if fingerprint, ok := prepared.reviewedModels[provider]; ok {
		return fingerprint
	}
	return compilerir.Fingerprint(prepared.bundle.Model().Fingerprint().String())
}

func extensionReceiverInventory(contract compilerir.ContractIR) ([]golem.RuntimeExtensionDeclaration, error) {
	methods, err := compilerir.InstanceExtensionMethods(contract)
	if err != nil {
		return nil, err
	}
	result := make([]golem.RuntimeExtensionDeclaration, len(methods))
	for index, method := range methods {
		result[index] = golem.RuntimeExtensionDeclaration{PackagePath: method.PackagePath, Receiver: method.Receiver.Name, Method: method.Name}
	}
	return result, nil
}

func (prepared *Prepared) ExtensionReceivers() []golem.RuntimeExtensionDeclaration {
	return append([]golem.RuntimeExtensionDeclaration(nil), prepared.extensionReceivers...)
}

func preparationError(err error) error {
	if value, ok := err.(*Error); ok {
		copy := *value
		return &copy
	}
	return err
}

func (prepared *Prepared) Registry() (*Registry, error) {
	registry, err := prepared.registry()
	return registry, preparationError(err)
}

func (prepared *Prepared) Compilation() (compilerir.CompilationIR, error) {
	var compilation compilerir.CompilationIR
	if err := json.Unmarshal(prepared.compilationJSON, &compilation); err != nil {
		return compilation, fail(CodeBundle, "preparation", "%v", err)
	}
	return compilation, nil
}

func (prepared *Prepared) CustomOperations() ([]compilerir.CustomOperationContractIR, error) {
	var operations []compilerir.CustomOperationContractIR
	if err := json.Unmarshal(prepared.operationsJSON, &operations); err != nil {
		return nil, fail(CodeContract, "contract.customOperations", "%v", err)
	}
	return operations, nil
}

func (prepared *Prepared) Operation(id compilerir.ExtensionID) (compilerir.CustomOperationContractIR, bool, error) {
	payload, present := prepared.operationJSON[id]
	if !present {
		return compilerir.CustomOperationContractIR{}, false, nil
	}
	var operation compilerir.CustomOperationContractIR
	if err := json.Unmarshal(payload, &operation); err != nil {
		return operation, false, fail(CodeContract, "contract.customOperations", "%v", err)
	}
	return operation, true, nil
}

func (prepared *Prepared) HasDataIncarnation() bool { return prepared.incarnation }

func (prepared *Prepared) Arguments() (*operationargs.Registry, error) { return prepared.arguments() }

func (prepared *Prepared) ValidateInvalidations() error { return prepared.invalidations() }
