package cli_test

import (
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"maps"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"regexp"
	"runtime"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/rogpeppe/go-internal/testscript"
	"github.com/santhosh-tekuri/jsonschema/v6"
	"gopkg.in/dnaeon/go-vcr.v4/pkg/cassette"
	"gopkg.in/dnaeon/go-vcr.v4/pkg/recorder"

	"github.com/sassdavid/relgap/internal/app"
	"github.com/sassdavid/relgap/internal/cli"
	"github.com/sassdavid/relgap/internal/report"
	"github.com/sassdavid/relgap/internal/sarif"
	"github.com/sassdavid/relgap/internal/scan"
	"github.com/sassdavid/relgap/internal/testutil"
	"github.com/sassdavid/relgap/internal/testutil/fakebin"
	"github.com/sassdavid/relgap/internal/testutil/ghtest"
	"github.com/sassdavid/relgap/internal/testutil/sarifcheck"
	"github.com/sassdavid/relgap/internal/testutil/vcr"
	"github.com/sassdavid/relgap/internal/testutil/vexcheck"
	"github.com/sassdavid/relgap/schemas"
)

const (
	scriptDir   = "../../testdata/script"
	cassetteDir = "../../testdata/cassettes"
	goldenDir   = "../../testdata/golden"
	testdataDir = "../../testdata"
)

// Test-only environment read by the relgap command of the test binary.
const (
	// envCassette replays (or with VCR_RECORD=1 records) every HTTP request from this cassette.
	envCassette = "TEST_CASSETTE"
	// envRedirect sends every HTTP request to this base URL, such as a fake server.
	envRedirect = "TEST_REDIRECT"
	// envNow fixes the clock (RFC 3339), so JSON envelopes are stable.
	envNow = "TEST_NOW"
	// envToken is a real token while recording and a dummy one otherwise. Scripts that test the
	// token path set GH_TOKEN=$TEST_GH_TOKEN. No RELGAP_ prefix: config warns about unknown ones.
	envToken = "TEST_GH_TOKEN"
	// envRequests names a file that gets a line per HTTP request relgap sends (see cmdRequests).
	envRequests = "TEST_REQUESTS"
)

func TestMain(m *testing.M) {
	fakebin.Serve()
	testscript.Main(m, map[string]func(){
		"relgap": func() {
			os.Exit(runRelgap(os.Args[1:]))
		},
		// expect-exit <code> relgap [args...] succeeds only when relgap exits with <code>.
		"expect-exit": func() {
			os.Exit(expectExit(os.Args[1:]))
		},
	})
}

func expectExit(args []string) int {
	const minArgs = 2
	if len(args) < minArgs || args[1] != "relgap" {
		_, _ = fmt.Fprintln(os.Stderr, "usage: expect-exit <code> relgap [args...]")
		return 1
	}
	want, err := strconv.Atoi(args[0])
	if err != nil {
		_, _ = fmt.Fprintf(os.Stderr, "expect-exit: bad code %q\n", args[0])
		return 1
	}
	got := runRelgap(args[2:])
	if got != want {
		_, _ = fmt.Fprintf(os.Stderr, "expect-exit: relgap exited %d, want %d\n", got, want)
		return 1
	}
	return 0
}

// runRelgap runs the CLI the way main does, with the test hooks from the environment.
func runRelgap(args []string) int {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	d := &app.Deps{
		Stdin:  os.Stdin,
		Stdout: os.Stdout,
		Stderr: os.Stderr,
		Env:    app.Env(os.Environ()),
		Clock:  time.Now,
		Getwd:  os.Getwd,
	}
	if now := os.Getenv(envNow); now != "" {
		t, err := time.Parse(time.RFC3339, now)
		if err != nil {
			_, _ = fmt.Fprintf(os.Stderr, "%s: %v\n", envNow, err)
			return 1
		}
		d.Clock = func() time.Time { return t }
	}
	if base := os.Getenv(envRedirect); base != "" {
		u, err := url.Parse(base)
		if err != nil {
			_, _ = fmt.Fprintf(os.Stderr, "%s: %v\n", envRedirect, err)
			return 1
		}
		d.HTTPTransport = redirect{base: u, rt: http.DefaultTransport}
	}
	if os.Getenv(envCassette) != "" && vcr.Recording() {
		// Recording overwrites the cassette on every exec, so an exec answered from an earlier
		// exec's cache would save fewer interactions. Each recording exec gets an empty cache.
		dir, err := os.MkdirTemp("", "relgap-record-cache-")
		if err != nil {
			_, _ = fmt.Fprintln(os.Stderr, err)
			return 1
		}
		defer os.RemoveAll(dir)
		// Registry entries the script wrote, such as a corpuspin entry, stay.
		if src := os.Getenv("RELGAP_CACHE_DIR"); src != "" {
			err = os.CopyFS(filepath.Join(dir, "registry"), os.DirFS(filepath.Join(src, "registry")))
			if err != nil && !errors.Is(err, fs.ErrNotExist) {
				_, _ = fmt.Fprintln(os.Stderr, err)
				return 1
			}
		}
		d.Env = append(d.Env, "RELGAP_CACHE_DIR="+dir)
	}
	if paths := os.Getenv(envCassette); paths != "" {
		chain, err := openCassettes(strings.Split(paths, ","))
		if err != nil {
			_, _ = fmt.Fprintln(os.Stderr, err)
			return 1
		}
		d.HTTPTransport = chain
		defer chain.stop()
	}
	if file := os.Getenv(envRequests); file != "" {
		d.HTTPTransport = requestLog{file: file, rt: cmp.Or[http.RoundTripper](d.HTTPTransport, http.DefaultTransport)}
	}
	return cli.Main(ctx, d, args)
}

