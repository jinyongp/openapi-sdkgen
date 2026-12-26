package typescript

import (
	"bytes"
	"encoding/json"
	"fmt"
	"regexp"
	"slices"
	"strings"

	"openapi-sdkgen/internal/compiler/ir"
	"openapi-sdkgen/internal/generator"
)

// ComparePlans reports how the declarations of two generated TypeScript SDKs
// differ. TypeScript types are structural, so replacing an inline type with a
// component of the same shape is not a change.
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
	comparison := newTypeComparison(before, after)
	baselineRoutes := make(map[string]string, len(matches))
	for _, match := range matches {
		previous, current := manifestRouteKey(before.operations[match.Baseline]), manifestRouteKey(after.operations[match.Candidate])
		baselineRoutes[current] = previous
		if previous != current {
			before.moved = append(before.moved, "["+quoteTS(previous)+"]", "["+quoteTS(current)+"]")
		}
	}
	for _, match := range matches {
		if err := comparison.operation(before.operations[match.Baseline], after.operations[match.Candidate]); err != nil {
			return nil, err
		}
	}
	matches, handlerChanges := generator.MatchOperations(handlerCalls(before.handlers, nil), handlerCalls(after.handlers, baselineRoutes))
	changes = append(changes, handlerChanges...)
	handlers := newTypeComparison(before, after)
	handlers.receives = true
	for _, match := range matches {
		if err := handlers.handler(before.handlers[match.Baseline], after.handlers[match.Candidate]); err != nil {
			return nil, err
		}
	}
	for _, compared := range []*typeComparison{comparison, handlers} {
		if err := compared.components(); err != nil {
			return nil, err
		}
		operations := generator.ReachableOperations(compared.roots, compared.uses)
		for _, finding := range compared.findings {
			finding.change.Operations = operations[finding.owner]
			changes = append(changes, finding.change)
		}
	}
	return generator.SortChanges(changes), nil
}

type comparedSDK struct {
	plan       *sourcePlan
	handlers   []comparedHandler
	operations []ManifestOperation
	calls      []generator.OperationCalls
	streams    map[string]generatedStream
	components map[string]*comparedType
	public     map[string]bool
	// categories maps a server error code to its category.
	categories map[string]string
	// moved lists the route keys of moved operations with their new keys. Link
	// types name their target by route.
	moved []string
	err   error
	// unions and shapes keep the resolved form of each type by its text.
	unions map[string][]*comparedType
	shapes map[string]objectShape
	// behind keeps the components that each component names.
	behind map[string][]*comparedType
}

func emptyComparedSDK() *comparedSDK {
	return &comparedSDK{
		streams: make(map[string]generatedStream), components: make(map[string]*comparedType), public: make(map[string]bool),
		categories: make(map[string]string), unions: make(map[string][]*comparedType), shapes: make(map[string]objectShape), behind: make(map[string][]*comparedType),
	}
}

func newComparedSDK(plan generator.Plan) (*comparedSDK, error) {
	result := emptyComparedSDK()
	if plan.IsZero() {
		return result, nil
	}
	value, err := plan.Value("typescript")
	if err != nil {
		return nil, err
	}
	prepared, ok := value.(*sourcePlan)
	if !ok || prepared.manifest == nil || prepared.modules == nil {
		return nil, fmt.Errorf("TypeScript source plan is unavailable")
	}
	inspections, err := InspectPlan(plan)
	if err != nil {
		return nil, err
	}
	contracts, err := EmissionInbound(plan)
	if err != nil {
		return nil, err
	}
	result.plan = prepared
	result.addHandlers(contracts)
	for _, schema := range prepared.modules.schemas {
		if schema.publicProjection {
			result.public[schema.name] = true
		}
	}
	errors, _, err := errorContracts(prepared.document)
	if err != nil {
		return nil, err
	}
	for _, contract := range errors {
		result.categories[contract.Code] = contract.Category
	}
	for _, stream := range prepared.streams {
		result.streams[operationRouteKey(stream.Operation)] = stream
	}
	for _, operation := range prepared.manifest.Operations {
		if operation.Visibility == "hidden" || operation.dependencyOnly {
			continue
		}
		route := manifestRouteKey(operation)
		calls := generator.NewOperationCalls(route, operation.OperationID)
		calls.Route = "api.$routes[" + quoteTS(route) + "]()"
		if operation.OperationID != "" {
			calls.Operation = memberPath("api.$operations", operation.OperationID) + "()"
		}
		if call := inspections[route].ResourceCall; call != nil {
			calls.Resource = generator.CallPath(*call)
			for _, terminal := range []string{".raw()", ".stream()"} {
				if callee, found := strings.CutSuffix(calls.Resource, terminal); found {
					calls.Resource = callee + "()"
				}
			}
		}
		result.operations = append(result.operations, operation)
		result.calls = append(result.calls, calls)
	}
	return result, nil
}

