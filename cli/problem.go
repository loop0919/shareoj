package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/pelletier/go-toml/v2"
)

type draft map[string]json.RawMessage

func (d draft) set(key string, value any) {
	// All callers pass JSON-compatible concrete values.
	d[key], _ = json.Marshal(value)
}

type codeConfig struct {
	Source   string `toml:"source"`
	Runtime  string `toml:"runtime"`
	Protocol string `toml:"protocol,omitempty"`
}

// schemaDirective is the first line init and pull write into problem.toml. Taplo (Even Better TOML) and Tombi read it
// and complete and check the file against the JSON Schema that the website serves from web/public/schemas.
const (
	schemaURL       = "https://www.share-oj.net/schemas/problem.schema.json"
	schemaDirective = "#:schema " + schemaURL + "\n"
)

// errorJudgeConfig holds the settings of the error judge, which compares numeric tokens and has no code file.
type errorJudgeConfig struct {
	Mode          string  `toml:"mode"`
	Epsilon       string  `toml:"epsilon"`
	MarginPercent *string `toml:"margin_percent,omitempty"`
}

type errorJudgeDraft struct {
	Mode          string `json:"mode"`
	Epsilon       string `json:"epsilon"`
	MarginPercent string `json:"marginPercent,omitempty"`
}

var marginPercentText = regexp.MustCompile(`^[0-9]{1,3}(\.[0-9]{1,6})?$`)

// loadErrorJudge mirrors the server's rules for errorJudge so that a malformed value is refused before anything is sent.
func loadErrorJudge(c errorJudgeConfig) (errorJudgeDraft, error) {
	if !slices.Contains([]string{"absolute", "relative", "either"}, c.Mode) {
		return errorJudgeDraft{}, errors.New(`error_judge.mode must be "absolute", "relative" or "either"`)
	}
	epsilons := make([]string, 0, 12)
	for i := 1; i <= 12; i++ {
		epsilons = append(epsilons, "1e-"+strconv.Itoa(i))
	}
	if !slices.Contains(epsilons, c.Epsilon) {
		return errorJudgeDraft{}, errors.New(`error_judge.epsilon must be one of "1e-1" to "1e-12"`)
	}
	margin := ""
	if c.MarginPercent != nil {
		margin = *c.MarginPercent
		value, err := strconv.ParseFloat(margin, 64)
		if !marginPercentText.MatchString(margin) || err != nil || value > 100 {
			return errorJudgeDraft{}, errors.New(`error_judge.margin_percent must be a decimal from 0 to 100 with up to 6 decimal places`)
		}
	}
	return errorJudgeDraft{Mode: c.Mode, Epsilon: c.Epsilon, MarginPercent: margin}, nil
}

type problemConfig struct {
	Title      string                `toml:"title"`
	Statement  string                `toml:"statement"`
	Editorial  *string               `toml:"editorial"`
	TimeMS     int                   `toml:"time_limit_ms"`
	MemoryMB   int                   `toml:"memory_limit_mb"`
	Difficulty *int                  `toml:"difficulty"`
	Generators map[string]codeConfig `toml:"generators"`
	Checker    *codeConfig           `toml:"checker"`
	Interactor *codeConfig           `toml:"interactor"`
	RunTwice   *codeConfig           `toml:"run_twice"`
	IgnoreCase *bool                 `toml:"ignore_case"`
	ErrorJudge *errorJudgeConfig     `toml:"error_judge"`
	Scoring    *scoringConfig        `toml:"scoring"`
	Tests      *testConfig           `toml:"tests"`
}

// scoringConfig selects partial scoring (ADR 0025). Its groups live in [[tests.groups]], next to the cases they list.
type scoringConfig struct {
	Mode       string      `toml:"mode"`
	Aggregator *codeConfig `toml:"aggregator"`
}

type testConfig struct {
	Directory string            `toml:"directory"`
	Suffix    string            `toml:"output_suffix"`
	Samples   []string          `toml:"samples"`
	Names     map[string]string `toml:"names,omitempty"`
	Groups    []groupConfig     `toml:"groups,omitempty"`
}

// groupConfig lists a group's cases by file stem patterns, like samples, because case names may be empty or repeated.
type groupConfig struct {
	Name   string   `toml:"name"`
	Points int      `toml:"points"`
	Cases  []string `toml:"cases"`
}

type program struct {
	Runtime  string `json:"runtime"`
	Source   string `json:"source"`
	Protocol string `json:"protocol,omitempty"`
}

type testFile struct {
	ID     string `json:"id"`
	Size   int    `json:"size"`
	SHA256 string `json:"sha256"`
}