// openCassettes opens the cassettes TEST_CASSETTE lists. Only the last one records, and only the
// requests the others don't answer, so adding an endpoint leaves the earlier recordings as they
// are. In a list it keeps what earlier execs of the script recorded into it.
func openCassettes(paths []string) (cassetteChain, error) {
	scrub := ghtest.Scrubber(os.Getenv(envToken))
	chain := make(cassetteChain, 0, len(paths))
	for i, path := range paths {
		last := i == len(paths)-1
		var (
			rec *recorder.Recorder
			err error
		)
		if vcr.Recording() && last && len(paths) > 1 {
			rec, err = recorder.New(strings.TrimSuffix(path, ".yaml"),
				recorder.WithMode(recorder.ModeReplayWithNewEpisodes),
				recorder.WithMatcher(scrub.Matcher()),
				recorder.WithSkipRequestLatency(true),
				recorder.WithHook(scrub.Scrub, recorder.BeforeSaveHook))
		} else {
			rec, err = vcr.New(path, vcr.Options{Record: vcr.Recording() && last, Scrubber: scrub})
		}
		if err != nil {
			return nil, fmt.Errorf("open cassette %s: %w", path, err)
		}
		chain = append(chain, rec)
	}
	return chain, nil
}

// cassetteChain answers each request from the first cassette that has it. TEST_CASSETTE lists
// the cassettes, separated by commas.
type cassetteChain []*recorder.Recorder

// stop saves the recording cassette and exits the process when that fails.
func (c cassetteChain) stop() {
	for _, rec := range c {
		if err := rec.Stop(); err != nil {
			_, _ = fmt.Fprintf(os.Stderr, "save cassette: %v\n", err)
			os.Exit(1)
		}
	}
}

func (c cassetteChain) RoundTrip(req *http.Request) (*http.Response, error) {
	var body []byte
	if req.Body != nil && req.Body != http.NoBody {
		b, err := io.ReadAll(req.Body)
		if err != nil {
			return nil, fmt.Errorf("read request body: %w", err)
		}
		body = b
	}
	for i, rec := range c {
		out := req.Clone(req.Context())
		if body != nil {
			out.Body = io.NopCloser(bytes.NewReader(body))
		}
		resp, err := rec.RoundTrip(out)
		if i < len(c)-1 && errors.Is(err, cassette.ErrInteractionNotFound) {
			continue
		}
		return resp, err //nolint:wrapcheck // the recorder's error is the result
	}
	return nil, errors.New("no cassette")
}

// osvQueryCounts counts the queries of an OSV querybatch request that ask about a version, and
// the first pages of those that ask about every version. The third result is false for any
// other request.
func osvQueryCounts(req *http.Request) (int, int, bool) {
	if req.URL.Host != "api.osv.dev" || req.URL.Path != "/v1/querybatch" || req.GetBody == nil {
		return 0, 0, false
	}
	body, err := req.GetBody()
	if err != nil {
		return 0, 0, false
	}
	defer body.Close()
	var batch struct {
		Queries []struct {
			Version   string `json:"version"`
			PageToken string `json:"page_token"`
		} `json:"queries"`
	}
	if json.NewDecoder(body).Decode(&batch) != nil {
		return 0, 0, false
	}
	versioned, versionless := 0, 0
	for _, q := range batch.Queries {
		switch {
		case q.Version != "":
			versioned++
		case q.PageToken == "":
			versionless++
		}
	}
	return versioned, versionless, true
}

// requestLog appends "METHOD URL" to a file for every request before sending it, with the number
// of versioned and versionless queries for an OSV querybatch.
type requestLog struct {
	file string
	rt   http.RoundTripper
}

func (l requestLog) RoundTrip(req *http.Request) (*http.Response, error) {
	f, err := os.OpenFile(l.file, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o600)
	if err != nil {
		return nil, fmt.Errorf("open request log: %w", err)
	}
	line := req.Method + " " + req.URL.Redacted()
	if versioned, versionless, ok := osvQueryCounts(req); ok {
		line += " osv_versioned_queries=" + strconv.Itoa(versioned) +
			" osv_versionless_queries=" + strconv.Itoa(versionless)
	}
	_, err = fmt.Fprintln(f, line)
	if closeErr := f.Close(); err == nil {
		err = closeErr
	}
	if err != nil {
		return nil, fmt.Errorf("write request log: %w", err)
	}
	return l.rt.RoundTrip(req) //nolint:wrapcheck // the transport's error is the result
}

type redirect struct {
	base *url.URL
	rt   http.RoundTripper
}

func (r redirect) RoundTrip(req *http.Request) (*http.Response, error) {
	out := req.Clone(req.Context())
	out.URL.Scheme, out.URL.Host, out.Host = r.base.Scheme, r.base.Host, r.base.Host
	return r.rt.RoundTrip(out)
}