func isComponentReference(value *comparedType) bool {
	return value.form == comparedName && len(value.arguments) == 1 && (value.text == "ComponentInput" || value.text == "ComponentOutput")
}

func comparedComponentName(reference string) (string, bool) {
	for _, prefix := range []string{"ComponentInput<", "ComponentOutput<"} {
		if literal, found := strings.CutPrefix(reference, prefix); found {
			var name string
			err := json.Unmarshal([]byte(strings.TrimSuffix(literal, ">")), &name)
			return name, err == nil
		}
	}
	return "", false
}

// component reads the declaration behind a ComponentInput or ComponentOutput
// reference. Unknown references stay opaque.
func (sdk *comparedSDK) component(reference string) *comparedType {
	if value, exists := sdk.components[reference]; exists {
		return value
	}
	value := comparedKeyword("unknown")
	if name, exists := comparedComponentName(reference); exists && sdk.plan != nil {
		direction := projectionOutput
		if strings.HasPrefix(reference, "ComponentInput<") {
			direction = projectionInput
		}
		source, err := schemaTypeForScope(sdk.plan.document, componentSchemaValue(sdk.plan.document, name), direction, typeRenderContract)
		if err == nil {
			value, err = parseComparedType(source)
		}
		if err != nil {
			value = comparedKeyword("unknown")
			if sdk.err == nil {
				sdk.err = fmt.Errorf("component %s: %w", reference, err)
			}
		}
	}
	sdk.components[reference] = value
	return value
}

func (sdk *comparedSDK) componentDocumentation(name string) string {
	schema, ok := componentSchemaValue(sdk.plan.document, name).(map[string]any)
	if !ok {
		return ""
	}
	var output bytes.Buffer
	emitSchemaValueJSDoc(&output, sdk.plan.document, "", schema, "")
	comment := strings.TrimSpace(output.String())
	return commentText(strings.TrimSuffix(strings.TrimPrefix(comment, "/*"), "*/"))
}

// describe adds a short component definition, so that a report shows why a
// component differs from the type it replaced.
func (sdk *comparedSDK) describe(value *comparedType) string {
	text := value.String()
	if !isComponentReference(value) {
		return text
	}
	if definition := sdk.component(text); definition.form != comparedObject && definition.form != comparedIntersection {
		if source := definition.String(); len(source) <= 120 {
			return text + " (" + source + ")"
		}
	}
	return text
}

type comparedResponse struct {
	key, documentation string
	data, headers      *comparedType
	// output is what the response adds to the operation output. A response
	// without a buffered body adds nothing.
	output *comparedType
}

type comparedOperation struct {
	input, options, output *comparedType
	responses, errors      []comparedResponse
	codes, links, stream   *comparedType
	// pagination is the paginate signature and page the type of its items.
	pagination string
	page       *comparedType
	buffered   bool
	// security lists the schemes of each security requirement.
	security [][]string
}

func (operation comparedOperation) types() []*comparedType {
	result := []*comparedType{operation.input, operation.output, operation.codes, operation.stream, operation.page}
	for _, responses := range [][]comparedResponse{operation.responses, operation.errors} {
		for _, response := range responses {
			result = append(result, response.data, response.headers)
		}
	}
	return result
}

