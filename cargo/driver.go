package cargo

import (
	"bytes"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"sort"
	"strconv"
	"strings"

	cgen "github.com/TechDufus/go-rust/codegen/c"
	"github.com/TechDufus/go-rust/interp"
	"github.com/TechDufus/go-rust/syntax"
)

// Options configures `gorust cargo build|run|check`.
type Options struct {
	ManifestPath      string
	Package           string
	Bin               string
	Release           bool
	NoDefaultFeatures bool
	Features          []string
	Output            string
	Emit              string
	ProgramArgs       []string
}

type depSpec struct {
	Alias           string // crate name in Rust code (with `-` -> `_`)
	Package         string // Cargo package name
	Path            string // relative path if path dep
	Version         string // semver requirement if registry dep
	Workspace       bool
	Optional        bool
	DefaultFeatures bool
	Features        []string
}

type manifest struct {
	Dir       string
	Path      string
	Name      string
	Version   string
	Edition   syntax.Edition
	Build     string // explicit build script path, or "false"
	LibName   string
	LibPath   string
	ProcMacro bool
	Bins      []binTarget
	Deps      []depSpec
	BuildDeps []depSpec
	Features  map[string][]string
	IsWS      bool
	WSMembers []string
	WSDeps    map[string]depSpec
	WSEdition syntax.Edition
	WSVersion string
}

type binTarget struct {
	Name string
	Path string
}

func parseEdition(s string) syntax.Edition {
	switch s {
	case "2015":
		return syntax.Edition2015
	case "2018":
		return syntax.Edition2018
	case "2021":
		return syntax.Edition2021
	case "2024":
		return syntax.Edition2024
	}
	return 0
}

func strVal(m map[string]any, k string) string {
	if m == nil {
		return ""
	}
	if s, ok := m[k].(string); ok {
		return s
	}
	return ""
}

func strSlice(v any) []string {
	arr, ok := v.([]any)
	if !ok {
		return nil
	}
	var out []string
	for _, x := range arr {
		if s, ok2 := x.(string); ok2 {
			out = append(out, s)
		}
	}
	return out
}