func scriptParams(t *testing.T, files ...string) testscript.Params {
	t.Helper()
	return testscript.Params{
		Files:               files,
		UpdateScripts:       testutil.Updating(),
		RequireExplicitExec: true,
		RequireUniqueNames:  true,
		Setup: func(env *testscript.Env) error {
			env.Setenv("HOME", filepath.Join(env.WorkDir, "home"))
			env.Setenv("XDG_CONFIG_HOME", filepath.Join(env.WorkDir, ".config"))
			env.Setenv("XDG_CACHE_HOME", filepath.Join(env.WorkDir, ".cache"))
			env.Setenv("NO_COLOR", "1")
			// A -race binary sleeps 1s before exiting by default, which digest_interrupt would count.
			env.Setenv("GORACE", "atexit_sleep_ms=0")
			// Keep only testscript's own bin directory, so a mise installed on the machine doesn't
			// change resolve output. Scripts that need a fake mise prepend its directory.
			bin, _, _ := strings.Cut(env.Getenv("PATH"), string(os.PathListSeparator))
			env.Setenv("PATH", bin)
			cassettes, err := filepath.Abs(cassetteDir)
			if err != nil {
				return err
			}
			env.Setenv("CASSETTES", cassettes)
			golden, err := filepath.Abs(goldenDir)
			if err != nil {
				return err
			}
			env.Setenv("GOLDEN", golden)
			testdata, err := filepath.Abs(testdataDir)
			if err != nil {
				return err
			}
			env.Setenv("TESTDATA", testdata)
			env.Setenv(envToken, ghtest.Token())
			if vcr.Recording() {
				env.Setenv(vcr.RecordEnv, "1")
			}
			env.Setenv(envRequests, filepath.Join(env.WorkDir, "requests.log"))
			env.Values[slowServerKey{}] = &slowServer{}
			return nil
		},
		// [recording] is true under VCR_RECORD=1. Scripts that only replay another script's
		// cassette skip then, so two processes never record the same file. [git] is true when
		// git is on the test process's PATH.
		Condition: func(cond string) (bool, error) {
			switch cond {
			case "recording":
				return vcr.Recording(), nil
			case "git":
				_, err := exec.LookPath("git")
				return err == nil, nil
			}
			return false, fmt.Errorf("unknown condition %q", cond)
		},
		Cmds: map[string]func(ts *testscript.TestScript, neg bool, args []string){
			"golden":       cmdGolden,
			"jsonschema":   cmdJSONSchema,
			"sarifschema":  cmdSARIFSchema,
			"vexschema":    cmdVEXSchema,
			"slowgithub":   cmdSlowGitHub,
			"countsmatch":  cmdCountsMatch,
			"gentree":      cmdGenTree,
			"requests":     cmdRequests,
			"usegit":       cmdUseGit,
			"genaudittree": cmdGenAuditTree,
			"osvqueries":   cmdOSVQueries,
			"corpuspin":    cmdCorpusPin,
		},
	}
}

// cmdUseGit puts the machine's git on the script's PATH, without the other programs in its
// directory, and keeps git away from the user's and the system's config. Scripts check the
// git condition first:
//
//	[!git] skip
//	usegit
func cmdUseGit(ts *testscript.TestScript, neg bool, args []string) {
	if neg || len(args) != 0 {
		ts.Fatalf("usage: usegit")
	}
	git, err := exec.LookPath("git")
	ts.Check(err)
	dir := filepath.Dir(git)
	if runtime.GOOS != "windows" { // Git for Windows keeps only git.exe and its GUIs in cmd/
		dir = ts.MkAbs("gitbin")
		ts.Check(os.MkdirAll(dir, 0o750))
		ts.Check(os.Symlink(git, filepath.Join(dir, "git")))
	}
	ts.Setenv("PATH", dir+string(os.PathListSeparator)+ts.Getenv("PATH"))
	for k, v := range map[string]string{
		"GIT_CONFIG_NOSYSTEM": "1",
		"GIT_AUTHOR_NAME":     "relgap test",
		"GIT_AUTHOR_EMAIL":    "test@relgap.invalid",
		"GIT_COMMITTER_NAME":  "relgap test",
		"GIT_COMMITTER_EMAIL": "test@relgap.invalid",
	} {
		ts.Setenv(k, v)
	}
}

// cmdGolden compares stdout, stderr or a file with a golden file under testdata/golden, or
// rewrites the golden file under GOLDEN_UPDATE=1. Large outputs that quote upstream release notes
// live there instead of in the script:
//
//	golden stdout digest/kubectl.md
func cmdGolden(ts *testscript.TestScript, neg bool, args []string) {
	const wantArgs = 2
	if neg || len(args) != wantArgs {
		ts.Fatalf("usage: golden <stdout|stderr|file> <path under testdata/golden>")
	}
	got := ts.ReadFile(args[0])
	path := filepath.Join(ts.Getenv("GOLDEN"), filepath.FromSlash(args[1]))
	if testutil.Updating() {
		ts.Check(os.MkdirAll(filepath.Dir(path), 0o750))
		ts.Check(os.WriteFile(path, []byte(got), 0o600))
		return
	}
	want, err := os.ReadFile(path)
	if err != nil {
		ts.Fatalf("read golden %s: %v (run `mise run test:golden -- -update` to create it)", args[1], err)
	}
	if string(want) != got {
		ts.Fatalf("%s differs from golden %s:\n%s\nrun `mise run test:golden -- -update` and review the diff",
			args[0], args[1], diffLines(string(want), got))
	}
}