func (sdk *comparedSDK) operation(item ManifestOperation) (comparedOperation, error) {
	document, operation, route := sdk.plan.document, item.compiled, manifestRouteKey(item)
	var source bytes.Buffer
	if err := emitOperationTypes(&source, document, operation, item); err != nil {
		return comparedOperation{}, err
	}
	// Call interfaces repeat the types below, which are compared directly.
	declared, _, _ := strings.Cut(source.String(), "interface "+operationLocalTypePrefix+"RawCall ")
	declarations, err := parseComparedDeclarations(declared)
	if err != nil {
		return comparedOperation{}, fmt.Errorf("operation %s: %w", route, err)
	}
	result := comparedOperation{options: declarations[operationLocalTypePrefix+"Options"], output: declarations[operationLocalTypePrefix+"Output"], input: &comparedType{form: comparedObject}, codes: &comparedType{form: comparedObject}}
	if len(item.InputSections) > 0 {
		result.input = declarations[operationInputTypeName(operation.OperationID, operation.Method, operation.Path)]
	}
	if result.input == nil || result.options == nil || result.output == nil {
		return comparedOperation{}, fmt.Errorf("operation %s has incomplete generated types", route)
	}
	if result.buffered, err = operationHasBufferedSuccess(document, operation); err != nil {
		return comparedOperation{}, err
	}
	responses, err := operationResponses(document, operation)
	if err != nil {
		return comparedOperation{}, err
	}
	successes, err := rawResponseBranchTypes(document, responses, typeRenderContract)
	if err != nil {
		return comparedOperation{}, err
	}
	branches := responseStatusBranches(responses, true)
	if result.responses, err = comparedResponses(branches, successes, 2); err != nil {
		return comparedOperation{}, fmt.Errorf("operation %s responses: %w", route, err)
	}
	for index, branch := range branches {
		if result.responses[index].output, err = responseOutput(document, operation, branch.Media); err != nil {
			return comparedOperation{}, fmt.Errorf("operation %s output: %w", route, err)
		}
	}
	failures, err := httpErrorBranchTypes(document, responses, typeRenderContract)
	if err != nil {
		return comparedOperation{}, err
	}
	if result.errors, err = comparedResponses(responseStatusBranches(responses, false), failures, 1); err != nil {
		return comparedOperation{}, fmt.Errorf("operation %s errors: %w", route, err)
	}
	catalog, err := parseComparedType(item.renderError(typeRenderContract))
	if err != nil {
		return comparedOperation{}, fmt.Errorf("operation %s errors: %w", route, err)
	}
	for _, operand := range unionOperands(catalog) {
		if operand.text == "ServerError" && len(operand.arguments) == 2 {
			var code string
			if err := json.Unmarshal([]byte(operand.arguments[0].text), &code); err != nil {
				return comparedOperation{}, fmt.Errorf("operation %s error code: %w", route, err)
			}
			result.codes.members = append(result.codes.members, comparedMember{name: code, value: operand.arguments[1]})
		}
	}
	for _, requirement := range item.security {
		schemes := make([]string, 0, len(requirement.schemes))
		for _, scheme := range requirement.schemes {
			schemes = append(schemes, scheme.Name)
		}
		result.security = append(result.security, schemes)
	}
	if operation.PaginationPlan != nil {
		// The input and options of the route are compared on their own.
		result.pagination = strings.ReplaceAll(paginationFunctionType(item, "Item", false), quoteTS(route), "Route")
		page, err := operationItemTypeForScope(document, operation, typeRenderContract)
		if err != nil {
			return comparedOperation{}, err
		}
		if result.page, err = parseComparedType(page); err != nil {
			return comparedOperation{}, fmt.Errorf("operation %s pagination: %w", route, err)
		}
	}
	result.links = &comparedType{form: comparedObject}
	for _, group := range linkGroupsForSource(sdk.plan.links, route) {
		// The generated type names the input of both linked operations, which
		// are compared on their own, so an operation without input is no change.
		for index := range group.Links {
			group.Links[index].SourceHasInput, group.Links[index].TargetHasInput = true, true
		}
		contract, err := linkGroupContract(document, group)
		if err != nil {
			return comparedOperation{}, err
		}
		link, err := parseComparedType(strings.NewReplacer(sdk.moved...).Replace(contract))
		if err != nil {
			return comparedOperation{}, fmt.Errorf("operation %s links: %w", route, err)
		}
		result.links.members = append(result.links.members, comparedMember{name: group.Name, value: link})
	}
	if stream, exists := sdk.streams[route]; exists {
		if result.stream, err = parseComparedType(stream.ItemType); err != nil {
			return comparedOperation{}, fmt.Errorf("operation %s stream: %w", route, err)
		}
	}
	return result, nil
}

