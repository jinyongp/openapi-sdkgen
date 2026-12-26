package golang

import (
	"fmt"
	"slices"
	"sort"
	"strconv"
	"strings"

	"openapi-sdkgen/internal/generator"
)

// ComparePlans reports how the declarations of two generated Go SDKs differ.
// Go types are nominal, so a field that names another type is a change even
// when both types have the same fields.
func (Generator) ComparePlans(baseline, candidate generator.Plan) ([]generator.Change, error) {
	before, err := newComparedSDK(baseline)
	if err != nil {
		return nil, err
	}
	after, err := newComparedSDK(candidate)
	if err != nil {
		return nil, err
	}
	matches, changes := generator.MatchOperations(before.calls, after.calls)
	comparison := declarationComparison{
		before: before.declarations, after: after.declarations,
		roots: make(map[string]generator.ChangedOperation), uses: make(map[string][]string), visited: make(map[comparedPair]bool),
		renamed: make(map[string]string), wrapped: make(map[string]bool),
	}
	baselineRoutes := make(map[string]string, len(matches))
	for _, match := range matches {
		previous, current := before.operations[match.Baseline], after.operations[match.Candidate]
		baselineRoutes[current.Route] = previous.Route
		comparison.operation(previous, current)
	}
	comparison.errors(before.errors, after.errors, baselineRoutes)
	handlers, handlerChanges := generator.MatchOperations(handlerCalls(before.handlers, nil), handlerCalls(after.handlers, baselineRoutes))
	changes = append(changes, handlerChanges...)
	for _, match := range handlers {
		comparison.handler(before.handlers[match.Baseline], after.handlers[match.Candidate])
	}
	if len(before.operations) == 0 {
		comparison.models(before.handlers)
	}
	for len(comparison.pending) != 0 {
		pair := comparison.pending[0]
		comparison.pending = comparison.pending[1:]
		comparison.declaration(pair)
	}
	operations := generator.ReachableOperations(comparison.roots, comparison.uses)
	for _, finding := range comparison.findings {
		finding.change.Operations = operations[finding.owner]
		changes = append(changes, finding.change)
	}
	return generator.SortChanges(changes), nil
}

type comparedSDK struct {
	declarations *declarationSet
	operations   []operationPlan
	calls        []generator.OperationCalls
	errors       comparedErrors
	handlers     []comparedHandler
}

func newComparedSDK(plan generator.Plan) (comparedSDK, error) {
	if plan.IsZero() {
		return comparedSDK{declarations: &declarationSet{}}, nil
	}
	value, err := plan.Value("golang")
	if err != nil {
		return comparedSDK{}, err
	}
	prepared, ok := value.(sourcePlan)
	if !ok {
		return comparedSDK{}, fmt.Errorf("invalid Go source plan")
	}
	declarations, err := newDeclarationSet(prepared)
	if err != nil {
		return comparedSDK{}, err
	}
	result := comparedSDK{declarations: declarations, errors: prepared.Errors, handlers: prepared.Handlers}
	for _, operation := range prepared.Operations {
		if operation.DependencyOnly || operation.Visibility == "hidden" {
			continue
		}
		calls := generator.NewOperationCalls(operation.Route, operation.OperationID)
		calls.Route, calls.Operation = "api.Routes."+operation.RouteName+"()", "api.Operations."+operation.Name+"()"
		if inspection := prepared.Inspection[operation.Route]; inspection.ResourceCall != nil {
			calls.Resource = generator.CallPath(*inspection.ResourceCall)
			for _, terminal := range []string{".Do()", ".Raw()", ".Stream()", ".WithOptions()"} {
				calls.Resource = strings.TrimSuffix(calls.Resource, terminal)
			}
		}
		result.operations = append(result.operations, operation)
		result.calls = append(result.calls, calls)
	}
	return result, nil
}

type comparedPair struct {
	before, after string
	request       bool
}

type declarationFinding struct {
	owner  string
	change generator.Change
}

type declarationComparison struct {
	before, after *declarationSet
	roots         map[string]generator.ChangedOperation
	uses          map[string][]string
	visited       map[comparedPair]bool
	pending       []comparedPair
	findings      []declarationFinding
	// renamed maps the declarations of an operation that has another name now.
	renamed map[string]string
	// wrapped holds the replaced types whose common declarations are queued.
	wrapped map[string]bool
	// owner is the operation or declaration that is being compared.
	owner string
}

