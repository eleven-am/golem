package relation

import (
	"maps"
	"slices"
	"strings"
	"testing"

	"github.com/eleven-am/golem/go/internal/compiler/ir"
)

func foreignKeyModels(posts ir.ModelDeclIR, localFields ...ir.FieldID) ir.ModelIR {
	user := model("user", "User", "users", []column{{"ID", "id", ir.TypeInt64, false}}, []string{"id"}, nil)
	return ir.ModelIR{
		Models: []ir.ModelDeclIR{posts, user},
		Relations: []ir.RelationIR{{
			ID: "rel", SourceModel: posts.ID, TargetModel: "user", LocalFields: localFields,
			ForeignKey: &ir.ForeignKeyIR{ID: "fk"},
		}},
	}
}

func authorPosts(primary []string, uniques [][]string) ir.ModelDeclIR {
	return model("post", "Post", "posts", []column{
		{"ID", "id", ir.TypeInt64, false},
		{"AuthorID", "author_id", ir.TypeInt64, false},
		{"EditorID", "editor_id", ir.TypeInt64, false},
	}, primary, uniques)
}

func postIndexes(base ir.ModelIR) []ir.IndexIR {
	for _, entry := range base.Models {
		if entry.ID == "post" {
			return entry.Indexes
		}
	}
	return nil
}

func TestApplyForeignKeyIndexesGeneratesUncoveredIndex(t *testing.T) {
	base := foreignKeyModels(authorPosts([]string{"id"}, nil), "post.AuthorID")
	if diagnostics := ApplyForeignKeyIndexes(&base, ir.NewIDRegistry()); len(diagnostics) != 0 {
		t.Fatalf("diagnostics: %v", diagnostics)
	}
	indexes := postIndexes(base)
	if len(indexes) != 1 {
		t.Fatalf("indexes = %#v, want one", indexes)
	}
	index := indexes[0]
	if index.PhysicalName != "idx_posts_author_id" || index.Unique || index.Method != ir.IndexBTree || index.Provider != ir.ProviderScopePortable || index.ModelID != "post" {
		t.Fatalf("unexpected generated index: %+v", index)
	}
	if len(index.Keys) != 1 || index.Keys[0].Column == nil || *index.Keys[0].Column != "post.AuthorID" {
		t.Fatalf("unexpected keys: %+v", index.Keys)
	}
}

func TestApplyForeignKeyIndexesSkipsCoveredColumns(t *testing.T) {
	declared := authorPosts([]string{"id"}, nil)
	author := ir.FieldID("post.AuthorID")
	declared.Indexes = []ir.IndexIR{{ID: "declared", ModelID: "post", PhysicalName: "idx_declared", Method: ir.IndexBTree, Provider: ir.ProviderScopePortable, Keys: []ir.IndexKeyIR{{Column: &author}, {Column: new(ir.FieldID)}}}}
	unscoped := authorPosts([]string{"id"}, nil)
	unscoped.Indexes = []ir.IndexIR{{ID: "scoped", ModelID: "post", PhysicalName: "idx_scoped", Method: ir.IndexBTree, Provider: ir.ProviderScopeSQLite, Keys: []ir.IndexKeyIR{{Column: &author}}}}
	partial := authorPosts([]string{"id"}, nil)
	partial.Indexes = []ir.IndexIR{{ID: "partial", ModelID: "post", PhysicalName: "idx_partial", Method: ir.IndexBTree, Provider: ir.ProviderScopePortable, Predicate: &ir.SchemaPredicateIR{Kind: "isNotNull"}, Keys: []ir.IndexKeyIR{{Column: &author}}}}

	cases := []struct {
		name     string
		posts    ir.ModelDeclIR
		local    []ir.FieldID
		wantName string
	}{
		{"leading primary key column", authorPosts([]string{"author_id", "id"}, nil), []ir.FieldID{"post.AuthorID"}, ""},
		{"leading unique column", authorPosts([]string{"id"}, [][]string{{"author_id", "editor_id"}}), []ir.FieldID{"post.AuthorID"}, ""},
		{"declared index", declared, []ir.FieldID{"post.AuthorID"}, ""},
		{"non-leading primary key column", authorPosts([]string{"id", "author_id"}, nil), []ir.FieldID{"post.AuthorID"}, "idx_posts_author_id"},
		{"provider-scoped index", unscoped, []ir.FieldID{"post.AuthorID"}, "idx_posts_author_id"},
		{"partial index", partial, []ir.FieldID{"post.AuthorID"}, "idx_posts_author_id"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			base := foreignKeyModels(tc.posts, tc.local...)
			before := len(postIndexes(base))
			if diagnostics := ApplyForeignKeyIndexes(&base, ir.NewIDRegistry()); len(diagnostics) != 0 {
				t.Fatalf("diagnostics: %v", diagnostics)
			}
			indexes := postIndexes(base)
			if tc.wantName == "" {
				if len(indexes) != before {
					t.Fatalf("covered foreign key gained an index: %+v", indexes)
				}
				return
			}
			if len(indexes) != before+1 || !slices.ContainsFunc(indexes, func(index ir.IndexIR) bool { return index.PhysicalName == ir.SQLIdentifier(tc.wantName) }) {
				t.Fatalf("indexes = %+v, want generated %s", indexes, tc.wantName)
			}
		})
	}
}