// comparedResponses joins declared statuses with their generated types. The
// type spells a default response as the statuses that remain, which would
// change whenever another response is declared. The data argument is the
// position of the body type.
func comparedResponses(branches []responseStatusBranch, types []string, data int) ([]comparedResponse, error) {
	result := make([]comparedResponse, 0, len(branches))
	for index, branch := range branches {
		value, err := parseComparedType(types[index])
		if err != nil {
			return nil, err
		}
		response := comparedResponse{key: branch.Response.Status, documentation: branch.Response.Description, data: value.arguments[data]}
		if branch.Media != nil {
			response.key += " " + branch.Media.ContentType
		}
		if len(value.arguments) > data+1 && data == 2 {
			response.headers = value.arguments[data+1]
		}
		result = append(result, response)
	}
	return result, nil
}

func responseOutput(document *ir.Document, operation ir.Operation, media *ir.MediaType) (*comparedType, error) {
	if media == nil {
		return comparedKeyword("void"), nil
	}
	if media.Raw["schema"] == nil && media.Raw["itemSchema"] != nil {
		return nil, nil
	}
	source, err := mediaOutputType(document, operation, *media, typeRenderContract)
	if err != nil {
		return nil, err
	}
	return parseComparedType(source)
}

func unionOperands(value *comparedType) []*comparedType {
	if value == nil {
		return nil
	}
	if value.form == comparedUnion {
		return value.arguments
	}
	return []*comparedType{value}
}

type typeFinding struct {
	owner  string
	change generator.Change
}

type typeComparison struct {
	before, after *comparedSDK
	roots         map[string]generator.ChangedOperation
	uses          map[string][]string
	relations     [typeFits]*typeRelation
	visited       map[componentPair]bool
	expanded      map[string]*typeExpansion
	// wrapped holds the replaced types whose common components are queued.
	wrapped  map[string]bool
	pending  []componentPair
	findings []typeFinding
	// owner is the operation or component that is being compared.
	owner string
	// receives is set for webhooks and callbacks. Their handlers read the input
	// and build the output, which is the reverse of what callers do.
	receives bool
	// unchanged is set while two equal types are compared for their documentation.
	unchanged bool
}

func newTypeComparison(before, after *comparedSDK) *typeComparison {
	return &typeComparison{
		before: before, after: after, roots: make(map[string]generator.ChangedOperation), uses: make(map[string][]string),
		visited: make(map[componentPair]bool), expanded: make(map[string]*typeExpansion), wrapped: make(map[string]bool),
	}
}

// componentPair names a component and the one that takes its place.
type componentPair struct{ before, after string }

// path starts the path of every change inside the component.
func (pair componentPair) path() string {
	if pair.before == pair.after {
		return pair.before
	}
	name, _ := comparedComponentName(pair.after)
	return pair.before + "(as " + quoteTS(name) + ")"
}

// visit queues two components, so that they are compared once for all of the
// declarations that name them.
func (comparison *typeComparison) visit(before, after *comparedType) {
	pair := componentPair{before.String(), after.String()}
	if pair.before != pair.after {
		comparison.uses[comparison.owner] = append(comparison.uses[comparison.owner], pair.path())
	}
	if !comparison.visited[pair] {
		comparison.visited[pair] = true
		comparison.pending = append(comparison.pending, pair)
	}
}

