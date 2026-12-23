// Package crap computes per-function CRAP (Change Risk Anti-Patterns) scores for a Go module
// using only the Go standard library (go/ast + go test -coverprofile).
//
// CRAP(f) = CC(f)^2 * (1 - cov(f))^3 + CC(f)
package crap

import (
	"bufio"
	"bytes"
	"cmp"
	"context"
	"crypto/sha256"
	"errors"
	"flag"
	"fmt"
	"go/ast"
	"go/build"
	"go/parser"
	"go/token"
	"io"
	"io/fs"
	"maps"
	"math"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"slices"
	"sort"
	"strconv"
	"strings"
)

type config struct {
	missing        string
	allow          []string
	exclude        []string
	threshold      float64
	uncoveredHints bool
}

type covBlockKey struct {
	file      string
	startLine int
	startCol  int
	endLine   int
	endCol    int
}

type covBlock struct {
	covBlockKey
	numStmt int
	count   int64
}

type funcScore struct {
	file           string
	symbol         string
	shortName      string
	literalID      string
	children       []covBlockKey
	uncoveredLines []string
	cc             int
	endCol         int
	endLine        int
	totalStmts     int
	coveredStmts   int
	cov            float64
	crap           float64
	startCol       int
	startLine      int
	allowed        bool
}

type exitCodeError struct{ code int }

func (e exitCodeError) Error() string { return fmt.Sprintf("exit %d", e.code) }

type reportOptions struct {
	baseline                         string
	top                              int
	failAbove, strictAllow, zeroOnly bool
}

func Run(ctx context.Context, args []string, out io.Writer) error {
	var opts reportOptions
	fsFlags := flag.NewFlagSet("go-crap", flag.ContinueOnError)
	cfgPath := fsFlags.String("config", ".crap.toml", "path to CRAP config file (optional)")
	coverPath := fsFlags.String("coverprofile", "", "existing go test -coverprofile output (runs go test if omitted)")
	thresholdFlag := fsFlags.Float64("threshold", -1, "CRAP threshold override (default 15.0 or config value)")
	fsFlags.BoolVar(&opts.failAbove, "fail-above", false, "exit 1 if any non-allowlisted function exceeds threshold")
	uncoveredHints := fsFlags.Bool("uncovered-hints", false, "show uncovered line spans for failing functions")
	fsFlags.BoolVar(&opts.strictAllow, "strict-allow", false, "exit 1 if any allowlist entry no longer exceeds threshold or does not match")
	includeNested := fsFlags.Bool("include-nested", false, "also scan nested Go modules under the module root")
	fsFlags.BoolVar(&opts.zeroOnly, "zero-cov", false, "list functions with 0% coverage ordered by cyclomatic complexity")
	fsFlags.IntVar(&opts.top, "top", 0, "limit printed rows (0 prints all failing functions or top 25 in report mode)")
	fsFlags.StringVar(&opts.baseline, "zero-baseline", "", "compare uncovered functions with a reviewed inventory")
	testFlags := fsFlags.String("test-flags", "-race -count=1", "extra flags passed to go test when generating coverage")
	if err := fsFlags.Parse(args); err != nil {
		return err
	}
	if math.IsNaN(*thresholdFlag) || math.IsInf(*thresholdFlag, 0) {
		return errors.New("non-finite threshold")
	}

	root, modPath, err := findModuleRoot()
	if err != nil {
		return err
	}

	cfg, err := loadConfig(root, *cfgPath)
	if err != nil {
		return err
	}
	if *thresholdFlag >= 0 {
		cfg.threshold = *thresholdFlag
	}
	if *uncoveredHints {
		cfg.uncoveredHints = true
	}

	profileFile := *coverPath
	if profileFile == "" {
		tmp, err := os.CreateTemp("", "go-crap-cover-*.out")
		if err != nil {
			return err
		}
		profileFile = tmp.Name()
		defer func() { _ = os.Remove(profileFile) }()
		if err := tmp.Close(); err != nil {
			return err
		}

		if err := generateCoverage(ctx, root, profileFile, *testFlags); err != nil {
			return err
		}
	}

	return scoreProfile(out, root, modPath, profileFile, cfg, opts, *includeNested)
}