func TestApplyForeignKeyIndexesCompositeKeepsForeignKeyOrder(t *testing.T) {
	base := foreignKeyModels(authorPosts([]string{"id"}, nil), "post.EditorID", "post.AuthorID")
	if diagnostics := ApplyForeignKeyIndexes(&base, ir.NewIDRegistry()); len(diagnostics) != 0 {
		t.Fatalf("diagnostics: %v", diagnostics)
	}
	indexes := postIndexes(base)
	if len(indexes) != 1 || indexes[0].PhysicalName != "idx_posts_editor_id_author_id" {
		t.Fatalf("indexes = %+v", indexes)
	}
	var order []ir.FieldID
	for _, key := range indexes[0].Keys {
		order = append(order, *key.Column)
	}
	if !slices.Equal(order, []ir.FieldID{"post.EditorID", "post.AuthorID"}) {
		t.Fatalf("key order = %v", order)
	}
}

func TestApplyForeignKeyIndexesIsStableAndSharesColumns(t *testing.T) {
	build := func() ir.ModelIR {
		base := foreignKeyModels(authorPosts([]string{"id"}, nil), "post.AuthorID")
		base.Relations = append(base.Relations, ir.RelationIR{ID: "rel2", SourceModel: "post", TargetModel: "user", LocalFields: []ir.FieldID{"post.AuthorID"}, ForeignKey: &ir.ForeignKeyIR{ID: "fk2"}})
		return base
	}
	first, second := build(), build()
	ApplyForeignKeyIndexes(&first, ir.NewIDRegistry())
	ApplyForeignKeyIndexes(&second, ir.NewIDRegistry())
	if len(postIndexes(first)) != 1 {
		t.Fatalf("two foreign keys on the same columns must share one index: %+v", postIndexes(first))
	}
	if !slices.EqualFunc(postIndexes(first), postIndexes(second), func(left, right ir.IndexIR) bool {
		return left.ID == right.ID && left.PhysicalName == right.PhysicalName
	}) {
		t.Fatalf("generated index differs between runs: %+v vs %+v", postIndexes(first), postIndexes(second))
	}
}