func (comparison *declarationComparison) add(change generator.Change) {
	comparison.findings = append(comparison.findings, declarationFinding{owner: comparison.owner, change: change})
}

// report adds a change of generated declarations. The operations package is
// internal, so its name is left out.
func (comparison *declarationComparison) report(class generator.ChangeClass, kind generator.ChangeKind, path, baseline, candidate string) {
	comparison.add(generator.Change{Class: class, Kind: kind, Path: publicText(path), Baseline: publicText(baseline), Candidate: publicText(candidate)})
}

func publicText(declaration string) string {
	return strings.ReplaceAll(declaration, "operations.", "")
}

func (comparison *declarationComparison) documentation(path, baseline, candidate string) {
	baseline, candidate = strings.TrimSpace(baseline), strings.TrimSpace(candidate)
	if baseline != "" && baseline != candidate {
		comparison.add(generator.Change{Class: generator.ChangeWarning, Kind: generator.DocumentationChanged, Path: publicText(path), Baseline: baseline, Candidate: candidate})
	}
}

// namedDeclarations are the suffixes of the operation declarations that callers
// use by name instead of through a method result.
var namedDeclarations = []string{"HTTPError", "SecurityRequirement", "PaginationMode", "Links"}

func (comparison *declarationComparison) operation(before, after operationPlan) {
	comparison.owner = before.Route
	comparison.roots[before.Route] = generator.ChangedOperation{Route: before.Route, OperationID: before.OperationID}
	group, name := "Operations", before.Name
	if before.Name != after.Name {
		group, name = "Routes", before.RouteName
	}
	previous, exists := comparison.before.types["operations."+group].method(name)
	current, remains := comparison.after.types["operations."+group].method(name)
	if exists && remains {
		path := group + "." + name
		if before.Name != after.Name {
			names := [2]string{before.Name, after.Name}
			comparison.rename(map[string][2]string{"operations": names, "models": names}, operationUses(before, previous), operationUses(after, current))
			comparison.report(generator.ChangeBreaking, generator.SignatureChanged, path, previous.String(), current.String())
			comparison.compatible(previous, current, true, false)
		} else {
			comparison.function(path, previous, current, true, false)
		}
		comparison.documentation(path, previous.documentation, current.documentation)
	}
	for _, suffix := range namedDeclarations {
		comparison.visit("operations."+before.Name+suffix, "operations."+after.Name+suffix, false)
	}
	linked, links := comparison.before.types["operations."+before.Name+"Links"] != nil, comparison.after.types["operations."+after.Name+"Links"] != nil
	if linked && !links {
		comparison.report(generator.ChangeBreaking, generator.MethodRemoved, "Links."+before.Name, before.Name+"Links", "")
	} else if links && !linked {
		comparison.report(generator.ChangeCompatible, generator.MethodAdded, "Links."+after.Name, "", after.Name+"Links")
	}
	if len(before.Security) < 2 && len(after.Security) > 1 {
		comparison.report(generator.ChangeBreaking, generator.FieldBecameRequired, before.Name+"SecurityRequirement", "", after.Name+"SecurityRequirement")
	}
	for _, change := range generator.SecurityChanges(comparison.roots[before.Route], securitySchemes(before), securitySchemes(after)) {
		comparison.add(change)
	}
}

func securitySchemes(operation operationPlan) [][]string {
	result := make([][]string, len(operation.Security))
	for index, requirement := range operation.Security {
		result[index] = requirement.Schemes
	}
	return result
}

// operationUses lists the types that callers of an operation can name.
func operationUses(operation operationPlan, function comparedFunction) []comparedUse {
	uses := function.uses(true, false)
	for _, suffix := range namedDeclarations {
		uses = append(uses, comparedUse{value: comparedType{form: "name", text: "operations." + operation.Name + suffix}})
	}
	return uses
}