// diffLines returns the first differing line of want and got.
func diffLines(want, got string) string {
	w, g := strings.Split(want, "\n"), strings.Split(got, "\n")
	for i := range max(len(w), len(g)) {
		var wl, gl string
		if i < len(w) {
			wl = w[i]
		}
		if i < len(g) {
			gl = g[i]
		}
		if wl != gl {
			return fmt.Sprintf("line %d:\n- %s\n+ %s", i+1, wl, gl)
		}
	}
	return ""
}

// cmdJSONSchema validates stdout, stderr or a file against an embedded schema:
//
//	jsonschema report-v1.json stdout
func cmdJSONSchema(ts *testscript.TestScript, neg bool, args []string) {
	const wantArgs = 2
	if len(args) != wantArgs {
		ts.Fatalf("usage: jsonschema <schema-file> <stdout|stderr|file>")
	}
	// ReadFile understands "stdout" and "stderr" as the last command's output.
	err := validateJSON(args[0], []byte(ts.ReadFile(args[1])))
	switch {
	case neg && err == nil:
		ts.Fatalf("%s unexpectedly valid against %s", args[1], args[0])
	case !neg && err != nil:
		ts.Fatalf("%s invalid against %s: %v", args[1], args[0], err)
	}
}

// cmdSARIFSchema validates stdout, stderr or a file against the SARIF 2.1.0 schema that GitHub's
// upload-sarif action uses:
//
//	sarifschema stdout
func cmdSARIFSchema(ts *testscript.TestScript, neg bool, args []string) {
	if len(args) != 1 {
		ts.Fatalf("usage: sarifschema <stdout|stderr|file>")
	}
	err := sarifcheck.Validate([]byte(ts.ReadFile(args[0])))
	switch {
	case neg && err == nil:
		ts.Fatalf("%s unexpectedly valid SARIF", args[0])
	case !neg && err != nil:
		ts.Fatalf("%s isn't valid SARIF 2.1.0: %v", args[0], err)
	}
}

// cmdVEXSchema validates stdout, stderr or a file against the OpenVEX v0.2.0 schema:
//
//	vexschema stdout
func cmdVEXSchema(ts *testscript.TestScript, neg bool, args []string) {
	if len(args) != 1 {
		ts.Fatalf("usage: vexschema <stdout|stderr|file>")
	}
	err := vexcheck.Validate([]byte(ts.ReadFile(args[0])))
	switch {
	case neg && err == nil:
		ts.Fatalf("%s unexpectedly valid OpenVEX", args[0])
	case !neg && err != nil:
		ts.Fatalf("%s isn't valid OpenVEX v0.2.0: %v", args[0], err)
	}
}

// validateJSON validates data against an embedded schema. Every embedded schema is loaded, so
// digest-v1.json can refer to report-v1.json.
func validateJSON(schemaName string, data []byte) error {
	names, globErr := fs.Glob(os.DirFS("../../schemas"), "*.json")
	if globErr != nil {
		return fmt.Errorf("list schemas: %w", globErr)
	}
	c := jsonschema.NewCompiler()
	c.AssertFormat()
	ids := map[string]string{}
	for _, name := range names {
		raw, err := schemas.Read(name)
		if err != nil {
			return err
		}
		doc, err := jsonschema.UnmarshalJSON(bytes.NewReader(raw))
		if err != nil {
			return fmt.Errorf("parse schema %s: %w", name, err)
		}
		id, _ := doc.(map[string]any)["$id"].(string)
		ids[name] = cmp.Or(id, name)
		if err = c.AddResource(ids[name], doc); err != nil {
			return fmt.Errorf("add schema %s: %w", name, err)
		}
	}
	sch, err := c.Compile(cmp.Or(ids[schemaName], schemaName))
	if err != nil {
		return fmt.Errorf("compile schema: %w", err)
	}
	inst, err := jsonschema.UnmarshalJSON(bytes.NewReader(data))
	if err != nil {
		return fmt.Errorf("parse instance: %w", err)
	}
	return sch.Validate(inst) //nolint:wrapcheck // the validation error is the message
}

// cmdCorpusPin writes the registry entry of a corpus tool with its golden_ref to the
// registry directory of $RELGAP_CACHE_DIR, as the live corpus does before it compares the golden:
//
//	corpuspin claude-code
func cmdCorpusPin(ts *testscript.TestScript, neg bool, args []string) {
	if neg || len(args) != 1 {
		ts.Fatalf("usage: corpuspin <tool>")
	}
	cache := ts.Getenv("RELGAP_CACHE_DIR")
	if cache == "" {
		ts.Fatalf("corpuspin needs RELGAP_CACHE_DIR")
	}
	tool, err := findCorpusTool(args[0])
	ts.Check(err)
	if tool.GoldenRef == "" {
		ts.Fatalf("%s has no golden_ref in corpus.yaml", tool.Tool)
	}
	ts.Check(pinEntry(tool, cache))
}

