package compile

import (
	"context"
	"slices"
	"testing"
)

func TestCompileIndexesUncoveredForeignKeysOnly(t *testing.T) {
	result := Compile(context.Background(), Config{Dir: "testdata/social", Pattern: ".", Root: "DefineSchema"})
	if len(result.Diagnostics) != 0 || result.Compilation == nil {
		t.Fatalf("diagnostics = %#v", result.Diagnostics)
	}
	byTable := map[string][]string{}
	for _, model := range result.Compilation.Model.Models {
		for _, index := range model.Indexes {
			byTable[string(model.Table.PhysicalName)] = append(byTable[string(model.Table.PhysicalName)], string(index.PhysicalName))
		}
	}
	for table, want := range map[string][]string{
		"comments":    {"idx_comments_author_id", "idx_comments_parent_id"},
		"posts":       {"idx_posts_author_created"},
		"friendships": {"idx_friendships_friend_user"},
		"post_tags":   {"idx_post_tags_tag_name"},
	} {
		for _, name := range want {
			if !slices.Contains(byTable[table], name) {
				t.Fatalf("%s indexes = %v, want %s", table, byTable[table], name)
			}
		}
	}
	for _, name := range []string{"idx_posts_author_id", "idx_comments_post_id", "idx_friendships_user_id", "idx_friendships_friend_id", "idx_post_tags_post_id"} {
		for table, names := range byTable {
			if slices.Contains(names, name) {
				t.Fatalf("covered foreign key got a redundant index %s in %s", name, table)
			}
		}
	}
}
