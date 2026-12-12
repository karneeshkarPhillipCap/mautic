package config

import (
	"fmt"
	"os"
	"path/filepath"
	"sort"
)

// BundleConfigFiles lists the files that ParameterLoader::loadDefaultParameters
// reads, in its order: app/bundles/*/Config/config.php, then
// plugins/*/Config/config.php. Each glob is sorted (Symfony Finder sorts the
// glob of each in() dir, and lists dirs in in() order).
func BundleConfigFiles(projectRoot string) ([]string, error) {
	var out []string
	for _, pattern := range []string{
		filepath.Join(projectRoot, "app", "bundles", "*", "Config"),
		filepath.Join(projectRoot, "plugins", "*", "Config"),
	} {
		dirs, err := filepath.Glob(pattern)
		if err != nil {
			return nil, err
		}
		if len(dirs) == 0 {
			// Finder::in() throws DirectoryNotFoundException.
			return nil, fmt.Errorf("config: no dir matches %s", pattern)
		}
		sort.Strings(dirs)
		for _, d := range dirs {
			if st, err := os.Stat(d); err != nil || !st.IsDir() {
				continue
			}
			f := filepath.Join(d, "config.php")
			if isFile(f) { // followLinks: Stat follows links
				out = append(out, f)
			}
		}
	}
	return out, nil
}

// LoadDefaults gives ParameterLoader::$defaultParameters: the merged
// 'parameters' of all bundle config files, plus local_config_path and
// local_root from p. It reads the PHP source and does not run PHP.
// A config file that uses PHP outside the supported subset in its
// 'parameters' is an error that names the file and line.
func LoadDefaults(p Paths, lookupEnv func(string) (string, bool)) (*Array, error) {
	files, err := BundleConfigFiles(p.ProjectRoot)
	if err != nil {
		return nil, err
	}
	res := newClassResolver(p.ProjectRoot, lookupEnv)
	defaults := NewArray()
	for _, f := range files {
		params, err := bundleParameters(f, res, lookupEnv)
		if err != nil {
			return nil, err
		}
		defaults = Merge(defaults, params)
	}
	// getLocalConfigFile(..., true) runs after the bundle files.
	defaults.SetStr("local_config_path", p.LocalConfig)
	if p.HasLocalRoot {
		defaults.SetStr("local_root", p.LocalRoot)
	}
	return defaults, nil
}

var keepParameters = map[string]bool{"parameters": true}

// bundleParameters is ($config = include $file)['parameters'] ?? [].
func bundleParameters(file string, res *classResolver, lookupEnv func(string) (string, bool)) (*Array, error) {
	src, err := os.ReadFile(file)
	if err != nil {
		return nil, fmt.Errorf("config: %w", err)
	}
	if len(src) == 0 {
		// include of an empty file returns 1, and 1['parameters'] ?? [] is [].
		return NewArray(), nil
	}
	stmts, err := parseFile(file, string(src), modeExpr, keepParameters)
	if err != nil {
		return nil, err
	}
	s := &scope{file: file, src: string(src), vars: map[string]Value{}, res: res, env: lookupEnv}
	v, _, err := s.run(stmts)
	if err != nil {
		return nil, err
	}
	// With no return, include gives 1. A non-array value gives
	// $config['parameters'] ?? [] = [] in PHP.
	cfg, isArr := v.(*Array)
	if !isArr {
		return NewArray(), nil
	}
	pv, _ := cfg.GetStr("parameters")
	if pv == nil {
		return NewArray(), nil
	}
	params, isArr := pv.(*Array)
	if !isArr {
		// array_merge() with a non-array is a TypeError.
		return nil, fmt.Errorf("config: %s: 'parameters' is %s, not an array", file, TypeName(pv))
	}
	if err := checkPlain(params); err != nil {
		return nil, fmt.Errorf("config: %s: parameters%w", file, err)
	}
	return params, nil
}
