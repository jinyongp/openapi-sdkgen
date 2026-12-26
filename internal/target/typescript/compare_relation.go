package typescript

import "slices"

// typeFit selects what a typeRelation asks of two types.
type typeFit uint8

const (
	// sameType holds when both SDKs declare the same type.
	sameType typeFit = iota
	// fitsResponse holds when baseline code can read a candidate response.
	fitsResponse
	// fitsRequest holds when the candidate accepts a baseline request.
	fitsRequest
	typeFits
)

// typeRelation decides whether a value of the source type fits the target
// type. It reads both types through their components, so component names and
// the order of declarations do not matter.
type typeRelation struct {
	fit            typeFit
	source, target *comparedSDK
	verdicts       map[string]bool
	// A recursive type reaches a pair that is still being checked. The pair is
	// then assumed to fit, and its result is final only after the pair that
	// started the recursion is decided. The stack holds the undecided pairs, and
	// open the lowest position on it that each of them depends on.
	open   map[string]int
	stack  []string
	lowest int
}

func (comparison *typeComparison) relation(fit typeFit) *typeRelation {
	if comparison.relations[fit] == nil {
		relation := &typeRelation{fit: fit, source: comparison.before, target: comparison.after, verdicts: make(map[string]bool), open: make(map[string]int)}
		if fit == fitsResponse {
			relation.source, relation.target = relation.target, relation.source
		}
		comparison.relations[fit] = relation
	}
	return comparison.relations[fit]
}

func (comparison *typeComparison) equal(before, after *comparedType) bool {
	return comparison.relation(sameType).holds(before, after)
}

// accepted reports whether baseline code still works with the candidate type.
func (comparison *typeComparison) accepted(before, after *comparedType, request bool) bool {
	if request {
		return comparison.relation(fitsRequest).holds(before, after)
	}
	return comparison.relation(fitsResponse).holds(after, before)
}

func (relation *typeRelation) decide(key string, check func() bool) bool {
	if verdict, decided := relation.verdicts[key]; decided {
		return verdict
	}
	if position, open := relation.open[key]; open {
		relation.lowest = min(relation.lowest, position)
		return true
	}
	position, outer := len(relation.stack), relation.lowest
	relation.stack, relation.open[key], relation.lowest = append(relation.stack, key), position, position
	holds := check()
	if holds && relation.lowest < position {
		relation.open[key] = relation.lowest
		relation.lowest = min(relation.lowest, outer)
		return true
	}
	for _, dependent := range relation.stack[position:] {
		delete(relation.open, dependent)
		if holds {
			relation.verdicts[dependent] = true
		}
	}
	relation.verdicts[key] = holds
	relation.stack, relation.lowest = relation.stack[:position], outer
	return holds
}

func (relation *typeRelation) holds(source, target *comparedType) bool {
	return relation.decide(source.String()+"\x00"+target.String(), func() bool {
		left, right := relation.source.operands(source), relation.target.operands(target)
		for _, value := range left {
			if !slices.ContainsFunc(right, func(option *comparedType) bool { return relation.operand(value, option) }) {
				return false
			}
		}
		if relation.fit != sameType {
			return true
		}
		for _, value := range right {
			if !slices.ContainsFunc(left, func(option *comparedType) bool { return relation.operand(option, value) }) {
				return false
			}
		}
		return true
	})
}

// operand compares two union members.
func (relation *typeRelation) operand(source, target *comparedType) bool {
	switch {
	case relation.fit != sameType && includes(target, source):
		return true
	case isObjectOperand(source) && isObjectOperand(target):
		return relation.decide("object\x00"+source.String()+"\x00"+target.String(), func() bool {
			return relation.objects(relation.source.shape(source), relation.target.shape(target))
		})
	case isObjectOperand(source) || isObjectOperand(target):
		return false
	case relation.fit != sameType && source.form == comparedTuple && target.form == comparedArray:
		items := source.arguments
		if source.rest != nil {
			items = append(slices.Clone(items), source.rest)
		}
		return !slices.ContainsFunc(items, func(item *comparedType) bool { return !relation.holds(item, target.arguments[0]) })
	case source.form != target.form || source.text != target.text || len(source.arguments) != len(target.arguments) || (source.rest == nil) != (target.rest == nil):
		return false
	}
	for index := range source.arguments {
		if !relation.holds(source.arguments[index], target.arguments[index]) {
			return false
		}
	}
	return source.rest == nil || relation.holds(source.rest, target.rest)
}

func (relation *typeRelation) objects(source, target objectShape) bool {
	if len(source.others) != len(target.others) {
		return false
	}
	for _, value := range source.others {
		if !slices.ContainsFunc(target.others, func(option *comparedType) bool { return relation.holds(value, option) }) {
			return false
		}
	}
	for _, value := range target.others {
		if !slices.ContainsFunc(source.others, func(option *comparedType) bool { return relation.holds(option, value) }) {
			return false
		}
	}
	remaining := make(map[string]comparedMember, len(target.members))
	for _, member := range target.members {
		remaining[member.name] = member
	}
	for _, member := range source.members {
		current, exists := remaining[member.name]
		delete(remaining, member.name)
		switch {
		case !exists && relation.fit == fitsResponse:
			continue
		case !exists:
			// A request can keep a field that the candidate allows as an undeclared key.
			if relation.fit == sameType || target.index == nil || !relation.holds(member.value, target.index) {
				return false
			}
			continue
		case member.optional && !current.optional || relation.fit == sameType && member.optional != current.optional:
			return false
		}
		if !relation.holds(member.value, current.value) {
			return false
		}
	}
	for _, member := range remaining {
		if relation.fit != fitsRequest || !member.optional {
			return false
		}
	}
	switch {
	case source.index == nil && target.index == nil:
		return true
	case target.index == nil:
		return relation.fit == fitsResponse
	case source.index == nil:
		return relation.fit == fitsRequest
	}
	return relation.holds(source.index, target.index)
}

