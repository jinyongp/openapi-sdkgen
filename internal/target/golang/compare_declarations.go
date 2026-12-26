package golang

import (
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"go/types"
	"path"
	"strconv"
	"strings"
)

// comparedType is one Go type expression with package-qualified names.
type comparedType struct {
	// form is "name", "literal" or the operator that builds the type.
	form      string
	text      string
	arguments []comparedType
}

func (value comparedType) String() string {
	arguments := make([]string, len(value.arguments))
	for index, argument := range value.arguments {
		arguments[index] = argument.String()
	}
	switch value.form {
	case "*", "[]", "...":
		return value.form + arguments[0]
	case "map":
		return "map[" + arguments[0] + "]" + arguments[1]
	case "generic":
		return value.text + "[" + strings.Join(arguments, ", ") + "]"
	default:
		return value.text
	}
}

type comparedField struct {
	name, documentation string
	value               comparedType
}

type comparedFunction struct {
	documentation string
	parameters    []comparedType
	results       []comparedType
}

func (function comparedFunction) String() string {
	parameters, results := make([]string, len(function.parameters)), make([]string, len(function.results))
	for index, parameter := range function.parameters {
		parameters[index] = parameter.String()
	}
	for index, result := range function.results {
		results[index] = result.String()
	}
	text := "func(" + strings.Join(parameters, ", ") + ")"
	switch len(results) {
	case 0:
		return text
	case 1:
		return text + " " + results[0]
	default:
		return text + " (" + strings.Join(results, ", ") + ")"
	}
}

type comparedConstant struct{ name, value, documentation string }

type comparedDeclaration struct {
	name, documentation string
	alias, structure    bool
	// response marks a model that the SDK decodes from a response.
	response     bool
	value        comparedType
	fields       []comparedField
	constants    []comparedConstant
	methods      map[string]comparedFunction
	constructors map[string]comparedFunction
}

func (declaration *comparedDeclaration) shortName() string {
	return declaration.name[strings.IndexByte(declaration.name, '.')+1:]
}

// comparedUse is a type that callers pass to the SDK or read from it.
type comparedUse struct {
	value   comparedType
	request bool
}

func (function comparedFunction) uses(request, result bool) []comparedUse {
	uses := make([]comparedUse, 0, len(function.parameters)+len(function.results))
	for _, parameter := range function.parameters {
		uses = append(uses, comparedUse{parameter, request})
	}
	for _, value := range function.results {
		uses = append(uses, comparedUse{value, result})
	}
	return uses
}

// uses lists the types behind a declaration. A model is a request or a response
// as a whole. The parameters of an operation are requests, and its results are
// responses.
func (declaration *comparedDeclaration) uses(request bool) []comparedUse {
	if !declaration.structure {
		return append(declaration.methodUses(request), comparedUse{declaration.value, request})
	}
	uses := declaration.methodUses(request)
	for _, field := range declaration.fields {
		uses = append(uses, comparedUse{field.value, request})
	}
	return uses
}

func (declaration *comparedDeclaration) methodUses(request bool) []comparedUse {
	var uses []comparedUse
	operation := strings.HasPrefix(declaration.name, "operations.")
	for _, name := range sortedKeys(declaration.methods) {
		uses = append(uses, declaration.methods[name].uses(request || operation, request && !operation)...)
	}
	// Only its constructors name the types behind the response of a handler.
	if isHandlerPackage(declaration.packageName()) {
		for _, name := range sortedKeys(declaration.constructors) {
			uses = append(uses, declaration.constructors[name].uses(request, request)...)
		}
	}
	return uses
}

// declarationSet holds the generated declarations that SDK callers can reach.
// It reads the source that emission publishes, before private files are packed.
type declarationSet struct {
	types map[string]*comparedDeclaration
	// registrations holds the documentation of the functions that register a
	// handler.
	registrations map[string]string
	// behind caches the declarations that each declaration names.
	behind map[declaredUse][]declaredUse
}

