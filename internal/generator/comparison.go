package generator

import (
	"slices"
	"sort"
	"strings"
)

// ChangeClass states what a declaration change asks of code that uses the SDK.
type ChangeClass string

const (
	// ChangeBreaking marks a change that existing SDK callers must react to.
	ChangeBreaking ChangeClass = "breaking"
	// ChangeWarning marks a change that callers can miss, such as dropped documentation.
	ChangeWarning ChangeClass = "warning"
	// ChangeCompatible marks an addition that existing callers can ignore.
	ChangeCompatible ChangeClass = "compatible"
)

// ChangeKind is a stable machine-readable name for one kind of change.
type ChangeKind string

const (
	OperationRemoved     ChangeKind = "operation-removed"
	OperationAdded       ChangeKind = "operation-added"
	CallRemoved          ChangeKind = "call-removed"
	CallAdded            ChangeKind = "call-added"
	SignatureChanged     ChangeKind = "signature-changed"
	MethodRemoved        ChangeKind = "method-removed"
	MethodAdded          ChangeKind = "method-added"
	TypeRemoved          ChangeKind = "type-removed"
	TypeChanged          ChangeKind = "type-changed"
	FieldRemoved         ChangeKind = "field-removed"
	FieldAdded           ChangeKind = "field-added"
	FieldBecameRequired  ChangeKind = "field-became-required"
	FieldBecameOptional  ChangeKind = "field-became-optional"
	BecameNullable       ChangeKind = "became-nullable"
	BecameNonNullable    ChangeKind = "became-non-nullable"
	ValueRemoved         ChangeKind = "value-removed"
	ValueAdded           ChangeKind = "value-added"
	ResponseRemoved      ChangeKind = "response-removed"
	ResponseAdded        ChangeKind = "response-added"
	SecurityChanged      ChangeKind = "security-changed"
	DocumentationChanged ChangeKind = "documentation-changed"
)

// ChangedOperation identifies one operation whose declarations a change reaches.
// The route of a webhook or callback is its location in the document, because
// the host decides at which path it receives requests.
type ChangedOperation struct {
	Route       string `json:"route"`
	OperationID string `json:"operationId,omitempty"`
}

// Change describes one difference between two generated declarations. Path
// names the declaration in the target language. Baseline and Candidate hold the
// declared text and are empty when that side does not declare it.
type Change struct {
	Class      ChangeClass        `json:"class"`
	Kind       ChangeKind         `json:"kind"`
	Path       string             `json:"path"`
	Operations []ChangedOperation `json:"operations"`
	Baseline   string             `json:"baseline,omitempty"`
	Candidate  string             `json:"candidate,omitempty"`
}

// ID names a change independently of its declared text, so that an accepted
// change can be referred to from a command line or a CI configuration.
func (change Change) ID() string { return string(change.Kind) + ":" + change.Path }

// PlanComparer is implemented by targets that can compare the declarations of
// two plans. A zero Plan stands for an SDK without operations and handlers.
type PlanComparer interface {
	ComparePlans(baseline, candidate Plan) ([]Change, error)
}

// IsZero reports whether no target produced the plan.
func (plan Plan) IsZero() bool { return plan.target == "" && plan.value == nil }

// OperationCalls lists the expressions that call one operation, or that name
// one handler. An empty expression means that the SDK does not expose it.
type OperationCalls struct {
	ChangedOperation
	Resource  string
	Route     string
	Operation string
	// Keys identify the operation in the other SDK, the most exact one first.
	// An empty key identifies nothing.
	Keys []string
}

// NewOperationCalls identifies an operation by its route, then by its ID.
func NewOperationCalls(route, operationID string) OperationCalls {
	return OperationCalls{ChangedOperation: ChangedOperation{Route: route, OperationID: operationID}, Keys: []string{route, operationID}}
}

