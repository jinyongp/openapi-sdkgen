package typescript

import (
	"slices"
	"sort"
	"strconv"
	"strings"

	"openapi-sdkgen/internal/generator"
)

// types compares two declarations of the same value. A response must still fit
// the type that callers read, and a request must still accept what they send.
func (comparison *typeComparison) types(path string, before, after *comparedType, request bool) {
	if !comparison.unchanged && comparison.equal(before, after) {
		// The comparison continues for the documentation of both types.
		comparison.unchanged = true
		defer func() { comparison.unchanged = false }()
	}
	left, right := splitBooleans(comparison.before.variants(before), comparison.after.variants(after))
	var pairs [][2]*comparedType
	settledLeft, settledRight := make(map[string]bool), make(map[string]bool)
	match := func() {
		left, right, pairs = pairEqual(left, right, pairs)
		for _, pair := range pairs {
			settledLeft[pair[0].String()], settledRight[pair[1].String()] = true, true
		}
	}
	match()
	for started := false; ; started = true {
		replaceLeft, replaceRight := comparison.replacements(left, right)
		if len(replaceLeft)+len(replaceRight) == 0 {
			break
		}
		if !started {
			finish := comparison.expand(path, before, after, request)
			if finish == nil {
				return
			}
			defer finish()
		}
		left, right = splitBooleans(comparison.before.expand(left, replaceLeft, settledLeft), comparison.after.expand(right, replaceRight, settledRight))
		match()
	}
	matched := func(side int) []*comparedType {
		values := make([]*comparedType, len(pairs))
		for index, pair := range pairs {
			values[index] = pair[side]
		}
		return values
	}
	left, right = comparison.before.distinct(left, matched(0)), comparison.after.distinct(right, matched(1))

	renamed, isRenamed := comparison.renamedValue(left, right)
	left, wasNull := withoutNull(left)
	right, isNull := withoutNull(right)
	if isRenamed {
		comparison.visit(renamed[0], renamed[1])
		left, right = nil, nil
	}
	if isNull && !hasUnknown(left) {
		comparison.directional(request, generator.BecameNullable, path, comparison.before.describe(before), comparison.after.describe(after))
	} else if wasNull && !hasUnknown(right) {
		comparison.directional(!request, generator.BecameNonNullable, path, comparison.before.describe(before), comparison.after.describe(after))
	}

	variants := comparison.newVariants(slices.Concat(matched(0), left), slices.Concat(matched(1), right))
	left, right, pairs = variants.pair(left, right, pairs, request)
	for _, pair := range pairs {
		if !isScalar(pair[0]) {
			comparison.structure(path+variants.label(pair[0], pair[1], comparison.before.operands(before)), pair[0], pair[1], request)
		}
	}
	if len(left)+len(right) == 0 {
		return
	}
	if allLiterals(left) && allLiterals(right) {
		for _, value := range left {
			comparison.report(generator.ChangeBreaking, generator.ValueRemoved, path+"("+value.text+")", value.text, "")
		}
		for _, value := range right {
			comparison.directional(request, generator.ValueAdded, path+"("+value.text+")", "", value.text)
		}
		return
	}
	compatible := request || len(left) == 0
	for _, value := range left {
		compatible = compatible && comparison.accepted(value, after, request)
	}
	if !request {
		for _, value := range right {
			compatible = compatible && comparison.accepted(before, value, request)
		}
	}
	comparison.replaced(path, before, after, compatible)
}

// replaced reports a type that changed as a whole. When both declarations read
// alike, the change is in a component that they name.
func (comparison *typeComparison) replaced(path string, before, after *comparedType, compatible bool) {
	if before.String() != after.String() {
		comparison.directional(compatible, generator.TypeChanged, path, comparison.before.describe(before), comparison.after.describe(after))
		comparison.common(before, after)
		return
	}
	for _, operand := range before.arguments {
		if isComponentReference(operand) {
			comparison.visit(operand, operand)
		} else {
			comparison.replaced(path, operand, operand, compatible)
		}
	}
}

// typeExpansion remembers the findings of one replaced type.
type typeExpansion struct {
	path     string
	active   bool
	findings []typeFinding
}

