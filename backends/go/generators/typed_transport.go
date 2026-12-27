package scaffold

import (
	"fmt"
	"go/types"
	"maps"
	"reflect"
	"slices"
	"strings"
	"unicode"
)

type typedTransport struct {
	action, method, portPath           string
	http, query, context, returnsError bool
	inputs                             []transportField
	result                             transportType
	imports                            map[string]string
	declarations                       strings.Builder
	budget, serial                     int
}

type transportField struct {
	name, jsonName string
	shape          transportType
}

type transportType struct {
	wire, native, convert string
	scalar                bool
}

func isContext(t types.Type) bool {
	named, ok := types.Unalias(t).(*types.Named)
	return ok && named.Obj().Pkg() != nil && named.Obj().Pkg().Path() == "context" && named.Obj().Name() == "Context"
}

func projectTypedTransport(kind, action, portPath, port string, contract *types.Interface, verb string) (*typedTransport, error) {
	refuse := func(reason string) (*typedTransport, error) {
		return nil, fmt.Errorf("cannot scaffold typed handler for inbound port %s: %s; register a handwritten adapter with explicit transport DTOs", port, reason)
	}
	if contract.NumMethods() != 1 || !contract.Method(0).Exported() {
		return refuse("expected exactly one exported method")
	}
	method := contract.Method(0)
	signature := method.Signature()
	if signature.Variadic() || signature.Params().Len() > 12 {
		return refuse("variadic methods or more than 12 parameters are unsupported")
	}
	results := signature.Results()
	hasError := results.Len() == 2 && types.Identical(results.At(1).Type(), types.Universe.Lookup("error").Type())
	if results.Len() != 1 && !hasError {
		return refuse("expected one result with an optional error")
	}
	p := &typedTransport{
		action: action, method: method.Name(), portPath: portPath, http: kind == "http", query: verb == "GET" || verb == "DELETE",
		returnsError: hasError, imports: map[string]string{}, budget: 48,
	}
	seen := make(map[string]bool)
	for index := 0; index < signature.Params().Len(); index++ {
		param := signature.Params().At(index)
		if index == 0 && isContext(param.Type()) {
			p.context = true
			continue
		}
		wireName := transportSnake(param.Name())
		if wireName == "" || seen[wireName] || privateTransportName(wireName) {
			return refuse("request parameters must have distinct, safe JSON field names")
		}
		seen[wireName] = true
		shape, err := p.project(param.Type(), true, 0)
		if err != nil {
			return refuse(fmt.Sprintf("parameter %s: %v", param.Name(), err))
		}
		if p.http && p.query && !shape.scalar {
			return refuse("HTTP query parameters must be scalar")
		}
		name := param.Name()
		p.inputs = append(p.inputs, transportField{strings.ToUpper(name[:1]) + name[1:], wireName, shape})
	}
	result, err := p.project(results.At(0).Type(), false, 0)
	if err != nil {
		return refuse(fmt.Sprintf("result: %v", err))
	}
	p.result = result
	return p, nil
}

func (p *typedTransport) project(typ types.Type, input bool, depth int) (transportType, error) {
	if depth > 4 || p.budget == 0 {
		return transportType{}, fmt.Errorf("wire payload exceeds the supported record depth or field count")
	}
	p.budget--
	if alias, ok := typ.(*types.Alias); ok && privateTransportName(transportSnake(alias.Obj().Name())) {
		return transportType{}, fmt.Errorf("sensitive payload types require an explicit wire contract")
	}
	typ = types.Unalias(typ)
	named, _ := typ.(*types.Named)
	if named != nil && (!named.Obj().Exported() || named.TypeArgs().Len() != 0) {
		return transportType{}, fmt.Errorf("nonexported and generic payload types are unsupported")
	}
	if named != nil {
		if privateTransportName(transportSnake(named.Obj().Name())) {
			return transportType{}, fmt.Errorf("sensitive payload types require an explicit wire contract")
		}
		methods := types.NewMethodSet(types.NewPointer(named))
		for _, method := range []string{"MarshalJSON", "MarshalText", "UnmarshalJSON", "UnmarshalText"} {
			if methods.Lookup(nil, method) != nil {
				return transportType{}, fmt.Errorf("payloads with custom serialization require an explicit wire contract")
			}
		}
	}
	switch base := typ.Underlying().(type) {
	case *types.Basic:
		switch base.Kind() {
		case types.Bool, types.String, types.Int, types.Int8, types.Int16, types.Int32, types.Int64,
			types.Uint, types.Uint8, types.Uint16, types.Uint32, types.Uint64, types.Float32, types.Float64:
			return transportType{wire: base.Name(), native: p.nativeType(typ), scalar: true}, nil
		}
	case *types.Struct:
		if named == nil {
			return transportType{}, fmt.Errorf("record payloads must be named")
		}
		return p.record(named, base, input, depth)
	case *types.Slice:
		if raw, ok := base.Elem().Underlying().(*types.Basic); ok && raw.Kind() == types.Byte {
			return transportType{}, fmt.Errorf("byte slices require an explicit wire encoding")
		}
		return p.sequence(typ, base.Elem(), -1, input, depth)
	case *types.Array:
		if base.Len() > 128 {
			return transportType{}, fmt.Errorf("fixed arrays may have at most 128 elements")
		}
		return p.sequence(typ, base.Elem(), base.Len(), input, depth)
	}
	return transportType{}, fmt.Errorf("expected a JSON scalar, record, array or slice")
}