// NewHandlerCalls identifies a webhook or callback by its place in the document,
// and a renamed webhook by its operation ID. The callbacks of an operation stay
// with it when its route changes, so sourceRoute names the operation in the
// baseline. Callbacks can share one component, and with it their operation ID.
func NewHandlerCalls(contract InboundOperationInspection, sourceRoute, operationID string) OperationCalls {
	place, webhookID := []string{contract.Kind, contract.ComponentName, sourceRoute, contract.Name, contract.Expression, contract.Method}, ""
	if contract.Kind == "webhook" {
		webhookID = operationID
	}
	return OperationCalls{ChangedOperation: ChangedOperation{Route: contract.Identity, OperationID: operationID}, Keys: []string{strings.Join(place, "\x00"), webhookID}}
}

func (calls OperationCalls) primary() string {
	for _, call := range []string{calls.Resource, calls.Operation, calls.Route} {
		if call != "" {
			return call
		}
	}
	return calls.ChangedOperation.Route
}

// OperationMatch pairs the indexes of one operation in both SDKs.
type OperationMatch struct{ Baseline, Candidate int }

// MatchOperations pairs operations by their keys, and reports removed, added and
// renamed calls.
func MatchOperations(baseline, candidate []OperationCalls) ([]OperationMatch, []Change) {
	matched := make(map[int]int, len(baseline))
	used := make(map[int]bool, len(candidate))
	for position, remaining := 0, true; remaining; position++ {
		remaining = false
		byKey := make(map[string]int)
		for index, operation := range candidate {
			if position < len(operation.Keys) && operation.Keys[position] != "" && !used[index] {
				byKey[operation.Keys[position]] = index
			}
		}
		for index, operation := range baseline {
			if position >= len(operation.Keys) {
				continue
			}
			remaining = true
			if _, exists := matched[index]; exists {
				continue
			}
			if target, exists := byKey[operation.Keys[position]]; exists && !used[target] {
				matched[index], used[target] = target, true
			}
		}
	}

	var matches []OperationMatch
	var changes []Change
	for index, before := range baseline {
		operations := []ChangedOperation{before.ChangedOperation}
		target, exists := matched[index]
		if !exists {
			changes = append(changes, Change{Class: ChangeBreaking, Kind: OperationRemoved, Path: before.ChangedOperation.Route, Operations: operations, Baseline: before.primary()})
			continue
		}
		matches = append(matches, OperationMatch{Baseline: index, Candidate: target})
		after := candidate[target]
		for _, call := range [][2]string{{before.Resource, after.Resource}, {before.Operation, after.Operation}, {before.Route, after.Route}} {
			switch {
			case call[0] == call[1]:
			case call[0] == "":
				changes = append(changes, Change{Class: ChangeCompatible, Kind: CallAdded, Path: call[1], Operations: operations, Candidate: call[1]})
			default:
				changes = append(changes, Change{Class: ChangeBreaking, Kind: CallRemoved, Path: call[0], Operations: operations, Baseline: call[0], Candidate: call[1]})
			}
		}
	}
	for index, after := range candidate {
		if !used[index] {
			changes = append(changes, Change{Class: ChangeCompatible, Kind: OperationAdded, Path: after.ChangedOperation.Route, Operations: []ChangedOperation{after.ChangedOperation}, Candidate: after.primary()})
		}
	}
	return matches, changes
}

// SecurityChanges reports an operation that needs credentials for a scheme that
// it did not use before. An SDK refuses such a call until the credentials are
// configured. Each requirement lists its schemes. An operation with several
// requirements also declares which one a call selects, and targets compare that
// declaration themselves.
func SecurityChanges(operation ChangedOperation, baseline, candidate [][]string) []Change {
	if len(baseline) > 1 || len(candidate) != 1 {
		return nil
	}
	return HandlerSecurityChanges(operation, baseline, candidate)
}