func scoreProfile(out io.Writer, root, modPath, profileFile string, cfg config, opts reportOptions, includeNested bool) error {
	blocksByFile, err := parseCoverProfile(profileFile, modPath)
	if err != nil {
		return err
	}

	funcs, err := scanModuleFuncs(root, cfg.exclude, includeNested)
	if err != nil {
		return err
	}

	for i := range funcs {
		scoreFunc(&funcs[i], blocksByFile[funcs[i].file], cfg.missing)
	}
	return report(out, funcs, cfg, opts)
}

// CheckComplexity rejects functions that exceed the threshold even when fully
// covered. It needs no coverage profile, so callers can run it before testing.
func CheckComplexity(out io.Writer) error {
	cfg, err := loadConfig(".", ".crap.toml")
	if err != nil {
		return err
	}
	funcs, err := scanModuleFuncs(".", cfg.exclude, true)
	if err != nil {
		return err
	}
	for i := range funcs {
		funcs[i].cov = 1
		funcs[i].crap = float64(funcs[i].cc)
	}
	applyAllowlist(funcs, cfg)
	violations := summarize(funcs, cfg.threshold).violations
	if len(violations) == 0 {
		return nil
	}
	slices.SortFunc(violations, compareScores)
	// These rows assume full coverage. Hints would report every line.
	cfg.uncoveredHints = false
	return errors.Join(printRows(out, cfg, violations), fmt.Errorf("%d functions exceed CRAP %.1f at any coverage", len(violations), cfg.threshold))
}

func loadConfig(root, cfgPath string) (config, error) {
	cfg := config{
		threshold: 15.0,
		missing:   "pessimistic",
	}
	resolvedCfgPath := cfgPath
	if !filepath.IsAbs(resolvedCfgPath) {
		resolvedCfgPath = filepath.Join(root, resolvedCfgPath)
	}
	if _, err := os.Stat(resolvedCfgPath); err == nil {
		loaded, loadErr := parseConfigFile(resolvedCfgPath)
		if loadErr != nil {
			return config{}, fmt.Errorf("parsing %s: %w", resolvedCfgPath, loadErr)
		}
		cfg = loaded
	} else if !os.IsNotExist(err) || cfgPath != ".crap.toml" {
		return config{}, err
	}
	return cfg, nil
}

func applyAllowlist(funcs []funcScore, cfg config) []string {
	allowExceeded := make(map[string]bool, len(cfg.allow))

	for i := range funcs {
		key, ok := matchAllow(funcs[i], cfg.allow)
		if !ok {
			continue
		}

		funcs[i].allowed = true
		if funcs[i].crap > cfg.threshold {
			allowExceeded[key] = true
		}
	}

	var staleAllow []string
	for _, entry := range cfg.allow {
		if !allowExceeded[entry] {
			staleAllow = append(staleAllow, entry)
		}
	}

	return staleAllow
}

func compareScores(a, b funcScore) int {
	return cmp.Or(cmp.Compare(b.crap, a.crap), cmp.Compare(b.cc, a.cc), cmp.Compare(a.file, b.file), cmp.Compare(a.startLine, b.startLine), cmp.Compare(a.startCol, b.startCol))
}

type summary struct {
	violations, zeroCov []funcScore
	allowlisted         int
	maxCrap, load       float64
}

func summarize(funcs []funcScore, threshold float64) summary {
	var s summary
	for _, fn := range funcs {
		s.maxCrap = max(s.maxCrap, fn.crap)
		if fn.cov == 0.0 {
			s.zeroCov = append(s.zeroCov, fn)
		}
		if fn.crap <= threshold {
			continue
		}
		if fn.allowed {
			s.allowlisted++
			continue
		}
		s.violations = append(s.violations, fn)
		s.load += fn.crap - threshold
	}
	return s
}