// maximumRepeatedFindings bounds the detail that a type repeats at every other
// place where the same replacement happened.
const maximumRepeatedFindings = 8

// expand starts the comparison of two types with different names. It returns
// nil when the same pair is already compared: a recursive type ends there, and
// another place gets the same findings under its own path.
func (comparison *typeComparison) expand(path string, before, after *comparedType, request bool) func() {
	key := comparison.owner + "\x00" + before.String() + "\x00" + after.String() + "\x00" + strconv.FormatBool(request) + strconv.FormatBool(comparison.unchanged)
	previous := comparison.expanded[key]
	if previous == nil {
		current, start := &typeExpansion{path: path, active: true}, len(comparison.findings)
		comparison.expanded[key] = current
		return func() {
			current.active, current.findings = false, slices.Clone(comparison.findings[start:])
		}
	}
	if previous.active {
		return nil
	}
	if len(previous.findings) <= maximumRepeatedFindings {
		for _, finding := range previous.findings {
			finding.change.Path = path + strings.TrimPrefix(finding.change.Path, previous.path)
			comparison.findings = append(comparison.findings, finding)
		}
		return nil
	}
	classes := make(map[generator.ChangeClass]bool)
	for _, finding := range previous.findings {
		classes[finding.change.Class] = true
	}
	for _, class := range []generator.ChangeClass{generator.ChangeBreaking, generator.ChangeCompatible} {
		if classes[class] {
			comparison.report(class, generator.TypeChanged, path, comparison.before.describe(before), comparison.after.describe(after))
			break
		}
	}
	return nil
}

func withoutNull(values []*comparedType) ([]*comparedType, bool) {
	kept := make([]*comparedType, 0, len(values))
	for _, value := range values {
		if value.form != comparedName || value.text != "null" {
			kept = append(kept, value)
		}
	}
	return kept, len(kept) != len(values)
}

func hasUnknown(values []*comparedType) bool {
	return slices.ContainsFunc(values, func(value *comparedType) bool { return value.String() == "unknown" })
}

// splitBooleans spells boolean as its literals when the other side names one.
func splitBooleans(left, right []*comparedType) ([]*comparedType, []*comparedType) {
	names := func(values []*comparedType) bool {
		return slices.ContainsFunc(values, func(value *comparedType) bool {
			return value.form == comparedLiteral && (value.text == "true" || value.text == "false")
		})
	}
	split := func(values []*comparedType) []*comparedType {
		var result []*comparedType
		for _, value := range values {
			if value.form == comparedName && value.text == "boolean" {
				result = append(result, &comparedType{form: comparedLiteral, text: "true"}, &comparedType{form: comparedLiteral, text: "false"})
				continue
			}
			result = append(result, value)
		}
		return result
	}
	if names(left) {
		right = split(right)
	}
	if names(right) {
		left = split(left)
	}
	return left, right
}

func pairEqual(left, right []*comparedType, pairs [][2]*comparedType) ([]*comparedType, []*comparedType, [][2]*comparedType) {
	byText := make(map[string]*comparedType, len(right))
	for _, value := range right {
		byText[value.String()] = value
	}
	matched := make(map[string]bool)
	var leftover []*comparedType
	for _, value := range left {
		key := value.String()
		if other := byText[key]; other != nil {
			if !matched[key] {
				matched[key] = true
				pairs = append(pairs, [2]*comparedType{value, other})
			}
			continue
		}
		leftover = append(leftover, value)
	}
	var added []*comparedType
	for _, value := range right {
		if !matched[value.String()] {
			added = append(added, value)
		}
	}
	return leftover, added, pairs
}

// variants lists union operands as they are declared. Only an intersection of
// plain values, such as string & "a", is replaced by its result.
func (sdk *comparedSDK) variants(value *comparedType) []*comparedType {
	var result []*comparedType
	for _, operand := range unionOperands(value) {
		if operand.form == comparedIntersection {
			if scalars, reduced := sdk.scalars(operand); reduced {
				result = append(result, scalars...)
				continue
			}
		}
		result = append(result, operand)
	}
	return result
}