// operands lists the members of a union. Components are replaced by what they
// declare, except for components that declare an object. Members that another
// member already includes, such as "a" beside string, are left out.
func (sdk *comparedSDK) operands(value *comparedType) []*comparedType {
	text := value.String()
	if known, exists := sdk.unions[text]; exists {
		return known
	}
	// An intersection that contains itself stays as it is.
	sdk.unions[text] = []*comparedType{value}
	var flat []*comparedType
	seen := make(map[string]bool)
	var add func(*comparedType)
	add = func(operand *comparedType) {
		key := operand.String()
		if seen[key] {
			return
		}
		seen[key] = true
		if operand.form == comparedUnion {
			for _, nested := range operand.arguments {
				add(nested)
			}
			return
		}
		if isComponentReference(operand) {
			if !sdk.declaresObject(operand) {
				add(sdk.component(key))
				return
			}
		} else if operand.form == comparedIntersection {
			if scalars, reduced := sdk.scalars(operand); reduced {
				for _, scalar := range scalars {
					add(scalar)
				}
				return
			}
		}
		switch {
		case operand.form == comparedName && key == "boolean":
			add(&comparedType{form: comparedLiteral, text: "true"})
			add(&comparedType{form: comparedLiteral, text: "false"})
		case operand.form == comparedName && key == "never":
		default:
			flat = append(flat, operand)
		}
	}
	add(value)
	result := make([]*comparedType, 0, len(flat))
	for _, operand := range flat {
		if !seen["unknown"] && !seen[wideType(operand)] || operand.String() == "unknown" {
			result = append(result, operand)
		}
	}
	sdk.unions[text] = result
	return result
}

// declaresObject reports whether a component reference stands for one object.
func (sdk *comparedSDK) declaresObject(reference *comparedType) bool {
	definition := sdk.component(reference.String())
	if definition.form == comparedIntersection {
		_, reduced := sdk.scalars(definition)
		return !reduced
	}
	return definition.form == comparedObject
}

// scalars reduces an intersection without members, such as string & "a", to
// the values that all of its operands allow.
func (sdk *comparedSDK) scalars(value *comparedType) ([]*comparedType, bool) {
	shape := sdk.shape(value)
	if len(shape.members) != 0 || shape.index != nil {
		return nil, false
	}
	result := []*comparedType{comparedKeyword("unknown")}
	for _, other := range shape.others {
		if isPresence(other) {
			continue
		}
		operands := sdk.operands(other)
		if slices.ContainsFunc(operands, func(operand *comparedType) bool { return !isScalar(operand) }) {
			return nil, false
		}
		var common []*comparedType
		for _, current := range result {
			for _, operand := range operands {
				if includes(operand, current) {
					common = append(common, current)
				} else if includes(current, operand) {
					common = append(common, operand)
				}
			}
		}
		result = common
	}
	return result, len(shape.others) != 0
}

// shape joins every component and intersection operand of an object.
func (sdk *comparedSDK) shape(value *comparedType) objectShape {
	text := value.String()
	shape, exists := sdk.shapes[text]
	if !exists {
		shape = newObjectShape(value)
		for settled := make(map[string]bool); ; {
			for len(shape.components) != 0 {
				shape.expand(sdk, componentReferences(shape.components), settled)
			}
			if !shape.dropNull() {
				break
			}
		}
		sdk.shapes[text] = shape
	}
	return shape
}

// dropNull joins an operand such as (T | null) as T, because an object that is
// also null has no value. It reports whether an operand changed.
func (shape *objectShape) dropNull() bool {
	if len(shape.members) == 0 && shape.index == nil {
		return false
	}
	changed, others := false, shape.others
	shape.others = nil
	for _, other := range others {
		if values, nullable := withoutNull(unionOperands(other)); nullable && len(values) != 0 && !isPresence(other) {
			changed = true
			shape.add(combine(comparedUnion, values...))
		} else {
			shape.others = append(shape.others, other)
		}
	}
	return changed
}

// isScalar recognizes a value without parts to compare.
func isScalar(value *comparedType) bool {
	return value.form == comparedLiteral || value.form == comparedOpaque || value.form == comparedName && len(value.arguments) == 0
}

func isObjectOperand(value *comparedType) bool {
	return value.form == comparedObject || value.form == comparedIntersection || isComponentReference(value)
}

// includes reports whether every value of a narrow scalar belongs to the wide type.
func includes(wide, narrow *comparedType) bool {
	text := wide.String()
	return text == "unknown" || isScalar(narrow) && (text == narrow.String() || text == wideType(narrow))
}

// wideType names the type that includes a literal. A boolean is always compared
// as its two literals.
func wideType(value *comparedType) string {
	if value.form != comparedLiteral {
		return ""
	}
	switch value.text[0] {
	case '"', '`':
		return "string"
	case 't', 'f':
		return ""
	default:
		return "number"
	}
}