// rename pairs the declarations that are named after a renamed operation or
// handler, so that the new name does not hide other changes. Names holds what
// such declarations start with in each package, before and after.
func (comparison *declarationComparison) rename(names map[string][2]string, previous, current []comparedUse) {
	named := func(set *declarationSet, side int, uses []comparedUse) map[string]bool {
		result := make(map[string]bool)
		set.reach(uses, func(name string, _ bool) bool {
			separator := strings.IndexByte(name, '.')
			prefix, owned := names[name[:separator]]
			if result[name] || !owned || !strings.HasPrefix(name[separator+1:], prefix[side]) {
				return false
			}
			result[name] = true
			return true
		})
		return result
	}
	remaining := named(comparison.after, 1, current)
	for name := range named(comparison.before, 0, previous) {
		separator := strings.IndexByte(name, '.') + 1
		prefix := names[name[:separator-1]]
		if candidate := name[:separator] + prefix[1] + name[separator+len(prefix[0]):]; remaining[candidate] && !remaining[name] {
			comparison.renamed[name] = candidate
		}
	}
}

// models compares the models of an SDK without operations, which exposes every
// schema of its document. A schema that a handler uses is compared there, in
// the direction of its use.
func (comparison *declarationComparison) models(handlers []comparedHandler) {
	used, prefixes := make(map[string]bool), []string{}
	for _, handler := range handlers {
		prefixes = append(prefixes, "models."+handler.model)
		comparison.before.reach(handler.uses(), func(name string, _ bool) bool {
			if used[name] {
				return false
			}
			used[name] = true
			prefixes = append(prefixes, name)
			if schema, found := strings.CutSuffix(name, "Input"); found {
				prefixes = append(prefixes, schema+"Output")
			} else if schema, found := strings.CutSuffix(name, "Output"); found {
				prefixes = append(prefixes, schema+"Input")
			}
			return true
		})
	}
	comparison.owner = "" // No operation or handler uses these models.
	requests := make(map[string]bool)
	for name, declaration := range comparison.before.types {
		if strings.HasPrefix(name, "models.") && strings.HasSuffix(name, "Input") && !declaration.response {
			comparison.before.reach([]comparedUse{{value: comparedType{form: "name", text: name}}}, func(name string, _ bool) bool {
				seen := requests[name]
				requests[name] = true
				return !seen
			})
		}
	}
	for name, declaration := range comparison.before.types {
		if !strings.HasPrefix(name, "models.") || slices.ContainsFunc(prefixes, func(prefix string) bool { return strings.HasPrefix(name, prefix) }) {
			continue
		}
		current := comparison.after.types[name]
		if current == nil {
			comparison.report(generator.ChangeBreaking, generator.TypeRemoved, name, name, "")
			continue
		}
		value := comparedType{form: "name", text: name}
		if target := comparison.after.resolve(value); !declaration.alias && current.alias && comparison.after.types[target.text] != nil {
			// The name now stands for another model, which can have the same fields.
			comparison.visit(name, target.text, requests[name])
			continue
		}
		comparison.visit(name, name, requests[name])
	}
}

func (declaration *comparedDeclaration) method(name string) (comparedFunction, bool) {
	if declaration == nil {
		return comparedFunction{}, false
	}
	function, exists := declaration.methods[name]
	return function, exists
}

// visit queues the declarations behind one named type. Request declarations
// treat an added required field as breaking.
func (comparison *declarationComparison) visit(before, after string, request bool) {
	if comparison.before.types[before] == nil || comparison.after.types[after] == nil {
		return
	}
	comparison.uses[comparison.owner] = append(comparison.uses[comparison.owner], before)
	pair := comparedPair{before: before, after: after, request: request}
	if !comparison.visited[pair] {
		comparison.visited[pair] = true
		comparison.pending = append(comparison.pending, pair)
	}
}

// same reports whether code written against the baseline type also accepts the
// candidate type, and queues the declarations that both types name.
func (comparison *declarationComparison) same(before, after comparedType, request bool) bool {
	previous, current := comparison.before.resolve(before), comparison.after.resolve(after)
	if previous.form == "name" && current.form == "name" && comparison.before.types[previous.text] != nil && comparison.after.types[current.text] != nil && comparison.continues(previous, current) {
		comparison.visit(previous.text, current.text, request)
		return true
	}
	if previous.form != current.form || previous.text != current.text || len(previous.arguments) != len(current.arguments) {
		comparison.common([]comparedUse{{previous, request}}, []comparedUse{{current, request}})
		return false
	}
	same := true
	for index := range previous.arguments {
		same = comparison.same(previous.arguments[index], current.arguments[index], request) && same
	}
	return same
}

