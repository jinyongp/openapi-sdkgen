package typescript

import (
	"encoding/json"
	"fmt"
	"sort"
	"strings"
)

type comparedForm uint8

const (
	// comparedName is a keyword, a runtime type or a generated component.
	comparedName comparedForm = iota
	comparedLiteral
	comparedObject
	comparedArray
	comparedTuple
	comparedUnion
	comparedIntersection
	// comparedOpaque keeps source text, such as a function type.
	comparedOpaque
)

type comparedMember struct {
	name          string
	optional      bool
	value         *comparedType
	documentation string
}

// comparedType is a parsed generated type. Arguments hold generic arguments,
// union or intersection operands, tuple items or an array element.
type comparedType struct {
	form      comparedForm
	text      string
	arguments []*comparedType
	members   []comparedMember
	index     *comparedType
	rest      *comparedType
	// source keeps the result of String, which also identifies the type.
	source string
}

// String spells a complete type, which must not change afterwards.
func (value *comparedType) String() string {
	if value.source == "" {
		value.source = value.spell()
	}
	return value.source
}

func (value *comparedType) spell() string {
	arguments := make([]string, len(value.arguments))
	for index, argument := range value.arguments {
		arguments[index] = argument.String()
	}
	switch value.form {
	case comparedName:
		if len(arguments) == 0 {
			return value.text
		}
		return value.text + "<" + strings.Join(arguments, ", ") + ">"
	case comparedObject:
		if len(value.members) == 0 && value.index != nil {
			return "Record<string, " + value.index.String() + ">"
		}
		members := make([]string, 0, len(value.members)+1)
		for _, member := range value.members {
			marker := ""
			if member.optional {
				marker = "?"
			}
			members = append(members, memberName(member.name)+marker+": "+member.value.String())
		}
		if value.index != nil {
			members = append(members, "[key: string]: "+value.index.String())
		}
		if len(members) == 0 {
			return "{}"
		}
		return "{ " + strings.Join(members, "; ") + " }"
	case comparedArray:
		if form := value.arguments[0].form; form == comparedUnion || form == comparedIntersection || form == comparedOpaque {
			return "(" + arguments[0] + ")[]"
		}
		return arguments[0] + "[]"
	case comparedTuple:
		if value.rest != nil {
			arguments = append(arguments, "...("+value.rest.String()+")[]")
		}
		return "[" + strings.Join(arguments, ", ") + "]"
	case comparedUnion:
		sort.Slice(arguments, func(i, j int) bool {
			if (arguments[i] == "null") != (arguments[j] == "null") {
				return arguments[j] == "null"
			}
			return arguments[i] < arguments[j]
		})
		return strings.Join(arguments, " | ")
	case comparedIntersection:
		for index, argument := range value.arguments {
			if argument.form == comparedUnion {
				arguments[index] = "(" + arguments[index] + ")"
			}
		}
		return strings.Join(arguments, " & ")
	default:
		return value.text
	}
}

func memberName(name string) string {
	if isTypeScriptBindingIdentifier(name) {
		return name
	}
	return quoteTS(name)
}

func memberPath(parent, name string) string {
	if isTypeScriptBindingIdentifier(name) {
		return parent + "." + name
	}
	return parent + "[" + quoteTS(name) + "]"
}

func comparedKeyword(text string) *comparedType {
	return &comparedType{form: comparedName, text: text}
}

// combine flattens nested operands and drops repeated ones.
func combine(form comparedForm, operands ...*comparedType) *comparedType {
	var flat []*comparedType
	seen := make(map[string]bool)
	var add func(*comparedType)
	add = func(operand *comparedType) {
		if operand.form == form {
			for _, nested := range operand.arguments {
				add(nested)
			}
			return
		}
		if key := operand.String(); !seen[key] {
			seen[key] = true
			flat = append(flat, operand)
		}
	}
	for _, operand := range operands {
		add(operand)
	}
	if len(flat) == 1 {
		return flat[0]
	}
	return &comparedType{form: form, arguments: flat}
}