func TestApplyForeignKeyIndexesBoundsLongNames(t *testing.T) {
	long := strings.Repeat("c", 40)
	posts := model("post", "Post", "posts_with_a_long_table_name", []column{
		{"ID", "id", ir.TypeInt64, false},
		{"A", long + "_a", ir.TypeInt64, false},
		{"B", long + "_b", ir.TypeInt64, false},
	}, []string{"id"}, nil)
	base := foreignKeyModels(posts, "post.A")
	other := foreignKeyModels(posts, "post.B")
	ApplyForeignKeyIndexes(&base, ir.NewIDRegistry())
	ApplyForeignKeyIndexes(&other, ir.NewIDRegistry())
	first, second := postIndexes(base)[0].PhysicalName, postIndexes(other)[0].PhysicalName
	if len(first) != maxIndexNameLength || len(second) != maxIndexNameLength || first == second {
		t.Fatalf("names must be bounded and distinct: %q %q", first, second)
	}
}

func takenAuthorIndexName(name string) ir.ModelDeclIR {
	posts := authorPosts([]string{"id"}, nil)
	editor := ir.FieldID("post.EditorID")
	posts.Indexes = []ir.IndexIR{{ID: "taken", ModelID: "post", PhysicalName: ir.SQLIdentifier(name), Method: ir.IndexBTree, Provider: ir.ProviderScopePortable, Keys: []ir.IndexKeyIR{{Column: &editor}}}}
	return posts
}

func generatedIndex(base ir.ModelIR) ir.IndexIR {
	for _, index := range postIndexes(base) {
		if index.ID != "taken" {
			return index
		}
	}
	return ir.IndexIR{}
}

func TestApplyForeignKeyIndexesFallsBackToHashedNameOnCollision(t *testing.T) {
	for _, taken := range []string{"idx_posts_author_id", "IDX_POSTS_AUTHOR_ID"} {
		base := foreignKeyModels(takenAuthorIndexName(taken), "post.AuthorID")
		if diagnostics := ApplyForeignKeyIndexes(&base, ir.NewIDRegistry()); len(diagnostics) != 0 {
			t.Fatalf("diagnostics: %v", diagnostics)
		}
		name := string(generatedIndex(base).PhysicalName)
		if !strings.HasPrefix(name, "idx_posts_author_id_") || len(name) != len("idx_posts_author_id_")+indexNameHashSize {
			t.Fatalf("taken %q: name = %q", taken, name)
		}
	}
}

func TestApplyForeignKeyIndexesReportsCollidingFallback(t *testing.T) {
	probe := foreignKeyModels(takenAuthorIndexName("idx_posts_author_id"), "post.AuthorID")
	ApplyForeignKeyIndexes(&probe, ir.NewIDRegistry())
	base := foreignKeyModels(takenAuthorIndexName("idx_posts_author_id"), "post.AuthorID")
	base.Models[0].Indexes = append(base.Models[0].Indexes, ir.IndexIR{ID: "taken2", ModelID: "post", PhysicalName: generatedIndex(probe).PhysicalName, Method: ir.IndexBTree, Provider: ir.ProviderScopePortable, Keys: base.Models[0].Indexes[0].Keys})
	diagnostics := ApplyForeignKeyIndexes(&base, ir.NewIDRegistry())
	if len(diagnostics) != 1 || diagnostics[0].Code != "P1_FOREIGN_KEY_INDEX_NAME_COLLISION" {
		t.Fatalf("diagnostics = %v", diagnostics)
	}
	if len(postIndexes(base)) != 2 {
		t.Fatalf("a collision must leave the model unchanged: %+v", postIndexes(base))
	}
}