func report(out io.Writer, funcs []funcScore, cfg config, opts reportOptions) error {
	staleAllow := applyAllowlist(funcs, cfg)
	slices.SortFunc(funcs, compareScores)
	s := summarize(funcs, cfg.threshold)
	newGap := false
	if opts.baseline != "" {
		var err error
		newGap, err = compareUncovered(out, opts.baseline, funcs)
		if err != nil {
			return err
		}
	}
	rowsToPrint := opts.rows(funcs, s.violations, s.zeroCov)
	if err := printRows(out, cfg, rowsToPrint); err != nil {
		return err
	}
	if _, err := fmt.Fprintf(out, "go-crap: %d functions, %d over %.1f (%d allowlisted), %d at 0%% cov, max %.1f, CRAP load %.1f\n",
		len(funcs), len(s.violations), cfg.threshold, s.allowlisted, len(s.zeroCov), s.maxCrap, s.load); err != nil {
		return err
	}

	if len(staleAllow) > 0 {
		if _, err := fmt.Fprintf(out, "go-crap: stale allowlist entries (under threshold or missing): %s\n", strings.Join(staleAllow, ", ")); err != nil {
			return err
		}
		if opts.strictAllow {
			return exitCodeError{code: 1}
		}
	}
	if opts.failAbove && (newGap || len(s.violations) > 0) {
		return exitCodeError{code: 1}
	}
	return nil
}

func printRows(out io.Writer, cfg config, rowsToPrint []funcScore) error {
	if len(rowsToPrint) == 0 {
		return nil
	}
	if _, err := fmt.Fprintf(out, "%8s  %4s  %6s  %-44s  %s\n", "CRAP", "CC", "COV", "FUNCTION", "LOCATION"); err != nil {
		return err
	}
	for _, fn := range rowsToPrint {
		tag := ""
		if fn.crap > cfg.threshold {
			tag = " [over threshold]"
		}
		if fn.allowed && fn.crap > cfg.threshold {
			tag = " [allowed]"
		}
		if _, err := fmt.Fprintf(out, "%8.3f  %4d  %5.1f%%  %-44s  %s:%d%s\n",
			fn.crap, fn.cc, fn.cov*100.0, fn.symbol, fn.file, fn.startLine, tag); err != nil {
			return err
		}
		if cfg.uncoveredHints && fn.crap > cfg.threshold && len(fn.uncoveredLines) > 0 {
			if _, err := fmt.Fprintf(out, "          uncovered lines: %s\n", strings.Join(fn.uncoveredLines, ", ")); err != nil {
				return err
			}
		}
	}
	return nil
}

// Compare uncovered functions by identity. Removing an unrelated untested function
// cannot conceal a new gap, even when the number of uncovered functions falls.
func compareUncovered(out io.Writer, baseline string, funcs []funcScore) (bool, error) {
	newGap := false
	// #nosec G304 -- The local caller selects the baseline with --zero-baseline.
	data, err := os.ReadFile(baseline)
	if err != nil {
		return false, err
	}
	known := map[string]int{}
	for _, name := range strings.Fields(string(data)) {
		known[name]++
	}
	for _, fn := range funcs {
		key := fn.file + ":" + fn.shortName + fn.literalID
		if known[key] > 0 {
			known[key]--
			if fn.cov > 0 {
				if _, err := fmt.Fprintf(out, "go-crap: covered this run %s\n", key); err != nil {
					return false, err
				}
			}
		} else if fn.cov == 0 {
			newGap = true
			if _, err := fmt.Fprintf(out, "go-crap: newly uncovered %s (%s:%d)\n", key, fn.file, fn.startLine); err != nil {
				return false, err
			}
		}
	}
	for _, key := range slices.Sorted(maps.Keys(known)) {
		if known[key] > 0 {
			if _, err := fmt.Fprintf(out, "go-crap: stale zero-baseline entry %s (missing from this build)\n", key); err != nil {
				return false, err
			}
		}
	}
	return newGap, nil
}