// cmdCountsMatch checks that every digest in the digest JSON files matches the outdated pins
// it belongs to: same latest version, as many versions as the pin is behind, the same count per
// kind. With -every, each outdated pin must have a digest in the files.
//
//	countsmatch [-every] outdated.json digest.json...
func cmdCountsMatch(ts *testscript.TestScript, neg bool, args []string) {
	every := len(args) > 0 && args[0] == "-every"
	if every {
		args = args[1:]
	}
	const minArgs = 2
	if neg || len(args) < minArgs {
		ts.Fatalf("usage: countsmatch [-every] <outdated.json> <digest.json>...")
	}
	var outdated outdatedJSON
	ts.Check(json.Unmarshal([]byte(ts.ReadFile(args[0])), &outdated))
	matched := map[int]bool{}
	for _, file := range args[1:] {
		var digest digestJSON
		ts.Check(json.Unmarshal([]byte(ts.ReadFile(file)), &digest))
		for _, d := range digest.Data.Tools {
			if err := outdated.match(d, matched); err != nil {
				ts.Fatalf("%s: %v", file, err)
			}
		}
	}
	if !every {
		return
	}
	for i, p := range outdated.Data.Pins {
		if p.Status == "outdated" && !matched[i] {
			ts.Fatalf("outdated pin %s %s has no digest", p.Tool, p.Current)
		}
	}
}

type outdatedJSON struct {
	Data struct {
		Pins []struct {
			Tool    string         `json:"tool"`
			Current string         `json:"current"`
			Latest  string         `json:"latest"`
			Status  string         `json:"status"`
			Behind  *behindJSON    `json:"behind"`
			Counts  map[string]int `json:"counts"`
		} `json:"pins"`
	} `json:"data"`
}

type behindJSON struct {
	Releases int `json:"releases"`
}

type digestJSON struct {
	Data struct {
		Tools []digestToolJSON `json:"tools"`
	} `json:"data"`
}

type digestToolJSON struct {
	Tool     string            `json:"tool"`
	From     string            `json:"from"`
	To       string            `json:"to"`
	Versions []json.RawMessage `json:"versions"`
	Counts   map[string]int    `json:"counts"`
}

// match checks d against every outdated pin with its tool and current version and marks them. A
// pin without counts has versions only, as a chart or image without notes has, so its counts
// aren't compared.
func (o *outdatedJSON) match(d digestToolJSON, matched map[int]bool) error {
	found := false
	for i, p := range o.Data.Pins {
		if p.Tool != d.Tool || p.Current != d.From || p.Status != "outdated" {
			continue
		}
		found, matched[i] = true, true
		if p.Latest != d.To || p.Behind == nil || p.Behind.Releases != len(d.Versions) ||
			(p.Counts != nil && !maps.Equal(p.Counts, d.Counts)) {
			return fmt.Errorf("%s %s..%s: digest has %d versions and counts %v; outdated has latest %s, %+v, counts %v",
				d.Tool, d.From, d.To, len(d.Versions), d.Counts, p.Latest, p.Behind, p.Counts)
		}
	}
	if !found {
		return fmt.Errorf("%s %s..%s matches no outdated pin", d.Tool, d.From, d.To)
	}
	return nil
}

// TestSpec_non_github_sources_1: a Bitbucket Cloud module source gives a bitbucket: pin that
// outdated compares and digest reads from the repository's changelog, through pagination, a 429
// retried and a 404 for a private repository.
func TestSpec_non_github_sources_1(t *testing.T) {
	t.Parallel()
	testscript.Run(t, scriptParams(t, filepath.Join(scriptDir, "spec_non_github_sources_1.txtar")))
}

// TestSpec_non_github_sources_2: a gitlab.com module source with nested groups gives a gitlab:
// pin whose digest reads its releases, and a self-managed host works once configured.
func TestSpec_non_github_sources_2(t *testing.T) {
	t.Parallel()
	testscript.Run(t, scriptParams(t, filepath.Join(scriptDir, "spec_non_github_sources_2.txtar")))
}

// TestSpec_non_github_sources_4: outdated compares image: pins from Docker Hub, ghcr.io,
// registry.k8s.io and public.ecr.aws against their tags, honours extractVersion, and digests the
// GitHub repository the source label names.
func TestSpec_non_github_sources_4(t *testing.T) {
	t.Parallel()
	testscript.Run(t, scriptParams(t, filepath.Join(scriptDir, "spec_non_github_sources_4.txtar")))
}

// TestScripts runs every testdata/script/*.txtar that isn't bound to a spec criterion.
func TestScripts(t *testing.T) {
	t.Parallel()
	matches, err := filepath.Glob(filepath.Join(scriptDir, "*.txtar"))
	if err != nil {
		t.Fatal(err)
	}
	var files []string
	for _, m := range matches {
		if base := filepath.Base(m); !strings.HasPrefix(base, "spec_") && !strings.HasPrefix(base, "pins_") {
			files = append(files, m)
		}
	}
	testscript.Run(t, scriptParams(t, files...))
}

// TestSpec_config_1: `config show --sources` prints key, value and source for every key (golden).
func TestSpec_config_1(t *testing.T) {
	t.Parallel()
	testscript.Run(t, scriptParams(t, filepath.Join(scriptDir, "spec_config_1.txtar")))
}

// TestSpec_tool_resolution_1: resolve prints the same ToolSpec for tf, terraform,
// TERRAFORM_VERSION and aqua:hashicorp/terraform, with the layer of each field (golden).
func TestSpec_tool_resolution_1(t *testing.T) {
	t.Parallel()
	testscript.Run(t, scriptParams(t, filepath.Join(scriptDir, "spec_tool_resolution_1.txtar")))
}