func (p *typedTransport) record(typ *types.Named, structure *types.Struct, input bool, depth int) (transportType, error) {
	var fields []transportField
	seen := make(map[string]bool)
	for index := 0; index < structure.NumFields(); index++ {
		field := structure.Field(index)
		tag := reflect.StructTag(structure.Tag(index))
		jsonName, _, _ := strings.Cut(tag.Get("json"), ",")
		wireName := transportSnake(field.Name())
		switch {
		case !field.Exported(), jsonName == "-", tag.Get("sensitive") == "true", tag.Get("secret") == "true", tag.Get("groot") == "sensitive",
			privateTransportName(wireName), privateTransportName(transportSnake(jsonName)):
			if input {
				return transportType{}, fmt.Errorf("cannot infer request construction for a record with private or omitted fields")
			}
			continue
		case field.Embedded(), wireName == "", seen[wireName]:
			return transportType{}, fmt.Errorf("embedded, ambiguous or unsupported record field names")
		}
		seen[wireName] = true
		shape, err := p.project(field.Type(), input, depth+1)
		if err != nil {
			return transportType{}, err
		}
		fields = append(fields, transportField{field.Name(), wireName, shape})
	}
	if len(fields) == 0 {
		return transportType{}, fmt.Errorf("record has no public wire fields")
	}
	p.serial++
	shape := transportType{
		wire: fmt.Sprintf("%sRecord%d", p.action, p.serial), native: p.nativeType(typ),
		convert: fmt.Sprintf("map%sWire%d", p.action, p.serial),
	}
	from, to := shape.direction(input)
	fmt.Fprintf(&p.declarations, "type %s struct {\n", shape.wire)
	for _, field := range fields {
		fmt.Fprintf(&p.declarations, "%s %s %cjson:%q%c\n", field.name, field.shape.wire, 96, field.jsonName, 96)
	}
	fmt.Fprintf(&p.declarations, "}\nfunc %s(value %s) %s {\n return %s{\n", shape.convert, from, to, to)
	for _, field := range fields {
		fmt.Fprintf(&p.declarations, "%s:%s,\n", field.name, field.shape.transform("value."+field.name, input))
	}
	p.declarations.WriteString("}\n}\n")
	return shape, nil
}

func (p *typedTransport) sequence(typ, element types.Type, length int64, input bool, depth int) (transportType, error) {
	item, err := p.project(element, input, depth+1)
	if err != nil {
		return transportType{}, err
	}
	prefix := "[]"
	if length >= 0 {
		prefix = fmt.Sprintf("[%d]", length)
	}
	p.serial++
	shape := transportType{
		wire: prefix + item.wire, native: p.nativeType(typ), convert: fmt.Sprintf("map%sWire%d", p.action, p.serial),
	}
	from, to := shape.direction(input)
	fmt.Fprintf(&p.declarations, "func %s(value %s) %s {\n", shape.convert, from, to)
	if length < 0 {
		fmt.Fprintf(&p.declarations, " if value == nil { return nil }; out := make(%s, len(value))\n", to)
	} else {
		fmt.Fprintf(&p.declarations, " var out %s\n", to)
	}
	fmt.Fprintf(&p.declarations, " for i, element := range value {out[i] = %s }; return out\n}\n", item.transform("element", input))
	return shape, nil
}

func (t transportType) direction(input bool) (string, string) {
	if input {
		return t.wire, t.native
	}
	return t.native, t.wire
}

