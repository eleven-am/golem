package operation

import (
	"context"
	"fmt"

	"github.com/eleven-am/golem/go/golem"
	readir "github.com/eleven-am/golem/go/internal/read/ir"
)

// EncodeReadWithComputed performs column-wise encoding so one computed slot can
// batch all sibling rows before values are serialized.
func (c *Compiler) EncodeReadWithComputed(ctx context.Context, root ReadRoot, rows []golem.RuntimeModelRow, resolve ComputedResolver) (any, error) {
	if c == nil || resolve == nil {
		return nil, fmt.Errorf("P5_COMPUTED_ENCODE: compiler and resolver are required")
	}
	encoded, failures, err := c.EncodeReadWithComputedPartial(ctx, root, rows, resolve)
	if err != nil {
		return nil, err
	}
	if len(failures) != 0 {
		return nil, failures[0].Err
	}
	return encoded, nil
}

// EncodeReadWithComputedPartial returns prepared data plus occurrence-local
// computed failures. It never places an error sentinel in the public data.
func (c *Compiler) EncodeReadWithComputedPartial(ctx context.Context, root ReadRoot, rows []golem.RuntimeModelRow, resolve ComputedResolver) (any, []ComputedFieldFailure, error) {
	if c == nil || resolve == nil {
		return nil, nil, fmt.Errorf("P5_COMPUTED_ENCODE: compiler and resolver are required")
	}
	if root.Page != nil {
		return c.encodeGeneratedPage(ctx, root, rows, resolve)
	}
	paths := make([][]any, len(rows))
	for index := range rows {
		paths[index] = []any{root.ResponseName}
		if root.Operation != readir.FindUnique {
			paths[index] = append(paths[index], index)
		}
	}
	encoded, failures, err := c.encodeComputedRowsPartial(ctx, root.Model, rows, root.Slots, resolve, paths)
	if err != nil {
		return nil, nil, err
	}
	if root.Operation == readir.FindUnique {
		if len(encoded) == 0 {
			return nil, failures, nil
		}
		if len(encoded) != 1 {
			return nil, nil, fmt.Errorf("P5_ENCODE_CARDINALITY: find-one returned %d rows", len(encoded))
		}
		return encoded[0], failures, nil
	}
	result := make([]any, len(encoded))
	for index := range encoded {
		result[index] = encoded[index]
	}
	return result, failures, nil
}
