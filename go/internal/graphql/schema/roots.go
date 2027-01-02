package schema

import (
	"bytes"
	"fmt"
	"sort"

	"github.com/eleven-am/golem/go/internal/compiler/ir"
	graphqlextension "github.com/eleven-am/golem/go/internal/graphql/extension"
)

func renderRoots(views []modelView, compilation ir.CompilationIR, allowMutationOnly bool) (string, string, string, error) {
	var query, mutation, subscription bytes.Buffer
	query.WriteString("type Query {\n")
	mutation.WriteString("type Mutation {\n")
	subscription.WriteString("type Subscription {\n")
	queryCount, mutationCount, subscriptionCount := 0, 0, 0
	for _, view := range views {
		enabled := map[ir.Operation]bool{}
		for _, operation := range view.contract.Operations {
			enabled[operation] = true
		}
		name, roots := view.contract.GraphQLName, view.contract.Roots
		unavailable := unavailableMutationOperations(view.model, view.contract, view.relations)
		if (enabled[ir.OperationCreate] || enabled[ir.OperationUpsert]) && unavailable[ir.OperationCreate] != "" {
			return "", "", "", fmt.Errorf("P8_GRAPHQL_HOOK_OWNED_EMPTY_CREATE: model %s enables create or upsert but its GraphQL create input has no client-owned fields", name)
		}
		if enabled[ir.OperationFindOne] {
			fmt.Fprintf(&query, "  %s(where: %sWhereUniqueInput!): %s\n", roots.FindOne, name, name)
			queryCount++
		}
		if enabled[ir.OperationFindMany] {
			limit, maximum := view.contract.Limits.GeneratedListPageSizes()
			if maximum == 0 {
				return "", "", "", fmt.Errorf("P8_GRAPHQL_PAGE_LIMIT: model %s needs room for a page item and lookahead", name)
			}
			fmt.Fprintf(&query, "  %s(where: %sWhereInput, orderBy: [%sOrderByInput!], first: Int = %d, after: String): %sListPage!\n", roots.FindMany, name, name, limit, name)
			queryCount++
		}
		if enabled[ir.OperationAggregate] {
			fmt.Fprintf(&query, "  %s(where: %sWhereInput): %sAggregate!\n", roots.Aggregate, name, name)
			queryCount++
		}
		if enabled[ir.OperationGroupBy] {
			fmt.Fprintf(&query, "  %s(by: [%sGroupField!]!, where: %sWhereInput, having: %sGroupHavingInput, orderBy: [%sGroupOrderByInput!], skip: Int, take: Int): [%sGroup!]!\n", roots.GroupBy, name, name, name, name, name)
			queryCount++
		}
		if enabled[ir.OperationRelationGroupBy] {
			fmt.Fprintf(&query, "  %s(by: [%sRelationGroupField!]!, where: %sWhereInput, having: %sRelationGroupHavingInput, orderBy: [%sRelationGroupOrderByInput!], skip: Int, take: Int): [%sRelationGroup!]!\n", roots.RelationGroupBy, name, name, name, name, name)
			queryCount++
		}
		if enabled[ir.OperationCreate] && unavailable[ir.OperationCreate] == "" {
			fmt.Fprintf(&mutation, "  %s(data: %sCreateInput!): %s!\n", roots.Create, name, name)
			mutationCount++
		}
		versioned := view.model.OptimisticConcurrency != nil
		if enabled[ir.OperationUpdate] && unavailable[ir.OperationUpdate] == "" {
			if versioned {
				fmt.Fprintf(&mutation, "  %s(where: %sWhereUniqueInput!, expectedVersion: BigInt!, data: %sUpdateInput!): %s!\n", roots.Update, name, name, name)
			} else {
				fmt.Fprintf(&mutation, "  %s(where: %sWhereUniqueInput!, data: %sUpdateInput!): %s!\n", roots.Update, name, name, name)
			}
			mutationCount++
		}
		if enabled[ir.OperationUpsert] && unavailable[ir.OperationUpsert] == "" {
			if versioned {
				fmt.Fprintf(&mutation, "  %s(where: %sWhereUniqueInput!, expectation: %sConcurrencyExpectationInput!, create: %sCreateInput!, update: %sUpdateInput!): %s!\n", roots.Upsert, name, name, name, name, name)
			} else {
				fmt.Fprintf(&mutation, "  %s(where: %sWhereUniqueInput!, create: %sCreateInput!, update: %sUpdateInput!): %s!\n", roots.Upsert, name, name, name, name)
			}
			mutationCount++
		}
		if enabled[ir.OperationDelete] {
			if versioned {
				fmt.Fprintf(&mutation, "  %s(where: %sWhereUniqueInput!, expectedVersion: BigInt!): %s!\n", roots.Delete, name, name)
			} else {
				fmt.Fprintf(&mutation, "  %s(where: %sWhereUniqueInput!): %s!\n", roots.Delete, name, name)
			}
			mutationCount++
		}
		if enabled[ir.OperationUpdateMany] && unavailable[ir.OperationUpdateMany] == "" {
			fmt.Fprintf(&mutation, "  %s(where: %sWhereInput!, data: %sUpdateManyInput!): BatchPayload!\n", roots.UpdateMany, name, name)
			mutationCount++
		}
		if enabled[ir.OperationDeleteMany] && unavailable[ir.OperationDeleteMany] == "" {
			fmt.Fprintf(&mutation, "  %s(where: %sWhereInput!): BatchPayload!\n", roots.DeleteMany, name)
			mutationCount++
		}
		if view.contract.Subscriptions {
			if view.contract.Event == nil {
				return "", "", "", fmt.Errorf("model %s enables subscriptions without an event contract", name)
			}
			fmt.Fprintf(&subscription, "  %s(where: %sWhereInput): %s!\n", roots.Events, name, view.contract.Event.PayloadTypeName)
			subscriptionCount++
		}
	}
	operations := append([]ir.CustomOperationContractIR(nil), compilation.Contract.CustomOperations...)
	sort.Slice(operations, func(i, j int) bool {
		if operations[i].Operation != operations[j].Operation {
			return operations[i].Operation < operations[j].Operation
		}
		if operations[i].Name != operations[j].Name {
			return operations[i].Name < operations[j].Name
		}
		return operations[i].ExtensionID < operations[j].ExtensionID
	})
	for _, operation := range operations {
		if operation.Invalidation != nil {
			arguments, err := renderGraphQLArguments(operation.InvalidationArguments(), 0)
			if err != nil {
				return "", "", "", fmt.Errorf("custom invalidation %s: %w", operation.Name, err)
			}
			fmt.Fprintf(&subscription, "  %s%s: Boolean!\n", operation.Invalidation.SubscriptionField, arguments)
			subscriptionCount++
		}
		result, err := graphQLTypeSDL(operation.Result)
		if err != nil {
			return "", "", "", fmt.Errorf("custom %s %s result: %w", operation.Operation, operation.Name, err)
		}
		takeDefault, _ := graphqlextension.SearchTakeDefault(compilation, operation)
		if operation.Pagination != nil {
			takeDefault = operation.Pagination.DefaultTake
		}
		arguments, err := renderGraphQLArguments(operation.Arguments, takeDefault)
		if err != nil {
			return "", "", "", fmt.Errorf("custom %s %s: %w", operation.Operation, operation.Name, err)
		}
		switch operation.Operation {
		case ir.CustomOperationQuery:
			fmt.Fprintf(&query, "  %s%s: %s\n", operation.Name, arguments, result)
			queryCount++
		case ir.CustomOperationMutation:
			fmt.Fprintf(&mutation, "  %s%s: %s\n", operation.Name, arguments, result)
			mutationCount++
		default:
			return "", "", "", fmt.Errorf("custom operation %s has unsupported kind %q", operation.Name, operation.Operation)
		}
	}
	query.WriteString("}")
	mutation.WriteString("}")
	subscription.WriteString("}")
	if queryCount == 0 {
		if allowMutationOnly && mutationCount != 0 {
			return "type Query {\n  golemMCPPlaceholder: Boolean\n}", mutation.String(), "", nil
		}
		return "", "", "", nil
	}
	if mutationCount == 0 {
		if subscriptionCount == 0 {
			return query.String(), "", "", nil
		}
		return query.String(), "", subscription.String(), nil
	}
	if subscriptionCount == 0 {
		return query.String(), mutation.String(), "", nil
	}
	return query.String(), mutation.String(), subscription.String(), nil
}
