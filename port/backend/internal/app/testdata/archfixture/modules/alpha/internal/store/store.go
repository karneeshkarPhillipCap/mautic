// Package store breaks rule 2 two times: a non-root package of another module,
// and a module that alpha does not depend on.
package store

import (
	_ "archfix/internal/platform/kernel"
	_ "archfix/modules/beta/sub"
	_ "archfix/modules/gamma"
)
