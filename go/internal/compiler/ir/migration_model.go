package ir

import "fmt"

func MigrationModelFingerprint(model ModelIR) (Fingerprint, error) {
	projection, err := cloneJSON(model)
	if err != nil {
		return "", err
	}
	storedEnums := make(map[EnumID]bool)
	for _, declaration := range projection.Models {
		for _, field := range declaration.Fields {
			if field.Scalar != nil {
				collectMigrationEnums(field.Scalar.Type, storedEnums)
			}
		}
	}
	projection.Enums = make([]EnumIR, 0, len(storedEnums))
	for _, enum := range model.Enums {
		if storedEnums[enum.ID] {
			projection.Enums = append(projection.Enums, enum)
		}
	}
	canonical, err := CanonicalModel(projection)
	if err != nil {
		return "", err
	}
	return fingerprint("golem:migration-model:v1", canonical), nil
}

func collectMigrationEnums(typ LogicalTypeIR, result map[EnumID]bool) {
	if typ.EnumID != nil {
		result[*typ.EnumID] = true
	}
	if typ.Element != nil {
		collectMigrationEnums(*typ.Element, result)
	}
}

func ReviewedModelFingerprint(active ModelIR, snapshotBytes []byte) (Fingerprint, error) {
	reviewed, err := DecodeHistoricalModelSnapshotJSON(snapshotBytes)
	if err != nil {
		return "", err
	}
	activeStorage, err := MigrationModelFingerprint(active)
	if err != nil {
		return "", err
	}
	reviewedStorage, err := MigrationModelFingerprint(reviewed.Model)
	if err != nil {
		return "", err
	}
	if activeStorage != reviewedStorage {
		return "", fmt.Errorf("compiled storage model differs from the reviewed migration head")
	}
	return reviewed.Fingerprint, nil
}
