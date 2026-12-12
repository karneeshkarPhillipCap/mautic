package config

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

// Paths holds the file locations that Mautic computes before it reads its
// configuration. Each field names the PHP code that it copies.
type Paths struct {
	// AppRoot is realpath(<root>/app), the $root of app/config/paths.php.
	AppRoot string
	// ProjectRoot is ParameterLoader::getProjectDirByRoot(AppRoot). It is also
	// the kernel project dir (%kernel.project_dir%) and, in a normal install,
	// %mautic.application_dir%.
	ProjectRoot string
	// LocalConfig is ParameterLoader::getLocalConfigFile(): the local.php path.
	LocalConfig string
	// ConfigBaseDir is ParameterLoader::getLocalConfigBaseDir(). The
	// parameters_local.php file is <ConfigBaseDir>/config/parameters_local.php.
	ConfigBaseDir string
	// LocalRoot is the default "local_root" parameter. HasLocalRoot is false
	// when PHP does not set it (the webroot is the project root).
	LocalRoot    string
	HasLocalRoot bool
	// PathsLocal is the paths_local.php file that was read, or "".
	PathsLocal string
	// LocalConfigSet is false when paths_local.php removed
	// $paths['local_config']. Then PHP does not set local_root.
	LocalConfigSet bool
	// AssetPrefix, Assets and Media are $paths['asset_prefix'],
	// $paths['assets'] and $paths['media'] (relative web paths). The PHP
	// offline error page builds its asset URLs from them.
	AssetPrefix, Assets, Media string
}

// ParametersLocal is the parameters_local.php path.
func (p Paths) ParametersLocal() string {
	return filepath.Join(p.ConfigBaseDir, "config", "parameters_local.php")
}

// WatchFiles are the files whose change can change the local parameters.
func (p Paths) WatchFiles() []string {
	return []string{
		p.LocalConfig,
		p.ParametersLocal(),
		filepath.Join(p.ProjectRoot, "config", "paths_local.php"),
		filepath.Join(p.AppRoot, "config", "paths_local.php"),
	}
}

// ResolvePaths copies the path logic of app/config/paths.php and
// ParameterLoader for the Mautic install at root (the dir that holds app/).
// lookupEnv reads the process environment (PHP getenv()).
func ResolvePaths(root string, lookupEnv func(string) (string, bool)) (Paths, error) {
	appRoot, err := filepath.EvalSymlinks(filepath.Join(root, "app"))
	if err != nil {
		return Paths{}, fmt.Errorf("config: Mautic app dir: %w", err)
	}
	appRoot, err = filepath.Abs(appRoot)
	if err != nil {
		return Paths{}, err
	}
	p := Paths{AppRoot: appRoot, ProjectRoot: projectDirByRoot(appRoot)}

	paths, pathsLocal, err := readPathsArray(p.AppRoot, p.ProjectRoot, lookupEnv)
	if err != nil {
		return Paths{}, err
	}
	p.PathsLocal = pathsLocal
	for _, f := range []struct {
		key string
		dst *string
	}{{"asset_prefix", &p.AssetPrefix}, {"assets", &p.Assets}, {"media", &p.Media}} {
		v, _ := paths.GetStr(f.key)
		if *f.dst, err = ToPHPString(v); err != nil {
			return Paths{}, fmt.Errorf("config: $paths['%s']: %w", f.key, err)
		}
	}

	// TEST_TOKEN + MAUTIC_LOCAL_CONFIG_FILE: a paratest worker config.
	if tok, ok := lookupEnv("TEST_TOKEN"); ok && tok != "" {
		if f, ok := lookupEnv("MAUTIC_LOCAL_CONFIG_FILE"); ok && f != "" {
			paths.SetStr("local_config", f)
		}
	}

	lc, _ := paths.GetStr("local_config")
	if lc == nil { // !isset()
		p.LocalConfig = filepath.Join(p.ProjectRoot, "config", "local.php")
	} else {
		p.LocalConfigSet = true
		s, err := ToPHPString(lc)
		if err != nil {
			return Paths{}, fmt.Errorf("config: $paths['local_config']: %w", err)
		}
		newPath := strings.ReplaceAll(s, "%kernel.project_dir%", p.ProjectRoot)
		oldPath := strings.ReplaceAll(s, "%kernel.project_dir%", p.AppRoot)
		p.LocalConfig = newPath
		// Old installs keep local.php in app/config.
		if !fileExists(newPath) && fileExists(oldPath) {
			p.LocalConfig = oldPath
		}
		if lr, _ := paths.GetStr("local_root"); lr != nil {
			s, err := ToPHPString(lr)
			if err != nil {
				return Paths{}, fmt.Errorf("config: $paths['local_root']: %w", err)
			}
			p.LocalRoot, p.HasLocalRoot = strings.ReplaceAll(s, "%kernel.project_dir%", p.ProjectRoot), true
		} else if w := webrootDir(p.ProjectRoot); w != p.ProjectRoot {
			p.LocalRoot, p.HasLocalRoot = w, true
		}
	}

	// getLocalConfigBaseDir. PHP returns the raw root in the last case,
	// which names the same dir as AppRoot.
	switch {
	case isBasePath(p.AppRoot, p.LocalConfig):
		p.ConfigBaseDir = p.AppRoot
	case isBasePath(p.ProjectRoot, p.LocalConfig):
		p.ConfigBaseDir = p.ProjectRoot
	default:
		p.ConfigBaseDir = p.AppRoot
	}
	return p, nil
}

