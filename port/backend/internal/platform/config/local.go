package config

import (
	"fmt"
)

// localFiles copies the include part of ParameterLoader::loadLocalParameters
// and ConfigAwareTrait::getConfig: local.php (with $parameters preset to []),
// then parameters_local.php in the same variable scope, each merged with
// array_merge. A missing file is skipped, as PHP does.
func localFiles(p Paths, lookupEnv func(string) (string, bool)) (*Array, error) {
	out := NewArray()
	vars := map[string]Value{}
	if fileExists(p.LocalConfig) {
		vars["parameters"] = NewArray()
		if err := includeStrict(p.LocalConfig, vars, lookupEnv); err != nil {
			return nil, err
		}
		params, err := parametersVar(p.LocalConfig, vars)
		if err != nil {
			return nil, err
		}
		out = Merge(out, params)
	}
	if f := p.ParametersLocal(); fileExists(f) {
		if err := includeStrict(f, vars, lookupEnv); err != nil {
			return nil, err
		}
		params, err := parametersVar(f, vars)
		if err != nil {
			return nil, err
		}
		out = Merge(out, params)
	}
	return out, nil
}

// parametersVar returns $parameters after a file ran. array_merge() with
// anything that is not an array is a TypeError in PHP.
func parametersVar(file string, vars map[string]Value) (*Array, error) {
	v, ok := vars["parameters"]
	if !ok {
		return nil, fmt.Errorf("config: %s: $parameters is not defined", file)
	}
	a, isArr := v.(*Array)
	if !isArr {
		return nil, fmt.Errorf("config: %s: $parameters must be an array, it is %s", file, TypeName(v))
	}
	return a.Clone(), nil
}

// localParameters copies ParameterLoader::loadLocalParameters: the local
// files, then the JSON of the MAUTIC_CONFIG_PARAMETERS environment variable
// (read with getenv), then db_driver = pdo_mysql.
func localParameters(files *Array, getenv func(string) (string, bool)) (*Array, error) {
	out := files.Clone()
	if raw, ok := getenv("MAUTIC_CONFIG_PARAMETERS"); ok && Truthy(raw) {
		v, err := JSONDecode(raw)
		if err != nil {
			return nil, fmt.Errorf("config: MAUTIC_CONFIG_PARAMETERS is not valid JSON: %w", err)
		}
		a, isArr := v.(*Array)
		if !isArr {
			return nil, fmt.Errorf("config: MAUTIC_CONFIG_PARAMETERS must be a JSON object or array, it is %s", TypeName(v))
		}
		out = Merge(out, a)
	}
	out.SetStr("db_driver", "pdo_mysql")
	return out, nil
}
