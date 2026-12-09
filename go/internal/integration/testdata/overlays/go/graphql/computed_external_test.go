package graphql_test

import (
	"testing"

	"github.com/eleven-am/golem/go/golem"
	golemgraphql "github.com/eleven-am/golem/go/graphql"
)

func TestComputedRequestRetainsTwoFieldLiteralCompatibility(t *testing.T) {
	request := golemgraphql.ComputedRequest{golem.RuntimeModelRow{}, []golemgraphql.ComputedArgument{{Name: "prefix", Value: "hello"}}}
	if len(request.Arguments) != 1 || request.Arguments[0].Name != "prefix" || request.Arguments[0].Value != "hello" {
		t.Fatalf("computed request arguments = %#v", request.Arguments)
	}
}
