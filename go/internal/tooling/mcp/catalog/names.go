package catalog

import (
	"cmp"
	"errors"
	"fmt"
	"slices"
	"strings"
)

const maxToolNameLength = 128

// NameCandidate identifies a declared tool before its name is resolved.
// Operation is the registered operation name, and Source identifies its
// declaration for diagnostics. An empty NameOverride selects the default.
type NameCandidate struct {
	Operation    string
	NameOverride string
	Source       string
}

// NamedTool pairs the resolved tool name with its originating declaration.
type NamedTool struct {
	Name string
	NameCandidate
}

// NameCollision reports all declarations that resolve to the same tool name.
type NameCollision struct {
	Name       string
	Candidates []NameCandidate
}

func (collision *NameCollision) Error() string {
	owners := make([]string, len(collision.Candidates))
	for index, candidate := range collision.Candidates {
		owners[index] = candidateLabel(candidate)
	}
	return fmt.Sprintf("MCP tool name %q is shared by %s", collision.Name, strings.Join(owners, ", "))
}

// NormalizeToolName converts a registered operation name to lower snake case.
// The final capital in an acronym starts the next word when followed by a
// lowercase letter, as in HTTPServer. Digits stay with the preceding word.
func NormalizeToolName(operation string) (string, error) {
	if operation == "" || (!nameLetter(operation[0]) && operation[0] != '_') {
		return "", fmt.Errorf("operation name %q must be an ASCII identifier", operation)
	}
	var name strings.Builder
	name.Grow(len(operation))
	for index := range len(operation) {
		current := operation[index]
		if !nameLetter(current) && !nameDigit(current) && current != '_' {
			return "", fmt.Errorf("operation name %q must be an ASCII identifier", operation)
		}
		if upperNameLetter(current) {
			if index > 0 {
				previous := operation[index-1]
				nextLower := index+1 < len(operation) && lowerNameLetter(operation[index+1])
				if lowerNameLetter(previous) || nameDigit(previous) || (upperNameLetter(previous) && nextLower) {
					name.WriteByte('_')
				}
			}
			current += 'a' - 'A'
		}
		name.WriteByte(current)
	}
	resolved := name.String()
	if err := validateToolName(resolved); err != nil {
		return "", err
	}
	return resolved, nil
}

// ResolveToolName preserves a nonempty explicit override exactly, including
// case and punctuation. Empty overrides select the operation's default name.
func ResolveToolName(operation, override string) (string, error) {
	if override == "" {
		return NormalizeToolName(operation)
	}
	if err := validateToolName(override); err != nil {
		return "", err
	}
	return override, nil
}

// RegisterToolNames validates a server's tool names together. Successful names
// are sorted by name. Errors include every invalid declaration and collision
// in a deterministic order, and leave the registry empty.
func RegisterToolNames(candidates []NameCandidate) ([]NamedTool, error) {
	ordered := slices.Clone(candidates)
	slices.SortFunc(ordered, compareNameCandidates)
	names := make([]NamedTool, 0, len(ordered))
	var problems []error
	for _, candidate := range ordered {
		name, err := ResolveToolName(candidate.Operation, candidate.NameOverride)
		if err != nil {
			problems = append(problems, fmt.Errorf("%s: %w", candidateLabel(candidate), err))
			continue
		}
		names = append(names, NamedTool{Name: name, NameCandidate: candidate})
	}
	slices.SortStableFunc(names, func(left, right NamedTool) int {
		return cmp.Compare(left.Name, right.Name)
	})
	for start := 0; start < len(names); {
		end := start + 1
		for end < len(names) && names[end].Name == names[start].Name {
			end++
		}
		if end-start > 1 {
			collision := &NameCollision{Name: names[start].Name, Candidates: make([]NameCandidate, 0, end-start)}
			for _, tool := range names[start:end] {
				collision.Candidates = append(collision.Candidates, tool.NameCandidate)
			}
			problems = append(problems, collision)
		}
		start = end
	}
	if err := errors.Join(problems...); err != nil {
		return nil, err
	}
	return names, nil
}

func compareNameCandidates(left, right NameCandidate) int {
	if order := cmp.Compare(left.Source, right.Source); order != 0 {
		return order
	}
	if order := cmp.Compare(left.Operation, right.Operation); order != 0 {
		return order
	}
	return cmp.Compare(left.NameOverride, right.NameOverride)
}

func candidateLabel(candidate NameCandidate) string {
	if candidate.Source == "" {
		return fmt.Sprintf("operation %q", candidate.Operation)
	}
	return fmt.Sprintf("operation %q from %q", candidate.Operation, candidate.Source)
}

func validateToolName(name string) error {
	if len(name) < 1 || len(name) > maxToolNameLength {
		return fmt.Errorf("MCP tool name %q must contain 1–%d characters", name, maxToolNameLength)
	}
	for index := range len(name) {
		character := name[index]
		if !nameLetter(character) && !nameDigit(character) && character != '_' && character != '-' && character != '.' {
			return fmt.Errorf("MCP tool name %q may contain only ASCII letters, digits, underscores, hyphens, and dots", name)
		}
	}
	return nil
}

func nameLetter(character byte) bool {
	return upperNameLetter(character) || lowerNameLetter(character)
}

func upperNameLetter(character byte) bool { return 'A' <= character && character <= 'Z' }
func lowerNameLetter(character byte) bool { return 'a' <= character && character <= 'z' }
func nameDigit(character byte) bool       { return '0' <= character && character <= '9' }