// common queues the components that two different types both lead to. A list
// around a component, for example, must not hide the changes of that component.
func (comparison *typeComparison) common(before, after *comparedType) {
	key := comparison.owner + "\x00" + before.String() + "\x00" + after.String()
	if comparison.unchanged || comparison.wrapped[key] {
		return
	}
	comparison.wrapped[key] = true
	remaining, seen := make(map[string]bool), make(map[string]bool)
	comparison.after.reach(after, func(component *comparedType) bool {
		known := remaining[component.String()]
		remaining[component.String()] = true
		return !known
	})
	comparison.before.reach(before, func(component *comparedType) bool {
		name := component.String()
		if seen[name] {
			return false
		}
		seen[name] = true
		if remaining[name] {
			comparison.visit(component, component)
		}
		return !remaining[name]
	})
}

func (comparison *typeComparison) report(class generator.ChangeClass, kind generator.ChangeKind, path, baseline, candidate string) {
	if comparison.unchanged && kind != generator.DocumentationChanged {
		return
	}
	comparison.findings = append(comparison.findings, typeFinding{owner: comparison.owner, change: generator.Change{Class: class, Kind: kind, Path: path, Baseline: baseline, Candidate: candidate}})
}

// directional reports a change that only one direction of data accepts.
func (comparison *typeComparison) directional(compatible bool, kind generator.ChangeKind, path, baseline, candidate string) {
	class := generator.ChangeBreaking
	if compatible {
		class = generator.ChangeCompatible
	}
	comparison.report(class, kind, path, baseline, candidate)
}

var placeholderDocumentation = regexp.MustCompile("^(OpenAPI property|OpenAPI component|[A-Z][a-z]+ parameter) `.*`\\.\n?")

func (comparison *typeComparison) documentation(path, baseline, candidate string) {
	baseline = strings.TrimSpace(placeholderDocumentation.ReplaceAllString(baseline, ""))
	candidate = strings.TrimSpace(placeholderDocumentation.ReplaceAllString(candidate, ""))
	if baseline != "" && baseline != candidate {
		comparison.report(generator.ChangeWarning, generator.DocumentationChanged, path, baseline, candidate)
	}
}

func operationDocumentation(operation ManifestOperation) string {
	lines := []string{operation.Summary, operation.Description}
	if operation.Deprecated {
		lines = append(lines, "@deprecated")
	}
	return strings.TrimSpace(strings.Join(lines, "\n\n"))
}

func (comparison *typeComparison) operation(before, after ManifestOperation) error {
	route := manifestRouteKey(before)
	comparison.owner = route
	comparison.roots[route] = generator.ChangedOperation{Route: route, OperationID: before.OperationID}
	previous, err := comparison.before.operation(before)
	if err != nil {
		return err
	}
	current, err := comparison.after.operation(after)
	if err != nil {
		return err
	}
	comparison.collect(route, previous.types()...)
	path := route + " "
	comparison.documentation(route, operationDocumentation(before), operationDocumentation(after))
	if before.compiled.RequestBody != nil && after.compiled.RequestBody != nil {
		comparison.documentation(path+"input.body", before.compiled.RequestBody.Description, after.compiled.RequestBody.Description)
	}
	comparison.input(path+"input", previous.input, current.input)
	comparison.objects(path+"options", previous.options, current.options, true)
	comparison.responses(path, previous, current)
	comparison.categories(previous.codes, current.codes)
	for _, change := range generator.SecurityChanges(comparison.roots[route], previous.security, current.security) {
		comparison.report(change.Class, change.Kind, change.Path, change.Baseline, change.Candidate)
	}

	for _, capability := range []struct {
		name          string
		before, after bool
	}{
		{"call", previous.buffered, current.buffered},
		{"stream", previous.stream != nil, current.stream != nil},
		{"paginate", previous.pagination != "", current.pagination != ""},
	} {
		if capability.before && !capability.after {
			comparison.report(generator.ChangeBreaking, generator.MethodRemoved, path+capability.name, capability.name, "")
		} else if !capability.before && capability.after {
			comparison.report(generator.ChangeCompatible, generator.MethodAdded, path+capability.name, "", capability.name)
		}
	}
	if previous.stream != nil && current.stream != nil {
		comparison.types(path+"stream[]", previous.stream, current.stream, false)
		for _, media := range removedNames(before.streamMediaTypes, after.streamMediaTypes) {
			comparison.report(generator.ChangeBreaking, generator.ValueRemoved, path+"stream.options.accept", quoteTS(media), "")
		}
	}
	if previous.pagination != "" && current.pagination != "" {
		if previous.pagination != current.pagination {
			comparison.report(generator.ChangeBreaking, generator.SignatureChanged, path+"paginate", previous.pagination, current.pagination)
		}
		// The items are part of the output, unless they come from another place there.
		if !slices.Equal(before.compiled.PaginationPlan.Response.Items, after.compiled.PaginationPlan.Response.Items) {
			comparison.types(path+"paginate[]", previous.page, current.page, false)
		}
	}
	comparison.objects(path+"links", previous.links, current.links, false)
	return nil
}