// typeParser reads the subset of TypeScript that this target emits.
type typeParser struct {
	source string
	offset int
	// declarations resolves the private names of one operation module.
	declarations map[string]*comparedType
	// documentation is the last comment, which ends at the documented offset.
	documentation string
	documented    int
}

func parseComparedType(source string) (*comparedType, error) {
	parser := &typeParser{source: source, declarations: make(map[string]*comparedType)}
	value, err := parser.union()
	if err != nil {
		return nil, err
	}
	if parser.skip(); parser.offset != len(source) {
		return nil, parser.failure("end of type")
	}
	return value, nil
}

// parseComparedDeclarations reads type aliases and interfaces in order. A
// declaration may name the ones before it.
func parseComparedDeclarations(source string) (map[string]*comparedType, error) {
	parser := &typeParser{source: source, declarations: make(map[string]*comparedType)}
	for parser.skip(); parser.offset != len(source); parser.skip() {
		keyword, name := parser.word(), ""
		if parser.skip(); keyword == "type" || keyword == "interface" {
			name = parser.word()
		}
		if name == "" {
			return nil, parser.failure("type or interface declaration")
		}
		if keyword == "interface" {
			if parser.accept("extends") {
				if _, err := parser.union(); err != nil {
					return nil, err
				}
			}
		} else if !parser.accept("=") {
			return nil, parser.failure("type alias value")
		}
		value, err := parser.union()
		if err != nil {
			return nil, fmt.Errorf("%s: %w", name, err)
		}
		parser.declarations[name] = value
	}
	return parser.declarations, nil
}

func (parser *typeParser) failure(expected string) error {
	end := min(len(parser.source), parser.offset+40)
	return fmt.Errorf("read generated TypeScript type: expected %s at %q", expected, parser.source[parser.offset:end])
}

// skip moves past space and comments and reports whether it crossed a line.
func (parser *typeParser) skip() bool {
	line := false
	for parser.offset < len(parser.source) {
		rest := parser.source[parser.offset:]
		switch {
		case rest[0] == '\n':
			line = true
			parser.offset++
		case rest[0] == ' ' || rest[0] == '\t' || rest[0] == '\r':
			parser.offset++
		case strings.HasPrefix(rest, "/*"):
			end := strings.Index(rest, "*/")
			if end < 0 {
				parser.offset = len(parser.source)
				return line
			}
			parser.offset += end + 2
			parser.documentation, parser.documented = commentText(rest[2:end]), parser.offset
		default:
			return line
		}
	}
	return line
}

func commentText(comment string) string {
	lines := strings.Split(strings.TrimLeft(comment, "*"), "\n")
	for index, line := range lines {
		lines[index] = strings.TrimSpace(strings.TrimPrefix(strings.TrimSpace(line), "*"))
	}
	return strings.TrimSpace(strings.Join(lines, "\n"))
}

func (parser *typeParser) accept(token string) bool {
	parser.skip()
	if !strings.HasPrefix(parser.source[parser.offset:], token) {
		return false
	}
	parser.offset += len(token)
	return true
}

func (parser *typeParser) word() string {
	start := parser.offset
	for parser.offset < len(parser.source) {
		value := parser.source[parser.offset]
		if value != '_' && value != '$' && (value < '0' || value > '9') && (value < 'a' || value > 'z') && (value < 'A' || value > 'Z') && value < 0x80 {
			break
		}
		parser.offset++
	}
	return parser.source[start:parser.offset]
}

func (parser *typeParser) operands(separator string, form comparedForm, next func() (*comparedType, error)) (*comparedType, error) {
	parser.accept(separator)
	first, err := next()
	if err != nil {
		return nil, err
	}
	operands := []*comparedType{first}
	for parser.accept(separator) {
		operand, err := next()
		if err != nil {
			return nil, err
		}
		operands = append(operands, operand)
	}
	return combine(form, operands...), nil
}

func (parser *typeParser) union() (*comparedType, error) {
	return parser.operands("|", comparedUnion, func() (*comparedType, error) {
		return parser.operands("&", comparedIntersection, parser.postfix)
	})
}