// distinct drops plain values that another member of the same union includes.
func (sdk *comparedSDK) distinct(values, matched []*comparedType) []*comparedType {
	provided, members := make(map[string]int), make(map[string]bool)
	for _, value := range slices.Concat(matched, values) {
		if text := value.String(); !members[text] {
			members[text] = true
			for _, operand := range sdk.operands(value) {
				provided[operand.String()]++
			}
		}
	}
	return slices.DeleteFunc(slices.Clone(values), func(value *comparedType) bool {
		if !isScalar(value) {
			return false
		}
		return !slices.ContainsFunc(sdk.operands(value), func(operand *comparedType) bool {
			text := operand.String()
			return provided[text] < 2 && (text == "unknown" || provided["unknown"] == 0) && provided[wideType(operand)] == 0
		})
	})
}

// expand replaces the selected component references by their definitions. A
// settled value was already replaced or matched on this side, so it adds
// nothing to the union again.
func (sdk *comparedSDK) expand(values []*comparedType, selected, settled map[string]bool) []*comparedType {
	var result []*comparedType
	for _, value := range values {
		reference := value.String()
		if !isComponentReference(value) || !selected[reference] {
			result = append(result, value)
			continue
		}
		if settled[reference] {
			continue
		}
		settled[reference] = true
		for _, operand := range sdk.variants(sdk.component(reference)) {
			if !settled[operand.String()] {
				result = append(result, operand)
			}
		}
	}
	return result
}

// replacements selects the component references of a union to replace on each
// side. A component that declares an object stays, because the variants of both
// sides are paired as a whole. So do two components that replace each other.
func (comparison *typeComparison) replacements(left, right []*comparedType) (map[string]bool, map[string]bool) {
	leadingLeft, leadingRight := comparison.leading(left, right, unionOperands)
	if len(leadingLeft)+len(leadingRight) != 0 {
		return leadingLeft, leadingRight
	}
	if _, renamed := comparison.renamedValue(left, right); renamed {
		return nil, nil
	}
	return comparison.before.valueReferences(left), comparison.after.valueReferences(right)
}

// renamedValue returns the only component on each side when one replaces the
// other and neither declares an object. Such a pair is compared on its own.
func (comparison *typeComparison) renamedValue(left, right []*comparedType) ([2]*comparedType, bool) {
	left, _ = withoutNull(left)
	right, _ = withoutNull(right)
	if len(left) != 1 || len(right) != 1 || !isComponentReference(left[0]) || !isComponentReference(right[0]) {
		return [2]*comparedType{}, false
	}
	pair := [2]*comparedType{left[0], right[0]}
	if comparison.before.declaresObject(pair[0]) || comparison.after.declaresObject(pair[1]) {
		return pair, false
	}
	_, wasNull := withoutNull(comparison.before.operands(pair[0]))
	_, isNull := withoutNull(comparison.after.operands(pair[1]))
	return pair, wasNull == isNull
}

// valueReferences selects the references that stand for anything but one object.
func (sdk *comparedSDK) valueReferences(values []*comparedType) map[string]bool {
	return componentReferences(slices.DeleteFunc(slices.Clone(values), func(value *comparedType) bool {
		return isComponentReference(value) && sdk.declaresObject(value)
	}))
}

// leading selects references that lead to a component the other side names.
// They are replaced first, so that both sides meet at that component.
func (comparison *typeComparison) leading(left, right []*comparedType, parts func(*comparedType) []*comparedType) (map[string]bool, map[string]bool) {
	leftNames, rightNames := componentReferences(left), componentReferences(right)
	choose := func(sdk *comparedSDK, names, targets map[string]bool) map[string]bool {
		result := make(map[string]bool)
		for name := range names {
			if sdk.leads(name, targets, parts, make(map[string]bool)) {
				result[name] = true
			}
		}
		return result
	}
	return choose(comparison.before, leftNames, rightNames), choose(comparison.after, rightNames, leftNames)
}

// leads reports whether the definition of a component names one of the targets.
func (sdk *comparedSDK) leads(reference string, targets map[string]bool, parts func(*comparedType) []*comparedType, visited map[string]bool) bool {
	visited[reference] = true
	for name := range componentReferences(parts(sdk.component(reference))) {
		if targets[name] || !visited[name] && sdk.leads(name, targets, parts, visited) {
			return true
		}
	}
	return false
}