// TestSpec_tool_resolution_4: registry lint rejects unknown keys and bad regexes with file:line.
func TestSpec_tool_resolution_4(t *testing.T) {
	t.Parallel()
	testscript.Run(t, scriptParams(t, filepath.Join(scriptDir, "spec_tool_resolution_4.txtar")))
}

// TestSpec_config_2: unknown keys and wrong types each produce a precise error.
func TestSpec_config_2(t *testing.T) {
	t.Parallel()
	testscript.Run(t, scriptParams(t, filepath.Join(scriptDir, "spec_config_2.txtar")))
}

// TestSpec_classification_4: --min-confidence hides entries below the threshold and counts them.
func TestSpec_classification_4(t *testing.T) {
	t.Parallel()
	testscript.Run(t, scriptParams(t, filepath.Join(scriptDir, "spec_classification_4.txtar")))
}

// TestSpec_pindiscovery_1: every detector has a testdata/script/pins_<detector>.txtar fixture
// with golden JSON. tfcensus pins come from drift --from-tfcensus, so its golden is a drift report.
func TestSpec_pindiscovery_1(t *testing.T) {
	t.Parallel()
	var files []string
	for _, name := range scan.Detectors() {
		file := filepath.Join(scriptDir, "pins_"+strings.ReplaceAll(name, "-", "_")+".txtar")
		data, err := os.ReadFile(file)
		if err != nil {
			t.Errorf("detector %s has no fixture: %v", name, err)
			continue
		}
		golden := "golden stdout pins/"
		if name == scan.DetectorTFCensus {
			golden = "golden stdout drift/"
		}
		if !strings.Contains(string(data), golden) {
			t.Errorf("%s has no golden JSON", file)
		}
		files = append(files, file)
	}
	testscript.Run(t, scriptParams(t, files...))
}

// TestSpec_pindiscovery_2: a dotfiles-shaped mise config parses the same with and without mise
// on PATH, and pins never runs mise ls.
func TestSpec_pindiscovery_2(t *testing.T) {
	t.Parallel()
	registryJSON, err := filepath.Abs("../../testdata/mise/registry.json")
	if err != nil {
		t.Fatal(err)
	}
	bin := fakebin.Install(t, "mise", fakebin.Spec{Rules: []fakebin.Rule{
		{Args: []string{"registry", "--json"}, StdoutFile: registryJSON},
		{Args: []string{"ls"}, Stdout: `{"terraform":[{"version":"0.1.0","requested_version":"0.1.0"}]}`},
	}})
	params := scriptParams(t, filepath.Join(scriptDir, "spec_pindiscovery_2.txtar"))
	setup := params.Setup
	params.Setup = func(env *testscript.Env) error {
		env.Setenv("FAKEMISE", filepath.Dir(bin))
		return setup(env)
	}
	// testscript runs the script as a parallel subtest, which starts after this function returns.
	t.Cleanup(func() {
		calls := fakebin.Calls(t, bin)
		if len(calls) == 0 {
			t.Error("pins never ran mise registry --json with the fake mise on PATH")
		}
		for _, c := range calls {
			if len(c.Args) == 0 || c.Args[0] != "registry" {
				t.Errorf("pins ran mise %s; it must read mise config files itself", strings.Join(c.Args, " "))
			}
		}
	})
	testscript.Run(t, params)
}

// TestSpec_pindiscovery_3: Dockerfile ARG TERRAFORM_VERSION and a renovate-commented
// ARG TG_VERSION map to terraform and terragrunt.
func TestSpec_pindiscovery_3(t *testing.T) {
	t.Parallel()
	testscript.Run(t, scriptParams(t, filepath.Join(scriptDir, "spec_pindiscovery_3.txtar")))
}

// TestSpec_pindiscovery_4: .terraform.lock.hcl gives exact tfprovider:hashicorp/aws pins and
// required_providers gives constraint pins.
func TestSpec_pindiscovery_4(t *testing.T) {
	t.Parallel()
	testscript.Run(t, scriptParams(t, filepath.Join(scriptDir, "spec_pindiscovery_4.txtar")))
}

// TestSpec_pindiscovery_7: drift --from-tfcensus reads a tfcensus inventory-v1 as rows per unit
// and workspace, with exact terraform or opentofu and tfprovider pins, alone or next to scanned
// roots, from a file or stdin. Another tool or schema_version exits 2.
func TestSpec_pindiscovery_7(t *testing.T) {
	t.Parallel()
	testscript.Run(t, scriptParams(t, filepath.Join(scriptDir, "spec_pindiscovery_7.txtar")))
}

// TestSpec_pindiscovery_8: a renovate comment above a line with one version makes it a pin in the
// files ADR-0015 lists, with the kind its datasource gives and a helm registryUrl kept, and the
// comment's pin replaces another detector's pin on that line.
func TestSpec_pindiscovery_8(t *testing.T) {
	t.Parallel()
	testscript.Run(t, scriptParams(t, filepath.Join(scriptDir, "pins_renovate_comment.txtar")))
}

// TestSpec_pindiscovery_9: module blocks with a registry source and a version, and Terragrunt
// tfr:// sources, give tfmodule pins that resolve through the Terraform registry; GitHub git
// sources with ?ref= give github: pins.
func TestSpec_pindiscovery_9(t *testing.T) {
	t.Parallel()
	testscript.Run(t, scriptParams(t, filepath.Join(scriptDir, "spec_pindiscovery_9.txtar")))
}

