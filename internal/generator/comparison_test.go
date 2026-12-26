package generator

import (
	"reflect"
	"testing"
)

func TestMatchOperationsPairsMovedAndRenamedOperations(t *testing.T) {
	calls := func(route, id, resource string) OperationCalls {
		result := NewOperationCalls(route, id)
		result.Resource, result.Operation, result.Route = resource, "operations."+id, "routes "+route
		return result
	}
	baseline := []OperationCalls{calls("GET /same", "same", "same"), calls("GET /old", "moved", ""), calls("GET /renamed", "before", ""), calls("GET /gone", "gone", "gone")}
	candidate := []OperationCalls{calls("GET /new", "moved", "moved"), calls("GET /renamed", "after", ""), calls("GET /same", "same", "same"), calls("GET /added", "added", "")}
	matches, changes := MatchOperations(baseline, candidate)
	if expected := []OperationMatch{{0, 2}, {1, 0}, {2, 1}}; !reflect.DeepEqual(matches, expected) {
		t.Fatalf("matches = %v", matches)
	}
	var actual []string
	for _, change := range SortChanges(changes) {
		actual = append(actual, string(change.Class)+" "+change.ID()+" "+change.Baseline+" "+change.Candidate)
	}
	expected := []string{
		"breaking operation-removed:GET /gone gone ",
		"breaking call-removed:operations.before operations.before operations.after",
		"breaking call-removed:routes GET /old routes GET /old routes GET /new",
		"compatible operation-added:GET /added  operations.added",
		"compatible call-added:moved  moved",
	}
	if !reflect.DeepEqual(actual, expected) {
		t.Fatalf("changes = %q", actual)
	}
}

func TestMatchOperationsFollowsHandlers(t *testing.T) {
	webhook := func(name, id string) OperationCalls {
		return NewHandlerCalls(InboundOperationInspection{Kind: "webhook", Identity: "#/webhooks/" + name, Name: name, Method: "POST"}, "", id)
	}
	callback := func(name, source, id string) OperationCalls {
		return NewHandlerCalls(InboundOperationInspection{Kind: "callback", Identity: source + " " + name, Name: name, Expression: "{$request.query.url}", Method: "POST"}, source, id)
	}
	baseline := []OperationCalls{webhook("same", ""), webhook("before", "renamed"), callback("done", "GET /a", "shared"), callback("done", "GET /b", "shared"), callback("gone", "GET /b", "shared")}
	candidate := []OperationCalls{callback("done", "GET /b", "shared"), callback("other", "GET /b", "shared"), callback("done", "GET /a", "shared"), webhook("after", "renamed"), webhook("same", "added")}
	// Callbacks that share a component also share its operation ID, which does
	// not tell them apart.
	if matches, _ := MatchOperations(baseline, candidate); !reflect.DeepEqual(matches, []OperationMatch{{0, 4}, {1, 3}, {2, 2}, {3, 0}}) {
		t.Fatalf("matches = %v", matches)
	}
}

func TestHandlerSecurityChangesComparesEveryRequirement(t *testing.T) {
	either := [][]string{{"key"}, {"token"}}
	for _, test := range []struct {
		name          string
		before, after [][]string
		expected      string
	}{
		{name: "alternative removed", before: either, after: [][]string{{"token"}}},
		{name: "alternative added", before: [][]string{{"key"}}, after: either},
		{name: "optional", after: [][]string{{"key"}, {}}},
		{name: "first alternatives", after: either, expected: " -> key | token"},
		{name: "other alternatives", before: [][]string{{"cookie"}, {}}, after: either, expected: "cookie |  -> key | token"},
		{name: "additional scheme", before: either, after: [][]string{{"key", "token"}}, expected: "key | token -> key + token"},
	} {
		actual := ""
		for _, change := range HandlerSecurityChanges(ChangedOperation{Route: "#/webhooks/a"}, test.before, test.after) {
			actual = change.Baseline + " -> " + change.Candidate
		}
		if actual != test.expected {
			t.Errorf("%s: got %q, want %q", test.name, actual, test.expected)
		}
	}
}

func TestSecurityChangesReportsNewCredentials(t *testing.T) {
	key, both, either := [][]string{{"key"}}, [][]string{{"key", "token"}}, [][]string{{"key"}, {"token"}}
	for _, test := range []struct {
		name          string
		before, after [][]string
		expected      string
	}{
		{name: "first requirement", after: key, expected: " -> key"},
		{name: "another scheme", before: key, after: [][]string{{"token"}}, expected: "key -> token"},
		{name: "additional scheme", before: key, after: both, expected: "key -> key + token"},
		{name: "fewer schemes", before: both, after: key},
		{name: "same scheme", before: key, after: key},
		{name: "no requirement", before: key},
		{name: "optional requirement", after: [][]string{{}}},
		{name: "selected requirement", before: key, after: either},
	} {
		actual := ""
		for _, change := range SecurityChanges(ChangedOperation{Route: "GET /a"}, test.before, test.after) {
			if actual = change.Baseline + " -> " + change.Candidate; change.Class != ChangeBreaking || change.ID() != "security-changed:GET /a" {
				t.Errorf("%s: %s %s", test.name, change.Class, change.ID())
			}
		}
		if actual != test.expected {
			t.Errorf("%s: got %q, want %q", test.name, actual, test.expected)
		}
	}
}

func TestCallPathDropsArguments(t *testing.T) {
	for expression, expected := range map[string]string{
		`api.users.byID({ id: "a)b" }).get(input)`:    `api.users.byID().get()`,
		`api.routes["GET /users/(id)"](input)`:        `api.routes["GET /users/(id)"]()`,
		`api.Users.List(models.Input{ID: f(1)}).Do()`: `api.Users.List().Do()`,
	} {
		if actual := CallPath(expression); actual != expected {
			t.Errorf("CallPath(%s) = %s", expression, actual)
		}
	}
}

func TestSortChangesKeepsTheMostSevereClass(t *testing.T) {
	first, second := ChangedOperation{Route: "GET /a"}, ChangedOperation{Route: "GET /b"}
	changes := SortChanges([]Change{
		{Class: ChangeWarning, Kind: DocumentationChanged, Path: "Item"},
		{Class: ChangeCompatible, Kind: FieldAdded, Path: "Item.id", Operations: []ChangedOperation{second}},
		{Class: ChangeBreaking, Kind: FieldAdded, Path: "Item.id", Operations: []ChangedOperation{first, second}},
	})
	expected := []Change{
		{Class: ChangeBreaking, Kind: FieldAdded, Path: "Item.id", Operations: []ChangedOperation{first, second}},
		{Class: ChangeWarning, Kind: DocumentationChanged, Path: "Item", Operations: []ChangedOperation{}},
	}
	if !reflect.DeepEqual(changes, expected) {
		t.Fatalf("changes = %#v", changes)
	}
}

func TestReachableOperationsFollowsSharedDeclarations(t *testing.T) {
	first, second := ChangedOperation{Route: "GET /a"}, ChangedOperation{Route: "GET /b"}
	reachable := ReachableOperations(
		map[string]ChangedOperation{"a": first, "b": second},
		map[string][]string{"a": {"Item"}, "b": {"Owner"}, "Item": {"Owner", "Item"}},
	)
	if !reflect.DeepEqual(reachable["Item"], []ChangedOperation{first}) || !reflect.DeepEqual(reachable["Owner"], []ChangedOperation{first, second}) {
		t.Fatalf("reachable = %v", reachable)
	}
}
