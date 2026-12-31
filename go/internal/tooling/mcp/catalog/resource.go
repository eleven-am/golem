package catalog

import (
	"fmt"
	"slices"
)

func removeResourceEnvelope(output JSONSchema) error {
	const invalid = "embedded resource requires an unconditional resource object with non-null string uri, mimeType and blob"
	props, _ := output["properties"].(map[string]JSONSchema)
	required, _ := output["required"].([]string)
	resource := props["resource"]
	fields, _ := resource["properties"].(map[string]JSONSchema)
	requiredFields, _ := resource["required"].([]string)
	if !slices.Contains(required, "resource") || resource["type"] != "object" || len(fields) != 3 || len(requiredFields) != 3 {
		return fmt.Errorf("%s", invalid)
	}
	for _, name := range []string{"uri", "mimeType", "blob"} {
		if fields[name]["type"] != "string" || !slices.Contains(requiredFields, name) {
			return fmt.Errorf("%s", invalid)
		}
	}
	delete(props, "resource")
	output["required"] = slices.DeleteFunc(required, func(name string) bool { return name == "resource" })
	return nil
}