// continues reports whether a declared type replaces the baseline type under a
// name that callers still have, or in a renamed operation.
func (comparison *declarationComparison) continues(before, after comparedType) bool {
	if before.text == after.text || comparison.renamed[before.text] == after.text {
		return true
	}
	// The baseline name can remain as an alias of the new type.
	return comparison.after.types[before.text] != nil && comparison.after.resolve(before).text == after.text
}

// common queues the declarations that two different types both lead to. A list
// around a model, for example, must not hide the changes of that model.
func (comparison *declarationComparison) common(before, after []comparedUse) {
	key := comparison.owner
	for _, use := range slices.Concat(before, after) {
		key += "\x00" + use.value.String() + "\x00" + strconv.FormatBool(use.request)
	}
	if comparison.wrapped[key] {
		return
	}
	comparison.wrapped[key] = true
	remaining := make(map[string]bool)
	comparison.after.reach(after, func(name string, _ bool) bool {
		seen := remaining[name]
		remaining[name] = true
		return !seen
	})
	seen := make(map[comparedPair]bool)
	comparison.before.reach(before, func(name string, request bool) bool {
		pair := comparedPair{before: name, after: name, request: request}
		if seen[pair] {
			return false
		}
		seen[pair] = true
		if remaining[name] {
			comparison.visit(name, name, request)
		}
		return !remaining[name]
	})
}

func (comparison *declarationComparison) function(path string, before, after comparedFunction, request, result bool) {
	if comparison.compatible(before, after, request, result) {
		if len(before.parameters) != len(after.parameters) {
			comparison.report(generator.ChangeCompatible, generator.SignatureChanged, path, before.String(), after.String())
		}
		return
	}
	previous, current := before.String(), after.String()
	if previous == current {
		// Only the types behind the same names differ.
		previous, current = comparison.before.expandFunction(before).String(), comparison.after.expandFunction(after).String()
	}
	comparison.report(generator.ChangeBreaking, generator.SignatureChanged, path, previous, current)
}

// compatible reports whether every baseline use of a function still compiles.
func (comparison *declarationComparison) compatible(before, after comparedFunction, request, result bool) bool {
	accepted := len(before.results) == len(after.results)
	for index := 0; index < min(len(before.results), len(after.results)); index++ {
		accepted = comparison.same(before.results[index], after.results[index], result) && accepted
	}
	return comparison.accepts(before.parameters, after.parameters, request) && accepted
}

// accepts reports whether every call written for the baseline parameters still
// compiles. A final variadic parameter can be omitted or replace one argument.
// It looks at every parameter, so that the types behind them are compared too.
func (comparison *declarationComparison) accepts(before, after []comparedType, request bool) bool {
	accepted := len(after) == len(before) || len(after) == len(before)+1 && after[len(before)].form == "..."
	for index := 0; index < min(len(before), len(after)); index++ {
		parameter, current := before[index], after[index]
		if parameter.form == "..." && current.form != "..." {
			accepted, parameter = false, parameter.arguments[0]
		} else if parameter.form != "..." && current.form == "..." {
			current = current.arguments[0]
		}
		accepted = comparison.same(parameter, current, request) && accepted
	}
	return accepted
}

func (comparison *declarationComparison) declaration(pair comparedPair) {
	comparison.owner = pair.before
	before, after := comparison.before.types[pair.before], comparison.after.types[pair.after]
	if before.name != after.name && comparison.renamed[before.name] != after.name {
		// An alias of another type keeps the name, but not always the methods.
		for name := range before.methods {
			if _, exists := after.methods[name]; !exists {
				comparison.report(generator.ChangeBreaking, generator.TypeChanged, before.name, before.name, after.name)
				comparison.common(before.uses(pair.request), after.uses(pair.request))
				return
			}
		}
	}
	comparison.documentation(before.name, before.documentation, after.documentation)
	switch {
	case before.structure && after.structure:
		comparison.fields(before, after, pair.request)
	case before.structure || after.structure:
		comparison.report(generator.ChangeBreaking, generator.TypeChanged, before.name, before.definition(), after.definition())
		comparison.common(before.uses(pair.request), after.uses(pair.request))
		return
	case !comparison.same(before.value, after.value, pair.request):
		comparison.report(generator.ChangeBreaking, generator.TypeChanged, before.name, before.definition(), after.definition())
		return
	}
	comparison.constants(before, after)
	comparison.functions(before, after, false, pair.request)
	comparison.functions(before, after, true, pair.request)
}