func parseDepTable(tbl map[string]any) []depSpec {
	if tbl == nil {
		return nil
	}
	var keys []string
	for k := range tbl {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	var out []depSpec
	for _, k := range keys {
		d := depSpec{
			Alias:           strings.ReplaceAll(k, "-", "_"),
			Package:         k,
			DefaultFeatures: true,
		}
		switch v := tbl[k].(type) {
		case string:
			d.Version = v
		case map[string]any:
			if pkg := strVal(v, "package"); pkg != "" {
				d.Package = pkg
			}
			d.Path = strVal(v, "path")
			d.Version = strVal(v, "version")
			if ws, ok := v["workspace"].(bool); ok {
				d.Workspace = ws
			}
			if opt, ok := v["optional"].(bool); ok {
				d.Optional = opt
			}
			if df, ok := v["default-features"].(bool); ok {
				d.DefaultFeatures = df
			}
			if df, ok := v["default_features"].(bool); ok {
				d.DefaultFeatures = df
			}
			d.Features = strSlice(v["features"])
		}
		out = append(out, d)
	}
	return out
}

func loadManifest(path string) (*manifest, error) {
	abs, err := filepath.Abs(path)
	if err != nil {
		return nil, err
	}
	data, err := os.ReadFile(abs)
	if err != nil {
		return nil, err
	}
	doc, err := ParseTOML(string(data))
	if err != nil {
		return nil, fmt.Errorf("%s: %w", abs, err)
	}
	dir := filepath.Dir(abs)
	m := &manifest{
		Dir:      dir,
		Path:     abs,
		Features: map[string][]string{},
		WSDeps:   map[string]depSpec{},
	}
	if ws, ok := doc["workspace"].(map[string]any); ok {
		m.IsWS = true
		m.WSMembers = strSlice(ws["members"])
		if wp, ok2 := ws["package"].(map[string]any); ok2 {
			m.WSEdition = parseEdition(strVal(wp, "edition"))
			m.WSVersion = strVal(wp, "version")
		}
		if wd, ok2 := ws["dependencies"].(map[string]any); ok2 {
			for _, ds := range parseDepTable(wd) {
				m.WSDeps[ds.Package] = ds
				m.WSDeps[strings.ReplaceAll(ds.Package, "-", "_")] = ds
			}
		}
	}
	if pkg, ok := doc["package"].(map[string]any); ok {
		m.Name = strVal(pkg, "name")
		m.Version = strVal(pkg, "version")
		if ed := strVal(pkg, "edition"); ed != "" {
			m.Edition = parseEdition(ed)
		}
		switch b := pkg["build"].(type) {
		case string:
			m.Build = b
		case bool:
			if !b {
				m.Build = "false"
			}
		}
	}
	if lib, ok := doc["lib"].(map[string]any); ok {
		m.LibName = strings.ReplaceAll(strVal(lib, "name"), "-", "_")
		if lp := strVal(lib, "path"); lp != "" {
			m.LibPath = filepath.Join(dir, lp)
		}
		if pm, ok2 := lib["proc-macro"].(bool); ok2 && pm {
			m.ProcMacro = true
		}
		if pm, ok2 := lib["proc_macro"].(bool); ok2 && pm {
			m.ProcMacro = true
		}
	}
	if m.LibPath == "" {
		defLib := filepath.Join(dir, "src", "lib.rs")
		if _, err := os.Stat(defLib); err == nil {
			m.LibPath = defLib
		}
	}
	if m.LibName == "" && m.Name != "" {
		m.LibName = strings.ReplaceAll(m.Name, "-", "_")
	}
	if bins, ok := doc["bin"].([]any); ok {
		for _, bi := range bins {
			if bm, ok2 := bi.(map[string]any); ok2 {
				bn := strVal(bm, "name")
				bp := strVal(bm, "path")
				if bp == "" && bn != "" {
					bp = filepath.Join("src", "bin", bn+".rs")
				}
				if bp != "" {
					m.Bins = append(m.Bins, binTarget{Name: bn, Path: filepath.Join(dir, bp)})
				}
			}
		}
	}
	if len(m.Bins) == 0 && m.Name != "" {
		defMain := filepath.Join(dir, "src", "main.rs")
		if _, err := os.Stat(defMain); err == nil {
			m.Bins = append(m.Bins, binTarget{Name: m.Name, Path: defMain})
		}
		// Also check src/bin/*.rs
		if entries, err := os.ReadDir(filepath.Join(dir, "src", "bin")); err == nil {
			for _, ent := range entries {
				if !ent.IsDir() && strings.HasSuffix(ent.Name(), ".rs") {
					bn := strings.TrimSuffix(ent.Name(), ".rs")
					m.Bins = append(m.Bins, binTarget{Name: bn, Path: filepath.Join(dir, "src", "bin", ent.Name())})
				}
			}
		}
	}
	if deps, ok := doc["dependencies"].(map[string]any); ok {
		m.Deps = parseDepTable(deps)
	}
	if bdeps, ok := doc["build-dependencies"].(map[string]any); ok {
		m.BuildDeps = parseDepTable(bdeps)
	}
	if bdeps, ok := doc["build_dependencies"].(map[string]any); ok {
		m.BuildDeps = append(m.BuildDeps, parseDepTable(bdeps)...)
	}
	if targets, ok := doc["target"].(map[string]any); ok {
		for tkey, tv := range targets {
			tm, ok2 := tv.(map[string]any)
			if !ok2 || !targetCfgMatchesHost(tkey) {
				continue
			}
			if td, ok3 := tm["dependencies"].(map[string]any); ok3 {
				m.Deps = append(m.Deps, parseDepTable(td)...)
			}
			if tbd, ok3 := tm["build-dependencies"].(map[string]any); ok3 {
				m.BuildDeps = append(m.BuildDeps, parseDepTable(tbd)...)
			}
			if tbd, ok3 := tm["build_dependencies"].(map[string]any); ok3 {
				m.BuildDeps = append(m.BuildDeps, parseDepTable(tbd)...)
			}
		}
	}
	if feats, ok := doc["features"].(map[string]any); ok {
		for k, v := range feats {
			m.Features[k] = strSlice(v)
		}
	}
	return m, nil
}

func findWorkspaceRoot(startDir string) *manifest {
	dir := startDir
	for {
		cand := filepath.Join(dir, "Cargo.toml")
		if _, err := os.Stat(cand); err == nil {
			if m, err := loadManifest(cand); err == nil && m.IsWS {
				return m
			}
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			return nil
		}
		dir = parent
	}
}

func loadLockVersions(wsDir string) map[string]string {
	out := map[string]string{}
	data, err := os.ReadFile(filepath.Join(wsDir, "Cargo.lock"))
	if err != nil {
		return out
	}
	doc, err := ParseTOML(string(data))
	if err != nil {
		return out
	}
	pkgs, ok := doc["package"].([]any)
	if !ok {
		return out
	}
	for _, pi := range pkgs {
		pm, ok2 := pi.(map[string]any)
		if !ok2 {
			continue
		}
		name := strVal(pm, "name")
		ver := strVal(pm, "version")
		if name != "" && ver != "" {
			out[name] = ver
		}
	}
	return out
}

func findRegistryCrate(pkgName, wantVer string) (string, error) {
	cargoHome := os.Getenv("CARGO_HOME")
	if cargoHome == "" {
		home, _ := os.UserHomeDir()
		cargoHome = filepath.Join(home, ".cargo")
	}
	regSrc := filepath.Join(cargoHome, "registry", "src")
	idxDirs, err := os.ReadDir(regSrc)
	if err != nil {
		return "", fmt.Errorf("crate `%s` not found in %s (run `cargo fetch` to populate registry cache)", pkgName, regSrc)
	}
	if wantVer != "" {
		wantVer = strings.TrimLeft(wantVer, "^~=> ")
	}
	var bestPath string
	var bestVer string
	prefix := pkgName + "-"
	for _, idx := range idxDirs {
		if !idx.IsDir() {
			continue
		}
		base := filepath.Join(regSrc, idx.Name())
		// Exact version match first
		if wantVer != "" {
			exact := filepath.Join(base, prefix+wantVer, "Cargo.toml")
			if _, err := os.Stat(exact); err == nil {
				return exact, nil
			}
		}
		entries, err := os.ReadDir(base)
		if err != nil {
			continue
		}
		for _, e := range entries {
			if !e.IsDir() || !strings.HasPrefix(e.Name(), prefix) {
				continue
			}
			ver := strings.TrimPrefix(e.Name(), prefix)
			if len(ver) == 0 || ver[0] < '0' || ver[0] > '9' {
				continue
			}
			cand := filepath.Join(base, e.Name(), "Cargo.toml")
			if _, err := os.Stat(cand); err != nil {
				continue
			}
			if wantVer != "" && strings.HasPrefix(ver, wantVer) {
				return cand, nil
			}
			if bestPath == "" || compareSemver(ver, bestVer) > 0 {
				bestPath = cand
				bestVer = ver
			}
		}
	}
	if bestPath != "" {
		return bestPath, nil
	}
	return "", fmt.Errorf("crate `%s` (%s) not found in %s", pkgName, wantVer, regSrc)
}

func compareSemver(a, b string) int {
	pa := strings.Split(strings.SplitN(a, "-", 2)[0], ".")
	pb := strings.Split(strings.SplitN(b, "-", 2)[0], ".")
	for i := 0; i < 3; i++ {
		var na, nb int
		if i < len(pa) {
			na, _ = strconv.Atoi(pa[i])
		}
		if i < len(pb) {
			nb, _ = strconv.Atoi(pb[i])
		}
		if na != nb {
			if na > nb {
				return 1
			}
			return -1
		}
	}
	return 0
}

type resolvedCrate struct {
	Manifest  *manifest
	Alias     string
	Features  map[string]bool
	Cfgs      []string
	Envs      map[string]string
	LinkFlags []string
	OutDir    string
}

func expandFeatures(m *manifest, enabled map[string]bool) (depFeats map[string][]string, optDeps map[string]bool) {
	depFeats = map[string][]string{}
	optDeps = map[string]bool{}
	changed := true
	for changed {
		changed = false
		for f := range enabled {
			for _, sub := range m.Features[f] {
				if strings.HasPrefix(sub, "dep:") {
					dep := strings.TrimPrefix(sub, "dep:")
					optDeps[dep] = true
					continue
				}
				if slash := strings.IndexByte(sub, '/'); slash >= 0 {
					dep := sub[:slash]
					feat := sub[slash+1:]
					weak := strings.HasSuffix(dep, "?")
					if weak {
						dep = strings.TrimSuffix(dep, "?")
					} else {
						optDeps[dep] = true
					}
					depFeats[dep] = append(depFeats[dep], feat)
					continue
				}
				optDeps[sub] = true
				if !enabled[sub] {
					enabled[sub] = true
					changed = true
				}
			}
		}
	}
	return depFeats, optDeps
}

func splitSemver(ver string) (major, minor, patch, pre string) {
	v := ver
	if plus := strings.IndexByte(v, '+'); plus >= 0 {
		v = v[:plus]
	}
	if dash := strings.IndexByte(v, '-'); dash >= 0 {
		pre = v[dash+1:]
		v = v[:dash]
	}
	parts := strings.Split(v, ".")
	if len(parts) > 0 {
		major = parts[0]
	}
	if len(parts) > 1 {
		minor = parts[1]
	}
	if len(parts) > 2 {
		patch = parts[2]
	}
	return
}

func resolveCrateGraph(root *manifest, rootDeps []depSpec, rootFeats map[string]bool, wsM *manifest, lockVers map[string]string) ([]*resolvedCrate, error) {
	var ordered []*resolvedCrate
	visited := map[string]*resolvedCrate{}
	visiting := map[string]bool{}

	var resolveDeps func(cur *manifest, deps []depSpec, feats map[string]bool) error
	resolveDeps = func(cur *manifest, deps []depSpec, feats map[string]bool) error {
		depFeats, optDeps := expandFeatures(cur, feats)
		for _, d := range deps {
			depKey := d.Package
			aliasDash := strings.ReplaceAll(d.Alias, "_", "-")
			if d.Optional {
				if !optDeps[d.Package] && !optDeps[d.Alias] && !optDeps[aliasDash] &&
					!feats[d.Package] && !feats[d.Alias] && !feats[aliasDash] {
					continue
				}
			}
			resolved := d
			resolved.Features = append([]string{}, d.Features...)
			for _, k := range []string{depKey, d.Alias, aliasDash} {
				if k != "" {
					resolved.Features = append(resolved.Features, depFeats[k]...)
				}
			}
			if d.Workspace && wsM != nil {
				if wsd, ok := wsM.WSDeps[d.Package]; ok {
					resolved.Path = wsd.Path
					resolved.Version = wsd.Version
					if resolved.Package == "" {
						resolved.Package = wsd.Package
					}
					if !wsd.DefaultFeatures {
						resolved.DefaultFeatures = false
					}
					resolved.Features = append(append([]string{}, wsd.Features...), d.Features...)
				}
			}
			var depManifestPath string
			if resolved.Path != "" {
				if filepath.IsAbs(resolved.Path) {
					depManifestPath = filepath.Join(resolved.Path, "Cargo.toml")
				} else {
					baseDir := cur.Dir
					if d.Workspace && wsM != nil {
						baseDir = wsM.Dir
					}
					depManifestPath = filepath.Join(baseDir, resolved.Path, "Cargo.toml")
				}
			} else {
				wantVer := lockVers[resolved.Package]
				if wantVer == "" {
					wantVer = resolved.Version
				}
				var err error
				depManifestPath, err = findRegistryCrate(resolved.Package, wantVer)
				if err != nil {
					return err
				}
			}
			dm, err := loadManifest(depManifestPath)
			if err != nil {
				return err
			}
			if dm.Edition == 0 && wsM != nil && wsM.WSEdition != 0 {
				dm.Edition = wsM.WSEdition
			}
			if dm.Edition == 0 {
				dm.Edition = syntax.Edition2021
			}
			key := dm.Path
			if rc, ok := visited[key]; ok {
				added := false
				want := resolved.Features
				if resolved.DefaultFeatures {
					// A second dependent that keeps default features turns
					// them on for everyone (cargo's feature unification).
					if _, hasDef := dm.Features["default"]; hasDef {
						want = append([]string{"default"}, want...)
					}
				}
				for _, f := range want {
					if !rc.Features[f] {
						rc.Features[f] = true
						added = true
					}
				}
				if added {
					if err := resolveDeps(dm, dm.Deps, rc.Features); err != nil {
						return err
					}
				}
				continue
			}
			if visiting[key] {
				continue
			}
			visiting[key] = true
			df := map[string]bool{}
			if resolved.DefaultFeatures {
				if _, hasDef := dm.Features["default"]; hasDef {
					df["default"] = true
				}
			}
			for _, f := range resolved.Features {
				df[f] = true
			}
			if err := resolveDeps(dm, dm.Deps, df); err != nil {
				return err
			}
			delete(visiting, key)
			rc := &resolvedCrate{
				Manifest: dm,
				Alias:    resolved.Alias,
				Features: df,
				Envs:     map[string]string{},
			}
			if rc.Alias == "" {
				rc.Alias = dm.LibName
			}
			visited[key] = rc
			ordered = append(ordered, rc)
		}
		return nil
	}
	if err := resolveDeps(root, rootDeps, rootFeats); err != nil {
		return nil, err
	}
	return ordered, nil
}

func crateToExternSpec(rc *resolvedCrate, release bool) interp.ExternCrateSpec {
	cfgs := append([]string{}, rc.Cfgs...)
	for f := range rc.Features {
		cfgs = append(cfgs, fmt.Sprintf(`feature="%s"`, f))
	}
	if release {
		cfgs = append(cfgs, syntax.ReleaseCfgSpec)
	}
	vMaj, vMin, vPat, vPre := splitSemver(rc.Manifest.Version)
	envs := map[string]string{
		"CARGO_MANIFEST_DIR":      rc.Manifest.Dir,
		"CARGO_PKG_NAME":          rc.Manifest.Name,
		"CARGO_PKG_VERSION":       rc.Manifest.Version,
		"CARGO_PKG_VERSION_MAJOR": vMaj,
		"CARGO_PKG_VERSION_MINOR": vMin,
		"CARGO_PKG_VERSION_PATCH": vPat,
		"CARGO_PKG_VERSION_PRE":   vPre,
	}
	if rc.OutDir != "" {
		envs["OUT_DIR"] = rc.OutDir
	}
	for k, v := range rc.Envs {
		envs[k] = v
	}
	return interp.ExternCrateSpec{
		Name:    rc.Alias,
		Path:    rc.Manifest.LibPath,
		Edition: rc.Manifest.Edition,
		Cfg:     cfgs,
		Envs:    envs,
	}
}

func runBuildScript(rc *resolvedCrate, wsM *manifest, lockVers map[string]string, release bool, stderr io.Writer) error {
	m := rc.Manifest
	if m.Build == "false" {
		return nil
	}
	buildPath := filepath.Join(m.Dir, "build.rs")
	if m.Build != "" {
		buildPath = filepath.Join(m.Dir, m.Build)
	}
	if _, err := os.Stat(buildPath); err != nil {
		return nil
	}
	src, err := os.ReadFile(buildPath)
	if err != nil {
		return err
	}
	var buildExterns []interp.ExternCrateSpec
	var buildCleanup []string
	defer func() {
		for _, d := range buildCleanup {
			os.RemoveAll(d)
		}
	}()
	if len(m.BuildDeps) > 0 {
		bOrdered, err := resolveCrateGraph(m, m.BuildDeps, rc.Features, wsM, lockVers)
		if err != nil {
			fmt.Fprintf(stderr, "warning: build-dependencies for `%s` failed to resolve: %v\n", m.Name, err)
		} else {
			for _, brc := range bOrdered {
				if err := runBuildScript(brc, wsM, lockVers, release, stderr); err != nil {
					fmt.Fprintf(stderr, "warning: build-dep build.rs for `%s` failed: %v\n", brc.Manifest.Name, err)
				}
				if brc.OutDir != "" {
					buildCleanup = append(buildCleanup, brc.OutDir)
				}
				if brc.Manifest.LibPath != "" {
					buildExterns = append(buildExterns, crateToExternSpec(brc, release))
				}
			}
		}
	}
	outDir, err := os.MkdirTemp("", "gorust-out-"+m.LibName+"-*")
	if err != nil {
		return err
	}
	rc.OutDir = outDir
	binPath := filepath.Join(outDir, "build_script")
	var bOut, bErr bytes.Buffer
	ed := m.Edition
	if ed == 0 {
		ed = syntax.Edition2021
	}
	// Cargo sets CARGO_PKG_* / CARGO_MANIFEST_DIR for the build script's
	// compilation too (env! in build.rs, e.g. crossbeam-utils).
	restore := map[string]*string{}
	for k, v := range crateToExternSpec(rc, release).Envs {
		if k == "OUT_DIR" {
			continue
		}
		if old, ok := os.LookupEnv(k); ok {
			restore[k] = &old
		} else {
			restore[k] = nil
		}
		os.Setenv(k, v)
	}
	code := cgen.Build(buildPath, string(src), cgen.BuildOptions{
		Edition:   ed,
		Externs:   buildExterns,
		Output:    binPath,
		CrateName: "build_script_build",
	}, &bOut, &bErr)
	for k, old := range restore {
		if old == nil {
			os.Unsetenv(k)
		} else {
			os.Setenv(k, *old)
		}
	}
	if code != 0 {
		fmt.Fprintf(stderr, "warning: build.rs for `%s` failed to compile: %s\n", m.Name, strings.TrimSpace(bErr.String()))
		return nil
	}
	cmd := exec.Command(binPath)
	cmd.Dir = m.Dir
	profile := "debug"
	optLevel := "0"
	if release {
		profile = "release"
		optLevel = "3"
	}
	target := hostTriple()
	rustcBin := os.Getenv("RUSTC")
	if rustcBin == "" {
		if p, err := exec.LookPath("rustc"); err == nil {
			rustcBin = p
		} else {
			rustcBin = "rustc"
		}
	}
	targetArch := runtime.GOARCH
	if targetArch == "amd64" {
		targetArch = "x86_64"
	} else if targetArch == "arm64" {
		targetArch = "aarch64"
	}
	targetOS := runtime.GOOS
	if targetOS == "darwin" {
		targetOS = "macos"
	}
	targetFamily := "unix"
	if targetOS == "windows" {
		targetFamily = "windows"
	}
	verMaj, verMin, verPat, verPre := splitSemver(m.Version)
	debugStr := "true"
	if release {
		debugStr = "false"
	}
	env := append(os.Environ(),
		"OUT_DIR="+outDir,
		"CARGO_MANIFEST_DIR="+m.Dir,
		"CARGO_PKG_NAME="+m.Name,
		"CARGO_PKG_VERSION="+m.Version,
		"CARGO_PKG_VERSION_MAJOR="+verMaj,
		"CARGO_PKG_VERSION_MINOR="+verMin,
		"CARGO_PKG_VERSION_PATCH="+verPat,
		"CARGO_PKG_VERSION_PRE="+verPre,
		"PROFILE="+profile,
		"OPT_LEVEL="+optLevel,
		"DEBUG="+debugStr,
		"NUM_JOBS="+fmt.Sprintf("%d", runtime.NumCPU()),
		"TARGET="+target,
		"HOST="+target,
		"RUSTC="+rustcBin,
		"CARGO_CFG_TARGET_ARCH="+targetArch,
		"CARGO_CFG_TARGET_OS="+targetOS,
		"CARGO_CFG_TARGET_FAMILY="+targetFamily,
		"CARGO_CFG_TARGET_POINTER_WIDTH=64",
		"CARGO_CFG_TARGET_ENDIAN=little",
	)
	for f := range rc.Features {
		env = append(env, "CARGO_FEATURE_"+strings.ToUpper(strings.ReplaceAll(f, "-", "_"))+"=1")
	}
	cmd.Env = env
	var runOut, runErr bytes.Buffer
	cmd.Stdout = &runOut
	cmd.Stderr = &runErr
	if err := cmd.Run(); err != nil {
		return fmt.Errorf("build.rs for `%s` failed: %v\n%s", m.Name, err, runErr.String())
	}
	for _, line := range strings.Split(runOut.String(), "\n") {
		line = strings.TrimSpace(line)
		var directive string
		switch {
		case strings.HasPrefix(line, "cargo::"):
			directive = strings.TrimPrefix(line, "cargo::")
		case strings.HasPrefix(line, "cargo:"):
			directive = strings.TrimPrefix(line, "cargo:")
		default:
			continue
		}
		switch {
		case strings.HasPrefix(directive, "rustc-cfg="):
			rc.Cfgs = append(rc.Cfgs, strings.TrimPrefix(directive, "rustc-cfg="))
		case strings.HasPrefix(directive, "rustc-env="):
			kv := strings.TrimPrefix(directive, "rustc-env=")
			if eq := strings.IndexByte(kv, '='); eq > 0 {
				rc.Envs[kv[:eq]] = kv[eq+1:]
			}
		case strings.HasPrefix(directive, "rustc-link-lib="):
			lib := strings.TrimPrefix(directive, "rustc-link-lib=")
			if idx := strings.LastIndexByte(lib, '='); idx >= 0 {
				lib = lib[idx+1:]
			}
			rc.LinkFlags = append(rc.LinkFlags, "-l"+lib)
		case strings.HasPrefix(directive, "rustc-link-search="):
			dir := strings.TrimPrefix(directive, "rustc-link-search=")
			if idx := strings.IndexByte(dir, '='); idx >= 0 {
				dir = dir[idx+1:]
			}
			rc.LinkFlags = append(rc.LinkFlags, "-L"+dir)
		}
	}
	return nil
}

func hostTriple() string {
	arch := "x86_64"
	if runtime.GOARCH == "arm64" {
		arch = "aarch64"
	}
	switch runtime.GOOS {
	case "darwin":
		return arch + "-apple-darwin"
	case "windows":
		return arch + "-pc-windows-msvc"
	default:
		return arch + "-unknown-linux-gnu"
	}
}

func targetCfgMatchesHost(spec string) bool {
	spec = strings.TrimSpace(spec)
	if spec == hostTriple() {
		return true
	}
	if strings.HasPrefix(spec, "cfg(") && strings.HasSuffix(spec, ")") {
		inner := spec[4 : len(spec)-1]
		toks, err := syntax.Lex("Cargo.toml", inner, syntax.Edition2021)
		if err != nil {
			return false
		}
		return syntax.EvalCfg(toks)
	}
	return false
}

// RunCommand executes `gorust cargo <build|run|check> [flags...]`.
func RunCommand(subcmd string, args []string, stdin io.Reader, stdout, stderr io.Writer) int {
	var opts Options
	for i := 0; i < len(args); i++ {
		a := args[i]
		if a == "--" {
			opts.ProgramArgs = args[i+1:]
			break
		}
		switch {
		case a == "--release" || a == "-r":
			opts.Release = true
		case a == "--no-default-features":
			opts.NoDefaultFeatures = true
		case a == "--manifest-path" && i+1 < len(args):
			i++
			opts.ManifestPath = args[i]
		case strings.HasPrefix(a, "--manifest-path="):
			opts.ManifestPath = strings.TrimPrefix(a, "--manifest-path=")
		case (a == "-p" || a == "--package") && i+1 < len(args):
			i++
			opts.Package = args[i]
		case strings.HasPrefix(a, "--package="):
			opts.Package = strings.TrimPrefix(a, "--package=")
		case a == "--bin" && i+1 < len(args):
			i++
			opts.Bin = args[i]
		case strings.HasPrefix(a, "--bin="):
			opts.Bin = strings.TrimPrefix(a, "--bin=")
		case (a == "-F" || a == "--features") && i+1 < len(args):
			i++
			for _, f := range strings.FieldsFunc(args[i], func(r rune) bool { return r == ',' || r == ' ' }) {
				opts.Features = append(opts.Features, f)
			}
		case strings.HasPrefix(a, "--features="):
			for _, f := range strings.FieldsFunc(strings.TrimPrefix(a, "--features="), func(r rune) bool { return r == ',' || r == ' ' }) {
				opts.Features = append(opts.Features, f)
			}
		case a == "-o" && i+1 < len(args):
			i++
			opts.Output = args[i]
		case strings.HasPrefix(a, "--emit="):
			opts.Emit = strings.TrimPrefix(a, "--emit=")
		default:
			fmt.Fprintf(stderr, "error: unknown cargo flag %q\n", a)
			return 2
		}
	}

	manifestPath := opts.ManifestPath
	if manifestPath == "" {
		cwd, _ := os.Getwd()
		manifestPath = filepath.Join(cwd, "Cargo.toml")
	}
	rootM, err := loadManifest(manifestPath)
	if err != nil {
		fmt.Fprintf(stderr, "error: %v\n", err)
		return 1
	}
	wsM := rootM
	if !wsM.IsWS {
		if found := findWorkspaceRoot(rootM.Dir); found != nil {
			wsM = found
		}
	}

	// Select target package if root manifest is a virtual workspace or `-p` was given.
	targetM := rootM
	if (rootM.Name == "" && rootM.IsWS) || opts.Package != "" {
		if wsM == nil || !wsM.IsWS {
			fmt.Fprintf(stderr, "error: -p specified outside workspace\n")
			return 1
		}
		var memberManifests []*manifest
		for _, pat := range wsM.WSMembers {
			matches, _ := filepath.Glob(filepath.Join(wsM.Dir, pat))
			for _, dir := range matches {
				cm, err := loadManifest(filepath.Join(dir, "Cargo.toml"))
				if err == nil {
					memberManifests = append(memberManifests, cm)
				}
			}
		}
		if opts.Package != "" {
			found := false
			for _, mm := range memberManifests {
				if mm.Name == opts.Package {
					targetM = mm
					found = true
					break
				}
			}
			if !found {
				fmt.Fprintf(stderr, "error: workspace package `%s` not found\n", opts.Package)
				return 1
			}
		} else {
			// Pick first member with a binary (or first member for check).
			for _, mm := range memberManifests {
				if len(mm.Bins) > 0 {
					targetM = mm
					break
				}
			}
			if targetM.Name == "" && len(memberManifests) > 0 {
				targetM = memberManifests[0]
			}
		}
	}
	if targetM.Edition == 0 && wsM != nil && wsM.WSEdition != 0 {
		targetM.Edition = wsM.WSEdition
	}
	if targetM.Edition == 0 {
		targetM.Edition = syntax.Edition2021
	}
	if targetM.Version == "" && wsM != nil {
		targetM.Version = wsM.WSVersion
	}

	lockVers := map[string]string{}
	if wsM != nil {
		lockVers = loadLockVersions(wsM.Dir)
	}
	if len(lockVers) == 0 {
		lockVers = loadLockVersions(targetM.Dir)
	}

	rootFeats := map[string]bool{}
	if !opts.NoDefaultFeatures {
		if _, hasDef := targetM.Features["default"]; hasDef {
			rootFeats["default"] = true
		}
	}
	for _, f := range opts.Features {
		rootFeats[f] = true
	}
	ordered, err := resolveCrateGraph(targetM, targetM.Deps, rootFeats, wsM, lockVers)
	if err != nil {
		fmt.Fprintf(stderr, "error: %v\n", err)
		return 1
	}

	// Helper to compute which non-proc-macro crates are reachable from a manifest.
	byPkg := map[string]*resolvedCrate{}
	for _, rc := range ordered {
		byPkg[rc.Manifest.Name] = rc
		if rc.Alias != "" {
			byPkg[rc.Alias] = rc
		}
	}
	reachableFrom := func(root *manifest, feats map[string]bool) map[*resolvedCrate]bool {
		vis := map[*resolvedCrate]bool{}
		var walk func(m *manifest, f map[string]bool)
		walk = func(m *manifest, f map[string]bool) {
			_, optDeps := expandFeatures(m, f)
			for _, dep := range m.Deps {
				if dep.Optional && !optDeps[dep.Alias] && !optDeps[dep.Package] {
					continue
				}
				rc := byPkg[dep.Package]
				if rc == nil {
					rc = byPkg[dep.Alias]
				}
				if rc == nil || rc.Manifest.ProcMacro || vis[rc] {
					continue
				}
				vis[rc] = true
				walk(rc.Manifest, rc.Features)
			}
		}
		walk(root, feats)
		return vis
	}
	targetReachable := reachableFrom(targetM, rootFeats)

	// Execute build.rs scripts & collect extern specs + proc-macros + link flags.
	var allExterns []interp.ExternCrateSpec
	externByRC := map[*resolvedCrate]interp.ExternCrateSpec{}
	var externs []interp.ExternCrateSpec
	var procMacros []interp.ProcMacroSpec
	var linkFlags []string
	var cleanupDirs []string
	defer func() {
		if os.Getenv("GORUST_KEEP_PROCMACRO") == "" {
			for _, d := range cleanupDirs {
				os.RemoveAll(d)
			}
		}
	}()

	for _, rc := range ordered {
		if err := runBuildScript(rc, wsM, lockVers, opts.Release, stderr); err != nil {
			fmt.Fprintf(stderr, "error: %v\n", err)
			return 1
		}
		if rc.OutDir != "" {
			cleanupDirs = append(cleanupDirs, rc.OutDir)
		}
		linkFlags = append(linkFlags, rc.LinkFlags...)
		if rc.Manifest.ProcMacro {
			pmReach := reachableFrom(rc.Manifest, rc.Features)
			var pmExterns []interp.ExternCrateSpec
			for _, depRC := range ordered {
				if pmReach[depRC] {
					if sp, ok := externByRC[depRC]; ok {
						pmExterns = append(pmExterns, sp)
					}
				}
			}
			specs, pmDir, err := compileProcMacroCrate(rc, pmExterns, opts.Release, stderr)
			if err != nil {
				fmt.Fprintf(stderr, "error: %v\n", err)
				return 1
			}
			if pmDir != "" {
				cleanupDirs = append(cleanupDirs, pmDir)
			}
			procMacros = append(procMacros, specs...)
			continue
		}
		if rc.Manifest.LibPath != "" {
			spec := crateToExternSpec(rc, opts.Release)
			allExterns = append(allExterns, spec)
			externByRC[rc] = spec
			if targetReachable[rc] {
				externs = append(externs, spec)
			}
		}
	}
	_ = allExterns
	// `proc_macro` is a sysroot crate: ordinary crates may `extern crate
	// proc_macro;` too (quote, syn and proc-macro2 with their default
	// `proc-macro` feature), where `proc_macro::is_available()` is false.
	if pmSpec, pmDir, err := procMacroRuntimeExtern(); err == nil {
		cleanupDirs = append(cleanupDirs, pmDir)
		externs = append([]interp.ExternCrateSpec{pmSpec}, externs...)
	} else {
		fmt.Fprintf(stderr, "error: %v\n", err)
		return 1
	}

	// If the target package itself has a lib.rs AND we are building a bin, expose the package's own lib as an extern crate!
	rootRC := &resolvedCrate{Manifest: targetM, Alias: targetM.LibName, Features: rootFeats, Envs: map[string]string{}}
	if err := runBuildScript(rootRC, wsM, lockVers, opts.Release, stderr); err != nil {
		fmt.Fprintf(stderr, "error: %v\n", err)
		return 1
	}
	if rootRC.OutDir != "" {
		cleanupDirs = append(cleanupDirs, rootRC.OutDir)
	}
	linkFlags = append(linkFlags, rootRC.LinkFlags...)
	rootCfgs := append([]string{}, rootRC.Cfgs...)
	for f := range rootFeats {
		rootCfgs = append(rootCfgs, fmt.Sprintf(`feature="%s"`, f))
	}
	if opts.Release {
		rootCfgs = append(rootCfgs, syntax.ReleaseCfgSpec)
	}

	// Set CARGO_PKG_* & OUT_DIR environment variables for env!() / include!() macros.
	origEnvs := map[string]string{}
	setEnv := func(k, v string) {
		if _, saved := origEnvs[k]; !saved {
			origEnvs[k] = os.Getenv(k)
		}
		os.Setenv(k, v)
	}
	defer func() {
		for k, v := range origEnvs {
			if v == "" {
				os.Unsetenv(k)
			} else {
				os.Setenv(k, v)
			}
		}
	}()
	rMaj, rMin, rPat, rPre := splitSemver(targetM.Version)
	setEnv("CARGO_MANIFEST_DIR", targetM.Dir)
	setEnv("CARGO_PKG_NAME", targetM.Name)
	setEnv("CARGO_PKG_VERSION", targetM.Version)
	setEnv("CARGO_PKG_VERSION_MAJOR", rMaj)
	setEnv("CARGO_PKG_VERSION_MINOR", rMin)
	setEnv("CARGO_PKG_VERSION_PATCH", rPat)
	setEnv("CARGO_PKG_VERSION_PRE", rPre)
	if rootRC.OutDir != "" {
		setEnv("OUT_DIR", rootRC.OutDir)
	}
	for k, v := range rootRC.Envs {
		setEnv(k, v)
	}

	// Pick entry file (bin or lib for check).
	var entryFile string
	var binName string
	if subcmd == "check" && len(targetM.Bins) == 0 && targetM.LibPath != "" {
		entryFile = targetM.LibPath
	} else {
		if opts.Bin != "" {
			for _, b := range targetM.Bins {
				if b.Name == opts.Bin {
					entryFile = b.Path
					binName = b.Name
					break
				}
			}
			if entryFile == "" {
				fmt.Fprintf(stderr, "error: binary target `%s` not found in %s\n", opts.Bin, targetM.Path)
				return 1
			}
		} else if len(targetM.Bins) > 0 {
			entryFile = targetM.Bins[0].Path
			binName = targetM.Bins[0].Name
		} else if targetM.LibPath != "" {
			entryFile = targetM.LibPath
		} else {
			fmt.Fprintf(stderr, "error: no bin or lib target found in %s\n", targetM.Path)
			return 1
		}
	}
	// If building a binary in a package that also has src/lib.rs, include the package's own lib crate!
	if targetM.LibPath != "" && entryFile != targetM.LibPath {
		externs = append(externs, interp.ExternCrateSpec{
			Name:    targetM.LibName,
			Path:    targetM.LibPath,
			Edition: targetM.Edition,
			Cfg:     rootCfgs,
		})
	}

	entrySrc, err := os.ReadFile(entryFile)
	if err != nil {
		fmt.Fprintf(stderr, "error: %v\n", err)
		return 1
	}

	rootCrate := binName
	if rootCrate == "" {
		rootCrate = targetM.Name
	}
	if entryFile == targetM.LibPath && targetM.LibName != "" {
		rootCrate = targetM.LibName
	}
	rootCrate = strings.ReplaceAll(rootCrate, "-", "_")

	switch subcmd {
	case "check":
		ct := "bin"
		if entryFile == targetM.LibPath {
			ct = "lib"
		}
		return interp.CheckWithOptions(entryFile, string(entrySrc), targetM.Edition, interp.CheckOptions{
			CrateType:  ct,
			Cfg:        rootCfgs,
			Externs:    externs,
			ProcMacros: procMacros,
			CrateName:  rootCrate,
		}, stderr)

	case "build":
		outPath := opts.Output
		if outPath == "" && (opts.Emit == "" || opts.Emit == "bin") {
			profDir := "debug"
			if opts.Release {
				profDir = "release"
			}
			baseDir := targetM.Dir
			if wsM != nil && wsM.IsWS {
				baseDir = wsM.Dir
			}
			targetDir := filepath.Join(baseDir, "target", profDir)
			_ = os.MkdirAll(targetDir, 0o755)
			if binName == "" {
				binName = targetM.Name
			}
			outPath = filepath.Join(targetDir, binName)
		}
		return cgen.Build(entryFile, string(entrySrc), cgen.BuildOptions{
			Edition:    targetM.Edition,
			Cfg:        rootCfgs,
			Externs:    externs,
			ProcMacros: procMacros,
			CrateName:  rootCrate,
			Optimize:   opts.Release,
			Output:     outPath,
			Emit:       opts.Emit,
			LinkFlags:  linkFlags,
		}, stdout, stderr)

	case "run":
		// Build native binary into target/<profile>/<bin> and execute it directly!
		profDir := "debug"
		if opts.Release {
			profDir = "release"
		}
		baseDir := targetM.Dir
		if wsM != nil && wsM.IsWS {
			baseDir = wsM.Dir
		}
		targetDir := filepath.Join(baseDir, "target", profDir)
		_ = os.MkdirAll(targetDir, 0o755)
		if binName == "" {
			binName = targetM.Name
		}
		outPath := filepath.Join(targetDir, binName)
		if code := cgen.Build(entryFile, string(entrySrc), cgen.BuildOptions{
			Edition:    targetM.Edition,
			Cfg:        rootCfgs,
			Externs:    externs,
			ProcMacros: procMacros,
			CrateName:  rootCrate,
			Optimize:   opts.Release,
			Output:     outPath,
			LinkFlags:  linkFlags,
		}, stdout, stderr); code != 0 {
			return code
		}
		cmd := exec.Command(outPath, opts.ProgramArgs...)
		cmd.Stdin = stdin
		cmd.Stdout = stdout
		cmd.Stderr = stderr
		if err := cmd.Run(); err != nil {
			if ee, ok := err.(*exec.ExitError); ok {
				return ee.ExitCode()
			}
			fmt.Fprintf(stderr, "error running %s: %v\n", outPath, err)
			return 1
		}
		return 0

	default:
		fmt.Fprintf(stderr, "error: unsupported cargo subcommand %q (supported: build, run, check)\n", subcmd)
		return 2
	}
}
