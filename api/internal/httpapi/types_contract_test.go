package httpapi

import (
	"bytes"
	"encoding/json"
	"path"
	"reflect"
	"strings"
	"testing"
	"time"

	"judge/api/internal/contests"
	"judge/api/internal/folders"
	"judge/api/internal/notifications"
	"judge/api/internal/posts"
	"judge/api/internal/problems"
	"judge/api/internal/profiles"
	"judge/api/internal/submissions"
	"judge/api/internal/tags"
)

// responseTypes are the Go types whose JSON the web's types in web/shared/types read. Their JSON Schemas go to
// testdata/contract/types.json, and web/scripts/check-api-types.mjs checks each zod schema and TypeScript type
// against the one it reads, so a field the web expects and the API no longer sends fails CI.
var responseTypes = map[string]any{
	"contests.Clarification":          contests.Clarification{},
	"contests.Contest":                contests.Contest{},
	"contests.ContestProblem":         contests.ContestProblem{},
	"contests.Draft":                  contests.Draft{},
	"contests.DraftResult":            contests.DraftResult{},
	"contests.DraftSummary":           contests.DraftSummary{},
	"contests.Entrant":                contests.Entrant{},
	"contests.ScheduledContest":       contests.ScheduledContest{},
	"contests.SetterInvitation":       contests.SetterInvitation{},
	"contests.Standing":               contests.Standing{},
	"contests.WatchSubmission":        contests.WatchSubmission{},
	"contests.Team":                   contests.Team{},
	"contests.TeamSummary":            contests.TeamSummary{},
	"contests.Venue":                  contests.Venue{},
	"folders.Folder":                  folders.Folder{},
	"httpapi.folderList":              folderList{},
	"httpapi.publicSample":            publicSample{},
	"notifications.Notification":      notifications.Notification{},
	"posts.Editorial":                 posts.Editorial{},
	"posts.Post":                      posts.Post{},
	"problems.Draft":                  problems.Draft{},
	"problems.FavoriteProblem":        problems.FavoriteProblem{},
	"problems.FeaturedApplication":    problems.FeaturedApplication{},
	"problems.FeaturedPage":           problems.FeaturedPage{},
	"problems.FeaturedPlan":           problems.FeaturedPlan{},
	"problems.FeaturedPreviewProblem": problems.FeaturedPreviewProblem{},
	"problems.FeaturedStandings":      problems.FeaturedStandings{},
	"problems.Problem":                problems.Problem{},
	"problems.PublicProblem":          problems.PublicProblem{},
	"problems.Readiness":              problems.Readiness{},
	"problems.Summary":                problems.Summary{},
	"profiles.Statistics":             profiles.Statistics{},
	"profiles.Visibility":             profiles.Visibility{},
	"profiles.Ranking":                profiles.Ranking{},
	"profiles.Profile":                profiles.Profile{},
	"submissions.CodeRun":             submissions.CodeRun{},
	"submissions.Embed":               submissions.Embed{},
	"submissions.Submission":          submissions.Submission{},
	"tags.Tag":                        tags.Tag{},
}

// jsonSchemas writes JSON Schemas of what encoding/json makes of Go types: every field it encodes, required unless
// omitempty or omitzero, and null where a nil pointer, slice or map can reach the output. Named structs go to
// components under their package and name. It reads the json tags alone, so fields the public OpenAPI hides are
// here too: the web reads them.
type jsonSchemas struct{ components map[string]any }

var (
	timeType      = reflect.TypeFor[time.Time]()
	rawType       = reflect.TypeFor[json.RawMessage]()
	marshalerType = reflect.TypeFor[json.Marshaler]()
)

func (s *jsonSchemas) of(t reflect.Type) map[string]any {
	switch {
	case t.Kind() == reflect.Pointer:
		return nullable(s.of(t.Elem()))
	case t == timeType:
		return map[string]any{"type": "string", "format": "date-time"}
	case t == rawType:
		return map[string]any{}
	case t.Kind() == reflect.Struct && strings.HasPrefix(t.Name(), "Nullable[") && t.Implements(marshalerType):
		// contests.Nullable encodes as its Value, null when unset.
		return nullable(s.of(t.Field(0).Type.Elem()))
	case t.Implements(marshalerType) || reflect.PointerTo(t).Implements(marshalerType):
		return map[string]any{}
	}
	switch t.Kind() {
	case reflect.Slice, reflect.Array:
		if t.Elem().Kind() == reflect.Uint8 {
			return map[string]any{"type": "string"}
		}
		items := s.of(t.Elem())
		if t.Kind() == reflect.Array {
			return map[string]any{"type": "array", "items": items}
		}
		return map[string]any{"type": []string{"array", "null"}, "items": items}
	case reflect.Map:
		return map[string]any{"type": []string{"object", "null"}, "additionalProperties": s.of(t.Elem())}
	case reflect.Struct:
		name := path.Base(t.PkgPath()) + "." + t.Name()
		if t.Name() == "" {
			return s.object(t)
		}
		if _, ok := s.components[name]; !ok {
			s.components[name] = nil // a type that refers to itself stops here
			s.components[name] = s.object(t)
		}
		return map[string]any{"$ref": "#/components/" + name}
	case reflect.String:
		return map[string]any{"type": "string"}
	case reflect.Bool:
		return map[string]any{"type": "boolean"}
	case reflect.Int, reflect.Int8, reflect.Int16, reflect.Int32, reflect.Int64,
		reflect.Uint, reflect.Uint16, reflect.Uint32, reflect.Uint64:
		return map[string]any{"type": "integer"}
	case reflect.Float32, reflect.Float64:
		return map[string]any{"type": "number"}
	default:
		return map[string]any{}
	}
}