// TestSpec_pindiscovery_10: outdated, drift, digest --base and --pull-request work on a fixture
// repository with renovate comment and Terraform module pins, and a chart pin's registryUrl picks
// its Artifact Hub repository.
func TestSpec_pindiscovery_10(t *testing.T) {
	t.Parallel()
	testscript.Run(t, scriptParams(t, filepath.Join(scriptDir, "spec_pindiscovery_10.txtar")))
}

// TestSpec_output_and_ci_1: every format × command cell of the output-and-ci.md table has a golden
// file that a script compares; spec_output_and_ci_1.txtar writes the cells no other script has.
func TestSpec_output_and_ci_1(t *testing.T) {
	t.Parallel()
	cells := map[string][]string{
		"digest":   {"digest/kubectl.tty", "digest/kubectl.txt", "digest/kubectl.md", "digest/kubectl.json"},
		"outdated": outdatedCells("outdated/project"),
		"drift":    outdatedCells("drift/tree"),
		"pins":     {"pins/matrix.tty", "pins/matrix.txt", "pins/matrix.md", "pins/matrix.json"},
	}
	scripts, err := filepath.Glob(filepath.Join(scriptDir, "*.txtar"))
	if err != nil {
		t.Fatal(err)
	}
	var all strings.Builder
	for _, s := range scripts {
		b, readErr := os.ReadFile(s)
		if readErr != nil {
			t.Fatal(readErr)
		}
		all.Write(b)
	}
	for cmd, goldens := range cells {
		for _, g := range goldens {
			if _, statErr := os.Stat(filepath.Join(goldenDir, filepath.FromSlash(g))); statErr != nil &&
				!testutil.Updating() {
				t.Errorf("%s: %v", cmd, statErr)
			}
			if !strings.Contains(all.String(), "golden stdout "+g+"\n") {
				t.Errorf("%s: no script compares %s", cmd, g)
			}
		}
	}
	testscript.Run(t, scriptParams(t, filepath.Join(scriptDir, "spec_output_and_ci_1.txtar")))
}

// outdatedCells lists the golden files of a command that has every format, sarif included.
func outdatedCells(base string) []string {
	return []string{base + ".tty", base + ".txt", base + ".md", base + ".json", base + ".sarif"}
}

// TestSpec_output_and_ci_2: SARIF from outdated and drift validates against the SARIF 2.1.0 schema
// that upload-sarif uses. Every SARIF golden file also validates, and each result names a rule at
// its ruleIndex, has a partial fingerprint and a relative or file URI.
func TestSpec_output_and_ci_2(t *testing.T) {
	t.Parallel()
	testscript.Run(t, scriptParams(t, filepath.Join(scriptDir, "spec_output_and_ci_2.txtar")))
	if testutil.Updating() {
		return
	}
	files, err := filepath.Glob(filepath.Join(goldenDir, "*", "*.sarif"))
	if err != nil {
		t.Fatal(err)
	}
	if len(files) < 5 {
		t.Fatalf("found %d SARIF golden files, want the outdated and drift ones", len(files))
	}
	for _, f := range files {
		t.Run(filepath.Base(f), func(t *testing.T) {
			t.Parallel()
			data, readErr := os.ReadFile(f)
			if readErr != nil {
				t.Fatal(readErr)
			}
			if validErr := sarifcheck.Validate(data); validErr != nil {
				t.Fatalf("invalid SARIF: %v", validErr)
			}
			checkSARIFResults(t, data)
		})
	}
}