// categories compares the category of every error code that the operation keeps.
func (comparison *typeComparison) categories(before, after *comparedType) {
	remaining := make(map[string]bool, len(after.members))
	for _, member := range after.members {
		remaining[member.name] = true
	}
	for _, member := range before.members {
		code := quoteTS(member.name)
		previous, current := comparison.before.categories[member.name], comparison.after.categories[member.name]
		if !remaining[member.name] || previous == current {
			continue
		}
		if previous != "" {
			comparison.report(generator.ChangeBreaking, generator.ValueRemoved, "ServerErrorCodesByCategory["+quoteTS(previous)+"]("+code+")", code, "")
		}
		if current != "" {
			comparison.report(generator.ChangeCompatible, generator.ValueAdded, "ServerErrorCodesByCategory["+quoteTS(current)+"]("+code+")", "", code)
		}
	}
}

func removedNames(before, after []string) []string {
	remaining := make(map[string]bool, len(after))
	for _, name := range after {
		remaining[name] = true
	}
	var result []string
	for _, name := range before {
		if !remaining[name] {
			result = append(result, name)
		}
	}
	return result
}

// input compares parameters one by one. An SDK declares a parameter group only
// while it has members, so a missing group is an empty one.
func (comparison *typeComparison) input(path string, before, after *comparedType) {
	groups := make(map[string]bool)
	for _, descriptor := range requestInputSectionDescriptors {
		groups[descriptor.inputProperty] = descriptor.parameterLocation && descriptor.section != inputSectionQuerystring
	}
	split := func(value *comparedType) (map[string]*comparedType, *comparedType) {
		parameters, remaining := make(map[string]*comparedType), &comparedType{form: comparedObject}
		for _, member := range value.members {
			if groups[member.name] {
				parameters[member.name] = member.value
				continue
			}
			member.documentation = ""
			remaining.members = append(remaining.members, member)
		}
		return parameters, remaining
	}
	previous, previousRest := split(before)
	current, currentRest := split(after)
	for _, descriptor := range requestInputSectionDescriptors {
		name := descriptor.inputProperty
		if previous[name] == nil && current[name] == nil {
			continue
		}
		pair := [2]*comparedType{previous[name], current[name]}
		for index := range pair {
			if pair[index] == nil {
				pair[index] = &comparedType{form: comparedObject}
			}
		}
		comparison.objects(path+"."+name, pair[0], pair[1], true)
	}
	comparison.objects(path, previousRest, currentRest, true)
}

func (comparison *typeComparison) responses(path string, before, after comparedOperation) {
	buffered := before.buffered && after.buffered
	single := buffered && len(before.responses) == 1 && len(after.responses) == 1
	if single {
		comparison.types(path+"output", before.output, after.output, false)
		if before.responses[0].isOutput() && after.responses[0].isOutput() && before.responses[0].key == after.responses[0].key {
			// The raw response has the same body.
			before.responses[0].data, after.responses[0].data = nil, nil
		}
	}
	comparison.responseSet(path+"response", before.responses, after.responses, func(response comparedResponse) bool {
		// The output joins every successful body, so another body type changes it.
		return !buffered || single || response.output == nil || comparison.accepted(before.output, response.output, false)
	})
	if buffered && !single {
		current := make(map[string]comparedResponse, len(after.responses))
		for _, response := range after.responses {
			current[response.key] = response
		}
		for _, response := range before.responses {
			other := current[response.key]
			if response.output != nil && other.output != nil && !(response.isOutput() && other.isOutput()) {
				comparison.types(path+"output("+response.key+")", response.output, other.output, false)
			}
		}
	}
	comparison.responseSet(path+"error", before.errors, after.errors, func(comparedResponse) bool { return true })

	comparison.objects(path+"error.details", before.codes, after.codes, false)
}

