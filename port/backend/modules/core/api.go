package core

import "mauticgo/modules/core/internal/domain"

// Name is the module name.
const Name = "core"

// RoutePrefix is the route group of the core module. port/proxy/routes.caddy
// sends it to Go.
const RoutePrefix = "/_go"

// Health is the JSON body of GET /_go/health. The type is defined in
// internal/domain, because the handlers cannot import this package (the
// module root imports them); the alias makes it part of the public API.
type Health = domain.Health