// checkSARIFResults checks what the schema can't: rule indexes, fingerprints and URIs.
func checkSARIFResults(t *testing.T, data []byte) {
	t.Helper()
	var l sarif.Log
	if err := json.Unmarshal(data, &l); err != nil {
		t.Fatal(err)
	}
	rules := l.Runs[0].Tool.Driver.Rules
	for i, r := range l.Runs[0].Results {
		if r.RuleIndex >= len(rules) || rules[r.RuleIndex].ID != r.RuleID {
			t.Errorf("result %d: ruleIndex %d doesn't name rule %s", i, r.RuleIndex, r.RuleID)
		}
		if r.PartialFingerprints["relgapFinding/v1"] == "" {
			t.Errorf("result %d: no relgapFinding/v1 fingerprint", i)
		}
		for _, loc := range r.Locations {
			uri := loc.PhysicalLocation.ArtifactLocation.URI
			if strings.Contains(uri, `\`) || (strings.Contains(uri, ":") && !strings.HasPrefix(uri, "file://")) {
				t.Errorf("result %d: URI %q is neither relative nor a file URI", i, uri)
			}
		}
	}
}

// TestSpec_output_and_ci_3: every --fail-on value has a testscript that exits 3 and one that exits 0.
func TestSpec_output_and_ci_3(t *testing.T) {
	t.Parallel()
	file := filepath.Join(scriptDir, "spec_output_and_ci_3.txtar")
	data, err := os.ReadFile(file)
	if err != nil {
		t.Fatal(err)
	}
	for _, v := range report.Values() {
		for _, code := range []string{"3", "0"} {
			re := regexp.MustCompile(`(?m)^exec expect-exit ` + code + ` relgap .*--fail-on ` + v + `( |$)`)
			if !re.Match(data) {
				t.Errorf("--fail-on %s has no line asserting exit %s", v, code)
			}
		}
	}
	testscript.Run(t, scriptParams(t, file))
}

// TestSpec_output_and_ci_8: digest --base and --pull-request digest the exact pins a change
// upgrades, from the base version to the head version, and list the other changed pins on
// stderr. A Renovate branch limits the digest to the dependency it names.
func TestSpec_output_and_ci_8(t *testing.T) {
	t.Parallel()
	testscript.Run(t, scriptParams(t, filepath.Join(scriptDir, "spec_output_and_ci_8.txtar")))
}

// TestSpec_output_and_ci_9: digest --base digests a raised lower bound from the old bound to the
// new one, and every digest lists the changed pins it covers.
func TestSpec_output_and_ci_9(t *testing.T) {
	t.Parallel()
	testscript.Run(t, scriptParams(t, filepath.Join(scriptDir, "spec_output_and_ci_9.txtar")))
}

// TestSpec_output_and_ci_12: outdated compares lychee and oxlint, whose tags switched prefix,
// with their newest versions, and a pin newer than every version found that has no tag is
// unknown with a note.
func TestSpec_output_and_ci_12(t *testing.T) {
	t.Parallel()
	testscript.Run(t, scriptParams(t, filepath.Join(scriptDir, "spec_output_and_ci_12.txtar")))
}

// TestSpec_output_and_ci_5: outdated over a 10-pin project matches the goldens in tty, plain, md
// and json, and its counts equal those of the full digests of the same ranges.
func TestSpec_output_and_ci_5(t *testing.T) {
	t.Parallel()
	testscript.Run(t, scriptParams(t, filepath.Join(scriptDir, "spec_output_and_ci_5.txtar")))
}

// TestSpec_source_adapters_2: the corpus subset (terraform, kubectl, awscli, argocd and
// claude-code) produces golden digests.
func TestSpec_source_adapters_2(t *testing.T) {
	t.Parallel()
	testscript.Run(t, scriptParams(t, filepath.Join(scriptDir, "spec_source_adapters_2.txtar")))
}

// TestSpec_enrichment_2: outdated --fail-on eol exits 3 on a fixture pinned to an EOL
// kubernetes minor, 0 on a supported one, and 1 when endoflife.date is down.
func TestSpec_enrichment_2(t *testing.T) {
	t.Parallel()
	testscript.Run(t, scriptParams(t, filepath.Join(scriptDir, "spec_enrichment_2.txtar")))
}

// TestSpec_vulnerability_audit_2: every unchecked reason appears in every format of outdated and
// audit, and VULNS shows ? for an unchecked pin.
func TestSpec_vulnerability_audit_2(t *testing.T) {
	t.Parallel()
	testscript.Run(t, scriptParams(t, filepath.Join(scriptDir, "spec_vulnerability_audit_2.txtar")))
}

// TestSpec_pindiscovery_6: unknown *_VERSION names appear in --unresolved with file:line.
func TestSpec_pindiscovery_6(t *testing.T) {
	t.Parallel()
	testscript.Run(t, scriptParams(t, filepath.Join(scriptDir, "spec_pindiscovery_6.txtar")))
}

type slowServerKey struct{}

// slowServer is a fake GitHub API that accepts requests and never answers them.
type slowServer struct {
	srv     *httptest.Server
	arrived chan struct{}
	done    chan struct{}
	since   time.Time
}

// cmdSlowGitHub drives a fake GitHub API that never answers:
//
//	slowgithub start     start it and point relgap at it (TEST_REDIRECT)
//	slowgithub wait      block until relgap has sent a request
//	slowgithub within 1s fail unless less than 1s passed since wait returned
func cmdSlowGitHub(ts *testscript.TestScript, neg bool, args []string) {
	const waitLimit = 30 * time.Second
	if neg || len(args) == 0 {
		ts.Fatalf("usage: slowgithub start|wait|within <duration>")
	}
	s, _ := ts.Value(slowServerKey{}).(*slowServer)
	switch args[0] {
	case "start":
		s.arrived = make(chan struct{}, 1)
		s.done = make(chan struct{})
		s.srv = httptest.NewServer(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) {
			select {
			case s.arrived <- struct{}{}:
			default:
			}
			select {
			case <-r.Context().Done():
			case <-s.done:
			}
		}))
		ts.Defer(func() {
			close(s.done)
			s.srv.Close()
		})
		ts.Setenv(envRedirect, s.srv.URL)
	case "wait":
		select {
		case <-s.arrived:
			s.since = time.Now()
		case <-time.After(waitLimit):
			ts.Fatalf("no request reached the fake GitHub API within %s", waitLimit)
		}
	case "within":
		limit, err := time.ParseDuration(args[1])
		ts.Check(err)
		took := time.Since(s.since)
		ts.Logf("exited %s after the interrupt", took.Round(time.Millisecond))
		if took > limit {
			ts.Fatalf("relgap took %s to exit after the interrupt, want under %s", took, limit)
		}
	default:
		ts.Fatalf("unknown slowgithub command %q", args[0])
	}
}

// TestSpec_output_and_ci_14: color follows the stream and the color variables: CLICOLOR_FORCE
// and FORCE_COLOR color piped output, NO_COLOR beats them, and --color always beats NO_COLOR.
func TestSpec_output_and_ci_14(t *testing.T) {
	t.Parallel()
	testscript.Run(t, scriptParams(t, filepath.Join(scriptDir, "spec_output_and_ci_14.txtar")))
}
