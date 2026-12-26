package golang

import (
	"strings"

	"openapi-sdkgen/internal/generator"
)

// comparedHandler names the declarations of one webhook or callback. It holds
// no part of the document, so that the document can be released.
type comparedHandler struct {
	contract    generator.InboundOperationInspection
	operationID string
	// name starts the names in the handler package, and model those of the
	// models that the document does not name.
	name, model string
	// security lists the schemes of each security requirement.
	security [][]string
}

func newComparedHandler(entry inboundOperationPlan) comparedHandler {
	definition := entry.Definition
	// The definition repeats its name when the document declares no ID.
	operationID, _ := definition.Operation.Raw["operationId"].(string)
	return comparedHandler{
		contract: generator.InboundOperationInspection{
			Kind: definition.Kind, Identity: definition.Identity, Name: definition.Name, Method: definition.Operation.Method, Expression: definition.Expression,
			SourceRoute: definition.SourceRoute, SourceOperationID: definition.SourceOperationID, ComponentName: definition.ComponentName,
		},
		operationID: operationID, name: entry.PublicName, model: entry.Operation.Name, security: securitySchemes(entry.Operation),
	}
}

func (handler comparedHandler) packageName() string { return handler.contract.Kind + "s" }

func (handler comparedHandler) constructor() string {
	return handler.packageName() + ".New" + handler.name + "Handler"
}

// uses lists the types that every handler function receives and returns.
func (handler comparedHandler) uses() []comparedUse {
	named := func(suffix string) comparedType {
		return comparedType{form: "name", text: handler.packageName() + "." + handler.name + suffix}
	}
	return []comparedUse{{value: named("Input")}, {value: named("Response"), request: true}}
}

// isHandlerPackage recognizes the packages that declare handlers.
func isHandlerPackage(name string) bool { return name == "webhooks" || name == "callbacks" }

func (declaration *comparedDeclaration) packageName() string {
	return declaration.name[:strings.IndexByte(declaration.name, '.')]
}

// handlerCalls lists the function that registers each handler. Code refers to a
// handler only by Go names, so a callback that keeps them is the same callback,
// even when its URL expression changed. The baseline routes are the previous
// routes of moved operations.
func handlerCalls(handlers []comparedHandler, baselineRoutes map[string]string) []generator.OperationCalls {
	result := make([]generator.OperationCalls, 0, len(handlers))
	for _, handler := range handlers {
		source := handler.contract.SourceRoute
		if route, moved := baselineRoutes[source]; moved {
			source = route
		}
		calls := generator.NewHandlerCalls(handler.contract, source, handler.operationID)
		calls.Operation = handler.constructor()
		calls.Keys = append(calls.Keys, calls.Operation)
		result = append(result, calls)
	}
	return result
}

// handler compares the input that a handler reads and the responses that it
// builds. The handler receives what an operation sends, so a new input field
// asks nothing of it, while a new required response field does.
func (comparison *declarationComparison) handler(before, after comparedHandler) {
	identity := before.contract.Identity
	comparison.owner = identity
	comparison.roots[identity] = generator.ChangedOperation{Route: identity, OperationID: before.operationID}
	if before.name != after.name {
		comparison.rename(map[string][2]string{before.packageName(): {before.name, after.name}, "models": {before.model, after.model}}, before.uses(), after.uses())
	}
	previous, current := before.uses(), after.uses()
	for index := range previous {
		comparison.visit(previous[index].value.text, current[index].value.text, previous[index].request)
	}
	comparison.documentation(before.constructor(), comparison.before.registrations[before.constructor()], comparison.after.registrations[after.constructor()])
	for _, change := range generator.HandlerSecurityChanges(comparison.roots[identity], before.security, after.security) {
		comparison.add(change)
	}
}