func (declaration *comparedDeclaration) definition() string {
	if declaration.structure {
		return "struct"
	}
	return declaration.value.String()
}

func (comparison *declarationComparison) fields(before, after *comparedDeclaration, request bool) {
	remaining := make(map[string]comparedField, len(after.fields))
	for _, field := range after.fields {
		remaining[field.name] = field
	}
	for _, field := range before.fields {
		path := before.name + "." + field.name
		current, exists := remaining[field.name]
		delete(remaining, field.name)
		if !exists {
			comparison.report(generator.ChangeBreaking, generator.FieldRemoved, path, comparison.before.describe(field.value), "")
			continue
		}
		comparison.documentation(path, field.documentation, current.documentation)
		if comparison.same(field.value, current.value, request) {
			continue
		}
		kind := generator.TypeChanged
		previousValue, previousOptional := optionalValue(comparison.before.resolve(field.value))
		currentValue, currentOptional := optionalValue(comparison.after.resolve(current.value))
		if previousOptional != currentOptional && comparison.same(previousValue, currentValue, request) {
			kind = generator.FieldBecameOptional
			if previousOptional {
				kind = generator.FieldBecameRequired
			}
		}
		previousText, currentText := comparison.before.describe(field.value), comparison.after.describe(current.value)
		if previousText == currentText {
			previousText, currentText = comparison.before.expand(field.value).String(), comparison.after.expand(current.value).String()
		}
		comparison.report(generator.ChangeBreaking, kind, path, previousText, currentText)
	}
	for _, field := range after.fields {
		if _, added := remaining[field.name]; !added {
			continue
		}
		class := generator.ChangeCompatible
		_, optional := optionalValue(comparison.after.resolve(field.value))
		if request && !optional && field.name != "AdditionalProperties" {
			class = generator.ChangeBreaking
		}
		comparison.report(class, generator.FieldAdded, before.name+"."+field.name, "", comparison.after.describe(field.value))
	}
}

func optionalValue(value comparedType) (comparedType, bool) {
	if value.form == "generic" && value.text == "types.Optional" {
		return value.arguments[0], true
	}
	return value, false
}

func (comparison *declarationComparison) constants(before, after *comparedDeclaration) {
	report := func(class generator.ChangeClass, kind generator.ChangeKind, name, baseline, candidate string) {
		comparison.add(generator.Change{Class: class, Kind: kind, Path: publicText(constantPath(before.name, name)), Baseline: baseline, Candidate: candidate})
	}
	remaining := make(map[string]comparedConstant, len(after.constants))
	for _, constant := range after.constants {
		remaining[comparison.baselineName(before, after, constant.name)] = constant
	}
	for _, constant := range before.constants {
		current, exists := remaining[constant.name]
		delete(remaining, constant.name)
		if !exists {
			report(generator.ChangeBreaking, generator.ValueRemoved, constant.name, constant.value, "")
			continue
		}
		if constant.value != current.value {
			report(generator.ChangeBreaking, generator.TypeChanged, constant.name, constant.value, current.value)
		}
		comparison.documentation(constantPath(before.name, constant.name), constant.documentation, current.documentation)
	}
	for _, constant := range after.constants {
		if _, added := remaining[comparison.baselineName(before, after, constant.name)]; added {
			report(generator.ChangeCompatible, generator.ValueAdded, constant.name, "", constant.value)
		}
	}
}

func constantPath(owner, name string) string {
	return owner[:strings.IndexByte(owner, '.')+1] + name
}