func componentReferences(values []*comparedType) map[string]bool {
	result := make(map[string]bool)
	for _, value := range values {
		if isComponentReference(value) {
			result[value.String()] = true
		}
	}
	return result
}

func allLiterals(values []*comparedType) bool {
	return !slices.ContainsFunc(values, func(value *comparedType) bool { return value.form != comparedLiteral })
}

// typeVariants pairs the objects, lists and streams of two unions.
type typeVariants struct {
	comparison *typeComparison
	// sizes counts the variants of one kind on each side.
	sizes [2]map[string]int
	// tags names the literal members that tell the objects of a side apart.
	tags map[string]bool
}

// variantKind groups the types that can be compared part by part.
func variantKind(value *comparedType) string {
	switch {
	case isScalar(value):
		return ""
	case isObjectOperand(value):
		return "object"
	case value.form == comparedArray:
		return "array"
	case value.form == comparedTuple:
		return "tuple"
	default:
		return value.text
	}
}

func (comparison *typeComparison) newVariants(left, right []*comparedType) *typeVariants {
	variants := &typeVariants{comparison: comparison, tags: make(map[string]bool)}
	repeated := make(map[string]bool)
	for side, values := range [][]*comparedType{left, right} {
		sizes, seen := make(map[string]int), make(map[string]bool)
		for _, value := range values {
			kind := variantKind(value)
			sizes[kind]++
			if kind != "object" {
				continue
			}
			for name, literal := range variants.literals(side, value) {
				variants.tags[name] = true
				repeated[name] = repeated[name] || seen[name+"\x00"+literal]
				seen[name+"\x00"+literal] = true
			}
		}
		variants.sizes[side] = sizes
	}
	for name := range repeated {
		if repeated[name] {
			delete(variants.tags, name)
		}
	}
	return variants
}

// literals returns the members of an object that have exactly one value.
func (variants *typeVariants) literals(side int, value *comparedType) map[string]string {
	sdk := variants.comparison.before
	if side == 1 {
		sdk = variants.comparison.after
	}
	result := make(map[string]string)
	for _, member := range sdk.shape(value).members {
		if operands := sdk.operands(member.value); len(operands) == 1 && operands[0].form == comparedLiteral {
			result[member.name] = operands[0].text
		}
	}
	return result
}

// pair finds the candidate variant of each baseline variant, best match first.
func (variants *typeVariants) pair(left, right []*comparedType, pairs [][2]*comparedType, request bool) ([]*comparedType, []*comparedType, [][2]*comparedType) {
	type match struct{ left, right, score int }
	var matches []match
	for leftIndex, value := range left {
		for rightIndex, other := range right {
			if score := variants.similarity(value, other, request); score > 0 {
				matches = append(matches, match{leftIndex, rightIndex, score})
			}
		}
	}
	sort.SliceStable(matches, func(i, j int) bool { return matches[i].score > matches[j].score })
	pairedLeft, pairedRight := make(map[int]int), make(map[int]bool)
	for _, match := range matches {
		if _, paired := pairedLeft[match.left]; !paired && !pairedRight[match.right] {
			pairedLeft[match.left], pairedRight[match.right] = match.right, true
		}
	}
	var removed, added []*comparedType
	for index, value := range left {
		if other, paired := pairedLeft[index]; paired {
			pairs = append(pairs, [2]*comparedType{value, right[other]})
		} else {
			removed = append(removed, value)
		}
	}
	for index, value := range right {
		if !pairedRight[index] {
			added = append(added, value)
		}
	}
	return removed, added, pairs
}