func findModuleRoot() (string, string, error) {
	dir, err := os.Getwd()
	if err != nil {
		return "", "", err
	}
	for {
		data, err := fs.ReadFile(os.DirFS(dir), "go.mod")
		if err == nil {
			for _, line := range strings.Split(string(data), "\n") {
				trimmed := strings.TrimSpace(line)
				if rest, ok := strings.CutPrefix(trimmed, "module "); ok {
					name, _, _ := strings.Cut(rest, "//")
					return dir, strings.Trim(strings.TrimSpace(name), `"`), nil
				}
			}
			return "", "", fmt.Errorf("module directive not found in %s", filepath.Join(dir, "go.mod"))
		}
		if !errors.Is(err, fs.ErrNotExist) {
			return "", "", fmt.Errorf("reading %s: %w", filepath.Join(dir, "go.mod"), err)
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			return "", "", errors.New("could not find go.mod in current or parent directories")
		}
		dir = parent
	}
}

func generateCoverage(ctx context.Context, root, profileFile, extraFlags string) error {
	args := []string{"test"}
	args = append(args, strings.Fields(extraFlags)...)
	args = append(args, "-covermode=atomic", "-coverpkg=./...", "-coverprofile="+profileFile, "./...")
	cmd := exec.CommandContext(ctx, "go", args...)
	cmd.Dir = root
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		return fmt.Errorf("go test failed: %w\n%s", err, strings.TrimSpace(stderr.String()))
	}
	return nil
}

func parseCoverProfile(profilePath, modPath string) (map[string][]covBlock, error) {
	// #nosec G304 -- The local caller selects the Go profile with --coverprofile.
	f, err := os.Open(profilePath)
	if err != nil {
		return nil, fmt.Errorf("opening coverprofile %s: %w", profilePath, err)
	}
	defer func() { _ = f.Close() }()

	sc := bufio.NewScanner(f)
	sc.Buffer(make([]byte, 64*1024), 4*1024*1024)
	if !sc.Scan() {
		if readErr := sc.Err(); readErr != nil {
			return nil, fmt.Errorf("reading coverprofile: %w", readErr)
		}
		return nil, errors.New("empty coverprofile")
	}
	switch strings.TrimSpace(sc.Text()) {
	case "mode: set", "mode: count", "mode: atomic":
	default:
		return nil, fmt.Errorf("invalid coverage header %q", sc.Text())
	}
	dedup, err := readBlocks(sc, modPath+"/")
	if err != nil {
		return nil, err
	}
	return groupBlocks(dedup), nil
}

func readBlocks(sc *bufio.Scanner, prefix string) (map[covBlockKey]*covBlock, error) {
	dedup := make(map[covBlockKey]*covBlock)
	for sc.Scan() {
		line := strings.TrimSpace(sc.Text())
		if line == "" {
			continue
		}
		if strings.HasPrefix(line, "mode:") {
			return nil, fmt.Errorf("duplicate coverage header %q", line)
		}

		blk, ok := parseCoverLine(line, prefix)
		if !ok {
			if strings.HasPrefix(line, prefix) {
				return nil, fmt.Errorf("invalid coverage block %q", line)
			}
			continue
		}
		if prev, exists := dedup[blk.covBlockKey]; exists {
			if blk.numStmt != prev.numStmt {
				return nil, fmt.Errorf("conflicting statement counts in coverage block %q", line)
			}
			if blk.count > prev.count {
				prev.count = blk.count
			}
		} else {
			b := blk
			dedup[blk.covBlockKey] = &b
		}
	}
	if err := sc.Err(); err != nil {
		return nil, fmt.Errorf("reading coverprofile: %w", err)
	}
	if len(dedup) == 0 {
		return nil, fmt.Errorf("coverprofile has no blocks for %s", prefix)
	}
	return dedup, nil
}

func groupBlocks(dedup map[covBlockKey]*covBlock) map[string][]covBlock {
	byFile := make(map[string][]covBlock)
	for _, b := range dedup {
		byFile[b.file] = append(byFile[b.file], *b)
	}
	for file := range byFile {
		sort.Slice(byFile[file], func(i, j int) bool {
			if byFile[file][i].startLine != byFile[file][j].startLine {
				return byFile[file][i].startLine < byFile[file][j].startLine
			}
			return byFile[file][i].startCol < byFile[file][j].startCol
		})
	}
	return byFile
}