// isOutput reports whether the raw body and the output have the same type. An
// envelope and a streamed body have another one.
func (response comparedResponse) isOutput() bool {
	return response.output != nil && response.output.String() == response.data.String()
}

func (comparison *typeComparison) responseSet(path string, before, after []comparedResponse, additive func(comparedResponse) bool) {
	remaining := make(map[string]comparedResponse, len(after))
	for _, response := range after {
		remaining[response.key] = response
	}
	for _, response := range before {
		name := path + "(" + response.key + ")"
		current, exists := remaining[response.key]
		delete(remaining, response.key)
		if !exists {
			comparison.report(generator.ChangeBreaking, generator.ResponseRemoved, name, comparison.before.describe(response.data), "")
			continue
		}
		comparison.documentation(name, response.documentation, current.documentation)
		if response.data != nil {
			comparison.types(name+".data", response.data, current.data, false)
		}
		if response.headers != nil && current.headers != nil {
			comparison.types(name+".headers", response.headers, current.headers, false)
		}
	}
	for _, response := range after {
		if _, added := remaining[response.key]; added {
			comparison.directional(additive(response), generator.ResponseAdded, path+"("+response.key+")", "", comparison.after.describe(response.data))
		}
	}
}

// components compares every component that declarations of both SDKs name, so a
// shared component is reported once for all operations that use it.
func (comparison *typeComparison) components() error {
	for len(comparison.pending) != 0 {
		pair := comparison.pending[0]
		comparison.pending = comparison.pending[1:]
		comparison.owner = pair.path()
		request := strings.HasPrefix(pair.before, "ComponentInput<") != comparison.receives
		comparison.types(pair.path(), comparison.before.component(pair.before), comparison.after.component(pair.after), request)
	}
	// Components that only a removed operation used are part of that removal.
	for reference := range comparison.uses {
		name, exists := comparedComponentName(reference)
		if !exists || !comparison.before.public[name] {
			continue
		}
		comparison.owner = reference
		path := "Components[" + quoteTS(name) + "]"
		if !comparison.after.public[name] {
			comparison.report(generator.ChangeBreaking, generator.TypeRemoved, path, path, "")
			continue
		}
		comparison.documentation(path, comparison.before.componentDocumentation(name), comparison.after.componentDocumentation(name))
	}
	for _, sdk := range []*comparedSDK{comparison.before, comparison.after} {
		if sdk.err != nil {
			return sdk.err
		}
	}
	return nil
}

// collect records the components that baseline declarations use.
func (comparison *typeComparison) collect(owner string, values ...*comparedType) {
	for _, value := range values {
		for _, component := range value.components() {
			reference := component.String()
			comparison.uses[owner] = append(comparison.uses[owner], reference)
			if _, known := comparison.uses[reference]; !known {
				comparison.uses[reference] = nil
				comparison.collect(reference, comparison.before.component(reference))
			}
		}
	}
}

// components lists the components that a type names.
func (value *comparedType) components() []*comparedType {
	if value == nil {
		return nil
	}
	if isComponentReference(value) {
		return []*comparedType{value}
	}
	var result []*comparedType
	for _, argument := range value.arguments {
		result = append(result, argument.components()...)
	}
	for _, member := range value.members {
		result = append(result, member.value.components()...)
	}
	return append(append(result, value.index.components()...), value.rest.components()...)
}

// reach walks the components behind a type. The visitor decides whether to look
// behind a component too.
func (sdk *comparedSDK) reach(value *comparedType, visit func(*comparedType) bool) {
	pending := value.components()
	for len(pending) != 0 {
		component := pending[len(pending)-1]
		pending = pending[:len(pending)-1]
		if !visit(component) {
			continue
		}
		reference := component.String()
		behind, known := sdk.behind[reference]
		if !known {
			behind = sdk.component(reference).components()
			sdk.behind[reference] = behind
		}
		pending = append(pending, behind...)
	}
}
