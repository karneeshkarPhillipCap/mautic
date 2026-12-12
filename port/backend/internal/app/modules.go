package app

import (
	"mauticgo/internal/platform/module"
	"mauticgo/modules/core"
)

// Modules is the list of all modules and plugins in the binary. This is the
// only place that names them. The order here is the tie-break order of Sort.
// `make module NAME=x` makes a new module; add its New() here.
func Modules() []module.Module {
	return []module.Module{
		core.New(),
	}
}