func newDeclarationSet(plan sourcePlan) (*declarationSet, error) {
	result := &declarationSet{types: make(map[string]*comparedDeclaration), registrations: make(map[string]string), behind: make(map[declaredUse][]declaredUse)}
	renderer := fileRenderer{}
	var files []*ast.File
	for _, file := range plan.Files {
		switch path.Dir(file.Path) {
		case "models", "internal/operations", "server/webhooks", "server/callbacks":
		default:
			continue
		}
		if path.Ext(file.Path) != ".go" || strings.HasPrefix(file.Template, "runtime/") || file.Source != "" {
			continue
		}
		content, err := renderer.render(file)
		if err != nil {
			return nil, err
		}
		parsed, err := parser.ParseFile(token.NewFileSet(), file.Path, content, parser.ParseComments|parser.SkipObjectResolution)
		if err != nil {
			return nil, fmt.Errorf("read generated Go file %s: %w", file.Path, err)
		}
		files = append(files, parsed)
	}
	locals := make(map[string]map[string]bool)
	for _, file := range files {
		names := locals[file.Name.Name]
		if names == nil {
			names = make(map[string]bool)
			locals[file.Name.Name] = names
		}
		for _, declaration := range file.Decls {
			if general, ok := declaration.(*ast.GenDecl); ok && general.Tok == token.TYPE {
				for _, spec := range general.Specs {
					names[spec.(*ast.TypeSpec).Name.Name] = true
				}
			}
		}
	}
	for _, file := range files {
		reader := newTypeReader(file, locals[file.Name.Name])
		for _, declaration := range file.Decls {
			if general, ok := declaration.(*ast.GenDecl); ok && general.Tok == token.TYPE {
				for _, spec := range general.Specs {
					result.addType(reader, general, spec.(*ast.TypeSpec))
				}
			}
		}
	}
	for _, file := range files {
		reader := newTypeReader(file, locals[file.Name.Name])
		for _, declaration := range file.Decls {
			switch declaration := declaration.(type) {
			case *ast.GenDecl:
				if declaration.Tok == token.CONST {
					result.addConstants(reader, declaration)
				}
			case *ast.FuncDecl:
				result.addFunction(reader, declaration)
			}
		}
	}
	return result, nil
}

func (set *declarationSet) addType(reader typeReader, general *ast.GenDecl, spec *ast.TypeSpec) {
	documentation := spec.Doc
	if documentation == nil && len(general.Specs) == 1 {
		documentation = general.Doc
	}
	declaration := &comparedDeclaration{
		name: reader.packageName + "." + spec.Name.Name, documentation: documentation.Text(), alias: spec.Assign.IsValid(),
		methods: make(map[string]comparedFunction), constructors: make(map[string]comparedFunction),
	}
	if structure, ok := spec.Type.(*ast.StructType); ok {
		declaration.structure = true
		for _, field := range structure.Fields.List {
			value := reader.read(field.Type)
			names := make([]string, 0, len(field.Names))
			for _, name := range field.Names {
				names = append(names, name.Name)
			}
			if len(field.Names) == 0 {
				text := strings.TrimPrefix(value.String(), "*")
				names = append(names, text[strings.LastIndexByte(text, '.')+1:])
			}
			for _, name := range names {
				if ast.IsExported(name) {
					declaration.fields = append(declaration.fields, comparedField{name: name, documentation: field.Doc.Text(), value: value})
				}
			}
		}
	} else {
		declaration.value = reader.read(spec.Type)
	}
	set.types[declaration.name] = declaration
}

func (set *declarationSet) addConstants(reader typeReader, general *ast.GenDecl) {
	for _, spec := range general.Specs {
		values := spec.(*ast.ValueSpec)
		if values.Type == nil {
			continue
		}
		owner := set.types[reader.read(values.Type).String()]
		if owner == nil {
			continue
		}
		for index, name := range values.Names {
			if !name.IsExported() || index >= len(values.Values) {
				continue
			}
			value := reader.read(values.Values[index]).String()
			owner.constants = append(owner.constants, comparedConstant{name: name.Name, value: value, documentation: values.Doc.Text()})
		}
	}
}

func (set *declarationSet) addFunction(reader typeReader, function *ast.FuncDecl) {
	if !function.Name.IsExported() {
		return
	}
	value := comparedFunction{documentation: function.Doc.Text(), parameters: reader.fields(function.Type.Params), results: reader.fields(function.Type.Results)}
	name := function.Name.Name
	if function.Recv != nil {
		receiver := strings.TrimPrefix(reader.read(function.Recv.List[0].Type).String(), "*")
		if owner := set.types[receiver]; owner != nil {
			owner.methods[name] = value
		}
		return
	}
	if reader.packageName != "models" && !isHandlerPackage(reader.packageName) || len(value.results) == 0 {
		return
	}
	owner := set.types[value.results[0].String()]
	if owner == nil {
		if isHandlerPackage(reader.packageName) {
			set.registrations[reader.packageName+"."+name] = value.documentation
		}
		return
	}
	// Generated codecs exist for every model. Only functions that select a
	// union member or a request media type are part of a caller's contract.
	if codec, found := strings.CutSuffix(name, owner.shortName()); found && (codec == "Parse" || strings.HasPrefix(codec, "Decode")) {
		owner.response = owner.response || codec == "DecodeResponse"
		return
	}
	owner.constructors[name] = value
}

// declaredUse names a declaration behind a type.
type declaredUse struct {
	name    string
	request bool
}

// declared lists the declarations that types name. An alias is only another
// name for its type.
func (set *declarationSet) declared(uses []comparedUse) []declaredUse {
	result, seen := []declaredUse{}, make(map[declaredUse]bool)
	var add func(comparedType, bool)
	add = func(value comparedType, request bool) {
		value = set.resolve(value)
		if use := (declaredUse{value.text, request}); value.form == "name" && set.types[value.text] != nil && !seen[use] {
			seen[use] = true
			result = append(result, use)
		}
		for _, argument := range value.arguments {
			add(argument, request)
		}
	}
	for _, use := range uses {
		add(use.value, use.request)
	}
	return result
}

