package typescript

import (
	"fmt"
	"slices"
	"strings"
	"testing"
)

func compareDeclaredTypes(t *testing.T, before, after string, components [2]map[string]string) []string {
	t.Helper()
	parse := func(source string) *comparedType {
		value, err := parseComparedType(source)
		if err != nil {
			t.Fatalf("%s: %v", source, err)
		}
		return value
	}
	var sdks [2]*comparedSDK
	for index := range sdks {
		sdks[index] = emptyComparedSDK()
		for name, source := range components[index] {
			sdks[index].components[`ComponentOutput<"`+name+`">`] = parse(source)
		}
	}
	comparison := newTypeComparison(sdks[0], sdks[1])
	comparison.types("value", parse(before), parse(after), false)
	if err := comparison.components(); err != nil {
		t.Fatal(err)
	}
	var changes []string
	for _, finding := range comparison.findings {
		changes = append(changes, string(finding.change.Class)+" "+finding.change.ID())
	}
	return changes
}

func TestCompareTypesFollowsComponentStructure(t *testing.T) {
	const cat, dog, lizard = `ComponentOutput<"Cat">`, `ComponentOutput<"Dog">`, `ComponentOutput<"Lizard">`
	pets := map[string]string{
		"Cat": `{ kind: "cat"; lives: number }`, "Dog": `{ kind: "dog"; good: boolean }`, "Lizard": `{ kind: "lizard" }`,
		"Pet": cat + " | " + dog, "Animal": `ComponentOutput<"Pet"> | ` + lizard, "Named": cat + ` & { name: string }`,
	}
	wide := make([]string, maximumRepeatedFindings+1)
	for index := range wide {
		wide[index] = "field" + string(rune('A'+index)) + ": string"
	}
	fields := strings.Join(wide, "; ")
	for _, test := range []struct {
		name          string
		before, after string
		components    [2]map[string]string
		expected      []string
	}{
		{name: "a union component is inlined", before: `ComponentOutput<"Pet">`, after: cat + " | " + dog, components: [2]map[string]string{pets, pets}},
		{name: "a union becomes a component", before: cat + " | " + dog, after: `ComponentOutput<"Pet">`, components: [2]map[string]string{pets, pets}},
		{name: "a nested union component is inlined", before: `ComponentOutput<"Animal">`, after: lizard + " | " + dog + " | " + cat, components: [2]map[string]string{pets, pets}},
		{name: "a union repeats a member", before: cat + ` | ComponentOutput<"Pet">`, after: cat + ` | { kind: "dog"; good: boolean }`, components: [2]map[string]string{pets, pets}},
		{name: "an intersection component is inlined", before: `ComponentOutput<"Named">`, after: cat + ` & { name: string }`, components: [2]map[string]string{pets, pets}},
		{name: "an intersection becomes a component", before: cat + ` & { name: string }`, after: `ComponentOutput<"Named">`, components: [2]map[string]string{pets, pets}},
		{
			name: "an inlined union loses a member", before: `ComponentOutput<"Pet"> | string`, after: cat + " | string", components: [2]map[string]string{pets, pets},
			expected: []string{`breaking type-changed:value`},
		},
		{
			name: "a renamed recursive component changes a field", before: `ComponentOutput<"Node">`, after: `ComponentOutput<"Branch">`,
			components: [2]map[string]string{{"Node": `{ size: number; next?: ComponentOutput<"Node"> }`}, {"Branch": `{ size: string; next?: ComponentOutput<"Branch"> }`}},
			expected:   []string{`breaking type-changed:ComponentOutput<"Node">(as "Branch").size`},
		},
		{
			name: "a component that extends itself is renamed", before: `ComponentOutput<"Node">`, after: `ComponentOutput<"Branch">`,
			components: [2]map[string]string{{"Node": `{ next?: ComponentOutput<"Node"> & { id: string } }`}, {"Branch": `{ next?: ComponentOutput<"Branch"> & { id: string } }`}},
		},
		{
			name: "one large component replaces another", before: `{ first: ComponentOutput<"Old">; second: ComponentOutput<"Old"> }`, after: `{ first: ComponentOutput<"New">; second: ComponentOutput<"New"> }`,
			components: [2]map[string]string{{"Old": "{ " + fields + "; kept: string }"}, {"New": "{ " + fields + "; kept: number }"}},
			expected:   []string{`breaking type-changed:ComponentOutput<"Old">(as "New").kept`},
		},
		{name: "a template literal is compared", before: "`image/${string}` | null", after: "null | `image/${string}`"},
		{name: "a comment holds quotes and brackets", before: "({\n/**\n * 5\" ( screen\n */\na?: string })[]", after: "({\n/** 5\" ( screen */\na?: string })[]"},
		{name: "a value is part of string", before: `string`, after: `string | "auto"`},
		{name: "null is part of unknown", before: `unknown`, after: `unknown | null`},
		{name: "a component is nullable already", before: `ComponentOutput<"Maybe">`, after: `ComponentOutput<"Maybe"> | null`, components: [2]map[string]string{{"Maybe": `{ id: string } | null`}, {"Maybe": `{ id: string } | null`}}},
		{name: "an object is never null", before: cat + ` & { name: string }`, after: cat + ` & ({ name: string } | null)`, components: [2]map[string]string{pets, pets}},
		{name: "a schema without a type restricts nothing", before: cat, after: `unknown & ` + cat, components: [2]map[string]string{pets, pets}},
		{name: "intersection operands change places", before: `{ a: string } & ({ b: string } | { c: string })`, after: `({ c: string } | { b: string }) & { a: string }`},
		{name: "index types change places", before: `{ a: string } & Record<string, unknown> & Record<string, string>`, after: `Record<string, string> & Record<string, unknown> & { a: string }`},
		{name: "an index type becomes a component", before: `Record<string, { id: string }>`, after: `Record<string, ComponentOutput<"Item">>`, components: [2]map[string]string{{}, {"Item": `{ id: string }`}}},
		{
			name: "a new member widens the index type", before: `{ a: number } & Record<string, number>`, after: `{ a: number; b?: string } & Record<string, number | string>`,
			expected: []string{`compatible field-added:value.b`, `breaking type-changed:value[string]`},
		},
		{
			name: "a new member fits the index type", before: `{ a: number } & Record<string, number>`, after: `{ a: number; b?: number } & Record<string, number>`,
			expected: []string{`compatible field-added:value.b`},
		},
		{name: "a stream item becomes a component", before: `StreamSource<{ id: string }>`, after: `StreamSource<ComponentOutput<"Item">>`, components: [2]map[string]string{{}, {"Item": `{ id: string }`}}},
		{
			name: "a stream item loses a field", before: `StreamSource<ComponentOutput<"Item">>`, after: `StreamSource<ComponentOutput<"Item">>`,
			components: [2]map[string]string{{"Item": `{ id: string; at: string }`}, {"Item": `{ id: string }`}},
			expected:   []string{`breaking field-removed:ComponentOutput<"Item">.at`},
		},
		{
			name: "a component changes inside an equal declaration", before: `ComponentOutput<"Id"> & (string | null)`, after: `ComponentOutput<"Id"> & (string | null)`,
			components: [2]map[string]string{{"Id": `string`}, {"Id": `{ value: string }`}},
			expected:   []string{`breaking type-changed:ComponentOutput<"Id">`},
		},
		{
			name: "variants share a literal member", before: `{ type: "a"; version: "1"; x: string } | { type: "b"; version: "1"; y: string }`,
			after:    `{ type: "b"; version: "1"; y: string; z?: string } | { type: "a"; version: "1"; x: string }`,
			expected: []string{`compatible field-added:value(type="b").z`},
		},
		{
			name: "variants without a literal member change places", before: `{ a: string } | { b: string }`, after: `{ b: string; c: string } | { a: string; d: string }`,
			expected: []string{`compatible field-added:value(object 1).d`, `compatible field-added:value(object 2).c`},
		},
		{
			name: "a large replacement is detailed once", before: `{ first: ComponentOutput<"Old">; second: ComponentOutput<"Old"> }`,
			after:      "{ first: { " + strings.ReplaceAll(fields, "string", "number") + "; kept: string }; second: { " + strings.ReplaceAll(fields, "string", "number") + "; kept: string } }",
			components: [2]map[string]string{{"Old": "{ " + fields + "; kept: string }"}, {}},
			expected: []string{
				`breaking type-changed:value.first.fieldA`, `breaking type-changed:value.first.fieldB`, `breaking type-changed:value.first.fieldC`,
				`breaking type-changed:value.first.fieldD`, `breaking type-changed:value.first.fieldE`, `breaking type-changed:value.first.fieldF`,
				`breaking type-changed:value.first.fieldG`, `breaking type-changed:value.first.fieldH`, `breaking type-changed:value.first.fieldI`,
				`breaking type-changed:value.second`,
			},
		},
	} {
		t.Run(test.name, func(t *testing.T) {
			if changes := compareDeclaredTypes(t, test.before, test.after, test.components); !slices.Equal(changes, test.expected) {
				t.Errorf("changes:\n%s\nwant:\n%s", strings.Join(changes, "\n"), strings.Join(test.expected, "\n"))
			}
		})
	}
}

// A graph of components that all refer to each other must not be repeated at
// every place that refers to them.
func TestCompareTypesReportsRenamedComponentsOnce(t *testing.T) {
	const size = 40
	graph := func(suffix, value string) (string, map[string]string) {
		var members []string
		for index := range size {
			members = append(members, fmt.Sprintf(`link%d?: ComponentOutput<"Node%d%s">`, index, index, suffix))
		}
		links, components := strings.Join(members, "; "), make(map[string]string)
		for index := range size {
			components[fmt.Sprintf("Node%d%s", index, suffix)] = fmt.Sprintf("{ id%d: %s; %s }", index, value, links)
		}
		return `ComponentOutput<"Node0` + suffix + `">`, components
	}
	before, previous := graph("", "string")
	after, current := graph("Dto", "number")
	changes := compareDeclaredTypes(t, before, after, [2]map[string]string{previous, current})
	if len(changes) != size || !slices.Contains(changes, `breaking type-changed:ComponentOutput<"Node7">(as "Node7Dto").id7`) {
		t.Errorf("%d changes, want one for each of the %d components:\n%s", len(changes), size, strings.Join(changes[:min(len(changes), 5)], "\n"))
	}
}