func TestApplyForeignKeyIndexesGivesCollidingGeneratedNamesDistinctForms(t *testing.T) {
	user := model("user", "User", "users", []column{{"ID", "id", ir.TypeInt64, false}}, []string{"id"}, nil)
	first := model("a", "A", "posts_author", []column{{"ID", "id", ir.TypeInt64, false}, {"UserID", "id2", ir.TypeInt64, false}}, []string{"id"}, nil)
	first.Fields[1].Scalar.Column = "id"
	second := model("b", "B", "posts", []column{{"ID", "id", ir.TypeInt64, false}, {"AuthorID", "author_id", ir.TypeInt64, false}}, []string{"id"}, nil)
	base := ir.ModelIR{Models: []ir.ModelDeclIR{first, second, user}, Relations: []ir.RelationIR{
		{ID: "r1", SourceModel: "a", TargetModel: "user", LocalFields: []ir.FieldID{"a.UserID"}, ForeignKey: &ir.ForeignKeyIR{ID: "fk1"}},
		{ID: "r2", SourceModel: "b", TargetModel: "user", LocalFields: []ir.FieldID{"b.AuthorID"}, ForeignKey: &ir.ForeignKeyIR{ID: "fk2"}},
	}}
	if diagnostics := ApplyForeignKeyIndexes(&base, ir.NewIDRegistry()); len(diagnostics) != 0 {
		t.Fatalf("diagnostics: %v", diagnostics)
	}
	names := map[ir.SQLIdentifier]struct{}{}
	for _, entry := range base.Models[:2] {
		if len(entry.Indexes) != 1 || entry.Indexes[0].PhysicalName == "idx_posts_author_id" {
			t.Fatalf("model %s must use the hash form for a shared plain name: %+v", entry.ID, entry.Indexes)
		}
		names[entry.Indexes[0].PhysicalName] = struct{}{}
	}
	if len(names) != 2 {
		t.Fatalf("generated names must be distinct: %v", names)
	}
}

func TestApplyForeignKeyIndexesKeepsIDWhenAnotherForeignKeyOnTheSameColumnsIsRemoved(t *testing.T) {
	two := foreignKeyModels(authorPosts([]string{"id"}, nil), "post.AuthorID")
	two.Relations = append(two.Relations, ir.RelationIR{ID: "rel2", SourceModel: "post", TargetModel: "user", LocalFields: []ir.FieldID{"post.AuthorID"}, ForeignKey: &ir.ForeignKeyIR{ID: "fk2"}})
	one := foreignKeyModels(authorPosts([]string{"id"}, nil), "post.AuthorID")
	one.Relations = two.Relations[1:]
	ApplyForeignKeyIndexes(&two, ir.NewIDRegistry())
	ApplyForeignKeyIndexes(&one, ir.NewIDRegistry())
	if postIndexes(two)[0].ID != postIndexes(one)[0].ID || postIndexes(two)[0].PhysicalName != postIndexes(one)[0].PhysicalName {
		t.Fatalf("index identity changed: %+v vs %+v", postIndexes(two)[0], postIndexes(one)[0])
	}
}

func TestApplyForeignKeyIndexesRegistersEqualityAccess(t *testing.T) {
	base := foreignKeyModels(authorPosts([]string{"id"}, nil), "post.AuthorID")
	ApplyForeignKeyIndexes(&base, ir.NewIDRegistry())
	var posts ir.ModelDeclIR
	for _, entry := range base.Models {
		if entry.ID == "post" {
			posts = entry
		}
	}
	if len(posts.EqualityIndexes) != 1 || posts.EqualityIndexes[0].FieldID != "post.AuthorID" || posts.EqualityIndexes[0].Kind != ir.EqualityViaIndex || *posts.EqualityIndexes[0].IndexID != posts.Indexes[0].ID {
		t.Fatalf("equality indexes = %+v", posts.EqualityIndexes)
	}
}

func indexNamesByColumns(base ir.ModelIR) map[string]string {
	result := map[string]string{}
	for _, index := range postIndexes(base) {
		var columns []string
		for _, key := range index.Keys {
			columns = append(columns, string(*key.Column))
		}
		result[strings.Join(columns, ",")] = string(index.PhysicalName)
	}
	return result
}

