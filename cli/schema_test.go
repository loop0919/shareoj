package main

import (
	"bytes"
	"encoding/json"
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/pelletier/go-toml/v2"
	"github.com/santhosh-tekuri/jsonschema/v6"
)

// The schema lives with the website, which serves it at schemaURL.
const schemaPath = "../web/public/schemas/problem.schema.json"

func problemSchema(t *testing.T) (*jsonschema.Schema, map[string]any) {
	t.Helper()
	data, err := os.ReadFile(schemaPath)
	if err != nil {
		t.Fatal(err)
	}
	var raw map[string]any
	if err := json.Unmarshal(data, &raw); err != nil {
		t.Fatal(err)
	}
	if raw["$id"] != schemaURL {
		t.Fatalf("$id %v differs from the URL init and pull write, %s", raw["$id"], schemaURL)
	}
	doc, err := jsonschema.UnmarshalJSON(bytes.NewReader(data))
	if err != nil {
		t.Fatal(err)
	}
	compiler := jsonschema.NewCompiler()
	if err := compiler.AddResource(schemaURL, doc); err != nil {
		t.Fatal(err)
	}
	schema, err := compiler.Compile(schemaURL)
	if err != nil {
		t.Fatal(err)
	}
	return schema, raw
}

// schemaError validates a problem.toml text as an editor does.
func schemaError(t *testing.T, schema *jsonschema.Schema, text string) error {
	t.Helper()
	var value map[string]any
	if err := toml.Unmarshal([]byte(text), &value); err != nil {
		t.Fatalf("not TOML: %v\n%s", err, text)
	}
	data, err := json.Marshal(value)
	if err != nil {
		t.Fatal(err)
	}
	instance, err := jsonschema.UnmarshalJSON(bytes.NewReader(data))
	if err != nil {
		t.Fatal(err)
	}
	return schema.Validate(instance)
}

// writtenFollowsSchema checks a problem.toml that init or pull wrote: it names the schema and passes it.
func writtenFollowsSchema(t *testing.T, directory string) {
	t.Helper()
	text, err := os.ReadFile(filepath.Join(directory, "problem.toml"))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(string(text), schemaDirective) {
		t.Fatalf("problem.toml does not start with the schema directive:\n%s", text)
	}
	schema, _ := problemSchema(t)
	if err := schemaError(t, schema, string(text)); err != nil {
		t.Fatalf("written problem.toml fails the schema: %v\n%s", err, text)
	}
}

// configKeys lists the keys readConfig decodes, as dotted paths. A slice adds "[]" and a free-form map adds "*".
func configKeys(typ reflect.Type, prefix string, keys map[string]bool) {
	for typ.Kind() == reflect.Pointer {
		typ = typ.Elem()
	}
	switch typ.Kind() {
	case reflect.Struct:
		for i := range typ.NumField() {
			name, _, _ := strings.Cut(typ.Field(i).Tag.Get("toml"), ",")
			keys[prefix+name] = true
			configKeys(typ.Field(i).Type, prefix+name+".", keys)
		}
	case reflect.Slice:
		if typ.Elem().Kind() == reflect.Struct {
			configKeys(typ.Elem(), prefix+"[].", keys)
		}
	case reflect.Map:
		if typ.Elem().Kind() != reflect.Struct {
			return
		}
		// The only map of tables is [generators], whose keys buildDraft limits to generatorRoles.
		for _, role := range generatorRoles {
			keys[prefix+role] = true
			configKeys(typ.Elem(), prefix+role+".", keys)
		}
	}
}