func (parser *typeParser) postfix() (*comparedType, error) {
	value, err := parser.primary()
	if err != nil {
		return nil, err
	}
	for {
		start := parser.offset
		if parser.skip() || !strings.HasPrefix(parser.source[parser.offset:], "[") {
			parser.offset = start
			return value, nil
		}
		parser.offset++
		if parser.accept("]") {
			value = &comparedType{form: comparedArray, arguments: []*comparedType{value}}
			continue
		}
		index, err := parser.union()
		if err != nil {
			return nil, err
		}
		if !parser.accept("]") {
			return nil, parser.failure("]")
		}
		value = &comparedType{form: comparedOpaque, text: value.String() + "[" + index.String() + "]"}
	}
}

func (parser *typeParser) primary() (*comparedType, error) {
	parser.skip()
	if parser.offset == len(parser.source) {
		return nil, parser.failure("type")
	}
	switch character := parser.source[parser.offset]; {
	case character == '"' || character == '`':
		end, ok := parser.quoted(parser.offset)
		if !ok {
			return nil, parser.failure("closed string")
		}
		text := parser.source[parser.offset:end]
		parser.offset = end
		return &comparedType{form: comparedLiteral, text: text}, nil
	case character == '-' || character >= '0' && character <= '9':
		start := parser.offset
		for parser.offset < len(parser.source) && strings.IndexByte("+-.0123456789eE", parser.source[parser.offset]) >= 0 {
			parser.offset++
		}
		return &comparedType{form: comparedLiteral, text: parser.source[start:parser.offset]}, nil
	case character == '{':
		return parser.object()
	case character == '[':
		return parser.tuple()
	case character == '(':
		return parser.parenthesized()
	}
	name := parser.word()
	switch name {
	case "":
		return nil, parser.failure("type")
	case "readonly":
		return parser.postfix()
	case "true", "false":
		return &comparedType{form: comparedLiteral, text: name}, nil
	case "keyof", "typeof", "infer":
		value, err := parser.postfix()
		if err != nil {
			return nil, err
		}
		return &comparedType{form: comparedOpaque, text: name + " " + value.String()}, nil
	}
	for strings.HasPrefix(parser.source[parser.offset:], ".") {
		parser.offset++
		name += "." + parser.word()
	}
	// Contract and Errors only locate a name in another generated module.
	name = strings.TrimPrefix(strings.TrimPrefix(name, "Contract."), "Errors.")
	if declared := parser.declarations[name]; declared != nil {
		return declared, nil
	}
	value := &comparedType{form: comparedName, text: name}
	if parser.accept("<") {
		for {
			argument, err := parser.union()
			if err != nil {
				return nil, err
			}
			value.arguments = append(value.arguments, argument)
			if !parser.accept(",") {
				break
			}
		}
		if !parser.accept(">") {
			return nil, parser.failure(">")
		}
	}
	switch {
	case name == "Readonly" && len(value.arguments) == 1:
		return value.arguments[0], nil
	case name == "Record" && len(value.arguments) == 2 && value.arguments[0].String() == "string":
		return &comparedType{form: comparedObject, index: value.arguments[1]}, nil
	}
	return value, nil
}

func (parser *typeParser) tuple() (*comparedType, error) {
	parser.offset++
	value := &comparedType{form: comparedTuple}
	for !parser.accept("]") {
		rest := parser.accept("...")
		item, err := parser.union()
		if err != nil {
			return nil, err
		}
		if rest {
			if item.form == comparedArray {
				item = item.arguments[0]
			}
			value.rest = item
		} else {
			value.arguments = append(value.arguments, item)
		}
		parser.accept(",")
	}
	return value, nil
}

// quoted returns the offset after the string or template that opens at start.
// Generated templates are media ranges and contain no escaped characters.
func (parser *typeParser) quoted(start int) (int, bool) {
	if parser.source[start] == '"' {
		return quotedTokenEnd(parser.source, start)
	}
	length := strings.IndexByte(parser.source[start+1:], '`')
	return start + length + 2, length >= 0
}