func TestApplyForeignKeyIndexesAreIndependentOfRelationOrder(t *testing.T) {
	relations := func(order ...int) ir.ModelIR {
		base := foreignKeyModels(authorPosts([]string{"id"}, nil), "post.AuthorID")
		all := []ir.RelationIR{
			{ID: "r1", SourceModel: "post", TargetModel: "user", LocalFields: []ir.FieldID{"post.AuthorID"}, ForeignKey: &ir.ForeignKeyIR{ID: "f1"}},
			{ID: "r2", SourceModel: "post", TargetModel: "user", LocalFields: []ir.FieldID{"post.AuthorID", "post.EditorID"}, ForeignKey: &ir.ForeignKeyIR{ID: "f2"}},
			{ID: "r3", SourceModel: "post", TargetModel: "user", LocalFields: []ir.FieldID{"post.EditorID"}, ForeignKey: &ir.ForeignKeyIR{ID: "f3"}},
		}
		base.Relations = nil
		for _, position := range order {
			base.Relations = append(base.Relations, all[position])
		}
		return base
	}
	forward, reverse := relations(0, 1, 2), relations(2, 1, 0)
	for _, base := range []*ir.ModelIR{&forward, &reverse} {
		if diagnostics := ApplyForeignKeyIndexes(base, ir.NewIDRegistry()); len(diagnostics) != 0 {
			t.Fatalf("diagnostics: %v", diagnostics)
		}
	}
	want := map[string]string{"post.AuthorID,post.EditorID": "idx_posts_author_id_editor_id", "post.EditorID": "idx_posts_editor_id"}
	if got := indexNamesByColumns(forward); !maps.Equal(got, want) {
		t.Fatalf("forward = %v, want %v", got, want)
	}
	if got := indexNamesByColumns(reverse); !maps.Equal(got, want) {
		t.Fatalf("reverse = %v, want %v", got, want)
	}
}

func TestApplyForeignKeyIndexesClashingNamesDoNotDependOnRelationOrder(t *testing.T) {
	build := func(reversed bool) ir.ModelIR {
		user := model("user", "User", "users", []column{{"ID", "id", ir.TypeInt64, false}}, []string{"id"}, nil)
		first := model("a", "A", "posts_author", []column{{"ID", "id", ir.TypeInt64, false}, {"UserID", "uid", ir.TypeInt64, false}}, []string{"id"}, nil)
		first.Fields[1].Scalar.Column = "id"
		second := model("b", "B", "posts", []column{{"ID", "id", ir.TypeInt64, false}, {"AuthorID", "author_id", ir.TypeInt64, false}}, []string{"id"}, nil)
		relations := []ir.RelationIR{
			{ID: "r1", SourceModel: "a", TargetModel: "user", LocalFields: []ir.FieldID{"a.UserID"}, ForeignKey: &ir.ForeignKeyIR{ID: "fk1"}},
			{ID: "r2", SourceModel: "b", TargetModel: "user", LocalFields: []ir.FieldID{"b.AuthorID"}, ForeignKey: &ir.ForeignKeyIR{ID: "fk2"}},
		}
		if reversed {
			relations[0], relations[1] = relations[1], relations[0]
		}
		return ir.ModelIR{Models: []ir.ModelDeclIR{first, second, user}, Relations: relations}
	}
	names := func(base ir.ModelIR) []ir.SQLIdentifier {
		return []ir.SQLIdentifier{base.Models[0].Indexes[0].PhysicalName, base.Models[1].Indexes[0].PhysicalName}
	}
	forward, reverse := build(false), build(true)
	for _, base := range []*ir.ModelIR{&forward, &reverse} {
		if diagnostics := ApplyForeignKeyIndexes(base, ir.NewIDRegistry()); len(diagnostics) != 0 {
			t.Fatalf("diagnostics: %v", diagnostics)
		}
	}
	if !slices.Equal(names(forward), names(reverse)) {
		t.Fatalf("names depend on relation order: %v vs %v", names(forward), names(reverse))
	}
	for _, name := range names(forward) {
		if !strings.HasPrefix(string(name), "idx_posts_author_id_") {
			t.Fatalf("both clashing indexes must use the hash form, got %v", names(forward))
		}
	}
}