// object lists a struct's encoded fields, with those of embedded structs, as encoding/json promotes them.
func (s *jsonSchemas) object(t reflect.Type) map[string]any {
	properties, required := map[string]any{}, []string{}
	var add func(t reflect.Type)
	add = func(t reflect.Type) {
		for field := range t.Fields() {
			tag := field.Tag.Get("json")
			if tag == "-" {
				continue
			}
			name, options, _ := strings.Cut(tag, ",")
			if field.Anonymous && name == "" {
				embedded := field.Type
				if embedded.Kind() == reflect.Pointer {
					embedded = embedded.Elem()
				}
				if embedded.Kind() == reflect.Struct {
					add(embedded)
					continue
				}
			}
			if !field.IsExported() {
				continue
			}
			if name == "" {
				name = field.Name
			}
			omitted := false
			for option := range strings.SplitSeq(options, ",") {
				omitted = omitted || option == "omitempty" || option == "omitzero"
			}
			schema := s.of(field.Type)
			if omitted {
				// An omitted nil never reaches the output as null.
				schema = notNull(schema)
			} else {
				required = append(required, name)
			}
			properties[name] = schema
		}
	}
	add(t)
	return map[string]any{"type": "object", "properties": properties, "required": required}
}

func nullable(schema map[string]any) map[string]any {
	if ref, ok := schema["$ref"]; ok {
		return map[string]any{"anyOf": []any{map[string]any{"$ref": ref}, map[string]any{"type": "null"}}}
	}
	out := map[string]any{}
	for k, v := range schema {
		out[k] = v
	}
	switch kind := schema["type"].(type) {
	case string:
		out["type"] = []string{kind, "null"}
	case []string:
		if !strings.Contains(strings.Join(kind, ","), "null") {
			out["type"] = append(append([]string{}, kind...), "null")
		}
	}
	return out
}

func notNull(schema map[string]any) map[string]any {
	if anyOf, ok := schema["anyOf"].([]any); ok && len(anyOf) == 2 {
		return anyOf[0].(map[string]any)
	}
	kind, ok := schema["type"].([]string)
	if !ok {
		return schema
	}
	out := map[string]any{}
	for k, v := range schema {
		out[k] = v
	}
	var kept []string
	for _, k := range kind {
		if k != "null" {
			kept = append(kept, k)
		}
	}
	if len(kept) == 1 {
		out["type"] = kept[0]
	} else {
		out["type"] = kept
	}
	return out
}

func TestTypesContract(t *testing.T) {
	s := &jsonSchemas{components: map[string]any{}}
	types := map[string]any{}
	for name, value := range responseTypes {
		types[name] = s.of(reflect.TypeOf(value))
	}
	raw, err := json.Marshal(map[string]any{"types": types, "components": s.components})
	if err != nil {
		t.Fatal(err)
	}
	var indented bytes.Buffer
	if err := json.Indent(&indented, raw, "", "  "); err != nil {
		t.Fatal(err)
	}
	indented.WriteByte('\n')
	checkContract(t, "types.json", indented.Bytes())
}

func TestJSONSchemasFollowEncodingJSON(t *testing.T) {
	type inner struct {
		A int `json:"a"`
	}
	type sample struct {
		inner
		Name     string            `json:"name"`
		Note     string            `json:"note,omitempty"`
		Hidden   string            `json:"hidden" hidden:"true"`
		Skipped  string            `json:"-"`
		Count    *int              `json:"count"`
		Optional *int              `json:"optional,omitempty"`
		List     []string          `json:"list"`
		Map      map[string]int    `json:"map"`
		At       time.Time         `json:"at"`
		Minutes  contests.Minutes  `json:"minutes"`
		Raw      json.RawMessage   `json:"raw"`
		Ratio    float64           `json:"ratio"`
		unused   bool              //nolint:unused // an unexported field is not encoded
		Child    *inner            `json:"child"`
		Updated  *time.Time        `json:"updated"`
		Children map[string]*inner `json:"children,omitempty"`
	}
	s := &jsonSchemas{components: map[string]any{}}
	got, err := json.Marshal(s.of(reflect.TypeFor[sample]()))
	if err != nil {
		t.Fatal(err)
	}
	want := `{"$ref":"#/components/httpapi.sample"}`
	if string(got) != want {
		t.Fatalf("got %s, want %s", got, want)
	}
	object, err := json.Marshal(s.components["httpapi.sample"])
	if err != nil {
		t.Fatal(err)
	}
	want = `{"properties":{"a":{"type":"integer"},"at":{"format":"date-time","type":"string"},` +
		`"child":{"anyOf":[{"$ref":"#/components/httpapi.inner"},{"type":"null"}]},` +
		`"children":{"additionalProperties":{"anyOf":[{"$ref":"#/components/httpapi.inner"},{"type":"null"}]},"type":"object"},` +
		`"count":{"type":["integer","null"]},"hidden":{"type":"string"},"list":{"items":{"type":"string"},"type":["array","null"]},` +
		`"map":{"additionalProperties":{"type":"integer"},"type":["object","null"]},"minutes":{"type":["integer","null"]},` +
		`"name":{"type":"string"},"note":{"type":"string"},"optional":{"type":"integer"},"ratio":{"type":"number"},"raw":{},"updated":{"format":"date-time","type":["string","null"]}},` +
		`"required":["a","name","hidden","count","list","map","at","minutes","raw","ratio","child","updated"],"type":"object"}`
	if string(object) != want {
		t.Fatalf("got\n%s\nwant\n%s", object, want)
	}
}
