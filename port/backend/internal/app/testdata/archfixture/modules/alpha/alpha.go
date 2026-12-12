// Package alpha depends on beta only (see the deps map in arch_test.go).
package alpha

import (
	_ "archfix/internal/phpcompat/fmt"
	_ "archfix/modules/alpha/internal/store"
	_ "archfix/modules/beta"
	_ "archfix/plugins/delta"
)