func parseCoverLine(line, modPrefix string) (covBlock, bool) {
	fields := strings.Fields(line)
	if len(fields) != 3 {
		return covBlock{}, false
	}
	colon := strings.LastIndexByte(fields[0], ':')
	if colon <= 0 {
		return covBlock{}, false
	}
	rawFile := fields[0][:colon]
	if !strings.HasPrefix(rawFile, modPrefix) {
		return covBlock{}, false
	}
	relFile := strings.TrimPrefix(rawFile, modPrefix)

	spanParts := strings.Split(fields[0][colon+1:], ",")
	if len(spanParts) != 2 {
		return covBlock{}, false
	}
	sLine, sCol, ok1 := parseLineCol(spanParts[0])
	eLine, eCol, ok2 := parseLineCol(spanParts[1])
	if !ok1 || !ok2 || eLine < sLine || eLine == sLine && eCol < sCol {
		return covBlock{}, false
	}
	numStmt, err1 := strconv.Atoi(fields[1])
	count, err2 := strconv.ParseInt(fields[2], 10, 64)
	if err1 != nil || err2 != nil || numStmt < 0 || count < 0 {
		return covBlock{}, false
	}
	return covBlock{
		covBlockKey: covBlockKey{
			file:      relFile,
			startLine: sLine,
			startCol:  sCol,
			endLine:   eLine,
			endCol:    eCol,
		},
		numStmt: numStmt,
		count:   count,
	}, true
}

func parseLineCol(s string) (int, int, bool) {
	a, b, ok := strings.Cut(s, ".")
	if !ok {
		return 0, 0, false
	}
	l, err1 := strconv.Atoi(a)
	c, err2 := strconv.Atoi(b)
	if err1 != nil || err2 != nil || l < 1 || c < 1 {
		return 0, 0, false
	}
	return l, c, true
}

func scanModuleFuncs(root string, excludes []string, includeNested bool) ([]funcScore, error) {
	var out []funcScore
	err := walkSources(root, excludes, includeNested, func(name string, src []byte) error {
		fset := token.NewFileSet()
		file, err := parser.ParseFile(fset, name, src, 0)
		if err != nil {
			return fmt.Errorf("parsing %s: %w", name, err)
		}
		out = append(out, fileFunctions(fset, file, name, src)...)
		return nil
	})
	return out, err
}

// SourceHashes fingerprints the files scored by verification, including nested modules.
func SourceHashes() (map[string][sha256.Size]byte, error) {
	cfg, err := loadConfig(".", ".crap.toml")
	if err != nil {
		return nil, err
	}
	files := make(map[string][sha256.Size]byte)
	err = walkSources(".", cfg.exclude, true, func(name string, src []byte) error {
		files[name] = sha256.Sum256(src)
		return nil
	})
	return files, err
}

func walkSources(root string, excludes []string, includeNested bool, visit func(string, []byte) error) error {
	skipDirs := map[string]bool{
		".git": true, "vendor": true, "node_modules": true, "target": true,
		"tmp": true, ".claude": true, "testdata": true,
	}

	return filepath.WalkDir(root, func(p string, d fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		rel, err := filepath.Rel(root, p)
		if err != nil {
			return err
		}
		slashRel := filepath.ToSlash(rel)
		if d.IsDir() {
			if p != root && (skipDirs[d.Name()] || strings.HasPrefix(d.Name(), ".")) {
				return filepath.SkipDir
			}
			if p != root && !includeNested {
				if _, statErr := os.Stat(filepath.Join(p, "go.mod")); statErr == nil {
					return filepath.SkipDir
				}
			}
			if isExcluded(slashRel, excludes) {
				return filepath.SkipDir
			}
			return nil
		}
		src, err := readSource(p, d.Name(), slashRel, excludes)
		if err != nil || src == nil {
			return err
		}
		return visit(slashRel, src)
	})
}

func readSource(p, name, slashRel string, excludes []string) ([]byte, error) {
	if !strings.HasSuffix(name, ".go") || strings.HasSuffix(name, "_test.go") {
		return nil, nil
	}
	matched, err := build.Default.MatchFile(filepath.Dir(p), name)
	if err != nil {
		return nil, err
	}
	if !matched {
		return nil, nil
	}
	if isExcluded(slashRel, excludes) {
		return nil, nil
	}
	// #nosec G304 -- The source path comes from the repository walk.
	src, err := os.ReadFile(p)
	if err != nil {
		return nil, err
	}
	if isGeneratedFile(src) {
		return nil, nil
	}
	return src, nil
}