type testCase struct {
	Name       string    `json:"name"`
	IsSample   bool      `json:"isSample"`
	Input      string    `json:"input"`
	Output     string    `json:"output"`
	InputFile  *testFile `json:"inputFile,omitempty"`
	OutputFile *testFile `json:"outputFile,omitempty"`
	Groups     []string  `json:"groups,omitempty"`
}

type scoring struct {
	Mode       string         `json:"mode"`
	Groups     []scoringGroup `json:"groups"`
	Aggregator *program       `json:"aggregator,omitempty"`
}

type scoringGroup struct {
	Name   string `json:"name"`
	Points int    `json:"points"`
}

// The server's limits for partial scoring; the judge uses the same ones.
const (
	maxFullScore     = 1_000_000
	maxScoringGroups = 100
)

// The server's limits on a draft's files, which check and pull apply before anything is sent or written.
const (
	maxCodeBytes  = 65536     // a program, and problem.toml
	maxTextBytes  = 400000    // the statement or the editorial as a file
	maxTextChars  = 100000    // the same text in characters
	maxCases      = 100       // test cases
	maxCaseBytes  = 16 << 20  // one input or one output
	maxTestsBytes = 512 << 20 // every input and output together
)

// generatorRoles are the programs [generators] may hold.
var generatorRoles = []string{"input", "output", "validation"}

func validText(value string, limit int) bool {
	return utf8.ValidString(value) && !strings.ContainsRune(value, 0) && utf8.RuneCountInString(value) <= limit
}

// normalizeTestData turns CRLF and lone CR into LF and ends non-empty data with LF, as the server does.
func normalizeTestData(s string) string {
	s = strings.ReplaceAll(strings.ReplaceAll(s, "\r\n", "\n"), "\r", "\n")
	if s != "" && !strings.HasSuffix(s, "\n") {
		s += "\n"
	}
	return s
}

