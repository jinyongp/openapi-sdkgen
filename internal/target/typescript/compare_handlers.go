package typescript

import (
	"fmt"

	"openapi-sdkgen/internal/generator"
)

// comparedHandler holds the declarations of one webhook or callback.
type comparedHandler struct {
	contract    generator.InboundOperationInspection
	operationID string
	// route and operation are the types that name the handler.
	route, operation  string
	params, body      string
	hasBody, required bool
	responses         []inboundResponseVariant
	security          any
}

func (sdk *comparedSDK) addHandlers(contracts []generator.InboundOperationInspection) {
	add := func(handler comparedHandler, source inboundDefinitionSource) {
		handler.contract = contracts[len(sdk.handlers)]
		// The definition repeats its name when the document declares no ID.
		handler.operationID, _ = source.operation["operationId"].(string)
		sdk.handlers = append(sdk.handlers, handler)
	}
	for _, definition := range sdk.plan.webhooks {
		add(comparedHandler{
			operation: indexedType("Webhooks", definition.name, definition.method), params: definition.paramsType,
			body: definition.bodyType, hasBody: definition.hasBody, required: definition.bodyRequired, responses: definition.responseVariants, security: definition.security,
		}, definition.schemaSource)
	}
	for _, definition := range sdk.plan.callbacks {
		handler := comparedHandler{
			params: definition.paramsType, body: definition.bodyType, hasBody: definition.hasBody, required: definition.bodyRequired,
			responses: definition.responseVariants, security: definition.security,
		}
		root, keys := callbackLookupPath(definition, false)
		if definition.componentName != "" || definition.sourceOperationID != "" {
			handler.operation = indexedType(root, keys...)
		}
		if definition.componentName == "" {
			root, keys = callbackLookupPath(definition, true)
			handler.route = indexedType(root, keys...)
		}
		add(handler, definition.schemaSource)
	}
}

func indexedType(name string, keys ...string) string {
	for _, key := range keys {
		name += "[" + quoteTS(key) + "]"
	}
	return name
}

// handlerCalls lists the types that name each handler. The baseline routes are
// the previous routes of moved operations.
func handlerCalls(handlers []comparedHandler, baselineRoutes map[string]string) []generator.OperationCalls {
	result := make([]generator.OperationCalls, 0, len(handlers))
	for _, handler := range handlers {
		source := handler.contract.SourceRoute
		if route, moved := baselineRoutes[source]; moved {
			source = route
		}
		calls := generator.NewHandlerCalls(handler.contract, source, handler.operationID)
		calls.Operation, calls.Route = handler.operation, handler.route
		result = append(result, calls)
	}
	return result
}

type handlerTypes struct {
	// params holds one object for each parameter location, and body an object
	// with the declared body as its only member.
	params, body *comparedType
	responses    []*comparedType
	security     [][]string
}

func (sdk *comparedSDK) handler(handler comparedHandler) (handlerTypes, error) {
	fail := func(err error) (handlerTypes, error) {
		return handlerTypes{}, fmt.Errorf("handler %s: %w", handler.contract.Identity, err)
	}
	result := handlerTypes{body: &comparedType{form: comparedObject}}
	var err error
	if result.params, err = parseComparedType(handler.params); err != nil {
		return fail(err)
	}
	if handler.hasBody {
		value, err := parseComparedType(handler.body)
		if err != nil {
			return fail(err)
		}
		if !handler.required {
			value = withoutKeyword(value, "undefined")
		}
		result.body.members = []comparedMember{{name: "body", optional: !handler.required, value: value}}
	}
	for _, response := range handler.responses {
		value, err := parseComparedType(response.typeName)
		if err != nil {
			return fail(err)
		}
		result.responses = append(result.responses, value)
	}
	requirements, err := inboundSecurityRequirements(sdk.plan.document, handler.security)
	if err != nil {
		return fail(err)
	}
	for _, requirement := range requirements {
		schemes := make([]string, 0, len(requirement.Schemes))
		for _, scheme := range requirement.Schemes {
			schemes = append(schemes, scheme.Name)
		}
		result.security = append(result.security, schemes)
	}
	return result, nil
}

// handler compares the context that a handler reads and the responses that it
// can return.
func (comparison *typeComparison) handler(before, after comparedHandler) error {
	identity := before.contract.Identity
	comparison.owner = identity
	comparison.roots[identity] = generator.ChangedOperation{Route: identity, OperationID: before.operationID}
	previous, err := comparison.before.handler(before)
	if err != nil {
		return err
	}
	current, err := comparison.after.handler(after)
	if err != nil {
		return err
	}
	comparison.collect(identity, append([]*comparedType{previous.params, previous.body}, previous.responses...)...)
	// Every location is declared, even without parameters.
	for index, location := range previous.params.members {
		comparison.objects(identity+" context.params."+location.name, location.value, current.params.members[index].value, false)
	}
	comparison.objects(identity+" context", previous.body, current.body, false)
	comparison.handlerResponses(identity+" response", before.responses, after.responses, previous.responses, current.responses)
	for _, change := range generator.HandlerSecurityChanges(comparison.roots[identity], previous.security, current.security) {
		comparison.report(change.Class, change.Kind, change.Path, change.Baseline, change.Candidate)
	}
	return nil
}

func (comparison *typeComparison) handlerResponses(path string, before, after []inboundResponseVariant, previous, current []*comparedType) {
	if len(before) == 0 && len(after) == 0 {
		return
	}
	declared := func(values []*comparedType) *comparedType {
		if len(values) == 0 {
			return comparedKeyword("InboundResponse")
		}
		return combine(comparedUnion, values...)
	}
	accepted := declared(current)
	if len(before) == 0 || len(after) == 0 {
		// Without declared responses, a handler can return any response.
		comparison.directional(len(after) == 0, generator.TypeChanged, path, declared(previous).String(), accepted.String())
		return
	}
	remaining := make(map[string]*comparedType, len(after))
	for index, response := range after {
		remaining[response.key] = current[index]
	}
	for index, response := range before {
		name := path + "(" + response.key + ")"
		value, exists := remaining[response.key]
		delete(remaining, response.key)
		if exists {
			comparison.objects(name, previous[index], value, true)
			continue
		}
		// A response for a range or for every other status can take its place.
		comparison.directional(comparison.accepted(previous[index], accepted, true), generator.ResponseRemoved, name, previous[index].String(), "")
	}
	for index, response := range after {
		if _, added := remaining[response.key]; added {
			comparison.report(generator.ChangeCompatible, generator.ResponseAdded, path+"("+response.key+")", "", current[index].String())
		}
	}
}