// schemaKeys lists the keys the schema names, in the form of configKeys.
func schemaKeys(t *testing.T, root, node map[string]any, prefix string, keys map[string]bool) {
	t.Helper()
	if ref, ok := node["$ref"].(string); ok {
		name, found := strings.CutPrefix(ref, "#/definitions/")
		target, _ := root["definitions"].(map[string]any)[name].(map[string]any)
		if !found || target == nil {
			t.Fatalf("unresolved $ref %s", ref)
		}
		schemaKeys(t, root, target, prefix, keys)
	}
	// A table that carries its own description refers to its definition through allOf, since draft-07 ignores the
	// siblings of $ref.
	if all, ok := node["allOf"].([]any); ok {
		for _, part := range all {
			schemaKeys(t, root, part.(map[string]any), prefix, keys)
		}
	}
	if properties, ok := node["properties"].(map[string]any); ok {
		if node["additionalProperties"] != false {
			t.Errorf("%s: a table with named keys must refuse unknown ones, as the CLI does", prefix)
		}
		for name, child := range properties {
			keys[prefix+name] = true
			schemaKeys(t, root, child.(map[string]any), prefix+name+".", keys)
		}
	}
	// A generator and an aggregator take no protocol. The schema accepts the empty one that pull used to write, as a
	// pattern so that editors do not offer the key.
	patterns, _ := node["patternProperties"].(map[string]any)
	for pattern := range patterns {
		name, anchored := strings.CutPrefix(pattern, "^")
		name, closed := strings.CutSuffix(name, "$")
		if !anchored || !closed {
			t.Fatalf("%s: unexpected key pattern %s", prefix, pattern)
		}
		keys[prefix+name] = true
	}
	if items, ok := node["items"].(map[string]any); ok {
		schemaKeys(t, root, items, prefix+"[].", keys)
	}
}

func TestSchemaNamesEveryKey(t *testing.T) {
	_, raw := problemSchema(t)
	want, got := map[string]bool{}, map[string]bool{}
	configKeys(reflect.TypeFor[problemConfig](), "", want)
	schemaKeys(t, raw, raw, "", got)
	if !reflect.DeepEqual(want, got) {
		t.Fatalf("keys differ\nCLI:    %v\nschema: %v", sortedKeys(want), sortedKeys(got))
	}
}

func sortedKeys(keys map[string]bool) []string {
	list := make([]string, 0, len(keys))
	for key := range keys {
		list = append(list, key)
	}
	slices.Sort(list)
	return list
}