// readPathsArray gives the $paths array of app/config/paths.php after
// paths_local.php ran. paths.php itself is copied here, because it uses
// PHP (include, if, a static call) that the strict parser does not read.
// TestPHPSourcesUnchanged fails when app/config/paths.php changes.
func readPathsArray(appRoot, projectRoot string, lookupEnv func(string) (string, bool)) (*Array, string, error) {
	paths := NewArray()
	paths.SetStr("themes", "themes")
	paths.SetStr("assets", "app/assets")
	paths.SetStr("media", "media")
	paths.SetStr("asset_prefix", "")
	paths.SetStr("plugins", "plugins")
	paths.SetStr("translations", "translations")
	paths.SetStr("local_config", "%kernel.project_dir%/config/local.php")

	file := ""
	if f := filepath.Join(projectRoot, "config", "paths_local.php"); fileExists(f) {
		file = f
	} else if f := filepath.Join(appRoot, "config", "paths_local.php"); fileExists(f) {
		file = f
	}
	if file != "" {
		vars := map[string]Value{"paths": paths, "root": appRoot, "projectRoot": projectRoot}
		if err := includeStrict(file, vars, lookupEnv); err != nil {
			return nil, "", err
		}
		arr, ok := vars["paths"].(*Array)
		if !ok {
			// array_merge() in paths.php throws a TypeError.
			return nil, "", fmt.Errorf("config: %s: $paths must stay an array, it is %s", file, TypeName(vars["paths"]))
		}
		paths = arr
	}
	return paths, file, nil
}

// includeStrict runs a PHP file of the strict subset with vars as its
// variable scope, like PHP include. vars gets the changed variables.
func includeStrict(file string, vars map[string]Value, lookupEnv func(string) (string, bool)) error {
	src, err := os.ReadFile(file)
	if err != nil {
		return fmt.Errorf("config: %w", err)
	}
	stmts, err := parseFile(file, string(src), modeStrict, nil)
	if err != nil {
		return err
	}
	abs, err := filepath.Abs(file)
	if err != nil {
		return err
	}
	s := &scope{file: abs, src: string(src), vars: vars, env: lookupEnv}
	_, _, err = s.run(stmts)
	return err
}

// projectDirByRoot is ParameterLoader::getProjectDirByRoot: the nearest dir
// above root that has composer.json, else dirname(root).
func projectDirByRoot(root string) string {
	start := filepath.Dir(root)
	for dir := start; ; dir = filepath.Dir(dir) {
		if isFile(filepath.Join(dir, "composer.json")) {
			return dir
		}
		if dir == filepath.Dir(dir) {
			return start
		}
	}
}

// webrootDir is ParameterLoader::getWebrootDir.
func webrootDir(projectRoot string) string {
	data, err := os.ReadFile(filepath.Join(projectRoot, "composer.json"))
	if err != nil {
		return projectRoot
	}
	v, err := JSONDecode(string(data))
	if err != nil {
		return projectRoot
	}
	composer, ok := v.(*Array)
	if !ok {
		return projectRoot
	}
	web := dig(composer, "extra", "mautic-scaffold", "locations", "web-root")
	if web == nil {
		web = dig(composer, "extra", "public-dir")
	}
	if web == nil {
		web = "."
	}
	s, err := ToPHPString(web)
	if err != nil {
		return projectRoot // rtrim() of an array is a TypeError; PHP would fail
	}
	s = strings.TrimRight(s, "/")
	if s == "." || s == "" {
		return projectRoot
	}
	p := projectRoot + "/" + s
	if st, err := os.Stat(p); err == nil && st.IsDir() {
		return p
	}
	return projectRoot
}

// dig is $a['k1']['k2']... ?? null.
func dig(a *Array, keys ...string) Value {
	var cur Value = a
	for _, k := range keys {
		arr, ok := cur.(*Array)
		if !ok {
			return nil
		}
		if cur, ok = arr.GetStr(k); !ok {
			return nil
		}
	}
	return cur
}

// isBasePath is Symfony Path::isBasePath for absolute "/" paths.
func isBasePath(base, p string) bool {
	base, p = filepath.Clean(base), filepath.Clean(p)
	if base == "/" {
		return strings.HasPrefix(p, "/")
	}
	return p == base || strings.HasPrefix(p, base+"/")
}

func fileExists(p string) bool {
	_, err := os.Stat(p)
	return err == nil
}

func isFile(p string) bool {
	st, err := os.Stat(p)
	return err == nil && st.Mode().IsRegular()
}

// includeReturn runs a strict PHP file and returns the value of its return
// statement (1 when it has none, as PHP include does).
func includeReturn(file string, vars map[string]Value, lookupEnv func(string) (string, bool)) (Value, error) {
	src, err := os.ReadFile(file)
	if err != nil {
		return nil, fmt.Errorf("config: %w", err)
	}
	stmts, err := parseFile(file, string(src), modeStrict, nil)
	if err != nil {
		return nil, err
	}
	abs, err := filepath.Abs(file)
	if err != nil {
		return nil, err
	}
	s := &scope{file: abs, src: string(src), vars: vars, env: lookupEnv}
	v, ok, err := s.run(stmts)
	if err != nil {
		return nil, err
	}
	if !ok {
		return int64(1), nil
	}
	return v, nil
}