// reach walks the declarations behind types. The visitor decides whether to
// look behind a declaration too.
func (set *declarationSet) reach(uses []comparedUse, visit func(name string, request bool) bool) {
	pending := set.declared(uses)
	for len(pending) != 0 {
		use := pending[len(pending)-1]
		pending = pending[:len(pending)-1]
		if !visit(use.name, use.request) {
			continue
		}
		behind, known := set.behind[use]
		if !known {
			behind = set.declared(set.types[use.name].uses(use.request))
			set.behind[use] = behind
		}
		pending = append(pending, behind...)
	}
}

// resolve follows aliases to the type that the compiler sees.
func (set *declarationSet) resolve(value comparedType) comparedType {
	for seen := 0; value.form == "name" && seen <= len(set.types); seen++ {
		declaration := set.types[value.text]
		if declaration == nil || !declaration.alias || declaration.structure {
			break
		}
		value = declaration.value
	}
	return value
}

// expand replaces every alias inside a type expression.
func (set *declarationSet) expand(value comparedType) comparedType {
	value = set.resolve(value)
	value.arguments = set.expandAll(value.arguments)
	return value
}

func (set *declarationSet) expandAll(values []comparedType) []comparedType {
	result := make([]comparedType, len(values))
	for index, value := range values {
		result[index] = set.expand(value)
	}
	return result
}

func (set *declarationSet) expandFunction(function comparedFunction) comparedFunction {
	return comparedFunction{parameters: set.expandAll(function.parameters), results: set.expandAll(function.results)}
}

// describe adds the definition of a short named type, so that a report shows
// why two names differ.
func (set *declarationSet) describe(value comparedType) string {
	text := value.String()
	inner := value
	if inner.form == "generic" && len(inner.arguments) == 1 {
		inner = inner.arguments[0]
	}
	declaration := set.types[inner.text]
	if inner.form != "name" || declaration == nil || declaration.structure {
		return text
	}
	definition := declaration.value.String()
	if declaration.alias {
		definition = set.resolve(inner).String()
	}
	return text + " (" + definition + ")"
}

type typeReader struct {
	packageName string
	imports     map[string]string
	locals      map[string]bool
}

func newTypeReader(file *ast.File, locals map[string]bool) typeReader {
	reader := typeReader{packageName: file.Name.Name, imports: make(map[string]string, len(file.Imports)), locals: locals}
	for _, imported := range file.Imports {
		location, err := strconv.Unquote(imported.Path.Value)
		if err != nil {
			continue
		}
		name := path.Base(location)
		if imported.Name != nil {
			reader.imports[imported.Name.Name] = name
		} else {
			reader.imports[name] = name
		}
	}
	return reader
}

func (reader typeReader) fields(list *ast.FieldList) []comparedType {
	if list == nil {
		return nil
	}
	var result []comparedType
	for _, field := range list.List {
		for range max(1, len(field.Names)) {
			result = append(result, reader.read(field.Type))
		}
	}
	return result
}

func (reader typeReader) read(expression ast.Expr) comparedType {
	operator := func(form string, operands ...ast.Expr) comparedType {
		arguments := make([]comparedType, len(operands))
		for index, operand := range operands {
			arguments[index] = reader.read(operand)
		}
		return comparedType{form: form, arguments: arguments}
	}
	switch expression := expression.(type) {
	case *ast.Ident:
		if reader.locals[expression.Name] {
			return comparedType{form: "name", text: reader.packageName + "." + expression.Name}
		}
		return comparedType{form: "name", text: expression.Name}
	case *ast.SelectorExpr:
		if qualifier, ok := expression.X.(*ast.Ident); ok {
			name := qualifier.Name
			if imported, exists := reader.imports[name]; exists {
				name = imported
			}
			return comparedType{form: "name", text: name + "." + expression.Sel.Name}
		}
	case *ast.ParenExpr:
		return reader.read(expression.X)
	case *ast.StarExpr:
		return operator("*", expression.X)
	case *ast.Ellipsis:
		return operator("...", expression.Elt)
	case *ast.ArrayType:
		if expression.Len == nil {
			return operator("[]", expression.Elt)
		}
	case *ast.MapType:
		return operator("map", expression.Key, expression.Value)
	case *ast.IndexExpr:
		result := operator("generic", expression.Index)
		result.text = reader.read(expression.X).String()
		return result
	case *ast.IndexListExpr:
		result := operator("generic", expression.Indices...)
		result.text = reader.read(expression.X).String()
		return result
	case *ast.FuncType:
		function := comparedFunction{parameters: reader.fields(expression.Params), results: reader.fields(expression.Results)}
		return comparedType{form: "literal", text: function.String()}
	case *ast.InterfaceType:
		return comparedType{form: "literal", text: "interface"}
	}
	return comparedType{form: "literal", text: types.ExprString(expression)}
}