func isGeneratedFile(src []byte) bool {
	limit := len(src)
	if limit > 2048 {
		limit = 2048
	}
	for _, line := range strings.Split(string(src[:limit]), "\n") {
		if strings.HasPrefix(line, "// Code generated ") && strings.HasSuffix(strings.TrimSpace(line), " DO NOT EDIT.") {
			return true
		}
	}
	return false
}

func isExcluded(slashRel string, excludes []string) bool {
	for _, pat := range excludes {
		clean := strings.TrimSuffix(strings.TrimSpace(pat), "/")
		if clean == "" {
			continue
		}
		if slashRel == clean || strings.HasPrefix(slashRel, clean+"/") {
			return true
		}
		if matched, _ := path.Match(clean, slashRel); matched {
			return true
		}
	}
	return false
}

func formatFuncName(fn *ast.FuncDecl) string {
	if fn.Recv == nil || len(fn.Recv.List) == 0 {
		return fn.Name.Name
	}
	recv := formatExpr(fn.Recv.List[0].Type)
	return "(" + recv + ")." + fn.Name.Name
}

func formatExpr(e ast.Expr) string {
	switch t := e.(type) {
	case *ast.Ident:
		return t.Name
	case *ast.StarExpr:
		return "*" + formatExpr(t.X)
	case *ast.IndexExpr:
		return formatExpr(t.X)
	case *ast.IndexListExpr:
		return formatExpr(t.X)
	default:
		return "_"
	}
}

func cyclomaticComplexity(body *ast.BlockStmt) int {
	cc := 1
	ast.Inspect(body, func(n ast.Node) bool {
		switch node := n.(type) {
		case *ast.FuncLit:
			return false
		case *ast.IfStmt, *ast.ForStmt, *ast.RangeStmt:
			cc++
		case *ast.CaseClause:
			if len(node.List) > 0 {
				cc++
			}
		case *ast.CommClause:
			if node.Comm != nil {
				cc++
			}
		case *ast.BinaryExpr:
			if node.Op == token.LAND || node.Op == token.LOR {
				cc++
			}
		}
		return true
	})
	return cc
}

func scoreFunc(fn *funcScore, fileBlocks []covBlock, missingMode string) {
	total := 0
	covered := 0
	var uncovered []string
blocks:
	for _, b := range fileBlocks {
		if !posInSpan(b.startLine, b.startCol, fn.startLine, fn.startCol, fn.endLine, fn.endCol) {
			continue
		}
		for _, child := range fn.children {
			if posInSpan(b.startLine, b.startCol, child.startLine, child.startCol, child.endLine, child.endCol) {
				continue blocks
			}
		}
		total += b.numStmt
		if b.count > 0 {
			covered += b.numStmt
		} else if len(uncovered) < 6 {
			if b.startLine == b.endLine {
				uncovered = append(uncovered, fmt.Sprintf("L%d", b.startLine))
			} else {
				uncovered = append(uncovered, fmt.Sprintf("L%d-%d", b.startLine, b.endLine))
			}
		}
	}
	fn.totalStmts = total
	fn.coveredStmts = covered
	fn.uncoveredLines = uncovered

	switch {
	case total > 0:
		fn.cov = float64(covered) / float64(total)
	case len(fileBlocks) == 0 && missingMode != "optimistic":
		fn.cov = 0.0
	default:
		fn.cov = 1.0
	}
	uncov := 1.0 - fn.cov
	fn.crap = float64(fn.cc*fn.cc)*uncov*uncov*uncov + float64(fn.cc)
}

func posInSpan(line, col, sLine, sCol, eLine, eCol int) bool {
	if line < sLine || line > eLine {
		return false
	}
	if line == sLine && col < sCol {
		return false
	}
	if line == eLine && col > eCol {
		return false
	}
	return true
}

