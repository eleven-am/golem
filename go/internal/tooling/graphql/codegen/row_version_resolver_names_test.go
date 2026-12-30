package codegen

import (
	"strings"
	"testing"
)

func TestEmitKeepsDocumentedRowVersionAlongsideVersion(t *testing.T) {
	const sdl = `type Query {
  raceNote: RaceNote
  plainNote: PlainNote
}

type RaceNote {
  version: String!
  "Révision for writes. The text golemRowVersionField is preserved." _version: String!
  golemRowVersionField: Boolean
}

type PlainNote {
  "Révision for writes." _version: String!
}
`
	request := customScalarListRequest(frameworkModule(t))
	request.SDL = sdl
	result, err := Emit(request)
	if err != nil {
		t.Fatal(err)
	}
	output := make(map[string]string, len(result.Files))
	for _, file := range result.Files {
		output[file.Filename] = string(file.Source)
	}
	resolvers := output[ResolversFilename]
	for _, method := range []string{
		"func (r *raceNoteResolver) Version(",
		"func (r *raceNoteResolver) GolemRowVersionField(",
		"func (r *raceNoteResolver) GolemRowVersionField2(",
		"func (r *plainNoteResolver) Version(",
	} {
		if strings.Count(resolvers, method) != 1 {
			t.Errorf("expected exactly one %s in generated resolvers", method)
		}
	}
	executor := output["zz_golem_graphql_exec_shared.gen.go"]
	for _, dispatch := range []string{`case "_version":`, `case "version":`, `_RaceNote__version(`, `_RaceNote_version(`} {
		if !strings.Contains(executor, dispatch) {
			t.Errorf("shared executor is missing %q", dispatch)
		}
	}
	if !strings.Contains(output[ExecutableFilename], "Input: `"+sdl+"`") {
		t.Fatal("embedded executable schema differs from the original SDL")
	}
}
