package graphql

import (
	"testing"

	"github.com/eleven-am/golem/go/internal/invalidationcontract"
)

func TestPreparedTypedContainersDetachAtSharedDecoderBoundary(t *testing.T) {
	source := map[string]any{"lists": [][]int32{{1, 2}}, "bytes": []byte{3, 4}}
	copied, err := coercePrepared[map[string]any](source)
	if err != nil {
		t.Fatal(err)
	}
	copied["lists"].([][]int32)[0][0] = 99
	copied["bytes"].([]byte)[0] = 88
	if source["lists"].([][]int32)[0][0] != 1 || source["bytes"].([]byte)[0] != 3 {
		t.Fatal("assignable container bypassed detached decoding")
	}
	var nilList []int32
	nilCopy, err := coercePrepared[[]int32](nilList)
	if err != nil || nilCopy != nil {
		t.Fatalf("nil list changed: %#v %v", nilCopy, err)
	}
	emptyCopy, err := coercePrepared[[]int32]([]int32{})
	if err != nil || emptyCopy == nil || len(emptyCopy) != 0 {
		t.Fatalf("empty list changed: %#v %v", emptyCopy, err)
	}
	var nilMap map[string]int32
	mapCopy, err := coercePrepared[map[string]int32](nilMap)
	if err != nil || mapCopy != nil {
		t.Fatalf("nil map changed: %#v %v", mapCopy, err)
	}
}

func TestPreparedInvalidationContractsRemainCopyIsolated(t *testing.T) {
	_, bundle, spec, descriptor := invalidationCompilation(t)
	first, err := invalidationBindingContract(bundle, spec, fmtID(descriptor.Metadata().ModelID()), invalidationcontract.ReadableRows)
	if err != nil {
		t.Fatal(err)
	}
	first.Invalidation.Dependencies[0].Binder.Name = "changed"
	first.Arguments[0].Name = "changed"
	second, err := invalidationBindingContract(bundle, spec, fmtID(descriptor.Metadata().ModelID()), invalidationcontract.ReadableRows)
	if err != nil {
		t.Fatal(err)
	}
	if second.Arguments[0].Name == "changed" || second.Invalidation.Dependencies[0].Binder.Name == "changed" {
		t.Fatal("binding contract leaked mutable preparation state")
	}
}

func BenchmarkInvalidationBindingContract(b *testing.B) {
	_, bundle, spec, descriptor := invalidationCompilation(b)
	model := fmtID(descriptor.Metadata().ModelID())
	if _, err := invalidationBindingContract(bundle, spec, model, invalidationcontract.ReadableRows); err != nil {
		b.Fatal(err)
	}
	b.ReportAllocs()
	b.ResetTimer()
	for b.Loop() {
		if _, err := invalidationBindingContract(bundle, spec, model, invalidationcontract.ReadableRows); err != nil {
			b.Fatal(err)
		}
	}
}