func (t transportType) transform(value string, input bool) string {
	if t.convert != "" {
		return t.convert + "(" + value + ")"
	}
	from, to := t.direction(input)
	if from == to {
		return value
	}
	return to + "(" + value + ")"
}

func (p *typedTransport) nativeType(typ types.Type) string {
	return types.TypeString(typ, func(pkg *types.Package) string {
		if alias, ok := p.imports[pkg.Path()]; ok {
			return alias
		}
		// The registration already imports its own inbound port package.
		if pkg.Path() == p.portPath {
			return "inbound"
		}
		alias := fmt.Sprintf("wireType%d", len(p.imports))
		p.imports[pkg.Path()] = alias
		return alias
	})
}

func transportSnake(name string) string {
	if name == "" || name[0] == '_' || strings.HasSuffix(name, "_") || strings.Contains(name, "__") {
		return ""
	}
	var out strings.Builder
	for i, ch := range name {
		if ch > unicode.MaxASCII || !unicode.IsLetter(ch) && !unicode.IsDigit(ch) && ch != '_' {
			return ""
		}
		if unicode.IsUpper(ch) && i > 0 && name[i-1] != '_' &&
			(unicode.IsLower(rune(name[i-1])) || unicode.IsDigit(rune(name[i-1])) ||
				i+1 < len(name) && unicode.IsLower(rune(name[i+1]))) {
			out.WriteByte('_')
		}
		out.WriteRune(unicode.ToLower(ch))
	}
	return out.String()
}

func privateTransportName(wireName string) bool {
	switch wireName {
	case "api_key", "access_key", "client_key", "encryption_key", "signing_key":
		return true
	}
	for part := range strings.SplitSeq(wireName, "_") {
		switch part {
		case "password", "passwd", "secret", "token", "credential", "credentials", "private", "authorization", "cookie", "dsn", "ssn":
			return true
		}
	}
	return false
}

func (p *typedTransport) writeImports(src *strings.Builder) {
	for _, key := range slices.Sorted(maps.Keys(p.imports)) {
		fmt.Fprintf(src, "%s %q\n", p.imports[key], key)
	}
	if !p.http && p.returnsError {
		fmt.Fprintf(src, "%q\n", runtimeModule+"/mcpx")
	}
}

func (p *typedTransport) writeDTOs(src *strings.Builder) {
	src.WriteString(p.declarations.String())
	fmt.Fprintf(src, "type %sInput struct {\n", p.action)
	body := p.http && !p.query && len(p.inputs) > 0
	if body {
		src.WriteString("Body struct {\n")
	}
	for _, field := range p.inputs {
		tag := fmt.Sprintf("json:%q", field.jsonName)
		if p.http && p.query {
			tag = fmt.Sprintf("query:%q required:\"true\"", field.jsonName)
		}
		fmt.Fprintf(src, "%s %s %c%s%c\n", field.name, field.shape.wire, 96, tag, 96)
	}
	if body {
		src.WriteString("}\n")
	}
	fmt.Fprintf(src, "}\ntype %sOutput struct {\n", p.action)
	if p.http {
		src.WriteString("Body struct {\n")
	}
	fmt.Fprintf(src, "Result %s %cjson:\"result\"%c\n", p.result.wire, 96, 96)
	if p.http {
		src.WriteString("}\n")
	}
	src.WriteString("}\n")
}

func (p *typedTransport) writeInvocation(src *strings.Builder, port string) {
	var params []string
	if p.context {
		params = append(params, "ctx")
	}
	for _, field := range p.inputs {
		base := "input."
		if p.http && !p.query {
			base += "Body."
		}
		params = append(params, field.shape.transform(base+field.name, true))
	}
	result := "result"
	if p.returnsError {
		result += ",err"
	}
	fmt.Fprintf(src, "%s := %s.%s(%s)\n", result, port, p.method, strings.Join(params, ", "))
	if p.returnsError {
		if p.http {
			src.WriteString("if err != nil { return nil, huma.Error500InternalServerError(\"Internal error\") }\n")
		} else {
			fmt.Fprintf(src, "if err != nil { return mcpx.Public(ctx,err), %sOutput{},nil }\n", p.action)
		}
	}
	value := p.result.transform("result", false)
	if p.http {
		fmt.Fprintf(src, "output := new(%sOutput); output.Body.Result = %s; return output,nil\n", p.action, value)
	} else {
		fmt.Fprintf(src, "return nil, %sOutput{Result:%s},nil\n", p.action, value)
	}
}