// baselineName spells the name of a candidate constant or constructor as a
// renamed operation would have had it before. Such names start with the type,
// or with the handler that a response belongs to.
func (comparison *declarationComparison) baselineName(before, after *comparedDeclaration, name string) string {
	if comparison.renamed[before.name] == after.name {
		previous, current := before.shortName(), after.shortName()
		if isHandlerPackage(before.packageName()) {
			previous, current = "New"+strings.TrimSuffix(previous, "Response"), "New"+strings.TrimSuffix(current, "Response")
		}
		if rest, found := strings.CutPrefix(name, current); found {
			return previous + rest
		}
	}
	return name
}

// functions compares methods and constructors. A failed or combined response
// repeats the raw response's status methods, which are reported only once.
func (comparison *declarationComparison) functions(owner, candidate *comparedDeclaration, constructors, request bool) {
	prefix, before, after := owner.name+".", owner.methods, candidate.methods
	if constructors {
		prefix, before, after = owner.packageName()+".", owner.constructors, make(map[string]comparedFunction, len(candidate.constructors))
		for name, function := range candidate.constructors {
			after[comparison.baselineName(owner, candidate, name)] = function
		}
	}
	short := owner.shortName()
	operation := strings.HasPrefix(owner.name, "operations.")
	repeated := func(name string) bool {
		if !operation || !strings.HasPrefix(name, "As") {
			return false
		}
		for _, suffix := range []string{"HTTPError", "Output"} {
			base, found := strings.CutSuffix(owner.name, suffix)
			target, _ := strings.CutSuffix(candidate.name, suffix)
			if found && comparison.before.types[base+"RawResponse"] != nil {
				// An envelope gives the output another type than the raw response.
				previous, declared := comparison.before.types[base+"RawResponse"].method(name)
				current, remains := comparison.after.types[target+"RawResponse"].method(name)
				output, exists := before[name]
				changed, kept := after[name]
				return declared == exists && remains == kept && previous.String() == output.String() && current.String() == changed.String()
			}
		}
		return false
	}
	names := make([]string, 0, len(before)+len(after))
	for name := range before {
		names = append(names, name)
	}
	for name := range after {
		if _, exists := before[name]; !exists {
			names = append(names, name)
		}
	}
	sort.Strings(names)
	for _, name := range names {
		if repeated(name) {
			continue
		}
		previous, exists := before[name]
		current, remains := after[name]
		removed, added := generator.MethodRemoved, generator.MethodAdded
		if operation && strings.HasPrefix(name, "As") && len(name) > 2 || constructors && isHandlerPackage(owner.packageName()) {
			removed, added = generator.ResponseRemoved, generator.ResponseAdded
		} else if constructors && len(previous.parameters)+len(current.parameters) == 0 {
			removed, added = generator.ValueRemoved, generator.ValueAdded
		}
		path := prefix + name
		switch {
		case !remains:
			if operation || !repeatsMember(name, short, owner.methods, candidate.methods) {
				comparison.report(generator.ChangeBreaking, removed, path, previous.String(), "")
			}
		case !exists:
			if operation || !repeatsMember(name, short, candidate.methods, owner.methods) {
				comparison.report(generator.ChangeCompatible, added, path, "", current.String())
			}
		default:
			// A model is a request or a response as a whole. An operation's
			// parameters are requests and its results are responses.
			comparison.function(path, previous, current, request || operation, request && !operation)
			comparison.documentation(path, previous.documentation, current.documentation)
		}
	}
}

// repeatsMember reports whether a union member that only the declared side has
// is already reported through its As method. Every member also has a With method
// and a constructor, and a discriminator mapping adds a second set of names.
func repeatsMember(name, owner string, declared, other map[string]comparedFunction) bool {
	only := func(method string) bool {
		_, exists := declared[method]
		_, remains := other[method]
		return exists && !remains
	}
	for _, prefix := range []string{"With", owner + "From"} {
		if member, found := strings.CutPrefix(name, prefix); found && only("As"+member) {
			return true
		}
	}
	mapped := func(method string) bool {
		return strings.HasPrefix(method, "AsMapped") || strings.HasPrefix(method, "AsDefaultMapping")
	}
	if !mapped(name) {
		return false
	}
	for method, function := range declared {
		if strings.HasPrefix(method, "As") && !mapped(method) && only(method) && function.String() == declared[name].String() {
			return true
		}
	}
	return false
}