func readText(root *os.Root, name string, limit int) (string, error) {
	if !filepath.IsLocal(name) {
		return "", fmt.Errorf("path must stay inside the problem directory: %q", name)
	}
	f, err := root.Open(name)
	if err != nil {
		return "", err
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil {
		return "", err
	}
	if !info.Mode().IsRegular() || info.Size() > int64(limit) {
		return "", fmt.Errorf("%s: expected a regular file of at most %d bytes", name, limit)
	}
	data, err := io.ReadAll(io.LimitReader(f, int64(limit)+1))
	if err != nil {
		return "", err
	}
	if len(data) > limit || !validText(string(data), limit) {
		return "", fmt.Errorf("%s: requires UTF-8 without NUL, at most %d bytes", name, limit)
	}
	return string(data), nil
}

func readMarkdown(root *os.Root, name string) (string, error) {
	value, err := readText(root, name, maxTextBytes)
	if err != nil {
		return "", err
	}
	if !validText(value, maxTextChars) {
		return "", fmt.Errorf("%s: exceeds 100000 characters", name)
	}
	return value, nil
}

var runtimeID = regexp.MustCompile(`^[a-z0-9][a-z0-9-]{0,63}$`)

func loadProgram(root *os.Root, config codeConfig, role string) (program, error) {
	p := program{Runtime: config.Runtime, Protocol: config.Protocol}
	validProtocol := p.Protocol == "" ||
		role != "" && p.Protocol == "legacy" ||
		role != "" && p.Protocol == "testlib" && (p.Runtime == "cpp23-gcc" || p.Runtime == "cpp23-clang") ||
		role == "interactor" && p.Protocol == "communication"
	if !runtimeID.MatchString(p.Runtime) || !validProtocol {
		return p, errors.New("invalid runtime/protocol (testlib requires cpp23-gcc or cpp23-clang)")
	}
	var err error
	p.Source, err = readText(root, config.Source, maxCodeBytes)
	return p, err
}

func loadProblem(directory string) (draft, error) {
	d, _, err := readProblem(directory)
	return d, err
}

// readProblem also returns warnings about partial scoring that the server reports only as readiness issues.
func readProblem(directory string) (draft, []string, error) {
	root, err := os.OpenRoot(directory)
	if err != nil {
		return nil, nil, err
	}
	defer root.Close()
	c, err := readConfig(root)
	if err != nil {
		return nil, nil, err
	}
	b, err := buildDraft(root, c)
	return b.draft, b.notes, err
}

func readConfig(root *os.Root) (problemConfig, error) {
	c := problemConfig{TimeMS: 2000, MemoryMB: 512}
	data, err := readText(root, "problem.toml", maxCodeBytes)
	if err != nil {
		return c, err
	}
	if err := toml.NewDecoder(strings.NewReader(data)).DisallowUnknownFields().Decode(&c); err != nil {
		return c, fmt.Errorf("problem.toml: %w", err)
	}
	return c, nil
}

// lowLimitWarning is what check says about limits under which some languages fail just by starting.
const lowLimitWarning = "time_limit_ms below 100 or memory_limit_mb below 64: some languages exceed these limits just by starting, and a submission's output counts toward memory_limit_mb"

// built is a problem directory read once: the draft to save, the warnings about it, and the test cases and statement
// text that went into it. cases is nil without [tests].
type built struct {
	draft     draft
	notes     []string
	cases     []testCase
	statement string
}

func buildDraft(root *os.Root, c problemConfig) (built, error) {
	if c.Interactor != nil && c.Interactor.Protocol == "communication" && c.MemoryMB > 256 {
		return built{}, errors.New("communication requires memory_limit_mb between 1 and 256 per process")
	}
	if !validText(c.Title, 120) || c.TimeMS < 5 || c.TimeMS > 5000 || c.TimeMS%5 != 0 || c.MemoryMB < 1 || c.MemoryMB > 512 {
		return built{}, errors.New("title must be at most 120 characters; time_limit_ms: 5..5000 in steps of 5; memory_limit_mb: 1..512")
	}
	if c.Difficulty != nil && (*c.Difficulty < 1 || *c.Difficulty > 10) {
		return built{}, errors.New("difficulty must be 1..10")
	}
	d := draft{}
	d.set("title", c.Title)
	d.set("timeLimitMs", strconv.Itoa(c.TimeMS))
	d.set("memoryLimitMb", strconv.Itoa(c.MemoryMB))
	if c.Difficulty != nil {
		d.set("difficulty", *c.Difficulty)
	}
	var imageWarnings []string
	statement := ""
	texts := map[string]string{"markdown": c.Statement}
	if c.Editorial != nil {
		texts["editorial"] = *c.Editorial
	}
	for key, name := range texts {
		value, err := readMarkdown(root, name)
		if err != nil {
			return built{}, err
		}
		notes, err := imageNotes(root, name, value)
		if err != nil {
			return built{}, err
		}
		imageWarnings = append(imageWarnings, notes...)
		d.set(key, value)
		if key == "markdown" {
			statement = value
		}
	}
	slices.Sort(imageWarnings)
	generators := map[string]program{}
	for role, config := range c.Generators {
		if !slices.Contains(generatorRoles, role) {
			return built{}, fmt.Errorf("unknown generator: %s", role)
		}
		p, err := loadProgram(root, config, "")
		if err != nil {
			return built{}, fmt.Errorf("%s generator: %w", role, err)
		}
		generators[role] = p
	}
	if len(generators) > 0 {
		d.set("generators", generators)
	}
	// Keys are the problem.toml table names; the draft key for run_twice is runTwice.
	judges := map[string]*codeConfig{"checker": c.Checker, "interactor": c.Interactor, "run_twice": c.RunTwice}
	chosen := 0
	for _, config := range judges {
		if config != nil {
			chosen++
		}
	}
	if c.IgnoreCase != nil {
		if *c.IgnoreCase && chosen > 0 {
			return built{}, errors.New("ignore_case is only available for plain judging and error_judge")
		}
		d.set("ignoreCase", *c.IgnoreCase)
	}
	if c.ErrorJudge != nil {
		chosen++
	}
	if chosen > 1 {
		return built{}, errors.New("choose one of checker, interactor, run_twice or error_judge")
	}
	if c.ErrorJudge != nil {
		e, err := loadErrorJudge(*c.ErrorJudge)
		if err != nil {
			return built{}, err
		}
		d.set("errorJudge", e)
	}
	for role, config := range judges {
		if config != nil {
			p, err := loadProgram(root, *config, role)
			if err != nil {
				return built{}, fmt.Errorf("%s: %w", role, err)
			}
			key := role
			if role == "run_twice" {
				key = "runTwice"
			}
			d.set(key, p)
		}
	}
	if c.Scoring != nil {
		s, err := loadScoring(root, c)
		if err != nil {
			return built{}, err
		}
		d.set("scoring", s)
	} else if c.Tests != nil && len(c.Tests.Groups) > 0 {
		return built{}, errors.New(`[[tests.groups]] requires [scoring] with mode = "groups" or "aggregate"`)
	}
	var notes []string
	if c.TimeMS < 100 || c.MemoryMB < 64 {
		notes = append(notes, lowLimitWarning)
	}
	notes = append(notes, imageWarnings...)
	var cases []testCase
	if c.Tests != nil {
		var caseNotes []string
		var err error
		if cases, caseNotes, err = loadCases(root, c); err != nil {
			return built{}, err
		}
		d.set("testCases", cases)
		notes = append(notes, caseNotes...)
		// A sample between markers has asked to be kept in step.
		samples, _ := markedSamples(cases)
		if _, updated, _ := syncSamples(statement, samples); updated > 0 {
			notes = append(notes, c.Statement+": the marked samples differ from the sample test cases; run shareoj samples <directory>")
		}
		// A solver fails the sample run on a case the statement never showed (issue #29). With an interactor or a
		// run-twice judge the input goes to the judge code and not to the submission, so the statement need not show it.
		if c.Interactor == nil && c.RunTwice == nil {
			var missing []string
			for _, s := range cases {
				if s.IsSample && !sampleInStatement(statement, s) {
					missing = append(missing, strconv.Quote(s.Name))
				}
			}
			if len(missing) > 0 {
				notes = append(notes, c.Statement+": the statement does not show the sample(s) "+strings.Join(missing, ", ")+"; write them in or run shareoj samples <directory>")
			}
		}
	}
	if c.Scoring != nil && c.Scoring.Mode == "aggregate" && c.Scoring.Aggregator == nil {
		notes = append(notes, `mode = "aggregate" without [scoring.aggregator]: push keeps the remote aggregator, and publishing needs one`)
	}
	return built{draft: d, notes: notes, cases: cases, statement: statement}, nil
}

// loadScoring mirrors the server's structural rules for partial scoring, which refuse the whole save otherwise.
func loadScoring(root *os.Root, c problemConfig) (scoring, error) {
	s := scoring{Mode: c.Scoring.Mode, Groups: []scoringGroup{}}
	if s.Mode != "groups" && s.Mode != "aggregate" {
		return s, errors.New(`scoring.mode must be "groups" or "aggregate"`)
	}
	// Membership is listed per group in [[tests.groups]], so groups cannot be checked without the cases.
	if c.Tests == nil {
		return s, errors.New("[scoring] requires [tests]; list each group and its cases in [[tests.groups]]")
	}
	if a := c.Scoring.Aggregator; a != nil {
		if s.Mode != "aggregate" {
			return s, errors.New(`[scoring.aggregator] requires mode = "aggregate"`)
		}
		// The aggregator runs in the judge's sandbox and has no protocol to choose.
		p, err := loadProgram(root, *a, "")
		if err != nil {
			return s, fmt.Errorf("scoring aggregator: %w", err)
		}
		s.Aggregator = &p
	}
	if len(c.Tests.Groups) > maxScoringGroups {
		return s, fmt.Errorf("at most %d [[tests.groups]]", maxScoringGroups)
	}
	names, total := map[string]bool{}, 0
	for _, g := range c.Tests.Groups {
		trimmed := strings.TrimSpace(g.Name)
		if trimmed == "" || !validText(g.Name, 64) || strings.ContainsFunc(g.Name, unicode.IsControl) || names[trimmed] {
			return s, fmt.Errorf("group names must be non-blank, unique after trimming spaces, at most 64 characters, without control characters: %q", g.Name)
		}
		if g.Points < 0 || g.Points > maxFullScore {
			return s, fmt.Errorf("group %q: points must be an integer 0..%d", g.Name, maxFullScore)
		}
		names[trimmed] = true
		total += g.Points
		s.Groups = append(s.Groups, scoringGroup{Name: g.Name, Points: g.Points})
	}
	if len(s.Groups) > 0 && (total < 1 || total > maxFullScore) {
		return s, fmt.Errorf("the full score (sum of group points) must be 1..%d, got %d", maxFullScore, total)
	}
	return s, nil
}

// loadCases also maps the stems in [[tests.groups]] to each case's groups, in the order of the groups.
func loadCases(root *os.Root, c problemConfig) ([]testCase, []string, error) {
	t := c.Tests
	if !filepath.IsLocal(t.Directory) {
		return nil, nil, errors.New("tests.directory must stay inside the problem directory")
	}
	if t.Suffix == "" {
		t.Suffix = ".out"
	}
	if t.Suffix != ".out" && t.Suffix != ".diff" {
		return nil, nil, errors.New("tests.output_suffix must be .out or .diff")
	}
	dir, err := root.OpenRoot(t.Directory)
	if err != nil {
		return nil, nil, err
	}
	defer dir.Close()
	entries, err := fs.ReadDir(dir.FS(), ".")
	if err != nil {
		return nil, nil, err
	}
	inputs, outputs := []string{}, []string{}
	for _, entry := range entries {
		name := entry.Name()
		if strings.HasSuffix(name, ".in") {
			inputs = append(inputs, strings.TrimSuffix(name, ".in"))
		}
		if strings.HasSuffix(name, t.Suffix) {
			outputs = append(outputs, strings.TrimSuffix(name, t.Suffix))
		}
	}
	slices.Sort(inputs)
	slices.Sort(outputs)
	if !slices.Equal(inputs, outputs) || len(inputs) > maxCases {
		return nil, nil, errors.New("tests require paired input/output files, at most 100 cases")
	}
	samples, err := matchCases(inputs, t.Samples)
	if err != nil {
		return nil, nil, fmt.Errorf("samples: %w", err)
	}
	for name := range t.Names {
		if !slices.Contains(inputs, name) {
			return nil, nil, fmt.Errorf("named case %q does not exist", name)
		}
	}
	groups := map[string][]string{}
	var notes []string
	for _, g := range t.Groups {
		matched, err := matchCases(inputs, g.Cases)
		if err != nil {
			return nil, nil, fmt.Errorf("group %q: %w", g.Name, err)
		}
		for _, stem := range inputs {
			if matched[stem] {
				groups[stem] = append(groups[stem], g.Name)
			}
		}
		// A group without cases gives its points to every judged submission, so the server refuses to publish it.
		if len(g.Cases) == 0 {
			notes = append(notes, fmt.Sprintf("group %q lists no cases; publishing and contests need a case in every group", g.Name))
		}
	}
	if c.Scoring != nil {
		var ungrouped []string
		for _, stem := range inputs {
			if !samples[stem] && len(groups[stem]) == 0 {
				ungrouped = append(ungrouped, strconv.Quote(stem))
			}
		}
		if len(t.Groups) == 0 {
			notes = append(notes, "[scoring] has no [[tests.groups]]; publishing and contests need at least one group")
		} else if len(ungrouped) > 0 {
			notes = append(notes, "non-sample cases in no group: "+strings.Join(ungrouped, ", ")+"; publishing and contests need every one in a group")
		}
	}
	cases, names, total := []testCase{}, map[string]bool{}, 0
	for _, name := range inputs {
		label := name
		if mapped, ok := t.Names[name]; ok {
			label = mapped
		}
		trimmed := strings.TrimSpace(label)
		if !validText(label, 64) || (label != "" && trimmed == "") || strings.ContainsFunc(label, unicode.IsControl) || (trimmed != "" && names[trimmed]) {
			return nil, nil, fmt.Errorf("invalid or duplicate test case name: %q", label)
		}
		names[trimmed] = true
		input, err := readText(dir, name+".in", maxCaseBytes)
		if err != nil {
			return nil, nil, err
		}
		output, err := readText(dir, name+t.Suffix, maxCaseBytes)
		if err != nil {
			return nil, nil, err
		}
		// Files written on Windows are CRLF, and Python's input() on Linux keeps the CR.
		input, output = normalizeTestData(input), normalizeTestData(output)
		total += len(input) + len(output)
		if total > maxTestsBytes {
			return nil, nil, errors.New("test data exceeds 512 MiB")
		}
		cases = append(cases, testCase{Name: label, IsSample: samples[name], Input: input, Output: output, Groups: groups[name]})
	}
	// Nothing refuses this one: samples are public, so judging on them alone is usually a forgotten test set.
	if len(cases) > 0 && !slices.ContainsFunc(cases, func(c testCase) bool { return !c.IsSample }) {
		notes = append(notes, "every test case is a sample; add non-sample cases unless the samples are the whole test set")
	}
	return cases, notes, nil
}

// matchCases returns the stems that samples or group cases select. Each entry is a path.Match pattern, so a plain stem
// selects itself, and must match a case, since an entry that selects nothing is likely a typo.
func matchCases(stems, patterns []string) (map[string]bool, error) {
	matched := map[string]bool{}
	for _, pattern := range patterns {
		if _, err := path.Match(pattern, ""); err != nil {
			return nil, fmt.Errorf("invalid pattern %q", pattern)
		}
		found := false
		for _, stem := range stems {
			if ok, _ := path.Match(pattern, stem); ok {
				matched[stem], found = true, true
			}
		}
		if !found {
			return nil, fmt.Errorf("no case matches %q", pattern)
		}
	}
	return matched, nil
}

func decodeJSON(data []byte, target any) error {
	decoder := json.NewDecoder(bytes.NewReader(data))
	if err := decoder.Decode(target); err != nil {
		return err
	}
	var extra any
	if err := decoder.Decode(&extra); err != io.EOF {
		return errors.New("expected a single JSON value")
	}
	return nil
}