// closing returns the offset after the bracket that matches the one at start.
func (parser *typeParser) closing(start int) (int, error) {
	depth := 0
	for index := start; index < len(parser.source); index++ {
		switch parser.source[index] {
		case '"', '`':
			end, ok := parser.quoted(index)
			if !ok {
				return 0, parser.failure("closed string")
			}
			index = end - 1
		case '/':
			// Comments hold any text, including unbalanced quotes and brackets.
			if strings.HasPrefix(parser.source[index:], "/*") {
				length := strings.Index(parser.source[index+2:], "*/")
				if length < 0 {
					return 0, parser.failure("closed comment")
				}
				index += length + 3
			}
		case '(', '[', '{':
			depth++
		case ')', ']', '}':
			if depth--; depth == 0 {
				return index + 1, nil
			}
		}
	}
	return 0, parser.failure("closing bracket")
}

func (parser *typeParser) parenthesized() (*comparedType, error) {
	start := parser.offset
	end, err := parser.closing(start)
	if err != nil {
		return nil, err
	}
	parser.offset = end
	if parser.accept("=>") {
		if _, err := parser.union(); err != nil {
			return nil, err
		}
		return &comparedType{form: comparedOpaque, text: strings.Join(strings.Fields(parser.source[start:parser.offset]), " ")}, nil
	}
	parser.offset = start + 1
	value, err := parser.union()
	if err != nil {
		return nil, err
	}
	if !parser.accept(")") {
		return nil, parser.failure(")")
	}
	return value, nil
}

func (parser *typeParser) object() (*comparedType, error) {
	parser.offset++
	value := &comparedType{form: comparedObject}
	for {
		if parser.accept("}") {
			return value, nil
		}
		member := comparedMember{}
		start := parser.offset
		documentation := ""
		if strings.TrimSpace(parser.source[parser.documented:start]) == "" {
			documentation = parser.documentation
		}
		if parser.source[start] == '(' {
			end, err := parser.closing(start)
			if err != nil {
				return nil, err
			}
			parser.offset = end
			if !parser.accept(":") {
				return nil, parser.failure("call signature result")
			}
			if _, err := parser.union(); err != nil {
				return nil, err
			}
			member.value = &comparedType{form: comparedOpaque, text: strings.Join(strings.Fields(parser.source[start:parser.offset]), " ")}
			member.name = "()"
			value.members = append(value.members, member)
			parser.separator()
			continue
		}
		if word := parser.word(); word == "readonly" {
			parser.skip()
			start = parser.offset
		} else {
			parser.offset = start
		}
		indexed := false
		switch character := parser.source[parser.offset]; character {
		case '"':
			end, ok := quotedTokenEnd(parser.source, start)
			if !ok {
				return nil, parser.failure("closed member name")
			}
			if err := json.Unmarshal([]byte(parser.source[start:end]), &member.name); err != nil {
				return nil, fmt.Errorf("read generated TypeScript member name: %w", err)
			}
			parser.offset = end
		case '[':
			end, err := parser.closing(start)
			if err != nil {
				return nil, err
			}
			parser.offset, indexed = end, true
		default:
			if member.name = parser.word(); member.name == "" {
				return nil, parser.failure("member name")
			}
		}
		member.optional = parser.accept("?")
		if !parser.accept(":") {
			return nil, parser.failure("member type")
		}
		var err error
		if member.value, err = parser.union(); err != nil {
			return nil, err
		}
		parser.separator()
		if indexed {
			value.index = member.value
			continue
		}
		if member.optional {
			member.value = withoutKeyword(member.value, "undefined")
		}
		member.documentation = documentation
		value.members = append(value.members, member)
	}
}

func (parser *typeParser) separator() {
	if !parser.accept(";") {
		parser.accept(",")
	}
}

func withoutKeyword(value *comparedType, keyword string) *comparedType {
	if value.form != comparedUnion {
		return value
	}
	kept := make([]*comparedType, 0, len(value.arguments))
	for _, operand := range value.arguments {
		if operand.form != comparedName || operand.text != keyword {
			kept = append(kept, operand)
		}
	}
	return combine(comparedUnion, kept...)
}