// similarity ranks how likely two variants are the same one. Zero means that
// they are different variants.
func (variants *typeVariants) similarity(before, after *comparedType, request bool) int {
	kind := variantKind(before)
	if kind == "" || kind != variantKind(after) {
		return 0
	}
	const equal, tagged, accepted = 1 << 40, 1 << 20, 1 << 19
	comparison, score := variants.comparison, 0
	if variants.sizes[0][kind] == 1 && variants.sizes[1][kind] == 1 {
		return equal
	}
	if kind == "object" {
		other := variants.literals(1, after)
		for name, literal := range variants.literals(0, before) {
			if current, exists := other[name]; exists && variants.tags[name] {
				if current != literal {
					return 0
				}
				score += tagged
			}
		}
		// Up to a thousand points rank the share of common members.
		previous, current, common := comparison.before.shape(before).members, comparison.after.shape(after), 0
		for _, member := range previous {
			if _, exists := current.member(member.name); exists {
				common++
			}
		}
		if total := len(previous) + len(current.members) - common; total != 0 {
			score += 1000 * common / total
		}
	}
	if comparison.equal(before, after) {
		return score + equal
	}
	if comparison.accepted(before, after, request) {
		score += accepted
	}
	return score
}

// label tells the variants of a union apart in a path. A variant without a tag
// has the position of its baseline declaration.
func (variants *typeVariants) label(before, after *comparedType, declared []*comparedType) string {
	kind := variantKind(before)
	if variants.sizes[0][kind] < 2 && variants.sizes[1][kind] < 2 {
		return ""
	}
	if kind == "object" {
		current, tag := variants.literals(1, after), ""
		for name, literal := range variants.literals(0, before) {
			if variants.tags[name] && current[name] == literal && (tag == "" || name < tag) {
				tag = name
			}
		}
		if tag != "" {
			return "(" + tag + "=" + current[tag] + ")"
		}
	}
	position := 1
	for _, value := range declared {
		if value.String() == before.String() {
			break
		}
		if variantKind(value) == kind {
			position++
		}
	}
	return "(" + kind + " " + strconv.Itoa(position) + ")"
}

// structure compares two types of the same kind.
func (comparison *typeComparison) structure(path string, before, after *comparedType, request bool) {
	switch {
	case isComponentReference(before) && isComponentReference(after):
		comparison.visit(before, after)
	case isObjectOperand(before):
		comparison.objects(path, before, after, request)
	case len(before.arguments) != len(after.arguments) || (before.rest == nil) != (after.rest == nil):
		comparison.replaced(path, before, after, comparison.accepted(before, after, request))
	case before.form == comparedTuple:
		for index := range before.arguments {
			comparison.types(path+"["+literalTS(index)+"]", before.arguments[index], after.arguments[index], request)
		}
		if before.rest != nil {
			comparison.types(path+"[]", before.rest, after.rest, request)
		}
	default:
		// An array and a stream have one item type.
		for index := range before.arguments {
			comparison.types(path+"[]", before.arguments[index], after.arguments[index], request)
		}
	}
}

type objectShape struct {
	members []comparedMember
	index   *comparedType
	// components and others are the intersection operands that stay separate.
	components, others []*comparedType
}

func newObjectShape(value *comparedType) objectShape {
	var shape objectShape
	shape.add(value)
	return shape
}

func (shape *objectShape) add(value *comparedType) {
	switch {
	case value.form == comparedIntersection:
		for _, operand := range value.arguments {
			shape.add(operand)
		}
	case isComponentReference(value):
		shape.components = append(shape.components, value)
	case value.form == comparedObject:
		if value.index != nil && value.index.String() != "never" {
			// An undeclared key has to fit every operand.
			switch {
			case shape.index == nil || shape.index.String() == "unknown":
				shape.index = value.index
			case value.index.String() != "unknown":
				shape.index = combine(comparedIntersection, shape.index, value.index)
			}
		}
		for _, member := range value.members {
			shape.join(member)
		}
	case value.String() == "unknown":
		// A schema without a type does not restrict the other operands.
	default:
		shape.others = append(shape.others, value)
	}
}

func (shape *objectShape) join(member comparedMember) {
	position := slices.IndexFunc(shape.members, func(existing comparedMember) bool { return existing.name == member.name })
	if position < 0 {
		shape.members = append(shape.members, member)
		return
	}
	existing := &shape.members[position]
	existing.optional = existing.optional && member.optional
	if existing.documentation == "" {
		existing.documentation = member.documentation
	}
	switch {
	case isPresence(member.value):
	case isPresence(existing.value):
		existing.value = member.value
	default:
		existing.value = combine(comparedIntersection, existing.value, member.value)
	}
}

