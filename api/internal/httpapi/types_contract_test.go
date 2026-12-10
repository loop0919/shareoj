package httpapi

import (
	"bytes"
	"encoding/json"
	"reflect"
	"testing"

	"github.com/danielgtaylor/huma/v2"

	"judge/api/internal/contests"
	"judge/api/internal/folders"
	"judge/api/internal/notifications"
	"judge/api/internal/posts"
	"judge/api/internal/problems"
	"judge/api/internal/profiles"
	"judge/api/internal/tags"
)

// responseTypes are the Go types whose JSON the web's zod schemas in web/shared/types read. Their JSON Schemas go to
// testdata/contract/types.json, and web/scripts/check-api-types.test.ts checks each zod schema against the one it
// reads, so a field the web expects and the API no longer sends fails CI.
var responseTypes = map[string]any{
	"contests.ScheduledContest":       contests.ScheduledContest{},
	"folders.Folder":                  folders.Folder{},
	"httpapi.folderList":              folderList{},
	"httpapi.publicSample":            publicSample{},
	"notifications.Notification":      notifications.Notification{},
	"posts.Editorial":                 posts.Editorial{},
	"posts.Post":                      posts.Post{},
	"problems.Draft":                  problems.Draft{},
	"problems.FeaturedApplication":    problems.FeaturedApplication{},
	"problems.FeaturedPage":           problems.FeaturedPage{},
	"problems.FeaturedPlan":           problems.FeaturedPlan{},
	"problems.FeaturedPreviewProblem": problems.FeaturedPreviewProblem{},
	"problems.FeaturedStandings":      problems.FeaturedStandings{},
	"problems.Problem":                problems.Problem{},
	"problems.PublicProblem":          problems.PublicProblem{},
	"problems.Readiness":              problems.Readiness{},
	"problems.Summary":                problems.Summary{},
	"profiles.Profile":                profiles.Profile{},
	"tags.Tag":                        tags.Tag{},
}

func TestTypesContract(t *testing.T) {
	registry := huma.NewMapRegistry("#/components/schemas/", huma.DefaultSchemaNamer)
	out := map[string]any{}
	types := map[string]*huma.Schema{}
	for name, value := range responseTypes {
		types[name] = registry.Schema(reflect.TypeOf(value), true, name)
	}
	out["types"] = types
	out["components"] = registry.Map()
	raw, err := json.Marshal(out)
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