// HandlerSecurityChanges reports a webhook or callback whose requests always
// need a credential that the host did not check before. Generated handlers
// refuse them until the host accepts the credential.
func HandlerSecurityChanges(operation ChangedOperation, baseline, candidate [][]string) []Change {
	covered := func(requirement []string) bool {
		return len(requirement) == 0 || slices.ContainsFunc(baseline, func(known []string) bool {
			return !slices.ContainsFunc(requirement, func(scheme string) bool { return !slices.Contains(known, scheme) })
		})
	}
	if len(candidate) == 0 || slices.ContainsFunc(candidate, covered) {
		return nil
	}
	describe := func(requirements [][]string) string {
		names := make([]string, len(requirements))
		for index, requirement := range requirements {
			names[index] = strings.Join(requirement, " + ")
		}
		return strings.Join(names, " | ")
	}
	return []Change{{
		Class: ChangeBreaking, Kind: SecurityChanged, Path: operation.Route, Operations: []ChangedOperation{operation},
		Baseline: describe(baseline), Candidate: describe(candidate),
	}}
}

// CallPath removes argument text from a call expression. Argument names and
// placeholders describe the input, which targets compare separately.
func CallPath(expression string) string {
	var output strings.Builder
	depth := 0
	var quote rune
	escaped := false
	for _, r := range expression {
		switch {
		case quote != 0:
			if depth == 0 {
				output.WriteRune(r)
			}
			if escaped {
				escaped = false
			} else if r == '\\' {
				escaped = true
			} else if r == quote {
				quote = 0
			}
			continue
		case r == '"' || r == '\'' || r == '`':
			quote = r
		case r == '(':
			if depth == 0 {
				output.WriteRune(r)
			}
			depth++
			continue
		case r == ')':
			depth--
		}
		if depth == 0 {
			output.WriteRune(r)
		}
	}
	return output.String()
}

// SortChanges merges findings for the same declaration and orders them by
// class and path. The most severe class wins when one declaration is reached
// both as a request and as a response.
func SortChanges(changes []Change) []Change {
	severity := map[ChangeClass]int{ChangeBreaking: 0, ChangeWarning: 1, ChangeCompatible: 2}
	type identity struct {
		kind                      ChangeKind
		path, baseline, candidate string
	}
	indexes := make(map[identity]int, len(changes))
	result := make([]Change, 0, len(changes))
	for _, change := range changes {
		key := identity{change.Kind, change.Path, change.Baseline, change.Candidate}
		index, exists := indexes[key]
		if !exists {
			indexes[key] = len(result)
			change.Operations = append([]ChangedOperation{}, change.Operations...)
			result = append(result, change)
			continue
		}
		if severity[change.Class] < severity[result[index].Class] {
			result[index].Class = change.Class
		}
		result[index].Operations = append(result[index].Operations, change.Operations...)
	}
	for index := range result {
		result[index].Operations = sortedOperations(result[index].Operations)
	}
	sort.SliceStable(result, func(i, j int) bool {
		a, b := result[i], result[j]
		if a.Class != b.Class {
			return severity[a.Class] < severity[b.Class]
		}
		if a.Path != b.Path {
			return a.Path < b.Path
		}
		return a.Kind < b.Kind
	})
	return result
}

func sortedOperations(operations []ChangedOperation) []ChangedOperation {
	sort.Slice(operations, func(i, j int) bool {
		if operations[i].Route != operations[j].Route {
			return operations[i].Route < operations[j].Route
		}
		return operations[i].OperationID < operations[j].OperationID
	})
	result := operations[:0]
	for index, operation := range operations {
		if index == 0 || operation != operations[index-1] {
			result = append(result, operation)
		}
	}
	return result
}

// ReachableOperations finds the operations that reach each declaration.
// Uses maps a declaration, or an operation root, to the declarations it names.
func ReachableOperations(roots map[string]ChangedOperation, uses map[string][]string) map[string][]ChangedOperation {
	result := make(map[string][]ChangedOperation)
	names := make([]string, 0, len(roots))
	for root := range roots {
		names = append(names, root)
	}
	sort.Strings(names)
	for _, root := range names {
		seen := map[string]bool{root: true}
		pending := []string{root}
		for len(pending) != 0 {
			name := pending[len(pending)-1]
			pending = pending[:len(pending)-1]
			result[name] = append(result[name], roots[root])
			for _, used := range uses[name] {
				if !seen[used] {
					seen[used] = true
					pending = append(pending, used)
				}
			}
		}
	}
	return result
}