// TestSchemaAgreesWithCheck writes each problem.toml into a problem directory and compares the schema's verdict with
// the CLI's. The schema must never refuse what the CLI reads, and the mistakes listed here are ones it catches too.
// @ADR-0054
func TestSchemaAgreesWithCheck(t *testing.T) {
	schema, _ := problemSchema(t)
	dir := example(t)
	for _, name := range []string{"checker.cpp", "interactor.py", "run_twice.py", "aggregator.cpp"} {
		write(t, filepath.Join(dir, name), "// code\n")
	}
	for _, name := range []string{"01", "02"} {
		write(t, filepath.Join(dir, "tests", name+".in"), "1 2\n")
		write(t, filepath.Join(dir, "tests", name+".out"), "3\n")
	}
	base := strings.Split(template, "[generators.input]")[0]
	tests := "[tests]\ndirectory = \"tests\"\n"
	judge := func(table, runtime, protocol string) string {
		text := "[" + table + "]\nsource = \"checker.cpp\"\nruntime = \"" + runtime + "\"\n"
		if protocol != "-" {
			text += "protocol = \"" + protocol + "\"\n"
		}
		return text
	}
	errorJudge := func(mode, epsilon, margin string) string {
		text := "[error_judge]\nmode = \"" + mode + "\"\nepsilon = \"" + epsilon + "\"\n"
		if margin != "-" {
			text += "margin_percent = \"" + margin + "\"\n"
		}
		return text
	}
	group := func(name string, points int) string {
		return fmt.Sprintf("[[tests.groups]]\nname = %q\npoints = %d\ncases = [\"0*\"]\n", name, points)
	}
	manyGroups := func(count int) string {
		var text strings.Builder
		for i := range count {
			text.WriteString(group("g"+strconv.Itoa(i), 1))
		}
		return text.String()
	}
	top := func(line string) string { return line + "\nstatement = \"statement.md\"\n" }
	for _, tc := range []struct {
		name, text string
		ok         bool
	}{
		{"init", template, true},
		{"statement only", "statement = \"statement.md\"\n", true},
		{"no statement", "title = \"A\"\n", false},
		{"unknown key", base + "points = 100\n", false},
		{"long title", top("title = \"" + strings.Repeat("あ", 121) + "\""), false},
		{"longest title", top("title = \"" + strings.Repeat("あ", 120) + "\""), true},
		{"time limit bounds", top("time_limit_ms = 100"), true},
		{"shortest time limit", top("time_limit_ms = 5"), true},
		{"time limit too short", top("time_limit_ms = 4"), false},
		{"time limit step", top("time_limit_ms = 152"), false},
		{"time limit in steps of 5", top("time_limit_ms = 150"), true},
		{"time limit too long", top("time_limit_ms = 5005"), false},
		{"time limit as text", top("time_limit_ms = \"2000\""), false},
		{"memory limit bounds", top("memory_limit_mb = 64"), true},
		{"smallest memory limit", top("memory_limit_mb = 1"), true},
		{"memory limit zero", top("memory_limit_mb = 0"), false},
		{"memory limit too large", top("memory_limit_mb = 1024"), false},
		{"difficulty", top("difficulty = 10"), true},
		{"difficulty zero", top("difficulty = 0"), false},
		{"unknown generator", base + "[generators.solution]\nsource = \"output.cpp\"\nruntime = \"cpp23-gcc\"\n", false},
		{"generator without runtime", base + "[generators.input]\nsource = \"input.cpp\"\n", false},
		{"generator without source", base + "[generators.input]\nruntime = \"cpp23-gcc\"\n", false},
		{"generator with unknown key", base + "[generators.input]\nsource = \"input.cpp\"\nruntime = \"cpp23-gcc\"\nargs = \"1\"\n", false},
		{"generator with protocol", base + judge("generators.input", "cpp23-gcc", "testlib"), false},
		{"generator with the empty protocol of old pulls", base + judge("generators.input", "cpp23-gcc", ""), true},
		{"runtime outside the list", base + judge("generators.input", "python3", "-"), true},
		{"malformed runtime", base + judge("generators.input", "C++23", "-"), false},
		{"checker", base + judge("checker", "pypy311", "-"), true},
		{"legacy checker", base + judge("checker", "pypy311", "legacy"), true},
		{"communication", top("memory_limit_mb = 256") + judge("interactor", "python314", "communication"), true},
		{"communication over limit", top("memory_limit_mb = 257") + judge("interactor", "python314", "communication"), false},
		{"communication default limit", top("") + judge("interactor", "python314", "communication"), false},
		{"communication checker", top("memory_limit_mb = 256") + judge("checker", "python314", "communication"), false},
		{"communication run twice", top("memory_limit_mb = 256") + judge("run_twice", "python314", "communication"), false},
		{"testlib checker", base + judge("checker", "cpp23-clang", "testlib"), true},
		{"testlib outside C++23", base + judge("checker", "pypy311", "testlib"), false},
		{"unknown protocol", base + judge("checker", "cpp23-gcc", "polygon"), false},
		{"interactor", base + judge("interactor", "cpp23-gcc", "testlib"), true},
		{"run_twice", base + judge("run_twice", "cpp23-gcc", "-"), true},
		{"checker and interactor", base + judge("checker", "cpp23-gcc", "-") + judge("interactor", "cpp23-gcc", "-"), false},
		{"checker and run_twice", base + judge("checker", "cpp23-gcc", "-") + judge("run_twice", "cpp23-gcc", "-"), false},
		{"interactor and run_twice", base + judge("interactor", "cpp23-gcc", "-") + judge("run_twice", "cpp23-gcc", "-"), false},
		{"checker and error_judge", base + judge("checker", "cpp23-gcc", "-") + errorJudge("either", "1e-6", "-"), false},
		{"interactor and error_judge", base + judge("interactor", "cpp23-gcc", "-") + errorJudge("either", "1e-6", "-"), false},
		{"run_twice and error_judge", base + judge("run_twice", "cpp23-gcc", "-") + errorJudge("either", "1e-6", "-"), false},
		{"ignore case", base + "ignore_case = true\n", true},
		{"ignore case and error judge", base + "ignore_case = true\n" + errorJudge("either", "1e-6", "-"), true},
		{"ignore case and checker", base + "ignore_case = true\n" + judge("checker", "cpp23-gcc", "-"), false},
		{"case sensitive checker", base + "ignore_case = false\n" + judge("checker", "cpp23-gcc", "-"), true},
		{"error_judge", base + errorJudge("relative", "1e-12", "-"), true},
		{"error_judge margins", base + errorJudge("absolute", "1e-1", "100.000000"), true},
		{"error_judge three digit margin", base + errorJudge("absolute", "1e-1", "099.5"), true},
		{"error_judge zero margin", base + errorJudge("absolute", "1e-1", "0"), true},
		{"error_judge unknown mode", base + errorJudge("both", "1e-6", "-"), false},
		{"error_judge unknown epsilon", base + errorJudge("either", "1e-13", "-"), false},
		{"error_judge epsilon as number", base + "[error_judge]\nmode = \"either\"\nepsilon = 1e-6\n", false},
		{"error_judge without epsilon", base + "[error_judge]\nmode = \"either\"\n", false},
		{"error_judge margin over 100", base + errorJudge("either", "1e-6", "100.5"), false},
		{"error_judge margin of 7 decimals", base + errorJudge("either", "1e-6", "0.1234567"), false},
		{"error_judge negative margin", base + errorJudge("either", "1e-6", "-1"), false},
		{"tests", base + tests + "output_suffix = \".out\"\nsamples = [\"sample*\"]\n\n[tests.names]\n01 = \"small\"\n", true},
		{"tests without directory", base + "[tests]\nsamples = [\"sample1\"]\n", false},
		{"unknown suffix", base + tests + "output_suffix = \".ans\"\n", false},
		{"long case name", base + tests + "[tests.names]\n01 = \"" + strings.Repeat("a", 65) + "\"\n", false},
		{"groups", base + "[scoring]\nmode = \"groups\"\n" + tests + group("小課題1", 30) + group("小課題2", 70), true},
		{"aggregate", base + "[scoring]\nmode = \"aggregate\"\n[scoring.aggregator]\nsource = \"aggregator.cpp\"\nruntime = \"cpp23-gcc\"\n" + tests + group("a", 100), true},
		{"aggregate without aggregator", base + "[scoring]\nmode = \"aggregate\"\n" + tests + group("a", 100), true},
		{"aggregator with mode groups", base + "[scoring]\nmode = \"groups\"\n[scoring.aggregator]\nsource = \"aggregator.cpp\"\nruntime = \"cpp23-gcc\"\n" + tests + group("a", 100), false},
		{"aggregator with protocol", base + "[scoring]\nmode = \"aggregate\"\n[scoring.aggregator]\nsource = \"aggregator.cpp\"\nruntime = \"cpp23-gcc\"\nprotocol = \"testlib\"\n" + tests + group("a", 100), false},
		{"unknown scoring mode", base + "[scoring]\nmode = \"sum\"\n" + tests + group("a", 100), false},
		{"scoring without mode", base + "[scoring]\n" + tests + group("a", 100), false},
		{"scoring without tests", base + "[scoring]\nmode = \"groups\"\n", false},
		{"groups without scoring", base + tests + group("a", 100), false},
		{"group without name", base + "[scoring]\nmode = \"groups\"\n" + tests + "[[tests.groups]]\npoints = 100\ncases = [\"0*\"]\n", false},
		{"negative points", base + "[scoring]\nmode = \"groups\"\n" + tests + group("a", -1) + group("b", 100), false},
		{"points over the full score", base + "[scoring]\nmode = \"groups\"\n" + tests + group("a", 1_000_001), false},
		{"100 groups", base + "[scoring]\nmode = \"groups\"\n" + tests + manyGroups(100), true},
		{"101 groups", base + "[scoring]\nmode = \"groups\"\n" + tests + manyGroups(101), false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			write(t, filepath.Join(dir, "problem.toml"), tc.text)
			_, checkErr := loadProblem(dir)
			schemaErr := schemaError(t, schema, tc.text)
			if (checkErr == nil) != tc.ok || (schemaErr == nil) != tc.ok {
				t.Fatalf("want ok=%v\ncheck:  %v\nschema: %v\n%s", tc.ok, checkErr, schemaErr, tc.text)
			}
		})
	}
}

