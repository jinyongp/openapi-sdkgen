package golang

import (
	"strconv"

	"openapi-sdkgen/internal/compiler/ir"
	"openapi-sdkgen/internal/generator"
	"openapi-sdkgen/internal/http/extension"
)

// comparedErrors describes the helpers that the root client declares for the
// server errors of all operations.
type comparedErrors struct {
	// contracts are the error codes by helper name.
	contracts map[string]comparedError
	// categories are the category constants by category.
	categories map[string]string
	// routes are the operations that can return each error code.
	routes map[string][]string
}

type comparedError struct{ Code, Category string }

func newComparedErrors(document *ir.Document, selection *generationSelection, contracts []errorContractPlan, names namePlan) comparedErrors {
	if len(contracts) == 0 {
		return comparedErrors{}
	}
	contracts, names = clientErrors(document, selection, contracts, names)
	result := comparedErrors{contracts: make(map[string]comparedError), categories: names.errorCategories, routes: make(map[string][]string)}
	for _, contract := range contracts {
		result.contracts[contract.Name] = comparedError{Code: contract.Code, Category: contract.Category}
	}
	planner, codes := extension.Planner{}, make(map[string][]string)
	view := *selection.view(document)
	operations := view.Operations
	for index, operation := range operations {
		view.Operations = operations[index : index+1]
		returned := make(map[string]bool)
		for name := range planner.ReachableErrorSchemas(&view) {
			if _, known := codes[name]; !known {
				codes[name] = nil
				for _, variant := range planner.ErrorEnvelopes(document, document.ComponentSchemas[name]) {
					codes[name] = append(codes[name], variant.Codes...)
				}
			}
			for _, code := range codes[name] {
				if !returned[code] {
					returned[code] = true
					result.routes[code] = append(result.routes[code], operation.RouteKey)
				}
			}
		}
	}
	return result
}

// errors compares the error helpers. Each of them is reported for the compared
// operations that can return its code, so the helpers of a removed operation
// are part of that removal.
func (comparison *declarationComparison) errors(before, after comparedErrors, baselineRoutes map[string]string) {
	const codeOwner, categoryOwner = "error code ", "error category "
	owned := make(map[string]bool)
	own := func(errors comparedErrors, baselineRoute func(string) string) {
		for _, contract := range errors.contracts {
			for _, route := range errors.routes[contract.Code] {
				if route = baselineRoute(route); route == "" {
					continue
				}
				owners := []string{codeOwner + contract.Code}
				if contract.Category != "" {
					owners = append(owners, categoryOwner+contract.Category)
				}
				for _, owner := range owners {
					owned[owner] = true
					comparison.uses[route] = append(comparison.uses[route], owner)
				}
			}
		}
	}
	own(before, func(route string) string { return comparison.roots[route].Route })
	own(after, func(route string) string { return baselineRoutes[route] })
	report := func(owner string, class generator.ChangeClass, kind generator.ChangeKind, path, baseline, candidate string) {
		if owned[owner] {
			comparison.owner = owner
			comparison.add(generator.Change{Class: class, Kind: kind, Path: path, Baseline: baseline, Candidate: candidate})
		}
	}

	for name, contract := range before.contracts {
		owner, path, code := codeOwner+contract.Code, name+"Code", strconv.Quote(contract.Code)
		current, exists := after.contracts[name]
		switch {
		case !exists:
			report(owner, generator.ChangeBreaking, generator.ValueRemoved, path, code, "")
			continue
		case contract.Code != current.Code:
			report(owner, generator.ChangeBreaking, generator.TypeChanged, path, code, strconv.Quote(current.Code))
		case contract.Category != current.Category:
			// A constant that only one side has is reported on its own.
			if constant := before.categories[contract.Category]; contract.Category != "" && after.categories[contract.Category] == constant {
				report(owner, generator.ChangeBreaking, generator.ValueRemoved, constant+"("+code+")", code, "")
			}
			if constant := after.categories[current.Category]; current.Category != "" && before.categories[current.Category] == constant {
				report(owner, generator.ChangeCompatible, generator.ValueAdded, constant+"("+code+")", "", code)
			}
		}
		if owned[owner] {
			comparison.owner = owner
			comparison.visit("models."+name+"Details", "models."+name+"Details", false)
		}
	}
	for name, contract := range after.contracts {
		if _, exists := before.contracts[name]; !exists {
			report(codeOwner+contract.Code, generator.ChangeCompatible, generator.ValueAdded, name+"Code", "", strconv.Quote(contract.Code))
		}
	}
	for category, constant := range before.categories {
		if after.categories[category] != constant {
			report(categoryOwner+category, generator.ChangeBreaking, generator.ValueRemoved, constant, strconv.Quote(category), "")
		}
	}
	for category, constant := range after.categories {
		if before.categories[category] != constant {
			report(categoryOwner+category, generator.ChangeCompatible, generator.ValueAdded, constant, "", strconv.Quote(category))
		}
	}
}