func (shape objectShape) member(name string) (comparedMember, bool) {
	index := slices.IndexFunc(shape.members, func(member comparedMember) bool { return member.name == name })
	if index < 0 {
		return comparedMember{}, false
	}
	return shape.members[index], true
}

// expand joins the definitions of the selected components, each of them once.
func (shape *objectShape) expand(sdk *comparedSDK, selected, settled map[string]bool) {
	components := shape.components
	shape.components = nil
	for _, component := range components {
		reference := component.String()
		switch {
		case settled[reference]:
		case selected[reference]:
			settled[reference] = true
			shape.add(sdk.component(reference))
		default:
			shape.components = append(shape.components, component)
		}
	}
}

// isPresence recognizes a member that is only required, without its own schema.
func isPresence(value *comparedType) bool { return value.String() == "{} | null" }

// objects compares members after joining intersection operands.
func (comparison *typeComparison) objects(path string, before, after *comparedType, request bool) {
	left, right := newObjectShape(before), newObjectShape(after)
	settledLeft, settledRight := make(map[string]bool), make(map[string]bool)
	// Components that both sides extend are compared on their own.
	var shared [][2]*comparedType
	for started := false; ; started = true {
		left.components, right.components, shared = pairEqual(left.components, right.components, shared)
		for _, pair := range shared {
			settledLeft[pair[0].String()], settledRight[pair[1].String()] = true, true
		}
		if len(left.components)+len(right.components) == 0 {
			break
		}
		replaceLeft, replaceRight := comparison.leading(left.components, right.components, func(value *comparedType) []*comparedType {
			return newObjectShape(value).components
		})
		if len(replaceLeft)+len(replaceRight) == 0 {
			if comparison.replaces(left, right) {
				shared = append(shared, [2]*comparedType{left.components[0], right.components[0]})
				break
			}
			replaceLeft, replaceRight = componentReferences(left.components), componentReferences(right.components)
		}
		if !started {
			finish := comparison.expand(path, before, after, request)
			if finish == nil {
				return
			}
			defer finish()
		}
		left.expand(comparison.before, replaceLeft, settledLeft)
		right.expand(comparison.after, replaceRight, settledRight)
	}
	for _, pair := range shared {
		comparison.visit(pair[0], pair[1])
	}
	// A member that only one side repeats beside a component combines with it.
	for _, name := range differingMembers(left.members, right.members) {
		for _, pair := range shared {
			if member, exists := comparison.before.shape(pair[0]).member(name); exists {
				left.join(member)
			}
			if member, exists := comparison.after.shape(pair[1]).member(name); exists {
				right.join(member)
			}
		}
	}
	if !comparison.others(path, before, after, left.others, right.others, request) {
		return
	}

	remaining := make(map[string]comparedMember, len(right.members))
	for _, member := range right.members {
		remaining[member.name] = member
	}
	for _, member := range left.members {
		name := memberPath(path, member.name)
		current, exists := remaining[member.name]
		delete(remaining, member.name)
		if !exists {
			accepted := request && right.index != nil && comparison.accepted(member.value, right.index, request)
			comparison.directional(accepted, generator.FieldRemoved, name, comparison.before.describe(member.value), "")
			continue
		}
		comparison.documentation(name, member.documentation, current.documentation)
		if member.optional != current.optional {
			kind := generator.FieldBecameRequired
			if current.optional {
				kind = generator.FieldBecameOptional
			}
			declare := func(sdk *comparedSDK, member comparedMember) string {
				marker := ""
				if member.optional {
					marker = "?"
				}
				return memberName(member.name) + marker + ": " + sdk.describe(member.value)
			}
			comparison.directional(current.optional == request, kind, name, declare(comparison.before, member), declare(comparison.after, current))
		}
		comparison.types(name, member.value, current.value, request)
	}
	widened := false
	for _, member := range right.members {
		if _, added := remaining[member.name]; added {
			comparison.directional(!request || member.optional, generator.FieldAdded, memberPath(path, member.name), "", comparison.after.describe(member.value))
			// Code that reads every key of a response also meets the new member.
			widened = widened || !request && left.index != nil && right.index != nil && !comparison.accepted(left.index, member.value, request)
		}
	}
	if widened {
		comparison.report(generator.ChangeBreaking, generator.TypeChanged, path+"[string]", comparison.before.describe(left.index), comparison.after.describe(right.index))
		return
	}
	comparison.index(path, left, right, request)
}