// tomlExamples returns the ```toml blocks of a Markdown file.
func tomlExamples(t *testing.T, path string) []string {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var examples []string
	for rest := string(data); ; {
		_, after, ok := strings.Cut(rest, "```toml\n")
		if !ok {
			return examples
		}
		block, next, ok := strings.Cut(after, "\n```")
		if !ok {
			t.Fatalf("%s: unterminated TOML example", path)
		}
		examples, rest = append(examples, block), next
	}
}

// Each document shows a whole problem.toml first and then tables to add to it, or a [tests] to put in place of its own.
func TestSchemaAcceptsDocumentedExamples(t *testing.T) {
	schema, _ := problemSchema(t)
	for path, count := range map[string]int{"README.md": 5, "guide.md": 2, "../web/app/content/docs/cli.md": 3} {
		examples := tomlExamples(t, path)
		if len(examples) != count {
			t.Fatalf("%s: expected %d TOML examples, got %d", path, count, len(examples))
		}
		for i, example := range examples {
			if strings.HasPrefix(example, "[tests]\n") {
				example = strings.Split(examples[0], "[tests]\n")[0] + example
			} else if i > 0 {
				example = examples[0] + "\n" + example
			}
			if err := schemaError(t, schema, example); err != nil {
				t.Errorf("%s: example %d fails the schema: %v", path, i+1, err)
			}
		}
	}
}