func matchAllow(fn funcScore, allow []string) (string, bool) {
	for _, entry := range allow {
		if entry == fn.symbol+fn.literalID || entry == fn.file+":"+fn.shortName+fn.literalID {
			return entry, true
		}
	}
	return "", false
}

func parseConfigFile(cfgPath string) (config, error) {
	// #nosec G304 -- The local caller selects the configuration file with --config.
	data, err := os.ReadFile(cfgPath)
	if err != nil {
		return config{}, err
	}
	cfg := config{
		threshold: 15.0,
		missing:   "pessimistic",
	}
	lines := strings.Split(string(data), "\n")
	var currentList string
	for i := 0; i < len(lines); i++ {
		line := stripTOMLComment(lines[i])
		if line == "" {
			continue
		}
		if currentList != "" {
			items, done := parseTOMLArrayFragment(line)
			appendConfigList(&cfg, currentList, items)
			if done {
				currentList = ""
			}
			continue
		}
		key, val, ok := strings.Cut(line, "=")
		if !ok {
			return config{}, fmt.Errorf("invalid config line %d", i+1)
		}
		key = strings.TrimSpace(key)
		val = strings.TrimSpace(val)
		if key == "allow" || key == "exclude" {
			if rest, ok := strings.CutPrefix(val, "["); ok {
				items, done := parseTOMLArrayFragment(rest)
				appendConfigList(&cfg, key, items)
				if !done {
					currentList = key
				}
			} else {
				return config{}, fmt.Errorf("expected list for %q", key)
			}
			continue
		}
		if err := cfg.setOption(key, val); err != nil {
			return config{}, err
		}
	}
	if currentList != "" {
		return config{}, fmt.Errorf("unterminated list %q", currentList)
	}
	return cfg, nil
}

func (cfg *config) setOption(key, val string) error {
	switch key {
	case "threshold":
		v, err := strconv.ParseFloat(val, 64)
		if err != nil {
			return fmt.Errorf("invalid threshold %q: %w", val, err)
		}
		if math.IsNaN(v) || math.IsInf(v, 0) || v < 0 {
			return fmt.Errorf("invalid threshold %q", val)
		}
		cfg.threshold = v
	case "missing":
		cfg.missing = strings.Trim(val, `"'`)
		if cfg.missing != "optimistic" && cfg.missing != "pessimistic" {
			return fmt.Errorf("invalid missing policy %q", val)
		}
	case "uncovered-hints", "uncovered_hints":
		if val != "true" && val != "false" {
			return fmt.Errorf("invalid hints setting %q", val)
		}
		cfg.uncoveredHints = val == "true"
	default:
		return fmt.Errorf("unknown config key %q", key)
	}
	return nil
}

func stripTOMLComment(line string) string {
	inQuote := false
	for i := 0; i < len(line); i++ {
		if line[i] == '"' && (i == 0 || line[i-1] != '\\') {
			inQuote = !inQuote
		} else if line[i] == '#' && !inQuote {
			return strings.TrimSpace(line[:i])
		}
	}
	return strings.TrimSpace(line)
}

func parseTOMLArrayFragment(s string) ([]string, bool) {
	done := false
	if idx := strings.IndexByte(s, ']'); idx >= 0 {
		s = s[:idx]
		done = true
	}
	var out []string
	for _, part := range strings.Split(s, ",") {
		p := strings.TrimSpace(part)
		if p == "" {
			continue
		}
		out = append(out, strings.Trim(p, `"'`))
	}
	return out, done
}

func appendConfigList(cfg *config, name string, items []string) {
	switch name {
	case "allow":
		cfg.allow = append(cfg.allow, items...)
	case "exclude":
		cfg.exclude = append(cfg.exclude, items...)
	}
}

func (opts reportOptions) rows(funcs, violations, zeroCov []funcScore) []funcScore {
	rowsToPrint := violations
	switch {
	case opts.zeroOnly:
		rowsToPrint = zeroCov
	case !opts.failAbove:
		rowsToPrint = funcs
		if opts.top <= 0 {
			opts.top = 25
		}
	}
	if opts.top > 0 && opts.top < len(rowsToPrint) {
		rowsToPrint = rowsToPrint[:opts.top]
	}
	return rowsToPrint
}