// replaces reports whether one component replaces another. The members beside
// them must not repeat a member of either component, because such a member
// belongs to both.
func (comparison *typeComparison) replaces(left, right objectShape) bool {
	if len(left.components) != 1 || len(right.components) != 1 || (left.index == nil) != (right.index == nil) {
		return false
	}
	if comparison.unchanged && !comparison.equal(left.components[0], right.components[0]) {
		return false
	}
	before, after := comparison.before.shape(left.components[0]), comparison.after.shape(right.components[0])
	return !slices.ContainsFunc(differingMembers(left.members, right.members), func(name string) bool {
		_, previous := before.member(name)
		_, current := after.member(name)
		return previous || current
	})
}

// differingMembers names the members that are not declared alike on both sides.
func differingMembers(left, right []comparedMember) []string {
	var result []string
	for _, member := range left {
		current, exists := objectShape{members: right}.member(member.name)
		if !exists || member.optional != current.optional || member.value.String() != current.value.String() {
			result = append(result, member.name)
		}
	}
	for _, member := range right {
		if _, exists := (objectShape{members: left}).member(member.name); !exists {
			result = append(result, member.name)
		}
	}
	return result
}

// others compares the operands of an intersection that are not objects, such
// as a union. It reports false when the whole type changed.
func (comparison *typeComparison) others(path string, before, after *comparedType, left, right []*comparedType, request bool) bool {
	if len(left) != len(right) {
		comparison.replaced(path, before, after, comparison.accepted(before, after, request))
		return comparison.unchanged
	}
	remaining := slices.Clone(right)
	var changed []*comparedType
	for _, value := range left {
		index := slices.IndexFunc(remaining, func(other *comparedType) bool { return comparison.equal(value, other) })
		if index < 0 {
			changed = append(changed, value)
			continue
		}
		comparison.types(path, value, remaining[index], request)
		remaining = slices.Delete(remaining, index, index+1)
	}
	for index, value := range changed {
		comparison.types(path, value, remaining[index], request)
	}
	return true
}

// index compares the values of undeclared keys. The generated type also lists
// every declared member there, which must not repeat the member changes.
func (comparison *typeComparison) index(path string, left, right objectShape, request bool) {
	path += "[string]"
	switch {
	case left.index == nil && right.index == nil:
		return
	case right.index == nil:
		comparison.report(generator.ChangeBreaking, generator.FieldRemoved, path, comparison.before.describe(left.index), "")
		return
	case left.index == nil:
		comparison.report(generator.ChangeCompatible, generator.FieldAdded, path, "", comparison.after.describe(right.index))
		return
	}
	declared := func(shape objectShape) map[string]bool {
		result := make(map[string]bool)
		for _, member := range shape.members {
			for _, operand := range unionOperands(member.value) {
				result[operand.String()] = true
			}
			result["undefined"] = true
		}
		return result
	}
	values := func(value *comparedType) map[string]bool {
		result := make(map[string]bool)
		for _, operand := range unionOperands(value) {
			result[operand.String()] = true
		}
		return result
	}
	own := func(shape objectShape, declared, other, otherDeclared map[string]bool) []*comparedType {
		var result []*comparedType
		for _, operand := range unionOperands(shape.index) {
			if key := operand.String(); !declared[key] || other[key] && !otherDeclared[key] {
				result = append(result, operand)
			}
		}
		return result
	}
	leftDeclared, rightDeclared := declared(left), declared(right)
	before := own(left, leftDeclared, values(right.index), rightDeclared)
	after := own(right, rightDeclared, values(left.index), leftDeclared)
	if len(before) == 0 && len(after) == 0 {
		return
	}
	if len(before) == 0 || len(after) == 0 {
		before, after = unionOperands(left.index), unionOperands(right.index)
	}
	comparison.types(path, combine(comparedUnion, before...), combine(comparedUnion, after...), request)
}