// catalogueRuntimes reads the API's catalogue from its source, since the CLI is a separate module.
func catalogueRuntimes(t *testing.T) []string {
	t.Helper()
	file, err := parser.ParseFile(token.NewFileSet(), "../api/internal/submissions/runtimes.go", nil, 0)
	if err != nil {
		t.Fatal(err)
	}
	literals := map[string]*ast.CompositeLit{}
	ast.Inspect(file, func(node ast.Node) bool {
		if spec, ok := node.(*ast.ValueSpec); ok && len(spec.Names) == 1 && len(spec.Values) == 1 {
			if literal, ok := spec.Values[0].(*ast.CompositeLit); ok {
				literals[spec.Names[0].Name] = literal
			}
		}
		return true
	})
	first := func(expr ast.Expr) string {
		if pair, ok := expr.(*ast.KeyValueExpr); ok {
			expr = pair.Key
		} else if literal, ok := expr.(*ast.CompositeLit); ok && len(literal.Elts) > 0 {
			expr = literal.Elts[0]
		}
		text, ok := expr.(*ast.BasicLit)
		if !ok {
			t.Fatalf("unexpected catalogue entry %T", expr)
		}
		id, err := strconv.Unquote(text.Value)
		if err != nil {
			t.Fatal(err)
		}
		return id
	}
	if literals["Runtimes"] == nil || literals["retiredRuntimes"] == nil {
		t.Fatal("the API catalogue has moved; update this test")
	}
	retired := map[string]bool{}
	for _, entry := range literals["retiredRuntimes"].Elts {
		retired[first(entry)] = true
	}
	var ids []string
	for _, entry := range literals["Runtimes"].Elts {
		// Text only prints its source, so the API refuses it for judge code and generators (JudgeCodeRuntime).
		if id := first(entry); !retired[id] && id != "text" {
			ids = append(ids, id)
		}
	}
	return ids
}

func TestSchemaOffersCurrentRuntimes(t *testing.T) {
	_, raw := problemSchema(t)
	runtime := raw["definitions"].(map[string]any)["runtime"].(map[string]any)
	var offered []string
	for _, id := range runtime["anyOf"].([]any)[0].(map[string]any)["enum"].([]any) {
		offered = append(offered, id.(string))
	}
	if want := catalogueRuntimes(t); !slices.Equal(offered, want) {
		t.Fatalf("the runtimes offered for completion differ from the API catalogue\nschema: %v\nAPI:    %v", offered, want)
	}
	// An ID outside the list stays valid, so an older copy of the schema does not flag a new runtime.
	if runtime["pattern"] != runtimeID.String() || runtime["anyOf"].([]any)[1] != true {
		t.Fatalf("runtime must accept any ID of the CLI's form %s", runtimeID)
	}
}

func TestInitNamesSchema(t *testing.T) {
	writtenFollowsSchema(t, example(t))
}
